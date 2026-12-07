package supervisor

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/tools"
)

const keepHandoffs = 20

// HandoffCap is the most of a handoff a fresh admiral is shown: the
// handoff budget (ADR-256), 4 KB unless $FLEET_HANDOFF_BUDGET sets it.
func HandoffCap() int { return sessions.HandoffBudget() }

// NameFlag is " --name X" for an admiral other than main, "" for main.
func NameFlag(name string) string {
	if isMain(name) {
		return ""
	}
	return " --name " + name
}

// ResetShell is the tmux run-shell command that replaces admiral name's
// session id with a fresh session after a handoff (qexe: the shell-quoted
// fleet binary); it does nothing once id was replaced. The delay lets a tool
// result reach the admiral first; tmux runs it, so it survives the admiral's
// MCP server being killed with the admiral.
func ResetShell(qexe, name, id string) string {
	only := ""
	if id != "" {
		only = " --session " + tools.Quote(id)
	}
	return tools.Silent("sleep 2; " + qexe + " admiral reset" + NameFlag(name) + " --handoff" + only)
}

// DraftsDir is where a restart saves the user's text and the old admiral's
// carry-over (ADR-140, ADR-231).
func DraftsDir(home string) string { return filepath.Join(home, "drafts") }

// UnansweredMark is in the name of a carry-over file in DraftsDir, which the
// fresh admiral reads with fleet_brief file=… (ADR-312).
const UnansweredMark = "-unanswered-"

func handoffPath(home, name string) string { return filepath.Join(DirOf(home, name), "handoff.md") }

// WriteHandoffOf writes one admiral's handoff.md, moving the previous one to
// handoffs/<timestamp>.md and keeping the last 20 of those. Each admiral has
// its own: a reset of print never hands it main's plans.
func WriteHandoffOf(home, name, text string) error {
	dir, err := mkdirOf(home, name)
	if err != nil {
		return err
	}
	old := filepath.Join(dir, "handoffs")
	if err := os.MkdirAll(old, 0o755); err != nil {
		return err
	}
	if st, err := os.Stat(handoffPath(home, name)); err == nil {
		// <mtime>-<n>.md: lexical order is time order, also on collisions.
		base := st.ModTime().Format("20060102T150405.000000000")
		dst := ""
		for i := 0; dst == "" || exists(dst); i++ {
			dst = filepath.Join(old, fmt.Sprintf("%s-%03d.md", base, i))
		}
		if err := os.Rename(handoffPath(home, name), dst); err != nil {
			return err
		}
		prune(old)
	}
	return os.WriteFile(handoffPath(home, name), []byte(strings.TrimRight(text, "\n")+"\n"), 0o644)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func prune(dir string) {
	es, _ := os.ReadDir(dir)
	var names []string
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for len(names) > keepHandoffs {
		os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

// ReadHandoffOf returns one admiral's latest handoff (capped at HandoffCap)
// and its time.
func ReadHandoffOf(home, name string) (string, time.Time, bool) {
	st, err := os.Stat(handoffPath(home, name))
	if err != nil {
		return "", time.Time{}, false
	}
	b, err := os.ReadFile(handoffPath(home, name))
	if err != nil {
		return "", time.Time{}, false
	}
	s := string(b)
	if n := HandoffCap(); len(s) > n {
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "\n…[truncated: the whole handoff is " + handoffPath(home, name) + "]"
	}
	return strings.TrimRight(s, "\n"), st.ModTime(), true
}
