package sidepane

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// boxMax is the widest a box gets, so a wide pane keeps lines readable.
const boxMax = 84

// box is rows inside a rounded border: the open deck card and the open
// "For you" card. It starts in column 1, so column 0 keeps the selection
// mark (›), and ends inside w.
type box struct {
	inner int // columns between "│ " and " │"
	edge  style
	rows  []Row
}

func newBox(w int, edge style) *box {
	return &box{inner: max(min(w, boxMax)-5, 12), edge: edge}
}

// top is the border's first line with title in it; r gives the line its
// target, keys and buttons (drawn on the border, before its corner).
func (b *box) top(title string, r Row) {
	bw := buttonsWidth(r.Buttons)
	title = clip(title, max(b.inner-2-bw, 4))
	fill := max(b.inner-1-ansi.StringWidth(title)-bw, 1)
	r.Text = " " + b.edge.Render("╭─ ") + title + " " + b.edge.Render(strings.Repeat("─", fill-1))
	r.Tail = b.edge.Render("─╮")
	if len(r.Buttons) == 0 {
		r.Text += b.edge.Render("─")
		r.Tail = b.edge.Render("╮")
	}
	r.Plain = true
	b.rows = append(b.rows, r)
}

// line is one line of the box: text, then buttons, then tail, the tail
// clipped and buttons that do not fit dropped.
func (b *box) line(text string, bs []Button, tail string) {
	text = clip(text, b.inner)
	for len(bs) > 0 && ansi.StringWidth(text)+buttonsWidth(bs) > b.inner {
		bs = bs[:len(bs)-1]
	}
	used := ansi.StringWidth(text) + buttonsWidth(bs)
	tail = clip(tail, max(b.inner-used, 0))
	pad := b.inner - used - ansi.StringWidth(tail)
	lead := " " + b.edge.Render("│") + " "
	if text == "" && len(bs) > 0 { // a button brings its own space
		lead, pad = lead[:len(lead)-1], pad+1
	}
	b.rows = append(b.rows, Row{Text: lead + text, Buttons: bs, Tail: tail + strings.Repeat(" ", max(pad, 0)) + " " + b.edge.Render("│")})
}

// target is a line of the box that is a row of its own: r's target, ID and
// keys, so j/k select it and Enter or a click runs it.
func (b *box) target(text string, r Row) {
	b.line(text, nil, "")
	last := &b.rows[len(b.rows)-1]
	last.Target, last.ID, last.Keys, last.Plain = r.Target, r.ID, r.Keys, true
}

// wrap puts s in the box over as many lines as it takes, in style s.
func (b *box) wrap(s string, in style) {
	for l := range strings.Lines(lipgloss.NewStyle().Width(b.inner).Render(oneLine(s))) {
		b.line(in.Render(strings.TrimRight(l, "\n")), nil, "")
	}
}

func (b *box) blank() { b.line("", nil, "") }

// end closes the box and returns its rows.
func (b *box) end() []Row {
	return append(b.rows, Row{Text: " " + b.edge.Render("╰"+strings.Repeat("─", b.inner+2)+"╯")})
}

func buttonsWidth(bs []Button) int {
	s, _ := drawButtons("", bs, "")
	return ansi.StringWidth(s)
}
