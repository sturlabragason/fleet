package acphost

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// lines draws b for width w, cached until b or w changes. Caller holds mu.
func (v *view) lines(b *block, w int) []segLine {
	if b.w == w && b.lines != nil {
		return b.lines
	}
	b.w, b.lines = w, nil
	pl := v.pal
	add := func(ls [][]seg, band string) {
		for _, l := range ls {
			b.lines = append(b.lines, segLine{segs: l, band: band})
		}
	}
	ind := func(n int) []seg { return []seg{{strings.Repeat(" ", n), sty{}}} }
	switch b.kind {
	case KindUser:
		you := sty{fg: pl.you, bold: true}
		text := sty{fg: pl.text, bold: true}
		band := pl.band
		var ls [][]seg
		for i, para := range strings.Split(strings.TrimRight(b.text, "\n "), "\n") {
			first := []seg{{" ", sty{}}, {glyphYou + " ", you}}
			if i > 0 {
				first = ind(3)
			}
			ls = append(ls, wrap([]seg{{para, text}}, w, first, ind(3))...)
		}
		add(ls, band)
	case KindAgent:
		add(markdown(b.text, w, 2, v.md()), "")
	case KindThought:
		text := strings.Join(strings.Fields(b.text), " ")
		st := sty{fg: pl.dim, italic: true}
		ls := wrap([]seg{{text, st}}, w-1, append(ind(2), seg{glyphThought + " ", sty{fg: pl.faint}}), ind(4))
		if len(ls) > 2 {
			ls = ls[:2]
			ls[1] = append(ls[1], seg{"…", st})
		}
		add(ls, "")
	case KindTool:
		g, c := pl.tool(b.status)
		title := firstLine(b.title)
		if title == "" {
			title = "tool call"
		}
		segs := []seg{{title, sty{fg: pl.sub}}}
		if b.sub != "" {
			segs = append(segs, seg{" → " + b.sub, sty{fg: pl.dim}})
		}
		if b.status == "failed" {
			segs = append(segs, seg{" failed", sty{fg: pl.err}})
		}
		segs = append(segs, v.diffSegs(b.diffs)...)
		ls := wrap(segs, w-1, append(ind(2), seg{g + " ", sty{fg: c, bold: true}}), ind(4))
		if len(ls) > 2 {
			ls = ls[:2]
			ls[1] = append(ls[1], seg{"…", sty{fg: pl.dim}})
		}
		add(ls, "")
	case KindPermission:
		if b.answer != "" {
			add(wrap([]seg{{firstLine(b.title), sty{fg: pl.dim}}, {" → " + b.answer, sty{fg: pl.text}}}, w,
				append(ind(2), seg{glyphAsk + " ", sty{fg: pl.dim, bold: true}}), ind(4)), "")
			break
		}
		add(wrap([]seg{{firstLine(b.title), sty{fg: pl.text, bold: true}}}, w,
			append(ind(2), seg{glyphAsk + " ", sty{fg: pl.waiting, bold: true}}), ind(4)), "")
		for i, o := range b.options {
			n := strconv.Itoa(i + 1)
			add(wrap([]seg{{o, sty{fg: pl.text}}}, w,
				append(ind(4), seg{n, sty{fg: pl.waiting, bold: true}}, seg{"  ", sty{}}), ind(4+len(n)+2)), "")
		}
	case KindAnswer:
		add(wrap([]seg{{"→ " + b.text, sty{fg: pl.dim}}}, w, ind(4), ind(6)), "")
	case KindCancel:
		add(wrap([]seg{{"⊘ cancel sent", sty{fg: pl.dim}}}, w, ind(2), ind(4)), "")
	case KindSession:
		add(wrap([]seg{{glyphNote + " session " + b.title + " " + b.text, sty{fg: pl.faint}}}, w, ind(2), ind(4)), "")
	case KindNotice:
		add([][]seg{clipSegs(v.noticeSegs(b), w)}, "")
	case KindCompaction:
		add([][]seg{clipSegs(v.compactionSegs(b), w)}, "")
	case KindPlan:
		add([][]seg{clipSegs([]seg{{"  " + glyphDone + " ", sty{fg: pl.dim, bold: true}}, {b.text, sty{fg: pl.dim}}}, w)}, "")
	case KindError:
		v.errorLines(b, w, strings.TrimRight(b.text, "\n "), add)
	case "note":
		if rest, ok := strings.CutPrefix(b.text, "! "); ok {
			v.errorLines(b, w, rest, add)
			break
		}
		add(wrap([]seg{{b.text, sty{fg: pl.dim}}}, w, append(ind(2), seg{glyphNote + " ", sty{fg: pl.faint}}), ind(4)), "")
	}
	if b.lines == nil {
		b.lines = []segLine{}
	}
	return b.lines
}

func (v *view) errorLines(b *block, w int, text string, add func([][]seg, string)) {
	pl := v.pal
	for i, para := range strings.Split(text, "\n") {
		first := []seg{{"  ", sty{}}, {glyphFailed + " ", sty{fg: pl.err, bold: true}}}
		if i > 0 {
			first = []seg{{"    ", sty{}}}
		}
		add(wrap([]seg{{strings.TrimLeft(para, " "), sty{fg: pl.err}}}, w, first, []seg{{"    ", sty{}}}), "")
	}
}

// header is the top row: name and profile on the left, status on the right.
func (v *view) header(w int) string {
	pl := v.pal
	st := v.status
	if st == "" {
		st = "starting"
	}
	right := []seg{{statusGlyph(st) + " " + st + " ", sty{fg: pl.status(st), bold: true}}}
	left := []seg{{" " + v.name, sty{fg: pl.text, bold: true}}}
	if v.profile != "" {
		left = append(left, seg{" · " + v.profile, sty{fg: pl.dim}})
	}
	room := w - segWidth(right) - 1
	if room < 1 {
		return v.paintLine(segLine{segs: clipSegs(right, w), band: pl.head}, w)
	}
	left = clipSegs(left, room)
	gap := w - segWidth(left) - segWidth(right)
	l := append(left, seg{strings.Repeat(" ", max(gap, 1)), sty{}})
	return v.paintLine(segLine{segs: append(l, right...), band: pl.head}, w)
}

// clipSegs cuts segs to w columns, ending in "…" when cut.
func clipSegs(ss []seg, w int) []seg {
	if segWidth(ss) <= w {
		return ss
	}
	var out []seg
	used := 0
	for _, s := range ss {
		sw := ansi.StringWidth(s.text)
		if used+sw <= w-1 {
			out = append(out, s)
			used += sw
			continue
		}
		if room := w - 1 - used; room > 0 {
			out = append(out, seg{ansi.Truncate(s.text, room, ""), s.st})
		}
		out = append(out, seg{"…", s.st})
		break
	}
	return out
}

// rule is the line above the input; scrolled back it says how to return.
func (v *view) rule(w, more int) string {
	pl := v.pal
	if more == 0 {
		return v.pt.paint(sty{fg: pl.rule}, strings.Repeat("─", w))
	}
	label := fmt.Sprintf(" ↓ %d newer lines · PgDn ", more)
	n := w - ansi.StringWidth(label) - 2
	if n < 0 {
		return v.pt.paint(sty{fg: pl.waiting}, ansi.Truncate(label, w, ""))
	}
	return v.pt.paint(sty{fg: pl.rule}, "──") + v.pt.paint(sty{fg: pl.waiting}, label) +
		v.pt.paint(sty{fg: pl.rule}, strings.Repeat("─", n))
}

// input is the input box, wrapped to the pane width and at most n rows
// high (scrolled to keep the cursor in view), with the cursor's 1-based
// column and its row among the rows returned. It records the rows for
// click. Caller holds mu.
func (v *view) input(w, n int) ([]string, int, int) {
	pw := ansi.StringWidth(inputPrompt)
	rows, crow, ccol := v.ed.layout(w - pw - 1)
	n = max(n, 1)
	if v.inTop > crow {
		v.inTop = crow
	}
	if v.inTop < crow-n+1 {
		v.inTop = crow - n + 1
	}
	v.inTop = max(min(v.inTop, len(rows)-n), 0)
	shown := rows[v.inTop:min(v.inTop+n, len(rows))]
	v.inRows, v.inX = shown, pw+1
	out := make([]string, len(shown))
	for k, r := range shown {
		var b strings.Builder
		for _, c := range r.cells {
			b.WriteString(c.s)
		}
		lead := v.pt.paint(sty{fg: v.pal.you, bold: true}, inputPrompt)
		if k > 0 || v.inTop > 0 {
			lead = strings.Repeat(" ", pw)
		}
		out[k] = lead + v.pt.paint(sty{fg: v.pal.text}, b.String())
	}
	return out, pw + ccol + 1, crow - v.inTop
}

// maxQueued is how many held prompts the pane lists above the input.
const maxQueued = 3

// queue lists the held prompts under a count and the key that sends them
// now, one line each, newest last. Caller holds mu.
func (v *view) queue(w int) []string {
	q := v.queued
	if len(q) == 0 {
		return nil
	}
	head := []seg{{fmt.Sprintf("  %d queued", len(q)), sty{fg: v.pal.sub}}, {" · ", sty{fg: v.pal.faint}},
		{"Alt-M", sty{fg: v.pal.sub}}, {" send now", sty{fg: v.pal.dim}}}
	out := []string{v.paintLine(segLine{segs: clipSegs(head, w)}, w)}
	if len(q) > maxQueued {
		q = q[len(q)-maxQueued:]
	}
	for _, t := range q {
		segs := []seg{{"  queued ", sty{fg: v.pal.dim}}, {clean(firstLine(t)), sty{fg: v.pal.sub}}}
		out = append(out, v.paintLine(segLine{segs: clipSegs(segs, w)}, w))
	}
	return out
}

// hint is the key line under the input; what Enter does follows the state.
func (v *view) hint(w int) string {
	pl := v.pal
	enter := "send"
	busy := v.status == "working" || v.status == "waiting"
	if busy {
		enter = "queue"
		if v.steers {
			enter = "steer"
		}
	}
	items := [][2]string{{"Enter", enter}, {"Esc", "cancel turn"}, {"Ctrl-T", "take over"}, {"Ctrl-V", "image"}, {"PgUp/PgDn", "scroll"}, {"Alt-Enter", "newline"}}
	if busy && v.steers {
		items = slices.Insert(items, 1, [2]string{"Ctrl-Q", "queue"})
	}
	if len(v.queued) > 0 {
		items = append(items[:1], append([][2]string{{"↑", "edit queued"}}, items[1:]...)...)
	}
	if len(v.asks) > 0 {
		items = append([][2]string{{"1-9", "answer"}}, items...)
	}
	if v.menu.shown {
		items = [][2]string{{"Tab/Enter", "complete"}, {"↑↓", "choose"}, {"Esc", "close"}}
	}
	for len(items) > 0 {
		segs := []seg{{" ", sty{}}}
		for i, it := range items {
			if i > 0 {
				segs = append(segs, seg{" · ", sty{fg: pl.faint}})
			}
			segs = append(segs, seg{it[0], sty{fg: pl.sub}}, seg{" " + it[1], sty{fg: pl.dim}})
		}
		if segWidth(segs) <= w {
			return v.paintLine(segLine{segs: segs}, w)
		}
		items = items[:len(items)-1]
	}
	return ""
}
