package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/keys"
	"github.com/sturlabragason/fleet/internal/logo"
)

// TestBgRow: the backdrop starts with a reset and writes one escape per
// colour change, blanks without one.
func TestBgRow(t *testing.T) {
	m := New(&fakeBE{}, "")
	m.bg.esc = []string{"<0>", "<1>"}
	var b strings.Builder
	m.bgRow(&b, []logo.FlowCell{{R: 'c'}, {R: 'd', Col: 1}, {R: ' ', Col: -1}, {R: 'e', Col: 1}})
	if want := "\x1b[0m<0>c<1>d e\x1b[0m"; b.String() != want {
		t.Errorf("bgRow = %q, want %q", b.String(), want)
	}
}

// TestFrameReuse: after a backdrop tick the overview's rows are reused, not
// redrawn; any other message redraws them.
func TestFrameReuse(t *testing.T) {
	m, _ := overview(120, 30, 2)
	draws := 0
	draw := func() string { draws++; return "head\nrow" }
	m.frame(draw)
	m.Update(bgMsg{gen: -1}) // a stale tick is still only a tick
	m.frame(draw)
	if draws != 1 {
		t.Errorf("a backdrop tick redrew the overview: %d draws, want 1", draws)
	}
	m.Update(infoMsg("x"))
	if m.frame(draw); draws != 2 {
		t.Errorf("a message did not redraw the overview: %d draws, want 2", draws)
	}
}

// patchModel is a 20x6 overview whose backdrop draws with marker escapes on
// a clock the test moves.
func patchModel(t *testing.T) (*Model, func() string, *time.Time) {
	t.Helper()
	m := New(&fakeBE{}, "")
	now := time.Unix(1000, 0)
	m.now = func() time.Time { return now }
	m.w, m.h = 20, 6
	draw := func() string { return "head\n\n\n\n\n" }
	_ = m.frame(draw) // sets the key and flow
	m.bg.esc = make([]string, logo.BackdropCols)
	for i := range m.bg.esc {
		m.bg.esc[i] = fmt.Sprintf("<%d>", i)
	}
	m.bg.frameT = -1
	m.bg.stale = true
	m.bgStart()
	return m, draw, &now
}

// rawOf runs cmd and returns the tea.Raw bytes it sends, "" when none.
func rawOf(cmd tea.Cmd) string {
	if cmd == nil {
		return ""
	}
	switch msg := cmd().(type) {
	case tea.RawMsg:
		return fmt.Sprint(msg.Msg)
	case tea.BatchMsg:
		for _, c := range msg {
			if r := rawOf(c); r != "" {
				return r
			}
		}
	}
	return ""
}

// tick sends a backdrop tick and the RawMsg of its patch, if any: Bubble
// Tea's round trip.
func tick(m *Model) {
	if _, cmd := m.Update(bgMsg{gen: m.bg.gen}); rawOf(cmd) != "" {
		m.Update(tea.RawMsg{Msg: rawOf(cmd)})
	}
}

// TestBgPatch: a tick well after a full frame goes out as a tea.Raw of only
// the changed backdrop cells, wrapped so Bubble Tea's cursor and pen survive,
// and View hands Bubble Tea the same frame; so does the RawMsg echo.
func TestBgPatch(t *testing.T) {
	m, draw, now := patchModel(t)
	v1 := m.frame(draw)
	*now = now.Add(time.Second)
	_, cmd := m.Update(bgMsg{gen: m.bg.gen})
	raw := rawOf(cmd)
	if !strings.HasPrefix(raw, syncOn+saveCursor+"\x1b[0m") || !strings.HasSuffix(raw, restoreCursor+syncOff) {
		t.Fatalf("patch is not wrapped: %q", raw)
	}
	if strings.Contains(raw, "head") {
		t.Errorf("patch redrew the header: %q", raw)
	}
	if v := m.frame(draw); v != v1 {
		t.Error("View after a patched tick is not the previous frame")
	}
	m.Update(tea.RawMsg{Msg: raw})
	if v := m.frame(draw); v != v1 {
		t.Error("View after the patch's RawMsg is not the previous frame")
	}
	// Nothing moved since the patch: the next tick at the same clock has nothing to send.
	m.bg.last = *now
	if _, cmd := m.Update(bgMsg{gen: m.bg.gen}); rawOf(cmd) != "" {
		t.Error("a tick with no change sent a patch")
	}
}

// TestBgPatchNeedsFrame: a tick draws a full frame instead of a patch when
// Bubble Tea may not have written the last frame yet, or after a resize.
func TestBgPatchNeedsFrame(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(m *Model, now *time.Time)
	}{
		{"just after a full frame", func(_ *Model, now *time.Time) { *now = now.Add(patchAfter / 2) }},
		{"resized", func(m *Model, now *time.Time) {
			*now = now.Add(time.Second)
			m.Update(tea.WindowSizeMsg{Width: 20, Height: 6})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, draw, now := patchModel(t)
			v1 := m.frame(draw)
			m.bg.t += 2 // the backdrop moved
			tc.prep(m, now)
			if _, cmd := m.Update(bgMsg{gen: m.bg.gen}); rawOf(cmd) != "" {
				t.Fatal("tick sent a patch")
			}
			if v := m.frame(draw); v == v1 {
				t.Error("tick without a patch returned the previous frame")
			}
		})
	}
}

// TestBgSettle: a full frame after a patch gives Bubble Tea its own values
// for the cells the patch already set, so it sends none of them again, and
// a later move still reaches the screen.
func TestBgSettle(t *testing.T) {
	m, draw, now := patchModel(t)
	v1 := m.frame(draw)
	*now = now.Add(time.Second)
	tick(m)
	drawn := slices.Clone(m.bg.drawn)
	if slices.Equal(drawn, m.bg.painted) {
		t.Fatal("patch changed nothing; the test needs a moving backdrop")
	}
	m.Update(infoMsg("x"))
	if v := m.frame(draw); v != v1 {
		t.Error("full frame after a patch resends the patched cells")
	}
	if !slices.Equal(m.bg.drawn, drawn) {
		t.Error("full frame changed what the screen shows")
	}
	m.bg.t += 2
	m.Update(infoMsg("y"))
	if v := m.frame(draw); v == v1 {
		t.Error("full frame after the backdrop moved sends nothing")
	}
}

// TestBgWrittenRow: a row whose tiles changed is rewritten by Bubble Tea
// from its first changed cell to its last, maybe shifting cells with ICH or
// DCH, so a full frame gives it the frame's own backdrop and a row that held
// patched cells forgets them all; the patched rows that did not change stay
// quiet.
func TestBgWrittenRow(t *testing.T) {
	m, draw, now := patchModel(t)
	_ = m.frame(draw)
	*now = now.Add(time.Second)
	tick(m)
	m.Update(infoMsg("x"))
	_ = m.frame(func() string { return "head\nx\n\n\n\n" })
	for j := range m.w { // row 1: written
		if m.bg.next[j] != (logo.FlowCell{}) && m.bg.emit[j] != m.bg.next[j] {
			t.Fatalf("written row: cell %d is Bubble Tea's old value, not the frame's", j)
		}
		if d := m.bg.drawn[j]; d != (logo.FlowCell{}) {
			t.Fatalf("written row after a patch: drawn[%d] = %v, not unknown", j, d)
		}
	}
	for j := m.w; j < len(m.bg.next); j++ { // rows 2+: quiet
		if m.bg.drawn[j] != m.bg.next[j] {
			t.Fatalf("quiet row lost the patch at %d", j)
		}
	}
}

// TestBgDriftRow: Bubble Tea repaints a row holding a wide character in
// full on every frame, so it is never quiet and the screen shows the frame.
func TestBgDriftRow(t *testing.T) {
	m, _, now := patchModel(t)
	draw := func() string { return "head\n\n界\n\n\n" } // the patch moves row 2
	_ = m.frame(draw)
	*now = now.Add(time.Second)
	tick(m)
	m.Update(infoMsg("x"))
	_ = m.frame(draw)
	for j := m.w; j < 2*m.w; j++ {
		if c := m.bg.next[j]; c != (logo.FlowCell{}) && (m.bg.emit[j] != c || m.bg.drawn[j] != c) {
			t.Fatalf("drift row: cell %d emits %v, drawn %v, frame has %v", j, m.bg.emit[j], m.bg.drawn[j], c)
		}
	}
}

func TestDrifts(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"\x1b[1mplain ascii\x1b[0m", false},
		{"box ─│╭ ●", false},
		{"wide 界", true},
		{"emoji 🙂 and e\u0301", true}, // totals agree, the cells do not
	} {
		if got := drifts(tc.raw); got != tc.want {
			t.Errorf("drifts(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// TestBgInflight: while a patch is between its tick and its RawMsg, a frame
// waits (it could reach the screen first) and a tick sends no second patch;
// the RawMsg draws the waiting frame, and after a resize clears the screen.
func TestBgInflight(t *testing.T) {
	for _, resize := range []bool{false, true} {
		m, draw, now := patchModel(t)
		v1 := m.frame(draw)
		*now = now.Add(time.Second)
		_, cmd := m.Update(bgMsg{gen: m.bg.gen})
		raw := rawOf(cmd)
		if raw == "" {
			t.Fatal("no patch")
		}
		m.bg.t += 2
		*now = now.Add(time.Second)
		if _, cmd := m.Update(bgMsg{gen: m.bg.gen}); rawOf(cmd) != "" {
			t.Error("second patch while one is in flight")
		}
		m.Update(infoMsg("x"))
		if v := m.frame(draw); v != v1 {
			t.Error("frame drawn while a patch is in flight")
		}
		if resize {
			m.Update(tea.WindowSizeMsg{Width: 20, Height: 6})
			_ = m.frame(draw)
		}
		_, cmd = m.Update(tea.RawMsg{Msg: raw})
		if got := cmd != nil && fmt.Sprint(cmd()) == fmt.Sprint(tea.ClearScreen()); got != resize {
			t.Errorf("resize %v: RawMsg clears the screen: %v", resize, got)
		}
		if !resize {
			if v := m.frame(draw); v == v1 {
				t.Error("RawMsg did not draw the waiting frame")
			}
		}
	}
}

// TestBackdropTicks: the backdrop ticks only while it runs; still, off or
// paused it starts no timer; z pauses it across a restart; a stale tick is
// dropped.
func TestBackdropTicks(t *testing.T) {
	dir := t.TempDir()
	m := New(&fakeBE{}, dir)
	if m.bgStart() == nil {
		t.Fatal("a running backdrop starts no tick")
	}
	m.SetStill(true)
	if m.bgStart() != nil {
		t.Error("a still backdrop ticks")
	}
	m.SetStill(false)
	m.SetBackdrop(false)
	if m.bgStart() != nil {
		t.Error("a backdrop that is off ticks")
	}
	m.SetBackdrop(true)
	m.bgStart()
	stale := bgMsg{m.bg.gen - 1}
	if m.bgTick(stale) != nil {
		t.Error("a stale tick chain keeps running")
	}
	if m.key("z"); !m.bg.paused || m.bgStart() != nil {
		t.Error("z does not pause the backdrop")
	}
	if !New(&fakeBE{}, dir).bg.paused {
		t.Error("the pause is not kept across a restart")
	}
	if cmd := m.key("z"); m.bg.paused || cmd == nil {
		t.Error("z again does not start the backdrop")
	}
}

// TestBackdropLean: the strands ease toward the selected tile's row and
// never jump there in one tick.
func TestBackdropLean(t *testing.T) {
	m, _ := overview(160, 40, 6)
	now := m.now()
	m.now = func() time.Time { return now }
	m.bgStart()
	want, ok := m.selRow()
	if !ok {
		t.Fatal("the selected tile has no row")
	}
	prev := 0.0
	for range 80 {
		now = now.Add(250 * time.Millisecond)
		m.bgTick(bgMsg{m.bg.gen})
		if step := m.bg.lean.Pull - prev; step <= 0 || step > 0.1 {
			t.Fatalf("pull stepped %.3f, want a small rise", step)
		}
		prev = m.bg.lean.Pull
	}
	if m.bg.lean.Pull < 0.85 || m.bg.lean.Row < want*0.85 {
		t.Errorf("after 20 s lean = %+v, want close to row %.1f at full pull", m.bg.lean, want)
	}
}

// TestBackdropShown: a terminal without colour gets no backdrop, reading panels
// (help, waits, answer) show it in full blurred-glass mode, and SetBackdrop(false)
// turns it off everywhere.
func TestBackdropShown(t *testing.T) {
	m, _ := overview(120, 30, 2)
	m.bg.key, m.bg.esc = "", nil
	lines := strings.Split(m.View().Content, "\n")
	if m.bg.esc == nil { // a test terminal has no colour: nothing is drawn
		for _, l := range lines {
			if strings.ContainsAny(ansi.Strip(l), "@%#░") {
				t.Fatalf("backdrop drawn without colour: %q", ansi.Strip(l))
			}
		}
	}
	m.help = &keys.Viewer{}
	if _, _, ok := m.bgShown(); ok {
		t.Error("the key list must have no moving backdrop behind it")
	}
	m.help = nil
	m.SetBackdrop(false)
	if _, _, ok := m.bgShown(); ok {
		t.Error("backdrop shown after SetBackdrop(false)")
	}
}
