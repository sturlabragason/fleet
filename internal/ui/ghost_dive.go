package ui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/theme"
)

// The dive and the surface (ADR-342). Enter on a tile in the ghost style
// grows a frame from the tile to the whole body in 0.25 s, then does what
// Enter does in classic. Esc with an agent in ▶ shrinks it back in 0.2 s
// before it clears ▶. The frames ride the backdrop's 12 fps tick (no timer
// of their own), so a still, paused or hidden backdrop, [ui] motion = false
// or a key pressed meanwhile go straight to the end state.

// HUDBackend is what a Backend adds to show the HUD on a dived agent's pane
// border while tmux zooms it: status, CTX, squad, leader and age.
type HUDBackend interface {
	SetHUD(agent string) error
}

const (
	diveFrames    = 4 // steps of the growth, drawn at the backdrop's ticks
	diveDur       = 250 * time.Millisecond
	surfaceFrames = 3
	surfaceDur    = 200 * time.Millisecond
)

type rect struct{ x, y, w, h int }

type diveRun struct {
	start   time.Time
	surface bool // shrinking back to the tile, else growing from it
	from    rect // the tile, in body coordinates
	end     func() tea.Cmd
}

// motionOn: the ghost motion switch is on and the backdrop ticks (it is not
// still, paused or off), since the motion rides its ticks.
func (m *Model) motionOn() bool { return m.style.Ghost && m.style.Motion && m.bgRuns() }

// enter is Enter on a tile: classic shows the agent at once; ghost dives
// first and sets the pane's HUD.
func (m *Model) enter() tea.Cmd {
	if !m.style.Ghost {
		return m.show()
	}
	name := m.selName()
	return m.diveStart(false, name, func() tea.Cmd { return m.dived(name) })
}

// dived is the end of a dive into name: the classic Enter on it, then its
// HUD unless the look went classic meanwhile.
func (m *Model) dived(name string) tea.Cmd {
	if name != "" {
		m.sel = name
	}
	show := m.show()
	hb, ok := m.be.(HUDBackend)
	if show == nil || !ok || !m.style.Ghost {
		return show
	}
	return func() tea.Msg {
		msg := show()
		if err := hb.SetHUD(name); err != nil {
			logx.For("ui").Warn("hud", "agent", name, "err", err)
		}
		return msg
	}
}

// diveStart plays a dive (or with surface, a surface) between name's tile
// and the body, then runs end; without motion it runs end at once.
func (m *Model) diveStart(surface bool, name string, end func() tea.Cmd) tea.Cmd {
	if !m.motionOn() || name == "" || !m.be.WallEnabled() {
		return end()
	}
	m.dive = &diveRun{start: m.now(), surface: surface, from: m.rectOf(name), end: end}
	return nil
}

// diveTick is a backdrop tick during a motion: the next frame, or the end
// after its time is up or once motion went off.
func (m *Model) diveTick() tea.Cmd {
	if m.dive.step(m.now()) >= m.dive.frames() || !m.motionOn() {
		return m.diveDone()
	}
	return nil
}

// diveDone ends a running motion at its end state: it runs what it was
// for. A key during a motion calls it first, so nothing is lost.
func (m *Model) diveDone() tea.Cmd {
	if m.dive == nil {
		return nil
	}
	end := m.dive.end
	m.dive = nil
	return end()
}

func (d *diveRun) frames() int {
	if d.surface {
		return surfaceFrames
	}
	return diveFrames
}

// step is how many of the motion's frames have passed at now.
func (d *diveRun) step(now time.Time) int {
	dur := diveDur
	if d.surface {
		dur = surfaceDur
	}
	return int(now.Sub(d.start) * time.Duration(d.frames()) / dur)
}

// rectOf is name's tile in body coordinates; in tier mode, or when it is
// not on screen, a small frame in the middle of the body.
func (m *Model) rectOf(name string) rect {
	if g := m.grid(); g.Cols > 0 {
		if _, tiered := m.tiers(); !tiered {
			for j, a := range m.agents[:min(g.Cards, len(m.agents))] {
				if a.Name == name {
					return rect{j % g.Cols * g.TileW, j / g.Cols * g.TileH, g.TileW, g.TileH}
				}
			}
		}
	}
	h := max(m.bodyH(), 3)
	return rect{m.w * 3 / 8, h * 3 / 8, max(m.w/4, 2), max(h/4, 2)}
}

// diveRect is the frame drawn now: from the tile to the body, a share
// (step+1)/frames of the way, the other way round for a surface.
func (m *Model) diveRect() rect {
	d := m.dive
	n := d.frames()
	k := min(d.step(m.now())+1, n) // dive: 1..4 of 4, the last one full
	if d.surface {
		k = max(n-1-d.step(m.now()), 0) // surface: 2, 1, 0 of 3, the last one the tile
	}
	to := rect{0, 0, m.w, max(m.bodyH(), 1)}
	lerp := func(a, b int) int { return a + (b-a)*k/n }
	return rect{lerp(d.from.x, to.x), lerp(d.from.y, to.y), max(lerp(d.from.w, to.w), 2), max(lerp(d.from.h, to.h), 2)}
}

// diveOver draws the dive's frame over the body lines; the backdrop shows
// through inside it.
func (m *Model) diveOver(lines []string) []string {
	r := m.diveRect()
	for len(lines) < r.y+r.h {
		lines = append(lines, "")
	}
	edge := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Select)).Bold(true)
	inner := max(r.w-2, 0)
	lines[r.y] = overlay(lines[r.y], r.x, edge.Render("┏"+strings.Repeat("━", inner)+"┓"), m.w)
	lines[r.y+r.h-1] = overlay(lines[r.y+r.h-1], r.x, edge.Render("┗"+strings.Repeat("━", inner)+"┛"), m.w)
	for y := r.y + 1; y < r.y+r.h-1; y++ {
		lines[y] = overlay(lines[y], r.x, edge.Render("┃"), m.w)
		lines[y] = overlay(lines[y], r.x+r.w-1, edge.Render("┃"), m.w)
	}
	return lines
}

// overlay writes seg over line from column x, padding a short line, and
// keeps the line within width columns.
func overlay(line string, x int, seg string, width int) string {
	if x >= width {
		return line
	}
	if w := ansi.StringWidth(line); w < x {
		line += strings.Repeat(" ", x-w)
	}
	sw := ansi.StringWidth(seg)
	out := ansi.Cut(line, 0, x) + "\x1b[m" + seg // no colour of the line bleeds into seg
	if rest := ansi.StringWidth(line); rest > x+sw {
		out += ansi.Cut(line, x+sw, rest)
	}
	return ansi.Truncate(out, width, "")
}

// ghostScreen is body with the ghost moments over it: the boot instead of the
// tiles while it plays, the dive's frame over them. Classic is body.
func (m *Model) ghostScreen() []string {
	if m.boot != nil && m.bootOn() {
		return m.bootLines()
	}
	lines := m.body()
	if m.dive != nil && m.style.Ghost {
		lines = m.diveOver(lines)
	}
	return lines
}
