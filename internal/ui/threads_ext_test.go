package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/threadpage"
	"github.com/sturlabragason/fleet/internal/threads"
)

var t0 = time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)

type threadsBE struct {
	fakeBE
	home  string
	view  threads.View
	cfg   threads.Config
	mu    sync.Mutex
	calls int
	acts  []string
}

func (b *threadsBE) ThreadsHome() string           { return b.home }
func (b *threadsBE) ThreadsConfig() threads.Config { return b.cfg }
func (b *threadsBE) ThreadsView(context.Context) (threads.View, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return b.view, nil
}
func (b *threadsBE) ResumeThread(_ context.Context, t threads.Thread) (string, error) {
	b.acts = append(b.acts, "resume "+t.ID)
	return "resumed " + t.ID, nil
}
func (b *threadsBE) ParkThread(_ context.Context, t threads.Thread) error {
	b.acts = append(b.acts, "park "+t.ID+" next="+t.Next)
	return nil
}
func (b *threadsBE) LetGoThread(_ context.Context, t threads.Thread, reason string) error {
	b.acts = append(b.acts, "letgo "+t.ID+" "+reason)
	return nil
}

func fixedView() threads.View {
	return threads.View{
		Now: t0, Active: 2, Quiet: 1, Paused: 1,
		Threads: []threads.Thread{
			{ID: "relay", Title: "relay retries", State: threads.Active, Live: "alpha", Touched: t0.Add(-time.Hour), Next: "add backoff"},
			{ID: "docs", Title: "docs portal", State: threads.Paused, Touched: t0.Add(-2 * time.Hour), Next: "fix the nav"},
			{ID: "tree", Title: "fleet tree", State: threads.Active, Touched: t0.Add(-3 * time.Hour)},
			{ID: "old", Title: "old idea", State: threads.Quiet, Touched: t0.Add(-72 * time.Hour)},
			{ID: "gone", Title: "gone one", State: threads.LetGo, Touched: t0},
		},
	}
}

// stubDerivation replaces tm-engine's LeftOff and Card with fixed ones.
func stubDerivation(t *testing.T) {
	t.Helper()
	lo, card := leftOff, threadCard
	leftOff = func(v threads.View, n int) []threads.Thread {
		var out []threads.Thread
		for _, th := range v.Threads {
			if th.State.Open() && th.Live == "" && len(out) < n {
				out = append(out, th)
			}
		}
		return out
	}
	threadCard = func(th threads.Thread, now time.Time) string {
		s := th.Title + "\nnext: " + th.Next
		if th.Next == "" {
			s = th.Title
		}
		return s
	}
	t.Cleanup(func() { leftOff, threadCard = lo, card })
}

func threadsModel(t *testing.T, be *threadsBE) (*Model, *time.Time) {
	t.Helper()
	stubDerivation(t)
	t.Setenv(startShownEnv, "") // a fresh pane; restored after the test
	return newThreadsModel(t, be)
}

// newThreadsModel starts an overview in the current environment, as a
// re-exec does.
func newThreadsModel(t *testing.T, be *threadsBE) (*Model, *time.Time) {
	t.Helper()
	zone.NewGlobal()
	be.home = fmt.Sprintf("%s/%p", t.Name(), be) // one cache per model
	clk := t0
	m := New(be, "")
	m.now = func() time.Time { return clk }
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(m.poll()())
	return m, &clk
}

func press(m *Model, k string) tea.Cmd {
	var msg tea.KeyPressMsg
	switch k {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEsc}
	case "down":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	default:
		r := []rune(k)
		msg = tea.KeyPressMsg{Code: r[0], Text: k}
	}
	_, c := m.Update(msg)
	return c
}

func TestThreadsBadge(t *testing.T) {
	be := &threadsBE{view: fixedView(), cfg: threads.Config{Header: true}}
	m, _ := threadsModel(t, be)
	if h := ansi.Strip(m.header()); !strings.Contains(h, "threads: 2 active · 1 quiet") {
		t.Fatalf("no badge: %q", h)
	}
	m.tx().cfg.Header = false
	if h := ansi.Strip(m.header()); strings.Contains(h, "active ·") {
		t.Fatalf("badge with header off: %q", h)
	}
	empty := &threadsBE{view: threads.View{Now: t0}, cfg: threads.Config{Header: true}}
	m2, _ := threadsModel(t, empty)
	if h := ansi.Strip(m2.header()); strings.Contains(h, "active ·") {
		t.Fatalf("badge without threads: %q", h)
	}
}

func TestThreadsPollCachesSnapshot(t *testing.T) {
	clk := t0
	now := threadsNow
	threadsNow = func() time.Time { return clk }
	t.Cleanup(func() { threadsNow = now })
	be := &threadsBE{view: fixedView()}
	m, _ := threadsModel(t, be)
	for range 5 {
		m.Update(m.poll()())
	}
	if be.calls != 1 {
		t.Fatalf("%d snapshots within 30 s, want 1", be.calls)
	}
	clk = clk.Add(threadsEvery)
	m.Update(m.poll()())
	c := cacheOf(be.home)
	c.mu.Lock()
	busy := c.busy
	c.mu.Unlock()
	if busy != nil {
		<-busy
	}
	if be.calls != 2 {
		t.Fatalf("%d snapshots after 30 s, want 2", be.calls)
	}
}

func TestStartCardOpensOnceAndActs(t *testing.T) {
	be := &threadsBE{view: fixedView(), cfg: threads.Config{Header: true}}
	m, _ := threadsModel(t, be)
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{"where you left off", "› docs portal", "next: fix the nav", "fleet tree", "old idea", "⏎ resume"} {
		if !strings.Contains(v, want) {
			t.Fatalf("start card lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "relay retries") || strings.Contains(v, "gone one") {
		t.Fatalf("start card shows a live or closed thread:\n%s", v)
	}
	press(m, "down")
	c := press(m, "p")
	if m.tx().open {
		t.Fatal("p did not close the card")
	}
	runCmd(m, c)
	if len(be.acts) != 1 || be.acts[0] != "park tree next=" {
		t.Fatalf("acts %v", be.acts)
	}
	if m.msg != "paused fleet tree" {
		t.Fatalf("msg %q", m.msg)
	}
	m.Update(m.poll()())
	if m.tx().open {
		t.Fatal("start card came back on a later poll")
	}
	// t opens every open thread; l lets the chosen one go.
	press(m, "t")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "open threads") || !strings.Contains(v, "Open, nobody on it · 2") || !strings.Contains(v, "Paused · 1") || !strings.Contains(v, "relay retries") || strings.Contains(v, "gone one") {
		t.Fatalf("t view:\n%s", v)
	}
	runCmd(m, press(m, "l"))
	if be.acts[1] != "letgo relay let go from the overview" {
		t.Fatalf("acts %v", be.acts)
	}
	press(m, "t")
	runCmd(m, press(m, "enter"))
	if be.acts[2] != "resume relay" || m.tx().open {
		t.Fatalf("acts %v open %v", be.acts, m.tx().open)
	}
	press(m, "t")
	press(m, "x")
	if m.tx().open || len(be.acts) != 3 {
		t.Fatalf("other key: open %v acts %v", m.tx().open, be.acts)
	}
}

func TestStartCardRender(t *testing.T) {
	be := &threadsBE{view: fixedView()}
	m, _ := threadsModel(t, be)
	var got []string
	for _, l := range m.threadsLines() {
		got = append(got, strings.TrimRight(ansi.Strip(l), " "))
	}
	want := []string{
		" where you left off",
		"",
		" › docs portal",
		"     next: fix the nav",
		"",
		"   fleet tree",
		"",
		"   old idea",
		"",
		"",
		" ↑↓ choose · ⏎ resume · p pause · l let go · Esc close",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("card view:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestStartCardSkippedWhenNothingLeftOff(t *testing.T) {
	v := fixedView()
	v.Threads = v.Threads[:1] // only a live one
	m, _ := threadsModel(t, &threadsBE{view: v})
	if m.tx().open {
		t.Fatal("card opened with nothing left off")
	}
}

func TestIdleReturnOpensOnce(t *testing.T) {
	v := fixedView()
	v.Focus = "tree"
	be := &threadsBE{view: v, cfg: threads.Config{IdleReturn: 30 * time.Minute}}
	m, clk := threadsModel(t, be)
	press(m, "esc") // close the start card
	*clk = clk.Add(29 * time.Minute)
	press(m, "x")
	if m.tx().open {
		t.Fatal("card before the idle gap")
	}
	*clk = clk.Add(31 * time.Minute)
	press(m, "x")
	x := m.tx()
	if !x.open || len(x.items) != 1 || x.items[0].ID != "tree" {
		t.Fatalf("idle return: open %v items %v", x.open, x.items)
	}
	press(m, "esc")
	*clk = clk.Add(time.Minute)
	press(m, "x")
	if m.tx().open {
		t.Fatal("idle card twice for one return")
	}
}

func TestClickNeverOpensCard(t *testing.T) {
	be := &threadsBE{view: fixedView(), cfg: threads.Config{IdleReturn: 30 * time.Minute}}
	m, clk := threadsModel(t, be)
	press(m, "esc") // close the start card
	*clk = clk.Add(5 * time.Hour)
	click := tea.MouseClickMsg{X: 2, Y: 0, Button: tea.MouseLeft}
	if _, ok := threadsUpdate(m, click); ok {
		t.Fatal("the threads extension swallowed an overview click")
	}
	m.Update(click)
	if m.tx().open {
		t.Fatal("a click after an idle gap opened the where-you-left-off card")
	}
	press(m, "t")
	if x := m.tx(); !x.open || x.title != "open threads" {
		t.Fatalf("t: open %v title %q", x.open, x.title)
	}
}

// A click on the overview while the start card or the t list is up closes
// it on the release and goes no further: the card replaces the board, so
// passing it on would act on a tile the user could not see.
func TestClickClosesCard(t *testing.T) {
	be := &threadsBE{view: fixedView()}
	m, _ := threadsModel(t, be)
	if !m.tx().open {
		t.Fatal("no start card")
	}
	for _, click := range []tea.MouseMsg{tea.MouseClickMsg{X: 2, Y: 5, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: 2, Y: 5, Button: tea.MouseLeft}} {
		if _, ok := threadsUpdate(m, click); !ok {
			t.Fatalf("a click on the card (%T) reached the board", click)
		}
	}
	if m.tx().open {
		t.Fatal("a click left the start card open")
	}
	press(m, "t")
	m.Update(tea.MouseClickMsg{X: 2, Y: 5, Button: tea.MouseLeft})
	m.Update(tea.MouseReleaseMsg{X: 2, Y: 5, Button: tea.MouseLeft})
	if m.tx().open {
		t.Fatal("a click left the t list open")
	}
}

// The overview re-execs on every new binary (ADR-62); that is not the user
// coming back, so the start card shows once per pane.
func TestStartCardNotAfterReexec(t *testing.T) {
	m, _ := threadsModel(t, &threadsBE{view: fixedView()})
	if !m.tx().open {
		t.Fatal("no start card on the first start")
	}
	m2, _ := newThreadsModel(t, &threadsBE{view: fixedView()})
	if m2.tx().open {
		t.Fatal("start card again after a re-exec")
	}
}

func TestIdleReturnOffAndFallback(t *testing.T) {
	be := &threadsBE{view: fixedView()}
	m, clk := threadsModel(t, be)
	press(m, "esc")
	*clk = clk.Add(5 * time.Hour)
	press(m, "x")
	if m.tx().open {
		t.Fatal("idle return fired with idle_return 0")
	}
	m.tx().cfg.IdleReturn = time.Minute
	*clk = clk.Add(5 * time.Hour)
	press(m, "x")
	if x := m.tx(); !x.open || x.items[0].ID != "relay" {
		t.Fatalf("fallback focus: %v", x.items)
	}
}

func TestHyperfocus(t *testing.T) {
	v := fixedView()
	v.Focus = "relay"
	be := &threadsBE{view: v}
	m, clk := threadsModel(t, be)
	press(m, "esc")
	*clk = clk.Add(3 * time.Hour)
	m.Update(m.poll()())
	if m.tx().note != "" {
		t.Fatal("hyperfocus on by default")
	}

	be2 := &threadsBE{view: v, cfg: threads.Config{Hyperfocus: 90 * time.Minute}}
	m, clk = threadsModel(t, be2)
	press(m, "esc")
	*clk = clk.Add(89 * time.Minute)
	m.Update(m.poll()())
	if m.tx().note != "" {
		t.Fatal("note before the stretch")
	}
	*clk = clk.Add(time.Minute)
	m.Update(m.poll()())
	want := "90 min on relay retries. delta and bravo are waiting on you."
	if m.msg != want {
		t.Fatalf("msg %q, want %q", m.msg, want)
	}
	*clk = clk.Add(time.Minute)
	m.Update(animMsg{})
	if m.msg != want {
		t.Fatal("note expired before any input")
	}
	press(m, "x")
	if m.msg == want {
		t.Fatal("input did not skip the note")
	}
	*clk = clk.Add(time.Hour)
	m.Update(m.poll()())
	if m.msg == want {
		t.Fatal("note twice in one focus stretch")
	}
}

type offlineTB struct {
	*threadsBE
	since time.Time
}

func (b offlineTB) OfflineSince() time.Time { return b.since }

// The page Sync is held while fleet finds the network down (ADR-110) and
// runs again once it is back.
func TestPageSyncHeldOffline(t *testing.T) {
	old := pageSync
	t.Cleanup(func() { pageSync = old })
	calls := 0
	pageSync = func(context.Context, string, threads.View, bool) (threadpage.Result, error) {
		calls++
		return threadpage.Result{}, nil
	}
	be := &threadsBE{home: t.TempDir()}
	for _, tc := range []struct {
		name  string
		since time.Time
		want  int
	}{{"offline", t0, 0}, {"back", time.Time{}, 1}} {
		calls = 0
		syncPage(offlineTB{be, tc.since}, threads.View{})
		if calls != tc.want {
			t.Errorf("%s: %d Syncs, want %d", tc.name, calls, tc.want)
		}
	}
}

// A network error never warns; any other failure warns once per
// pageWarnEvery.
func TestPageErrWarnsRarely(t *testing.T) {
	oldNow, oldWarned := threadsNow, pageWarned
	t.Cleanup(func() { threadsNow, pageWarned = oldNow, oldWarned })
	now := t0
	threadsNow = func() time.Time { return now }
	pageWarned = time.Time{}
	for _, tc := range []struct {
		err   string
		after time.Duration
		want  time.Time // pageWarned afterwards
	}{
		{"publish: dial tcp: lookup artifacts.example.org: no such host", 0, time.Time{}},
		{"artifact publish: exit status 22", 0, t0},
		{"artifact publish: exit status 22", time.Minute, t0},
		{"artifact publish: exit status 22", pageWarnEvery, t0.Add(time.Minute + pageWarnEvery)},
	} {
		now = now.Add(tc.after)
		logPageErr(fmt.Errorf("%s", tc.err))
		if !pageWarned.Equal(tc.want) {
			t.Errorf("after %q at %v: warned %v, want %v", tc.err, now, pageWarned, tc.want)
		}
	}
}
