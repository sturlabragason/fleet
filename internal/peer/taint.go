package peer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The taint gate (DESIGN §6.13, ADR-116 a). Once an admiral has been shown
// remote text, taint/<admiral>.json records it, and the admiral's risky
// tools need the user's yes (confirmed=true) until it is cleared (ADR-116 g). The
// file lives under the fleet home so the check needs no store or pairing.

// Taint is one admiral's taint record.
type Taint struct {
	Admiral  string    `json:"admiral"`
	Since    time.Time `json:"since"`
	Last     time.Time `json:"last"`
	Peers    []string  `json:"peers"`
	Messages []string  `json:"messages"`
	// Err is set when the record could not be read: the admiral counts as
	// tainted (fail closed) and Err says why.
	Err string `json:"-"`
}

// maxTaintIDs caps the message ids kept in one record.
const maxTaintIDs = 200

var admiralName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func taintDir(home string) string { return filepath.Join(home, "peer", "taint") }

func taintPath(home, admiral string) (string, error) {
	if !admiralName.MatchString(admiral) {
		return "", fmt.Errorf("bad admiral name %q", admiral)
	}
	return filepath.Join(taintDir(home), admiral+".json"), nil
}

// MarkTainted records that admiral was shown remote text from peers in the
// messages ids. It keeps the first Since and adds to the peers and ids.
func MarkTainted(home, admiral string, peers, ids []string) error {
	p, err := taintPath(home, admiral)
	if err != nil {
		return err
	}
	s, err := Open(home)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(taintDir(home), 0o700); err != nil {
		return err
	}
	unlock, _, err := s.flock(filepath.Join("taint", ".lock"), false)
	if err != nil {
		return err
	}
	defer unlock()
	now := time.Now().UTC()
	t := Taint{Admiral: admiral, Since: now}
	// An unreadable record is replaced: it already counted as tainted, and
	// the new one keeps it so.
	if err := readJSON(p, &t); err != nil || t.Since.IsZero() {
		t = Taint{Admiral: admiral, Since: now}
	}
	t.Admiral, t.Last = admiral, now
	t.Peers = union(t.Peers, peers)
	t.Messages = union(t.Messages, ids)
	if n := len(t.Messages); n > maxTaintIDs {
		t.Messages = t.Messages[n-maxTaintIDs:]
	}
	if err := writeJSON(p, t); err != nil {
		return err
	}
	s.audit(auditRec{Direction: "local", Decision: "tainted", Reason: "admiral " + admiral + " shown remote text from " + strings.Join(peers, ",")})
	return nil
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	for _, x := range a {
		seen[x] = true
	}
	for _, x := range b {
		if x != "" && !seen[x] {
			seen[x] = true
			a = append(a, x)
		}
	}
	return a
}

// TaintOf returns admiral's taint record and whether it is tainted. A record
// that can't be read, or a name that can't have one, counts as tainted.
func TaintOf(home, admiral string) (Taint, bool) {
	p, err := taintPath(home, admiral)
	if err != nil {
		return Taint{Admiral: admiral, Err: err.Error()}, true
	}
	var t Taint
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Taint{}, false
	}
	if err == nil {
		err = json.Unmarshal(b, &t)
	}
	if err != nil {
		return Taint{Admiral: admiral, Err: fmt.Sprintf("taint record unreadable: %v", err)}, true
	}
	t.Admiral = admiral
	return t, true
}

// Taints lists every tainted admiral, by name.
func Taints(home string) map[string]Taint {
	out := map[string]Taint{}
	es, _ := os.ReadDir(taintDir(home))
	for _, e := range es {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || strings.HasPrefix(name, ".") {
			continue
		}
		if t, on := TaintOf(home, name); on {
			out[name] = t
		}
	}
	return out
}

// ClearTaint removes admiral's taint: `fleet peer clear` behind HumanGate,
// the board, or the admiral's fleet_peer clear with the user's yes (ADR-116 g).
func ClearTaint(home, admiral string) error {
	p, err := taintPath(home, admiral)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if s, err := Open(home); err == nil {
		s.audit(auditRec{Direction: "local", Decision: "taint cleared", Reason: "admiral " + admiral})
	}
	return nil
}

// TaintLine says why an admiral's risky tools need the user's yes and how
// the taint is lifted.
func TaintLine(t Taint) string {
	if t.Err != "" {
		return fmt.Sprintf("admiral %s counts as tainted (%s): risky tools need the user's yes (confirmed=true) until it is cleared: fleet_peer action=clear after the user's yes, `fleet peer clear %s` in a shell, or c in the board's remote inbox (key i)", t.Admiral, t.Err, t.Admiral)
	}
	peers := append([]string(nil), t.Peers...)
	sort.Strings(peers)
	from := ""
	if len(peers) > 0 {
		from = " from " + strings.Join(peers, ", ")
	}
	return fmt.Sprintf("tainted by remote text%s since %s: risky tools need the user's yes (confirmed=true) until it is cleared: fleet_peer action=clear after the user's yes, `fleet peer clear %s` in a shell, or c in the board's remote inbox (key i)",
		from, t.Since.Local().Format("2006-01-02 15:04"), t.Admiral)
}
