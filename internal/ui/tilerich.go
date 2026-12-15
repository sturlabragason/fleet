package ui

import (
	"image/color"
	"regexp"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
)

// richRows is the fewest body rows (below the name and state lines) that
// get the medium tile; bigRows the large one (ADR-238).
const (
	richRows = 5
	bigRows  = 8
)

// nowMark opens the tile's activity line (the pane's last line).
const nowMark = "›"

// nextMark opens the tile's next-step line.
const nextMark = "→"

// nextRe finds a report's "next:" detail line (worker playbook, Finish).
var nextRe = regexp.MustCompile(`(?i)^\s*[-*]?\s*next:\s*(.+)$`)

// richLines are the rows of a medium or large tile below its name and
// state lines (ADR-238), n of them, each at most w cells. Fixed order, so a
// field sits at the same height on every tile: goal, activity, latest
// report, next step, (large only) run facts, then the progress bar and
// subagent dots. A field with nothing to say leaves its row blank.
func (m *Model) richLines(a *board.Agent, w, n int, col color.Color) []string {
	big := n >= bigRows
	span := 1
	if big {
		span = 2
	}
	dim := lipgloss.NewStyle().Foreground(colIdle)
	var out []string
	out = append(out, pad(styled(dim, wrapN(goalOf(a), cardMark+" ", w, span)), span)...)
	out = append(out, lipgloss.NewStyle().Foreground(colText).Render(nowText(a, w)))
	out = append(out, pad(m.reportRows(a, w, span), span)...)
	out = append(out, nextLine(a, w))
	if big {
		out = append(out, dim.Render(ansi.Truncate(m.facts(a), w, "…")))
	}
	last := barCell(m.barOf(a), col, w)
	rest := w
	if last != "" {
		rest -= ansi.StringWidth(last) + 2
	}
	if dots := subagentRow(a.Subagents, rest); rest >= 4 && dots != "" {
		last = strings.TrimSpace(last + "  " + dots)
	}
	for len(out) < n-1 {
		out = append(out, "")
	}
	return append(out[:n-1], ansi.Truncate(last, w, ""))
}

// nowText is the activity line, "› " and the pane's last line in w
// cells, or "" for a queued agent or an empty line.
func nowText(a *board.Agent, w int) string {
	if a.Status == "queued" || strings.TrimSpace(a.LastLine) == "" {
		return ""
	}
	return shorten(nowMark+" "+a.LastLine, w)
}

// goalOf is the task in one line: the card's goal, else the first line of
// the spawn prompt that is not a heading, skipping a labelled list such as
// the "Rules:" block a route's prompt opens with.
func goalOf(a *board.Agent) string {
	if a.Card != nil && a.Card.Goal != "" {
		return a.Card.Goal
	}
	for p := range strings.SplitSeq(a.Goal, "\n\n") {
		p = strings.TrimSpace(p)
		if head, _, list := strings.Cut(p, "\n"); list && strings.HasSuffix(head, ":") {
			continue
		}
		for l := range strings.SplitSeq(p, "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasSuffix(l, ":") && !strings.HasPrefix(l, "#") {
				return l
			}
		}
	}
	return ""
}

// reportRows is the latest report as "glyph state age: headline" over up
// to span rows, in the report's colour; "no report yet" dim without one.
func (m *Model) reportRows(a *board.Agent, w, span int) []string {
	r := a.Report
	if r == nil {
		return []string{lipgloss.NewStyle().Foreground(colIdle).Render("no report yet")}
	}
	g, c := reportStyle(r.State)
	st := r.State
	if a.Answered() {
		st += " (answered)"
	}
	head, _, _ := strings.Cut(strings.TrimSpace(r.Summary), "\n")
	pre := strings.TrimSpace(g+" "+st+" "+since(r.At, m.now())) + ": "
	return styled(lipgloss.NewStyle().Foreground(c), wrapN(head, pre, w, span))
}

// nextLine is the report's "next:" step, else the done-check verdict, else "".
func nextLine(a *board.Agent, w int) string {
	if r := a.Report; r != nil {
		for l := range strings.SplitSeq(r.Summary, "\n") {
			if mm := nextRe.FindStringSubmatch(l); mm != nil {
				return lipgloss.NewStyle().Foreground(colText).Render(ansi.Truncate(nextMark+" "+strings.TrimSpace(mm[1]), w, "…"))
			}
		}
	}
	if a.Card != nil && a.Card.Checked != nil {
		return cardLine(a, w)
	}
	return ""
}

// facts is the large tile's run line: model, effort, time on the current
// task, and the squad it leads or the leader it reports to.
func (m *Model) facts(a *board.Agent) string {
	var f []string
	if md := shortModel(a.Model); md != "" {
		f = append(f, md)
	}
	if a.Effort != "" {
		f = append(f, a.Effort)
	}
	start := a.TaskAt
	if start.IsZero() {
		start = a.Created
	}
	if t := since(start, m.now()); t != "" && a.Status != "queued" {
		f = append(f, "task "+t)
	}
	return strings.Join(append(f, m.crew(a)...), " · ")
}

// shortModel is the model name without its "claude-" prefix.
func shortModel(model string) string { return strings.TrimPrefix(model, "claude-") }

// crew is the squad the agent leads ("▲ squad of 3") and the leader it
// reports to ("↑ lead"), each when it has one.
func (m *Model) crew(a *board.Agent) []string {
	var f []string
	k := 0
	for _, o := range m.agents {
		if o.LeadBy == a.Name {
			k++
		}
	}
	if k > 0 {
		f = append(f, leadMark+" squad of "+strconv.Itoa(k))
	}
	if a.LeadBy != "" {
		f = append(f, "↑ "+a.LeadBy)
	}
	return f
}

// wrapN word-wraps prefix+s into at most n rows of w cells, the last one
// cut with "…" when text is left over. nil for empty s.
func wrapN(s, prefix string, w, n int) []string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" || w <= 0 {
		return nil
	}
	rows := strings.Split(ansi.Wrap(prefix+s, w, ""), "\n")
	if len(rows) <= n {
		return rows
	}
	rows = rows[:n]
	rows[n-1] = ansi.Truncate(rows[n-1], w-1, "") + "…"
	return rows
}

func styled(st lipgloss.Style, rows []string) []string {
	for i, r := range rows {
		rows[i] = st.Render(r)
	}
	return rows
}

// pad makes rows exactly n long, blank rows at the end.
func pad(rows []string, n int) []string {
	for len(rows) < n {
		rows = append(rows, "")
	}
	return rows[:n]
}
