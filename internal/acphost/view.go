package acphost

import (
	"io"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/colorprofile"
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
