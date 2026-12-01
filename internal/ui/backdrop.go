package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/theme"
)

// The overview's backdrop is the fleet mark stretched over the whole pane
// below the header, behind every tile and panel (ADR-176, ADR-180, ADR-181,
// ADR-183): its strands roam freely like Bezier ribbons, its lanes hold still
// and breathe on their own rhythms, and it leans toward the selected tile.
// Open space right of tiles is crisp; blank cells inside tiles and panels show
// a blurred, very-low-opacity frosted-glass layer of the same frame.
const (
	bgFPS    = 12  // frames a second while it runs; a tick sends tmux only the changed cells (ADR-180, ADR-225)
	bgDim    = 0.4 // open area behind tiles: the tiles stay the brightest thing
	leanEase = 8.0 // seconds to cover about 63% of a lean change: slow enough to stay under TestFlowSmooth's quarter row a frame
)

type bgMsg struct{ gen int }

type backdrop struct {
	off bool // NO_COLOR or TERM=dumb: no backdrop at all
	// profile is what the terminal shows, from Bubble Tea's ColorProfileMsg;
	// until it arrives (and always in tests) there is no colour to draw with.
	profile colorprofile.Profile
	paused  bool // z, kept in ui.json
	gen     int  // the running tick chain; a stale bgMsg is dropped
	seed    uint64
	t       float64
	last    time.Time
	lean    logo.Lean
	flow    *logo.Flow
	flowW   int
	flowH   int
	cells   []logo.FlowCell // newly rendered raw flow cells
	key     string          // size, theme, dim and glass mode the cells and escapes were drawn for
	esc     []string        // colour escapes (crisp + glass); nil: the terminal has no colour
	frameT  float64         // t the cells were drawn at
	// base is the overview without the backdrop, one entry per pane row.
	// A frame whose only news is a bgMsg reuses it, so backdrop ticks never
	// redraw the tiles (tickOnly).
	base     []logo.BackdropLine
	baseRaw  string
	baseW    int  // width base was parsed for
	baseFull bool // fullGlass mode base was parsed for
	tickOnly bool

	// Patching ticks (bgpatch.go). Cell records are w×(h-1), like cells.
	lastView string    // the frame Bubble Tea has
	fullAt   time.Time // when lastView last changed
	patched  bool      // this Update's tick went out as a patch: View is lastView
	stale    bool      // size, theme or mode changed: painted is unknown
	inflight bool      // a patch is between bgTick and its RawMsg
	deferred bool      // a frame waited for the patch in flight
	resized  bool      // the size changed while a patch was in flight
	painted  []logo.FlowCell
	drawn    []logo.FlowCell
	next     []logo.FlowCell // the backdrop of the frame being drawn
	emit     []logo.FlowCell // what that frame puts in each cell
	rowRaw   []string        // the overview rows of lastView, without the backdrop
	patcher  logo.BackdropPatcher
}

// SetBackdrop turns the backdrop off for NO_COLOR and TERM=dumb, where its
// density glyphs would only fight the tiles.
func (m *Model) SetBackdrop(on bool) { m.bg.off = !on }

// SetBackdropSeed seeds the backdrop's wandering control points so each live
// overview launch traces a unique non-repeating path; seed 0 uses the default.
func (m *Model) SetBackdropSeed(seed uint64) { m.bg.seed = seed }

// SetBackdropStart sets the starting clock of the drift, so an animated launch
// begins at a fresh point in the motion while a still frame stays at t=0.
func (m *Model) SetBackdropStart(t float64) { m.bg.t = t }

// bgRuns reports whether the backdrop ticks: on, moving and not paused.
func (m *Model) bgRuns() bool { return !m.bg.off && !m.still && !m.bg.paused }

// bgStart starts a new tick chain; the old one dies on its next tick.
func (m *Model) bgStart() tea.Cmd {
	m.bg.gen++
	m.bg.last = m.now()
	return m.bgNext()
}

func (m *Model) bgNext() tea.Cmd {
	if !m.bgRuns() {
		return nil // no timer at all: a still backdrop costs nothing
	}
	gen := m.bg.gen
	return tea.Tick(time.Second/bgFPS, func(time.Time) tea.Msg { return bgMsg{gen} })
}

// bgTick advances the backdrop's clock and eases its lean toward the
// selected tile.
func (m *Model) bgTick(msg bgMsg) tea.Cmd {
	if msg.gen != m.bg.gen || !m.bgRuns() {
		return nil
	}
	now := m.now()
	dt := min(max(now.Sub(m.bg.last).Seconds(), 0), 0.5)
	m.bg.t += dt
	m.bg.last = now
	k := 1 - math.Exp(-dt/leanEase)
	target := logo.Lean{Row: m.bg.lean.Row}
	if r, ok := m.selRow(); ok {
		target = logo.Lean{Row: r, Pull: 1}
	}
	m.bg.lean.Row += (target.Row - m.bg.lean.Row) * k
	m.bg.lean.Pull += (target.Pull - m.bg.lean.Pull) * k
	return tea.Batch(m.bgPatch(), m.bgNext())
}

// togglePause is z: hold the backdrop still, or let it move again; the
// choice survives a restart.
func (m *Model) togglePause() tea.Cmd {
	m.bg.paused = !m.bg.paused
	m.saveCursor()
	if m.bg.paused {
		m.msg, m.msgAt = "backdrop paused · z moves it again", m.now()
		return nil
	}
	return m.bgStart()
}

// selRow is the middle row of the selected tile in the backdrop's grid
// (the pane below the header), false when the grid doesn't show it.
func (m *Model) selRow() (float64, bool) {
	g := m.grid()
	if _, tiered := m.tiers(); tiered || m.help != nil || g.Cols == 0 {
		return 0, false
	}
	for j, a := range m.agents[:min(g.Cards, len(m.agents))] {
		if a.Name == m.sel {
			return float64(j/g.Cols*g.TileH) + float64(g.TileH)/2, true
		}
	}
	return 0, false
}

// frame is the pane: the overview's rows (redrawn unless only the backdrop
// ticked) with the backdrop in open space and blurred low-opacity glass in
// blank spans of tiles and panels, below the header. After a tick that went
// out as a patch (bgpatch.go) it is the last frame again, which Bubble Tea
// skips.
func (m *Model) frame(draw func() string) string {
	if m.bg.patched {
		return m.bg.lastView
	}
	if m.bg.inflight && m.bg.lastView != "" { // a new frame now could reach the screen before the patch
		m.bg.deferred = true
		return m.bg.lastView
	}
	_, fullGlass, _ := m.bgShown()
	if !m.bg.tickOnly || !m.baseFits(fullGlass) {
		raw := draw()
		if raw != m.bg.baseRaw || !m.baseFits(fullGlass) {
			m.bg.baseRaw = raw
			m.bg.baseW = m.w
			m.bg.baseFull = fullGlass
			m.bg.base = m.bg.base[:0]
			r, top := 0, m.top() // the header and radar strip get no backdrop
			for l := range strings.SplitSeq(raw, "\n") {
				if r < top {
					m.bg.base = append(m.bg.base, logo.BackdropLine{Raw: l})
				} else {
					m.bg.base = append(m.bg.base, logo.ParseBackdropLine(l, m.w, fullGlass))
				}
				r++
			}
		}
	}
	cells := m.bgCells()
	if m.bg.stale {
		clear(m.bg.painted) // a new size, theme or mode: Bubble Tea's cells are unknown
		m.bg.stale = false
	}
	clear(m.bg.next)
	var b strings.Builder
	for r, l := range m.bg.base {
		if r > 0 {
			b.WriteByte('\n')
		}
		if r == 0 || cells == nil || len(l.Spans) == 0 || r > m.h-1 {
			b.WriteString(l.Raw)
			continue
		}
		m.bgEmitRow(&b, l, r, cells)
	}
	m.settle()
	m.bg.rowRaw = m.bg.rowRaw[:0]
	for _, l := range m.bg.base {
		m.bg.rowRaw = append(m.bg.rowRaw, l.Raw)
	}
	s := b.String()
	if s != m.bg.lastView {
		m.bg.fullAt = m.now()
		m.bg.lastView = s
	}
	return s
}

// baseFits reports whether base was parsed for this width and glass mode.
func (m *Model) baseFits(fullGlass bool) bool {
	return len(m.bg.base) > 0 && m.bg.baseFull == fullGlass && m.bg.baseW == m.w
}

// bgCells is this frame's backdrop, w×(h-1) cells, nil when none is shown.
func (m *Model) bgCells() []logo.FlowCell {
	dim, fullGlass, ok := m.bgShown()
	if !ok || m.h < 2 || m.w < 1 {
		m.bg.key = ""
		return nil
	}
	w, h := m.w, m.h-1
	if key := fmt.Sprint(theme.Base, theme.Text, theme.Select, dim, fullGlass, w, h, m.bg.profile); key != m.bg.key {
		m.bg.key, m.bg.esc = key, logo.BackdropEscapes(m.bg.profile, dim)
		m.bg.stale = true
		if m.bg.flow == nil || m.bg.flowW != w || m.bg.flowH != h {
			if m.bg.seed != 0 {
				m.bg.flow = logo.NewFlowSeeded(w, h, m.bg.seed)
			} else {
				m.bg.flow = logo.NewFlow(w, h)
			}
			m.bg.flowW, m.bg.flowH = w, h
			m.bg.bgAlloc(w, h)
		}
		m.bg.frameT = -1
	}
	if m.bg.esc == nil {
		return nil
	}
	if m.bg.frameT != m.bg.t {
		m.bg.flow.Frame(m.bg.t, m.bg.lean, m.bg.cells)
		m.bg.frameT = m.bg.t
	}
	return m.bg.cells
}

// bgRow writes crisp cells after a reset, one escape per colour change.
func (m *Model) bgRow(b *strings.Builder, cells []logo.FlowCell) {
	logo.WriteBackdropSpan(b, cells, nil, m.bg.esc, false, "")
}

// bgShown reports whether the backdrop belongs on screen now, how bright open
// areas are, and whether the whole pane below the header is a reading panel
// that uses blurred glass across the full width (ADR-183). The theme picker
// is such a panel: without it crisp strands ran into its labels.
func (m *Model) bgShown() (dim float64, fullGlass, ok bool) {
	if m.bg.off {
		return 0, false, false
	}
	if m.help != nil { // the key list reads on a plain ground, nothing moving behind it
		return 0, false, false
	}
	if m.ans != nil || m.wv != nil || m.tp != nil || extView(m) != nil {
		return bgDim, true, true
	}
	if len(m.agents) == 0 {
		return 1, false, true
	}
	return bgDim, false, true
}

// bgOnEmpty reports whether an empty overview shows the backdrop instead of
// the static splash: the backdrop is on and the terminal draws colour.
func (m *Model) bgOnEmpty() bool {
	return !m.bg.off && m.bg.profile > colorprofile.ASCII
}
