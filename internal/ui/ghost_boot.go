package ui

import (
	"os"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/theme"
)

// The jack-in boot (ADR-342): when the ghost overview starts, the checks
// fleet already does type on, one line each, and it ends on the condition
// and how many agents need you. It runs bootFrames frames on the backdrop's
// 12 fps tick (no timer of its own); any key or click skips it, and reduced
// motion or a paused or hidden backdrop shows every line at once until the
// next housekeeping tick.

// Levels of a BootCheck, each drawn in its own colour.
const (
	BootInfo  = iota // a fact, no verdict: "---"
	BootOK           // "OK"
	BootStale        // "STALE": works, but look at it
	BootFail         // "FAIL"
)

// BootCheck is one line of the boot: what was checked, what was found and
// the verdict.
type BootCheck struct {
	Name, Value string
	Level       int
}

// BootBackend is what a Backend adds to feed the boot. BootChecks runs off
// the UI loop and must read only local, cached state: the boot never waits
// on the network.
type BootBackend interface {
	BootChecks() []BootCheck
}

// BootShownEnv marks a process (and its re-execs) that played the boot, so a
// rebuilt binary taking over the pane does not play it again.
const BootShownEnv = "FLEET_GHOST_BOOT_SHOWN"

const (
	bootFrames = 14 // ≈1.2 s at bgFPS: typing, then the end frame held
	bootType   = 10 // frames that type; the rest hold the end frame
)

type bootRun struct {
	frame  int
	checks []BootCheck
	got    bool // the checks arrived
}

type bootChecksMsg []BootCheck

// bootStart begins the boot when the ghost style and its boot are on and
// this process has not played it yet.
func (m *Model) bootStart() tea.Cmd {
	if !m.style.Ghost || !m.style.Boot || os.Getenv(BootShownEnv) != "" {
		return nil
	}
	_ = os.Setenv(BootShownEnv, "1") // Setenv fails only on a bad name
	m.boot = &bootRun{}
	be := m.be
	return func() tea.Msg {
		if bb, ok := be.(BootBackend); ok {
			return bootChecksMsg(bb.BootChecks())
		}
		return bootChecksMsg(nil)
	}
}

// bootStep is a backdrop tick during the boot: the next frame; it ends after
// bootFrames, or at once when the ghost style or its boot went off.
func (m *Model) bootStep() {
	m.boot.frame++
	if !m.bootOn() || m.boot.frame >= bootFrames {
		m.boot = nil
	}
}

// bootAnim ends a boot that does not move (reduced motion, or a backdrop
// that does not tick) on the housekeeping tick after its checks arrived:
// every line was on screen since they did.
func (m *Model) bootAnim() {
	if m.boot != nil && (!m.bootOn() || !m.bgRuns() && m.boot.got) {
		m.boot = nil
	}
}

// ghostTick is a backdrop tick seen by the ghost motions: the boot or the
// dive takes its next frame, and the tick draws a full frame instead of a
// backdrop-only patch, since the overview's rows changed.
func (m *Model) ghostTick(msg bgMsg) tea.Cmd {
	if msg.gen != m.bg.gen || !m.bgRuns() || m.boot == nil && m.dive == nil {
		return nil
	}
	m.bg.tickOnly = false
	if m.boot != nil {
		m.bootStep()
	}
	if m.dive != nil {
		return m.diveTick()
	}
	return nil
}

func (m *Model) bootOn() bool { return m.style.Ghost && m.style.Boot }

// bootSkip is any key or click during the boot: it ends, and the key does
// nothing else.
func (m *Model) bootSkip() bool {
	if m.boot == nil {
		return false
	}
	m.boot = nil
	return true
}

// bootLines is the boot below the header, centred: the checks typed on so
// far, then the condition line.
func (m *Model) bootLines() []string {
	lines := m.bootText()
	if m.bgRuns() {
		lines = typeOn(lines, m.boot.frame)
	}
	w := 0
	for _, l := range lines {
		w = max(w, ansi.StringWidth(l))
	}
	for i, l := range lines {
		lines[i] = l + strings.Repeat(" ", w-ansi.StringWidth(l))
	}
	avail := max(m.bodyH(), 1)
	return strings.Split(lipgloss.Place(m.w, avail, lipgloss.Center, lipgloss.Center, strings.Join(lines, "\n")), "\n")
}

// bootText is every line of the boot, fully typed.
func (m *Model) bootText() []string {
	ink := func(c string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }
	out := []string{ink(theme.Text).Bold(true).Render("FLEET // JACK-IN"), ""}
	worst := BootOK
	if !m.boot.got {
		out = append(out, ink(theme.Muted).Render("▸ checks       reading"))
	}
	for _, c := range m.boot.checks {
		verdict, col := bootVerdict(c.Level)
		worst = max(worst, c.Level)
		val := ansi.Truncate(c.Value, 30, "…")
		dots := strings.Repeat(".", max(2, 32-ansi.StringWidth(val)))
		out = append(out, ink(theme.Muted).Render("▸ ")+ink(theme.Text).Render(padRight(c.Name, 12))+" "+
			ink(theme.Subtext0).Render(val)+" "+ink(theme.Overlay0).Render(dots)+" "+ink(col).Bold(true).Render(verdict))
	}
	c, need := m.bootCondition(worst)
	return append(out, "", condColor(c).Bold(true).Render("CONDITION "+condWord[c])+ink(theme.Text).Render(" · "+need))
}

// bootCondition is the boot's last line: the header's condition (ADR-342),
// raised to AMBER by a stale check and to RED by a failed one, and how many
// agents need you.
func (m *Model) bootCondition(worst int) (int, string) {
	var qs []quota
	if g := m.ghost.gauges; g != nil {
		qs = quotas(g.Meters, m.now())
	}
	c := condition(m.agents, qs, m.now())
	switch worst {
	case BootFail:
		c = condRed
	case BootStale:
		c = max(c, condAmber)
	}
	n := 0
	for _, a := range m.agents {
		if s := a.Shown(); s == "error" || s == "waiting" {
			n++
		}
	}
	switch n {
	case 0:
		return c, "nothing needs you"
	case 1:
		return c, "1 needs you"
	}
	return c, strconv.Itoa(n) + " need you"
}

func bootVerdict(level int) (string, string) {
	switch level {
	case BootOK:
		return "OK", theme.Working
	case BootStale:
		return "STALE", theme.Waiting
	case BootFail:
		return "FAIL", theme.Error
	}
	return "---", theme.Muted
}

// typeOn cuts the lines to what frame has typed: an even share of the
// characters per typing frame, line after line; from bootType on, all of it.
func typeOn(lines []string, frame int) []string {
	total := 0
	for _, l := range lines {
		total += ansi.StringWidth(l)
	}
	left := total * min(frame+1, bootType) / bootType
	out := make([]string, len(lines))
	for i, l := range lines {
		w := ansi.StringWidth(l)
		out[i] = ansi.Truncate(l, min(w, left), "")
		left = max(left-w, 0)
	}
	return out
}

func padRight(s string, n int) string {
	return s + strings.Repeat(" ", max(n-ansi.StringWidth(s), 0))
}
