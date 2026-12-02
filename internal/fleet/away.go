package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/waits"
)

// Away is the "while you were away" catch-up of one agent (ADR-246): what
// landed, what waits on the user and what comes next since the user last
// looked at its pane. It is built from fleet's records only; no model runs.
type Away struct {
	Agent  string    `json:"agent"`
	Since  time.Time `json:"since,omitzero"` // the last look; zero: never looked
	Landed string    `json:"landed"`
	Waits  string    `json:"waits"`
	Next   string    `json:"next"`
	// Thread is "<id>: <title>" of the thread the agent works on, "" for
	// none (ADR-270).
	Thread string `json:"thread,omitempty"`
	// New is whether anything landed or started waiting since the last
	// look; only then does a pane focus show the recap.
	New bool `json:"new"`
}

// Lines are the lines of the recap: the thread when there is one, then
// the three.
func (a Away) Lines() []string {
	l := []string{"Landed: " + a.Landed, "Waits on you: " + a.Waits, "Next: " + a.Next}
	if a.Thread != "" {
		l = append([]string{"Thread " + a.Thread}, l...)
	}
	return l
}

// awayFile holds the last look per agent name.
func awayFile(home string) string { return filepath.Join(home, "lastlook.json") }

// LastLooks reads every agent's last look; a missing file is none.
func LastLooks(home string) (map[string]time.Time, error) {
	b, err := os.ReadFile(awayFile(home))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]time.Time{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read last looks: %w", err)
	}
	m := map[string]time.Time{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("parse last looks: %w", err)
	}
	return m, nil
}

// lookKeep is how long the stamp of an agent that is no longer live is
// kept, so a resumed agent still has its last look.
const lookKeep = 7 * 24 * time.Hour

// MarkLooked records that the user looked at name's pane at t, and drops
// the stamps of agents that are not live and were last looked at over
// lookKeep ago. Two focus hooks racing may lose one stamp; the next focus
// writes it again.
func (f *Fleet) MarkLooked(name string, t time.Time) error {
	m, err := LastLooks(f.Home)
	if err != nil {
		m = map[string]time.Time{} // a broken file is replaced, not fatal
	}
	m[name] = t
	b := f.Store.Load()
	for n := range m {
		if _, live := b.Agents[n]; !live && t.Sub(m[n]) > lookKeep {
			delete(m, n)
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode last looks: %w", err)
	}
	if err := fsx.WriteFile(awayFile(f.Home), data, 0o600); err != nil {
		return fmt.Errorf("write last looks: %w", err)
	}
	return nil
}

// AwayOf is name's recap since its last look. A live agent only.
func (f *Fleet) AwayOf(name string, now time.Time) (Away, error) {
	a, ok := f.Store.Load().Agents[name]
	if !ok {
		return Away{}, fmt.Errorf("no live agent %q", name)
	}
	looks, err := LastLooks(f.Home)
	if err != nil {
		return Away{}, err
	}
	th, _ := f.ThreadOf(name)
	return BuildAway(a, f.Mail().Box(f.ReportBox(name)), th, looks[name], now), nil
}

// BuildAway is a's recap from the messages in its report box (box) since
// the last look (zero: never looked, so its whole run), with th the thread
// it works on (zero: none). It is pure.
func BuildAway(a *board.Agent, box []mail.Msg, th ThreadRef, since, now time.Time) Away {
	r := Away{Agent: a.Name, Since: since, Landed: "nothing new", Waits: "nothing", Next: "—"}
	var reps []mail.Msg
	for _, m := range box {
		if m.Kind == mail.KindReport && m.From == a.Name && m.T.After(since) {
			reps = append(reps, m)
		}
	}
	if n := len(reps); n > 0 {
		r.New = true
		r.Landed = todo.OneLine(reps[n-1].Text)
		if n > 1 {
			r.Landed = fmt.Sprintf("%s (+%d earlier)", r.Landed, n-1)
		}
	}
	for _, it := range waits.Only(waits.Build(waits.Input{Agents: []*board.Agent{a}}, now), waits.Waiting) {
		r.Waits = it.Ask
		if !strings.Contains(it.Ask, it.Kind) {
			r.Waits = it.Kind + ": " + it.Ask
		}
		r.New = r.New || it.Since.After(since)
	}
	r.Next = awayNext(a, reps, th)
	if th.ID != "" {
		r.Thread = clip(th.ID + ": " + todo.OneLine(th.Title))
	}
	r.Landed, r.Waits, r.Next = clip(r.Landed), clip(r.Waits), clip(r.Next)
	return r
}

// awayWidth caps each recap line, so the three fit a status line.
const awayWidth = 70

func clip(s string) string {
	if rs := []rune(s); len(rs) > awayWidth {
		return strings.TrimSpace(string(rs[:awayWidth-1])) + "…"
	}
	return s
}

// awayNext is the newest report's next: line, else its thread's next step,
// else the agent's queue-less fallback: its goal while it works.
func awayNext(a *board.Agent, reps []mail.Msg, th ThreadRef) string {
	if n := len(reps); n > 0 {
		if l := nextLines(reps[n-1].Text); len(l) > 0 {
			return l[0]
		}
	}
	if r := a.Report; r != nil {
		if l := nextLines(r.Summary); len(l) > 0 {
			return l[0]
		}
	}
	if n := todo.OneLine(th.Next); n != "" {
		return n
	}
	if g := todo.OneLine(a.Goal); g != "" && a.Status == string(status.Working) {
		return "working on " + g
	}
	return "—"
}

// Line is the recap on one line for the tmux status message a pane
// focus shows.
func (a Away) Line() string {
	return a.Agent + " · " + strings.Join(a.Lines(), "  │  ")
}

// awayShow is how long a pane focus shows the recap in the status line.
const awayShow = "8000"

// LookedAt is a focus of name's pane (the pane-focus-in hook, ADR-246):
// when something is new since the last look it shows the recap in the
// status line of the pane's client for a few seconds, then it stamps the
// look. It never takes focus or waits for a key.
func (f *Fleet) LookedAt(name string, now time.Time) error {
	r, err := f.AwayOf(name, now)
	if err != nil {
		return err
	}
	if r.New {
		if a, ok := f.Store.Load().Agents[name]; ok && a.PaneID != "" {
			if _, err := f.T.Run("display-message", "-l", "-d", awayShow, "-t", a.PaneID, r.Line()); err != nil {
				return fmt.Errorf("show recap of %s: %w", name, err)
			}
		}
	}
	return f.MarkLooked(name, now)
}
