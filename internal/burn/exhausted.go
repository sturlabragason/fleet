package burn

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// ExhaustedFile holds the model groups a tool said are out of quota, though
// its quota reader still showed some left (agy's "Third-party quota
// reached"), so burn skips them until the stated reset.
const ExhaustedFile = "burn-exhausted.json"

// QuotaBlockedPrefix starts the blocked report fleet files for a burn agent
// whose tool refused it for quota.
const QuotaBlockedPrefix = "quota reached"

// TickUnit is the systemd unit that runs a burn tick, and TimerUnit the
// timer that starts it (examples/systemd).
const (
	TickUnit  = "fleet-burn.service"
	TimerUnit = "fleet-burn.timer"
)

// unknownReset is how long a group is held when the tool names no reset.
const unknownReset = time.Hour

// Hold is one exhausted model group.
type Hold struct {
	Until  time.Time `json:"until"`
	Reason string    `json:"reason"`
	Agent  string    `json:"agent,omitempty"`
}

// Holds maps HoldKey(profile, group) to its Hold.
type Holds map[string]Hold

// HoldKey keys Holds.
func HoldKey(profile, group string) string { return profile + "/" + group }

var (
	quotaReachedRe = regexp.MustCompile(`(?i)(?:[\w-]+\s+)?quota reached\b`)
	resetsInRe     = regexp.MustCompile(`(?i)resets in\s+((?:\d+\s*[dhms]\s*)+)`)
	durPartRe      = regexp.MustCompile(`(\d+)\s*([dhms])`)
)

// ParseQuotaReached finds a tool's "quota reached" notice in screen text and
// returns when it lifts ("Resets in 4h55m54s" after now, else an hour) and
// the notice itself.
func ParseQuotaReached(screen string, now time.Time) (until time.Time, reason string, ok bool) {
	flat := strings.Join(strings.Fields(screen), " ") // a notice may wrap across pane lines
	loc := quotaReachedRe.FindStringIndex(flat)
	if loc == nil {
		return time.Time{}, "", false
	}
	rest := flat[loc[0]:min(len(flat), loc[1]+300)]
	m := resetsInRe.FindStringSubmatchIndex(rest)
	if m == nil {
		return now.Add(unknownReset), flat[loc[0]:loc[1]], true
	}
	return now.Add(parseResetDuration(rest[m[2]:m[3]])), strings.TrimSpace(rest[:m[1]]), true
}

func parseResetDuration(s string) time.Duration {
	units := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}
	var d time.Duration
	for _, p := range durPartRe.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(p[1]) // the regexp matched digits only
		d += time.Duration(n) * units[strings.ToLower(p[2])]
	}
	if d <= 0 {
		return unknownReset
	}
	return d
}

// GroupOf is the burn group an agent running model spends ("" when the
// profile has no groups).
func GroupOf(model string, pcfg prefs.BurnProfile) string {
	for _, g := range pcfg.Groups {
		if inGroup(model, pcfg.GroupModels[g], pcfg.GroupModels) {
			return g
		}
	}
	return ""
}

// QuotaBlocked reports whether r is the blocked report fleet filed for a
// burn agent its tool refused for quota.
func QuotaBlocked(r *board.Report) bool {
	return r != nil && r.State == "blocked" && strings.HasPrefix(r.Summary, QuotaBlockedPrefix)
}

// QuotaNotice is ParseQuotaReached for one status line that is the tool's
// notice itself ("⚠ Third-party quota reached. ... Resets in 4h30m24s."),
// not an agent's prose that mentions one.
func QuotaNotice(line string, now time.Time) (until time.Time, reason string, ok bool) {
	line = strings.TrimLeftFunc(line, func(r rune) bool { return !unicode.IsLetter(r) })
	if loc := quotaReachedRe.FindStringIndex(line); loc == nil || loc[0] != 0 {
		return time.Time{}, "", false
	}
	return ParseQuotaReached(line, now)
}

// SetHolds adds h to home's ExhaustedFile, keeping the other holds.
func SetHolds(home string, h Holds) error {
	return updateHolds(home, func(all Holds) bool {
		maps.Copy(all, h)
		return len(h) > 0
	})
}

// TakeLapsed drops the holds that ended by now from home's ExhaustedFile and
// returns their keys, so the caller can start a burn tick for them at once.
func TakeLapsed(home string, now time.Time) ([]string, error) {
	var gone []string
	err := updateHolds(home, func(all Holds) bool {
		for k, v := range all {
			if !v.Until.After(now) {
				gone = append(gone, k)
				delete(all, k)
			}
		}
		return len(gone) > 0
	})
	return gone, err
}

// updateHolds runs fn on home's ExhaustedFile under a lock, since the
// resident poll and a burn tick both change it, and writes it back when fn
// says it changed.
func updateHolds(home string, fn func(Holds) bool) error {
	lf, err := os.OpenFile(filepath.Join(home, ExhaustedFile+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("lock burn holds: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("lock burn holds: %w", err)
	}
	defer sysx.Unlock(lf)
	all := readAllHolds(home)
	if !fn(all) {
		return nil
	}
	b, err := json.Marshal(all)
	if err != nil {
		return fmt.Errorf("encode burn holds: %w", err)
	}
	if err := fsx.WriteFile(filepath.Join(home, ExhaustedFile), append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write burn holds: %w", err)
	}
	return nil
}

func readAllHolds(home string) Holds {
	h := Holds{}
	b, err := os.ReadFile(filepath.Join(home, ExhaustedFile))
	if err != nil || json.Unmarshal(b, &h) != nil {
		return Holds{} // missing or unreadable: nothing held
	}
	return h
}

// ReadHolds reads home's ExhaustedFile without the holds that ended by now.
func ReadHolds(home string, now time.Time) Holds {
	h := readAllHolds(home)
	for k, v := range h {
		if !v.Until.After(now) {
			delete(h, k)
		}
	}
	return h
}
