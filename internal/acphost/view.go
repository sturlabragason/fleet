package acphost

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/sturlabragason/fleet/internal/acp"
)

// The pane when it is a terminal (ADR-82, ADR-85, ADR-121): a header with
// the agent's name, profile and status (left out when tmux's pane border
// already names the agent), the conversation, the input line and, in the
// focused pane only, a line of key hints. The frame is laid out again on
// every change, from the conversation kept as blocks, so a tool call is one
// line whose status changes in place and every line wraps to the pane's
// width and reflows when it is resized; only the rows that differ from the
// last frame are written, at most once per frameGap. Nothing blinks: glyphs
// and colours are static and the cursor is a steady bar.

// Terminal modes the pane sets on start and resets on exit.
const (
	// ScreenOn switches to the alternate screen, so the drawn frames never
	// pile up in tmux's history, and makes the cursor a steady bar.
	ScreenOn = "\x1b[?1049h\x1b[6 q\x1b[?25h"
	// ScreenOff restores the cursor and the normal screen.
	ScreenOff = "\x1b[0 q\x1b[?1049l"
	// FocusOn asks the terminal (tmux, with focus-events on) to report
	// focus in and out, so only the focused pane shows key hints.
	FocusOn  = "\x1b[?1004h"
	FocusOff = "\x1b[?1004l"
)

// frameGap is the shortest time between two frames: a burst of updates
// (a streamed message, a run of tool calls) is drawn once at its end.
const frameGap = 33 * time.Millisecond

// maxBlocks bounds what the pane keeps; the transcript has everything.
const maxBlocks = 1000

// block is one thing in the conversation: a prompt, a message, a tool call.
type block struct {
	kind                string
	text, title, status string
	sub, answer         string
	options             []string
	diffs               []acp.DiffStat // a tool call's file changes (ADR-229)
	w                   int            // width lines was drawn for; 0 means draw again
	lines               []segLine
}

// view is the pane's writer when the host reads keys.
type view struct {
	mu   sync.Mutex
	out  io.Writer
	size func() (int, int)
	pt   painter
	pal  palette

	name, profile, status string
	blocks                []*block
	tools                 map[string]*block // tool call id → its line
	asks                  map[string]*block // tool call id → its open question
	queued                []string          // prompts held until the turn ends
	plan                  []acp.PlanEntry   // the agent's current plan (ADR-229)
	ed                    editor
	dirty                 bool  // the box changed since the last draw
	inTop                 int   // first box row shown, when it is taller than its room
	inRows                []row // box rows on screen at the last draw
	inY, inX              int   // 1-based screen row and column of their first cell
	scroll                int   // lines scrolled back from the bottom
	page                  int   // body height at the last draw, for PgUp

	meter meter   // the usage footer (ADR-151)
	menu  cmdMenu // the slash-command menu (ADR-230)

	bordered bool // tmux's pane border names the agent: no header row
	steers   bool // Enter steers a running turn, Ctrl-Q holds (the admiral, ADR-233)
	focus    int  // 1 focused, -1 not, 0 not reported (hints shown)

	shown    []string  // rows on screen, to write only what changed
	shownW   int       // width shown was drawn at
	cursor   [2]int    // cursor column and row after the last frame
	drawnAt  time.Time // when the last frame was written
	drawWait bool      // a frame is due once frameGap has passed
	closed   bool      // the host is done: nothing more is written

	bodyStart, bodyEnd int         // 0-based row range of the conversation body in frame()
	bg                 acpBackdrop // blurred frosted-glass backdrop (ADR-183)
}

func newView(out io.Writer, size func() (int, int), p colorprofile.Profile, name, profile string) *view {
	return &view{out: out, size: size, pt: painter{p}, pal: themePalette(),
		name: name, profile: profile, tools: map[string]*block{}, asks: map[string]*block{}}
}

// draft is the user's unsent text in the box, trimmed ("" = empty).
func (v *view) draft() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return strings.TrimSpace(v.ed.text())
}

// add puts an entry into the conversation, or updates the block it belongs
// to (a tool call's status, a question's answer), and draws the screen.
func (v *view) add(e Entry) {
	e.Text, e.Title, e.Sub, e.SessionID = clean(e.Text), clean(e.Title), clean(e.Sub), clean(e.SessionID)
	if len(e.Options) > 0 {
		e.Options = append(e.Options[:0:0], e.Options...)
		for i := range e.Options {
			e.Options[i].Name = clean(e.Options[i].Name)
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	switch e.Kind {
	case KindStatus:
		v.status = e.Status
	case KindUsage:
		return
	case KindTool:
		if b := v.tools[e.ToolID]; b != nil && e.ToolID != "" {
			if e.Title != "" {
				b.title = e.Title
			}
			if e.Status != "" {
				b.status = e.Status
			}
			if e.Sub != "" {
				b.sub = e.Sub
			}
			if len(e.Diffs) > 0 {
				b.diffs = e.Diffs
			}
			b.w = 0
			break
		}
		b := &block{kind: KindTool, title: e.Title, status: e.Status, sub: e.Sub, diffs: e.Diffs}
		v.push(b)
		if e.ToolID != "" {
			v.tools[e.ToolID] = b
		}
	case KindPlan:
		v.setPlan(e.Plan)
	case KindNotice:
		v.push(&block{kind: KindNotice, title: e.Title, text: e.Text, status: e.Status})
	case KindCompaction:
		// A compaction's line changes in place, like a tool call's.
		key := "compaction:" + e.ToolID
		if b := v.tools[key]; b != nil {
			b.status, b.text, b.w = e.Status, e.Text, 0
			break
		}
		b := &block{kind: KindCompaction, status: e.Status, text: e.Text}
		v.push(b)
		v.tools[key] = b
	case KindPermission:
		b := &block{kind: KindPermission, title: e.Title}
		for _, o := range e.Options {
			b.options = append(b.options, o.Name)
		}
		v.push(b)
		v.asks[e.ToolID] = b
	case KindAnswer:
		if b := v.asks[e.ToolID]; b != nil {
			b.answer, b.w = e.Text, 0
			delete(v.asks, e.ToolID)
			break
		}
		v.push(&block{kind: KindAnswer, text: e.Text})
	default:
		v.push(&block{kind: e.Kind, text: e.Text, title: e.SessionID})
	}
	v.draw()
}

// clean makes agent text safe to measure and draw: a tab becomes four
// spaces, a CRLF a newline, and other control bytes (ESC, CR, BEL, DEL) are
// dropped, as the terminal would act on them while the width math counts
// them as nothing.
func clean(s string) string {
	ctl := func(r rune) bool { return (r < 0x20 && r != '\n') || r == 0x7f || (r >= 0x80 && r < 0xa0) }
	if !strings.ContainsFunc(s, ctl) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case !ctl(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// note prints a line of the host's own: "! ..." is an error.
func (v *view) note(s string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.push(&block{kind: "note", text: clean(s)})
	v.draw()
}

// Write is io.Writer: each line is a note.
func (v *view) Write(p []byte) (int, error) {
	for l := range strings.SplitSeq(strings.TrimRight(string(p), "\n"), "\n") {
		v.note(l)
	}
	return len(p), nil
}

// push adds b and drops the oldest blocks past maxBlocks. Caller holds mu.
func (v *view) push(b *block) {
	v.blocks = append(v.blocks, b)
	if len(v.blocks) <= maxBlocks {
		return
	}
	old := v.blocks[0]
	v.blocks = v.blocks[1:]
	for id, t := range v.tools {
		if t == old {
			delete(v.tools, id)
		}
	}
	for id, t := range v.asks {
		if t == old {
			delete(v.asks, id)
		}
	}
}

// setQueued shows the prompts held until the running turn ends.
func (v *view) setQueued(q []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.queued = append(v.queued[:0:0], q...)
	v.draw()
}

// restore puts text back into the input box, ahead of what is typed there.
func (v *view) restore(text string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.ed.empty() {
		text += "\n" + v.ed.text()
	}
	v.ed.clear()
	v.ed.insertText(text)
	v.draw()
}

// edit changes the input box; flush draws it.
func (v *view) edit(fn func(*editor)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	fn(&v.ed)
	v.dirty = true
}

// flush draws the screen if the input line changed since the last draw.
func (v *view) flush() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dirty {
		v.draw()
	}
}

// A paste of more than one line, or longer than pasteMax runes, shows in
// the input line as one "[Paste #N +L lines]" token, a rune from Unicode's
// supplementary private use area that take expands again.
const (
	pasteMax  = 200
	pasteBase = 0xF0000
)

func isPasteRune(r rune) bool { return r >= pasteBase && r <= 0xFFFFD }

// paste puts pasted text into the input box at the cursor.
func (v *view) paste(s string) { v.edit(func(e *editor) { e.paste(s) }) }

// attach puts an image attachment into the input box at the cursor.
func (v *view) attach(path string) { v.edit(func(e *editor) { e.attach(path) }) }

// take empties the input box and returns what it held, pastes expanded.
func (v *view) take() (s string) {
	v.edit(func(e *editor) { s = e.take() })
	return s
}

func (v *view) empty() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.ed.empty()
}

// click puts the cursor where the mouse clicked, if that is in the box
// (x and y are 1-based screen cells).
func (v *view) click(x, y int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := y - v.inY
	if k < 0 || k >= len(v.inRows) {
		return
	}
	v.ed.click(v.inRows[k], max(x-v.inX, 0))
	v.draw()
}

// scrollLines moves the conversation by n lines: positive is back in time.
func (v *view) scrollLines(n int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.scroll = max(v.scroll+n, 0)
	v.draw()
}

// scrollBy moves the conversation by n pages: positive is back in time.
func (v *view) scrollBy(pages int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	step := max(v.page/2, 1)
	v.scroll += pages * step
	if v.scroll < 0 {
		v.scroll = 0
	}
	v.draw()
}

// close stops drawing, before the terminal leaves the pane's screen.
func (v *view) close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closed = true
	v.bg.stop()
}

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
