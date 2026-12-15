package ui

import (
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/logo"
)

// A backdrop tick goes out as a patch of only the cells that changed, grouped
// by colour (ADR-180, ADR-225). Bubble Tea v2 could diff the whole frame
// itself, but it writes one colour escape per colour change and parses the
// whole pane every frame: about 3x the bytes and 2.7x the CPU on a 289x67
// pane. So bgTick hands the patch to tea.Raw, which Bubble Tea writes ahead
// of its next frame, and View hands Bubble Tea the unchanged frame. Two
// records per cell keep patches and frames in step:
//   - painted: what Bubble Tea's screen buffer holds, the backdrop of the
//     last full frame. A full frame rewrites only the cells that differ from it.
//   - drawn: what the terminal shows; patches diff against it.
//
// The zero FlowCell marks a cell that is not backdrop (a tile, the header) or
// is unknown.

// patchAfter is how long after a full frame the next tick may patch. tea.Raw
// output goes out ahead of a frame Bubble Tea has not written yet, which
// takes at most one renderer frame (17 ms at 60 fps); a tick sooner than this
// draws a full frame instead.
const patchAfter = 50 * time.Millisecond

const (
	syncOn        = "\x1b[?2026h" // synchronized update (DEC mode 2026)
	syncOff       = "\x1b[?2026l"
	saveCursor    = "\x1b7" // Bubble Tea tracks the cursor: put it back
	restoreCursor = "\x1b8"
)

// bgPatch is this tick's backdrop as a tea.Raw of the changed cells. It
// returns nil and leaves patched false when the tick needs a full frame.
func (m *Model) bgPatch() tea.Cmd {
	_, fullGlass, _ := m.bgShown()
	if !m.bg.tickOnly || m.bg.lastView == "" || m.bg.stale || !m.baseFits(fullGlass) || m.now().Sub(m.bg.fullAt) < patchAfter {
		return nil
	}
	if m.bg.inflight { // one patch at a time: Bubble Tea runs commands concurrently
		m.bg.patched = true
		return nil
	}
	cells := m.bgCells()
	if cells == nil || m.bg.stale { // stale: bgCells saw a new size, theme or mode
		return nil
	}
	m.bg.patched = true
	if p := m.patchCells(cells); p != "" {
		m.bg.inflight = true
		return tea.Raw(p)
	}
	return nil
}

// bgLanded handles a patch's RawMsg: Bubble Tea has queued the bytes, so a
// frame drawn from now on reaches the screen after them. A frame deferred
// while it was in flight is drawn now. A resize meanwhile left the patch on
// a screen of another size, so the screen is cleared and drawn again.
func (m *Model) bgLanded() tea.Cmd {
	bg := &m.bg
	bg.inflight = false
	bg.patched = !bg.deferred && bg.lastView != ""
	bg.deferred = false
	if bg.resized {
		bg.resized = false
		return tea.ClearScreen
	}
	return nil
}

// patchCells writes the cells that differ from drawn, inside a synchronized
// update that leaves the cursor and pen where Bubble Tea left them.
func (m *Model) patchCells(cells []logo.FlowCell) string {
	inner := m.bg.patcher.Patch(m.bg.base, 1, min(len(m.bg.base), m.h), m.w, 1, cells, m.bg.drawn, m.bg.esc)
	if len(inner) == 0 {
		return ""
	}
	return syncOn + saveCursor + string(inner) + restoreCursor + syncOff
}

// bgEmitRow writes row r's backdrop spans into b and records what Bubble
// Tea does with them. It rewrites a line from its first changed cell to its
// last, the unchanged cells between included (ultraviolet's putRange), so a
// row is either quiet or written:
//   - quiet: the row is as Bubble Tea holds it, apart from cells a patch
//     already set right. Those get Bubble Tea's own value, so it skips the row.
//   - written: every cell gets the frame's value. A cell Bubble Tea held right
//     may or may not be rewritten, so unless the screen shows the frame's
//     value there already, it is unknown and the next patch sends it.
func (m *Model) bgEmitRow(b *strings.Builder, l logo.BackdropLine, r int, cells []logo.FlowCell) {
	bg := &m.bg
	rowOff := (r - 1) * m.w
	quiet := r < len(bg.rowRaw) && bg.rowRaw[r] == l.Raw
	repaint := drifts(l.Raw) || r < len(bg.rowRaw) && drifts(bg.rowRaw[r])
	shifty := false // a mismatch on screen that ICH/DCH could move sideways
	for _, sp := range l.Spans {
		for j := rowOff + sp.C0; j < rowOff+sp.C1; j++ {
			shifty = shifty || bg.drawn[j] != bg.painted[j]
		}
	}
	quiet = quiet && !repaint
	for _, sp := range l.Spans {
		for j := rowOff + sp.C0; j < rowOff+sp.C1; j++ {
			c := cells[j]
			if sp.Glass {
				c = logo.GlassCell(c)
			}
			bg.next[j] = c
			if p := bg.painted[j]; p == (logo.FlowCell{}) || c != p && bg.drawn[j] != c {
				quiet = false
			}
		}
	}
	for si, sp := range l.Spans {
		b.WriteString(l.Segs[si])
		for j := rowOff + sp.C0; j < rowOff+sp.C1; j++ {
			c, p := bg.next[j], bg.painted[j]
			switch {
			case quiet:
				c = p
			case repaint:
				bg.drawn[j] = c
			case shifty:
				bg.drawn[j] = logo.FlowCell{}
			case c != p:
				bg.drawn[j] = c
			case bg.drawn[j] != c:
				bg.drawn[j] = logo.FlowCell{}
			}
			bg.painted[j], bg.emit[j] = c, c
		}
		logo.WriteBackdropSpan(b, bg.emit[rowOff+sp.C0:rowOff+sp.C1], nil, bg.esc, false, sp.Restore)
	}
	b.WriteString(l.Segs[len(l.Spans)])
}

// drifts reports whether Bubble Tea repaints a row holding this text in
// full on every frame (ultraviolet's lineHasDrift): a wide cell, or one whose
// width the width methods disagree about. Conservative: any rune that is
// not one column under both methods counts, a combining mark too.
func drifts(raw string) bool {
	for _, r := range ansi.Strip(raw) {
		if r < utf8.RuneSelf {
			continue
		}
		if s := string(r); ansi.StringWidth(s) != 1 || ansi.StringWidthWc(s) != 1 {
			return true
		}
	}
	return false
}

// settle forgets the cells this frame drew no backdrop in (a tile, a
// panel): Bubble Tea holds something else there.
func (m *Model) settle() {
	for i, c := range m.bg.next {
		if c == (logo.FlowCell{}) {
			m.bg.painted[i], m.bg.drawn[i] = c, c
		}
	}
}

// bgAlloc sizes the per-cell records for a w×h backdrop.
func (bg *backdrop) bgAlloc(w, h int) {
	bg.cells = make([]logo.FlowCell, w*h)
	bg.next = make([]logo.FlowCell, w*h)
	bg.painted = make([]logo.FlowCell, w*h)
	bg.drawn = make([]logo.FlowCell, w*h)
	bg.emit = make([]logo.FlowCell, w*h)
}
