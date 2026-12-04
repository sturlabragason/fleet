package keys

import (
	"cmp"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/theme"
)

// View is where the help is open: in tmux under fleet up (the Alt-key
// bindings work), on the overview (its own keys work), or both.
type View struct{ Tmux, Overview bool }

// All is every key: the overview under fleet up, and the docs.
var All = View{Tmux: true, Overview: true}

// shown reports whether b works in v.
func (b Binding) shown(v View) bool {
	if b.Group == SidePane { // the side pane's own keys work wherever it runs
		return true
	}
	if overviewOnly(b.Group) {
		return v.Overview
	}
	return v.Tmux || v.Overview && b.Alias != ""
}

// Label is the key as v shows it: "Alt-g / g" where both work, "g" on an
// overview outside fleet up, "(Alt-)1/2/4/6/9" for a run.
func (b Binding) Label(v View) string {
	switch {
	case b.Alias == "" || overviewOnly(b.Group) || !v.Overview:
		return b.Key
	case !v.Tmux:
		return b.Alias
	case strings.Contains(b.Alias, "/") && b.Key == "Alt-"+b.Alias: // a run reads better once
		return "(Alt-)" + b.Alias
	}
	return b.Key + " / " + b.Alias
}

// Essentials is the heading of the most-used keys, shown first.
const Essentials = "Essentials"

// row and section are the help before styling.
type row struct{ key, desc string }

type section struct {
	title string
	rows  []row
}

// sections is the help for v: the Essentials block (overview keys first on
// the overview), then each group's other rows. A filter keeps the rows whose
// key, description or group contains it, ignoring case.
func sections(v View, filter string) []section {
	f := strings.ToLower(strings.TrimSpace(filter))
	match := func(g string, r row) bool {
		return f == "" || strings.Contains(strings.ToLower(g+"\x00"+r.key+"\x00"+r.desc), f)
	}
	var top []Binding
	for _, b := range Bindings {
		if b.Top > 0 && b.shown(v) {
			top = append(top, b)
		}
	}
	slices.SortStableFunc(top, func(a, b Binding) int {
		if oa, ob := overviewOnly(a.Group), overviewOnly(b.Group); oa != ob && v.Overview {
			if oa {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Top, b.Top)
	})
	var out []section
	add := func(title string, bs []Binding) {
		s := section{title: title}
		for _, b := range bs {
			if r := (row{b.Label(v), b.Desc}); match(title, r) {
				s.rows = append(s.rows, r)
			}
		}
		if len(s.rows) > 0 {
			out = append(out, s)
		}
	}
	add(Essentials, top)
	for _, g := range Groups {
		var bs []Binding
		for _, b := range Bindings {
			if b.Group == g && b.Top == 0 && b.shown(v) {
				bs = append(bs, b)
			}
		}
		add(string(g), bs)
	}
	return out
}

// Styles colour the parts of the help; each returns its argument styled.
type Styles struct{ Head, Key, Desc, Dim func(string) string }

// Plain is the help without colour.
func Plain() Styles {
	id := func(s string) string { return s }
	return Styles{id, id, id, id}
}

// Themed is the help in the active theme: bold headings in the admiral
// colour and bold keys, every colour at least theme.MinContrast on the ground.
// Bold and the layout tell parts apart, so nothing relies on colour alone.
func Themed() Styles {
	p := theme.Active()
	r := func(st lipgloss.Style) func(string) string { return func(s string) string { return st.Render(s) } }
	return Styles{
		Head: r(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.Readable(p.Supervisor)))),
		Key:  r(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(p.Text))),
		Desc: r(lipgloss.NewStyle().Foreground(lipgloss.Color(p.Readable(p.Subtext0)))),
		Dim:  r(lipgloss.NewStyle().Foreground(lipgloss.Color(p.Readable(p.Overlay2)))),
	}
}

const (
	indent = "  "
	keyGap = 2 // between the key column and the description
	colGap = 4 // between the two columns
)

// block renders s with its keys aligned in one column; descriptions wrap
// on word boundaries only when width (> 0) is too narrow for them.
func (s section) block(width int, st Styles) (lines []string, w int) {
	kw := 0
	for _, r := range s.rows {
		kw = max(kw, ansi.StringWidth(r.key))
	}
	pad := strings.Repeat(" ", len(indent)+kw+keyGap)
	lines = []string{st.Head(s.title)}
	w = ansi.StringWidth(s.title)
	dw := 0
	if width > 0 {
		dw = max(8, width-len(pad))
	}
	for _, r := range s.rows {
		for i, d := range wrap(r.desc, dw) {
			if i == 0 {
				k := r.key + strings.Repeat(" ", kw-ansi.StringWidth(r.key)+keyGap)
				lines = append(lines, indent+st.Key(k)+st.Desc(d))
			} else {
				lines = append(lines, pad+st.Desc(d))
			}
			w = max(w, len(pad)+ansi.StringWidth(d))
		}
	}
	return lines, w
}

// Lines is the help for v at most width cells wide (<= 0: one column, no
// wrapping), filtered by filter. Two columns when width fits them.
func Lines(v View, width int, filter string, st Styles) []string {
	secs := sections(v, filter)
	blocks := make([][]string, len(secs))
	colW, total := 0, 0
	for i, s := range secs {
		var w int
		blocks[i], w = s.block(0, st)
		colW = max(colW, w)
		total += len(blocks[i]) + 1
	}
	if width > 0 && width >= 2*colW+colGap && len(secs) > 1 {
		return twoColumns(blocks, colW, total)
	}
	if width > 0 && width < colW {
		for i, s := range secs {
			blocks[i], _ = s.block(width, st)
		}
	}
	return stack(blocks)
}

// stack joins blocks top to bottom with a blank line between them.
func stack(blocks [][]string) []string {
	var out []string
	for i, b := range blocks {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, b...)
	}
	return out
}

// twoColumns stacks whole sections into two columns, splitting where the
// taller column is shortest.
func twoColumns(blocks [][]string, colW, total int) []string {
	split, left := len(blocks), 0
	for i, b := range blocks {
		if left+len(b)+1 > (total+1)/2 && i > 0 {
			split = i
			break
		}
		left += len(b) + 1
	}
	l, r := stack(blocks[:split]), stack(blocks[split:])
	out := make([]string, max(len(l), len(r)))
	for i := range out {
		var a, b string
		if i < len(l) {
			a = l[i]
		}
		if i < len(r) {
			b = r[i]
		}
		if b == "" {
			out[i] = a
			continue
		}
		out[i] = a + strings.Repeat(" ", colW+colGap-ansi.StringWidth(a)) + b
	}
	return out
}

// wrap splits s into lines of at most w cells on word boundaries (w <= 0: no wrap).
func wrap(s string, w int) []string {
	if w <= 0 || ansi.StringWidth(s) <= w {
		return []string{s}
	}
	var out []string
	cur := ""
	for word := range strings.FieldsSeq(s) {
		switch {
		case cur == "":
			cur = word
		case ansi.StringWidth(cur+" "+word) > w:
			out = append(out, cur)
			cur = word
		default:
			cur += " " + word
		}
	}
	return append(out, cur)
}

// Help is every key as plain text in one column: `fleet keys`.
func Help() string { return strings.Join(Lines(All, 0, "", Plain()), "\n") }

// PopupMargin is the blank column on each side of the help inside the popup.
const PopupMargin = 1

// Popup is what the tmux Alt-? popup lists.
var Popup = View{Tmux: true}

// PopupWidth is the tmux popup width: the widest one-column help line plus
// the border and a margin on each side.
func PopupWidth() int {
	w := 0
	for _, l := range Lines(Popup, 0, "", Plain()) {
		w = max(w, ansi.StringWidth(l))
	}
	return w + 2 + 2*PopupMargin
}

// PopupHeight is the tmux popup height: the help lines, the status line and
// the border.
func PopupHeight() int { return len(Lines(Popup, 0, "", Plain())) + 1 + 2 }

// Markdown returns the registry as a Markdown table: the content of the
// DESIGN.md and docs/keys.md keys blocks.
func Markdown() string { return markdown(false) }

// markdown is Markdown, without the extensions' keys when noExt is set:
// what the public docs hold.
func markdown(noExt bool) string {
	var b strings.Builder
	b.WriteString("| Group | Key | Description |\n|---|---|---|\n")
	for _, g := range Groups {
		for _, r := range Bindings {
			if r.Group == g && (!noExt || !r.Ext) {
				b.WriteString(mdRow(r) + "\n")
			}
		}
	}
	b.WriteString("\nKeys in **bold** are in the Essentials block at the top of the help. `Alt-?` (tmux) · `?` (overview): show the list; `/` filters it.\n")
	return b.String()
}

// mdRow is r's line in the Markdown table.
func mdRow(r Binding) string {
	k := "`" + r.Label(All) + "`"
	if r.Top > 0 {
		k = "**" + k + "**"
	}
	return "| " + string(r.Group) + " | " + k + " | " + r.Desc + " |"
}
