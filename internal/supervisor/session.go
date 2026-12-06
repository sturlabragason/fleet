// Package supervisor keeps the admiral's memory on disk (DESIGN.md §6.5):
// the current session record, notes in decisions.log, handoffs, and the
// context meter read from Copilot's own usage records. The package keeps its
// pre-ADR-26 name (the admiral was called the supervisor) so in-flight
// branches that import it keep compiling.
package supervisor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/jsonx"

	"github.com/sturlabragason/fleet/internal/legacy"
	"github.com/sturlabragason/fleet/internal/proc"
)

// BootID is this boot's kernel id, stamped on each saved session; a var so
// tests can simulate a reboot (ADR-297).
var BootID = proc.BootID

// BootPrompt starts a fresh admiral after a reset.
const BootPrompt = "You are taking over as fleet admiral. Call fleet_brief, tell the user in 1–3 lines what needs them, then wait."

// Session is the current admiral, stored in <home>/admiral/session.json.
type Session struct {
	SessionID  string    `json:"session_id"`
	Profile    string    `json:"profile"`
	PaneID     string    `json:"pane_id"`
	Started    time.Time `json:"started"`
	Generation int       `json:"generation"`
	Previous   string    `json:"previous,omitempty"`
	// Dir is the dir the session started in. Claude finds a session to
	// resume by its project dir, so a resume runs there (ADR-93).
	Dir string `json:"dir,omitempty"`
	// Driver is "acp" when the admiral runs under `fleet acp-host` (ADR-227):
	// wakes go to its host as prompts, never typed into the pane.
	Driver string `json:"driver,omitempty"`
	// Boot is the kernel boot id the session was last saved under: one
	// saved under an earlier boot was running when the machine stopped
	// (ADR-297).
	Boot string `json:"boot,omitempty"`

	// extra keeps keys this build does not know (ADR-62).
	extra jsonx.Extra
}

// DirOf is the directory of one admiral: main keeps <home>/admiral, any
// other admiral has <home>/admirals/<name> (DESIGN §6.12). For main, a
// <home>/supervisor dir from before ADR-26 is moved there and left as a
// symlink, so older binaries share the same files.
func DirOf(home, name string) string {
	if isMain(name) {
		return legacy.MoveDir(filepath.Join(home, "admiral"), filepath.Join(home, "supervisor"))
	}
	return filepath.Join(home, "admirals", name)
}

// IsAdmiralDir reports whether dir is an admiral's own dir or inside one:
// <home>/admiral (or its pre-ADR-26 <home>/supervisor name) or
// <home>/admirals/<name>.
func IsAdmiralDir(home, dir string) bool {
	if home == "" || dir == "" {
		return false
	}
	c := filepath.Clean(dir)
	for _, root := range []string{"admiral", "supervisor"} {
		if rel, err := filepath.Rel(filepath.Join(home, root), c); err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	rel, err := filepath.Rel(filepath.Join(home, "admirals"), c)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

func mkdirOf(home, name string) (string, error) {
	if isMain(name) {
		return legacy.MkdirAll(filepath.Join(home, "admiral"), filepath.Join(home, "supervisor"))
	}
	d := DirOf(home, name)
	return d, os.MkdirAll(d, 0o755)
}

func sessionPath(home, name string) string { return filepath.Join(DirOf(home, name), "session.json") }

// Load reads session.json; ok is false when it is missing or broken.
func Load(home string) (Session, bool) { return LoadOf(home, Main) }

// LoadOf is Load for one admiral.
func LoadOf(home, name string) (Session, bool) {
	var s Session
	b, err := os.ReadFile(sessionPath(home, name))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return Session{}, false
	}
	return s, true
}

// Save writes session.json atomically.
func Save(home string, s Session) error { return SaveOf(home, Main, s) }

// SaveOf is Save for one admiral.
func SaveOf(home, name string, s Session) error {
	if _, err := mkdirOf(home, name); err != nil {
		return err
	}
	s.Boot = BootID()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return fsx.WriteFile(sessionPath(home, name), append(b, '\n'), 0o644)
}

// FromEarlierBoot reports whether s was saved under a boot before this one
// and has a session id to resume: its admiral was running when the machine
// stopped (ADR-297).
func (s Session) FromEarlierBoot() bool {
	b := BootID()
	return b != "" && s.Boot != "" && s.Boot != b && s.SessionID != ""
}

// sessionJSON is Session without its methods, for jsonx.
type sessionJSON Session

func (x *Session) UnmarshalJSON(b []byte) error {
	var v sessionJSON
	e, err := jsonx.Unmarshal(b, &v)
	*x, x.extra = Session(v), e
	return err
}

func (x Session) MarshalJSON() ([]byte, error) { return jsonx.Marshal(sessionJSON(x), x.extra) }
