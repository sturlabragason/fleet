package sidepane

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/panels"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/wall"
)

// PanelsView is the view that draws the panels agents publish with
// fleet_sidepane (ADR-281), under the pomodoro (ADR-286), the admiral's
// notification cards (ADR-324) and the live task todos (ADR-289); a put
// or a pomodoro start opens it.
const PanelsView = "panels"

var panelsView = View{Name: PanelsView, Title: "Agent panels", Line: "the panels agents publish with fleet_sidepane",
	Defaults: Config{Every: time.Second}, Rows: panelsRows, Keys: panelsKeys}

// panelsKeys are the pomodoro's keys and u, which brings back the last
// swiped card with none selected.
var panelsKeys = func() map[byte]string {
	keys := map[byte]string{'u': FeedUndo}
	maps.Copy(keys, pomodoroKeys)
	return keys
}()

// Ensure opens view name with Show when no pane of it runs, and leaves a
// running one where it is (off the wall if the user hid it). opened says
// whether it called Show.
func Ensure(t *tmux.Client, w *wall.Wall, session, exe, name string) (msg string, opened bool, err error) {
	if _, ok, err := find(t, session, name); err != nil || ok {
		return "", false, err
	}
	msg, err = Show(t, w, session, exe, name)
	return msg, err == nil, err
}

func panelsRows(ctx context.Context, r Req) ([]Row, error) {
	ps, err := panels.List(r.Home)
	if err != nil {
		return nil, err
	}
	agents := board.NewStore(r.Home).Load().Agents
	live := func(name string) bool { _, ok := agents[name]; return ok }
	rows := append(pomodoroBlock(r.Home, r.Now, r.Width), feedBlock(r.Home, r.Sel, r.Now, r.Width)...)
	rows = append(rows, todosBlock(ctx, r.Now, r.Width, live)...)
	return append(rows, panelRows(Live(ps, agents), r.Now, r.Width)...), nil
}

// Live drops the unpinned panels of agents no longer on the board, which
// closed without fleet removing them (a crash, a board reset).
func Live(ps []panels.Panel, agents map[string]*board.Agent) []panels.Panel {
	out := ps[:0:0]
	for _, p := range ps {
		if _, on := agents[p.Owner]; on || p.Pin || panels.IsAdmiral(p.Owner) {
			out = append(out, p)
		}
	}
	return out
}

// panelRows draws the panels, a row per line; the heading carries the
// panel's target and each list or kv item its own (ADR-287).
func panelRows(ps []panels.Panel, now time.Time, width int) []Row {
	if len(ps) == 0 {
		return []Row{{Text: st.dim.Render("no panels; an agent adds one with fleet_sidepane action=put")}}
	}
	var rows []Row
	for i, p := range ps {
		if i > 0 {
			rows = append(rows, Row{})
		}
		rows = append(rows, Row{Text: panelHead(p, now, width-linkWidth(Row{Target: p.Target})), Target: p.Target})
		itemRows := p.Kind == panels.KindList || p.Kind == panels.KindKV
		for j, l := range panelLines(p, width-2) {
			r := Row{Text: "  " + l}
			if itemRows && j < len(p.Targets) {
				r.Target = p.Targets[j]
			}
			rows = append(rows, r)
		}
	}
	return rows
}

// panelHead is the title and who owns the panel, so a reader always knows
// whose text it is.
func panelHead(p panels.Panel, now time.Time, width int) string {
	title := cmp.Or(p.Title, p.Name)
	pin := ""
	if p.Pin {
		pin = " · pinned"
	}
	meta := " · " + p.Owner + " · " + board.Age(now.Sub(p.Updated)) + pin
	return st.head.Render(clip("▸ "+title, max(width-ansi.StringWidth(meta), 10))) + st.dim.Render(meta)
}

func panelLines(p panels.Panel, w int) []string {
	switch p.Kind {
	case panels.KindList:
		ls := make([]string, len(p.Items))
		for i, it := range p.Items {
			ls[i] = "• " + it
		}
		return ls
	case panels.KindKV:
		return kvLines(p.Items)
	case panels.KindProgress:
		return []string{bar(p.Done, p.Total, min(max(w-14, 5), 30)) + " " + p.Text}
	}
	return markdown(p.Text)
}

func kvLines(items []string) []string {
	keys, vals := make([]string, len(items)), make([]string, len(items))
	kw := 0
	for i, it := range items {
		k, v, _ := strings.Cut(it, ":")
		keys[i], vals[i] = strings.TrimSpace(k), strings.TrimSpace(v)
		kw = max(kw, min(ansi.StringWidth(keys[i]), 20))
	}
	ls := make([]string, len(items))
	for i := range items {
		k := clip(keys[i], 20)
		ls[i] = st.dim.Render(k+strings.Repeat(" ", kw-ansi.StringWidth(k))) + "  " + vals[i]
	}
	return ls
}

// bar is a progress bar w cells wide with the count after it.
func bar(done, total float64, w int) string {
	f := 0.0
	if r := done / total; total > 0 && r > 0 { // NaN and ±Inf fail r > 0 or are clamped
		f = min(r, 1)
	}
	n := int(math.Round(f * float64(w)))
	return st.ok.Render(strings.Repeat("█", n)) + st.dim.Render(strings.Repeat("░", w-n)) +
		fmt.Sprintf(" %s/%s", num(done), num(total))
}

func num(v float64) string { return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") }

// mdMarks are the emphasis markers markdown drops.
var mdMarks = strings.NewReplacer("**", "", "__", "", "`", "")

// markdown draws the small subset a panel needs: headings in bold, bullets
// as •, fences and emphasis markers dropped. Everything else is plain text.
func markdown(s string) []string {
	var ls []string
	for l := range strings.Lines(strings.TrimRight(s, "\n")) {
		l = strings.TrimRight(l, "\n")
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "```"):
			continue
		case strings.HasPrefix(t, "#"):
			ls = append(ls, st.head.Render(strings.TrimSpace(strings.TrimLeft(t, "#"))))
			continue
		case strings.HasPrefix(t, "- "), strings.HasPrefix(t, "* "):
			l = l[:len(l)-len(t)] + "• " + t[2:]
		}
		ls = append(ls, mdMarks.Replace(l))
	}
	return ls
}
