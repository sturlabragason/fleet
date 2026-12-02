package acphost

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// redraw draws every row again at once, after a resize.
func (v *view) redraw() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.dirty = false
	v.paint(true)
}

func (v *view) dims() (int, int) {
	w, h := 80, 24
	if v.size != nil {
		if a, b := v.size(); a > 0 && b > 0 {
			w, h = a, b
		}
	}
	return w, h
}

// setFocus records a focus report from the terminal: the key hints show
// in the focused pane only.
func (v *view) setFocus(in bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	f := -1
	if in {
		f = 1
	}
	if v.focus != f {
		v.focus = f
		v.syncBgTimer()
		v.draw()
	}
}

// draw writes the frame now, or once frameGap has passed since the last
// one, so a burst of changes is one frame. Caller holds mu.
func (v *view) draw() {
	v.dirty = false
	if v.drawWait {
		return
	}
	if wait := frameGap - time.Since(v.drawnAt); wait > 0 {
		v.drawWait = true
		time.AfterFunc(wait, func() {
			v.mu.Lock()
			defer v.mu.Unlock()
			v.drawWait = false
			v.paint(false)
		})
		return
	}
	v.paint(false)
}

// paint writes the rows that differ from what is on screen (all of them
// when full is set or the size changed), with the cursor hidden, inside
// one synchronized update so the terminal shows the frame at once. An
// unchanged frame writes nothing. Caller holds mu.
func (v *view) paint(full bool) {
	if v.closed {
		return
	}
	w, h := v.dims()
	rows, cx, cy := v.frame(w, h)
	v.bg.overlay(rows, w, v.bodyStart, v.bodyEnd, v.pt.p)
	if full || w != v.shownW || len(rows) != len(v.shown) {
		v.shown = nil
	}
	var b strings.Builder
	for i, r := range rows {
		if v.shown != nil && v.shown[i] == r {
			continue
		}
		fmt.Fprintf(&b, "\x1b[%d;1H%s", i+1, r)
		// Erasing after a full-width line would eat its last cell.
		if ansi.StringWidth(r) < w {
			b.WriteString("\x1b[K")
		}
	}
	if b.Len() == 0 && v.cursor == [2]int{cx, cy} {
		return
	}
	v.shown, v.shownW, v.cursor, v.drawnAt = rows, w, [2]int{cx, cy}, time.Now()
	_, _ = fmt.Fprintf(v.out, "\x1b[?2026h\x1b[?25l%s\x1b[%d;%dH\x1b[?25h\x1b[?2026l", b.String(), cy, cx)
}

// frame lays the screen out as h styled rows and returns where the cursor
// goes (1-based column, row). Caller holds mu.
func (v *view) frame(w, h int) (rows []string, cx, cy int) {
	var top, bottom []string
	if h >= 3 && !v.bordered {
		top = append(top, v.header(w))
	}
	menu := v.menuRows(w, h)
	var hint, foot string
	if h >= 8 && v.focus >= 0 {
		hint = v.hint(w)
	}
	if h >= 4 {
		foot = v.footer(w)
	}
	input, cx, crow := v.input(w, inputRows(h))
	// The rule above the input only shows scrolled back, to say so.
	ruled := h >= 6 && v.scroll > 0
	if ruled {
		bottom = append(bottom, "") // drawn once the scroll is known
	}
	if h >= 8 {
		bottom = append(bottom, v.planRows(w, h)...)
		bottom = append(bottom, v.queue(w)...)
	}
	bottom = append(bottom, menu...)
	bottom = append(bottom, input...)
	if hint != "" {
		bottom = append(bottom, hint)
	}
	if foot != "" {
		bottom = append(bottom, foot)
	}
	bodyH := max(h-len(top)-len(bottom), 0)
	v.page = bodyH
	body, more := v.body(w, bodyH)
	if ruled && v.scroll == 0 { // nothing to scroll back to: lay out without the rule
		return v.frame(w, h)
	}
	if ruled {
		bottom[0] = v.rule(w, more)
	}
	v.bodyStart = len(top)
	rows = append(rows, top...)
	rows = append(rows, body...)
	for len(rows) < h-len(bottom) {
		rows = append(rows, "")
	}
	v.bodyEnd = len(rows)
	rows = append(rows, bottom...)
	if len(rows) > h {
		cut := len(rows) - h
		rows = rows[cut:]
		v.bodyStart = max(v.bodyStart-cut, 0)
		v.bodyEnd = max(v.bodyEnd-cut, v.bodyStart)
	}
	v.inY = len(rows) - len(input) + 1
	if hint != "" {
		v.inY--
	}
	if foot != "" {
		v.inY--
	}
	return rows, cx, v.inY + crow
}

// inputRows is how many rows the input box may grow to in a pane h rows
// high: a third of it, at most 10.
func inputRows(h int) int {
	if h < 8 {
		return 1
	}
	return min(h/3, 10)
}

// body is the conversation's last n lines, v.scroll lines back, and how
// many newer lines are below them. Caller holds mu.
func (v *view) body(w, n int) ([]string, int) {
	if n <= 0 {
		return nil, 0
	}
	want := n + v.scroll
	var rev []segLine // newest first
	for i := len(v.blocks) - 1; i >= 0 && len(rev) < want; i-- {
		b := v.blocks[i]
		ls := v.lines(b, w)
		for _, l := range slices.Backward(ls) {
			rev = append(rev, l)
		}
		if i > 0 && (!compact(b.kind) || !compact(v.blocks[i-1].kind)) {
			rev = append(rev, segLine{})
		}
	}
	if v.scroll > len(rev)-n {
		v.scroll = max(len(rev)-n, 0)
	}
	end := min(len(rev), v.scroll+n)
	var out []string
	for j := end - 1; j >= v.scroll; j-- {
		out = append(out, v.paintLine(rev[j], w))
	}
	return out, v.scroll
}

// compact kinds sit on consecutive lines; anything else gets a blank line.
func compact(kind string) bool {
	switch kind {
	case KindTool, KindAnswer, KindCancel, KindSession, "note", KindPlan, KindNotice, KindCompaction:
		return true
	}
	return false
}

func (v *view) paintLine(l segLine, w int) string {
	var b strings.Builder
	for _, s := range l.segs {
		st := s.st
		if l.band != "" && st.bg == "" {
			st.bg = l.band
		}
		b.WriteString(v.pt.paint(st, s.text))
	}
	if l.band != "" && v.pt.color() {
		if pad := w - segWidth(l.segs); pad > 0 {
			b.WriteString(v.pt.paint(sty{bg: l.band}, strings.Repeat(" ", pad)))
		}
	}
	return b.String()
}
