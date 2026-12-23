package ui

import (
	"cmp"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/waits"
)

// waitsBE is fakeBE with the w/r backend: bravo waits on a picker, and
// Reply refuses once the prompt on screen is no longer what the user saw.
// Its actions are recorded in acts and drop the item from the list.
type waitsBE struct {
	fakeBE
	prompt  fleet.Pending
	replies []string // "name|option|yn|text|expect"
	acts    []string // "done ref" or "action id reason"
	gone    map[string]bool
	extra   []waits.Item // more rows, after the five every test has
}

func (b *waitsBE) Waits() []waits.Item {
	all := []waits.Item{
		{Kind: "ask", Source: "main", Ask: "reply to the Teams thread", Since: time.Now().Add(-48 * time.Hour), Ref: "aaaa1111", Section: waits.Waiting, Parent: "main", Ctx: "work"},
		{Kind: waits.Thread, Source: "notes", Ask: "review the draft", Since: time.Now().Add(-5 * time.Hour), Ref: "th-notes", Section: waits.Quiet, Parent: "notes", Ctx: "home"},
		{Kind: waits.Thread, Source: "deck", Ask: "slides 6-9", Since: time.Now().Add(-4 * time.Hour), Ref: "th-deck", Section: waits.Quiet, Parent: "deck", Ctx: "work"},
		{Kind: waits.Working, Source: "alpha", Agent: "alpha", Ask: "build it", Since: time.Now().Add(-time.Hour), Section: waits.Running, Parent: "alpha"},
		{Kind: waits.Prompt, Source: "bravo", Agent: "bravo", Ask: "Approve? [y/n]", Since: time.Now().Add(-time.Minute), Section: waits.Waiting, Parent: "bravo", Ctx: "work"},
	}
	var out []waits.Item
	for _, it := range append(all, b.extra...) {
		if !b.gone[it.Ref] {
			out = append(out, it)
		}
	}
	return out
}
func (b *waitsBE) DoneWait(it waits.Item) (string, error) {
	b.acts = append(b.acts, "done "+it.Ref)
	b.gone[it.Ref] = true
	return it.Ref, nil
}
func (b *waitsBE) ThreadAction(id, action, reason string) error {
	b.acts = append(b.acts, strings.TrimSpace(action+" "+id+" "+reason))
	b.gone[id] = true
	return nil
}
func (b *waitsBE) ActWait(it waits.Item, to string) (string, error) {
	t := cmp.Or(to, it.Target())
	b.acts = append(b.acts, "send "+t+" "+it.Ask)
	return "→ sent to " + t, nil
}
func (b *waitsBE) Pending(string) (fleet.Pending, error) { return b.prompt, nil }
func (b *waitsBE) Reply(name string, r fleet.Reply, expect string) (string, error) {
	b.replies = append(b.replies, strings.Join([]string{name, string(rune('0' + r.Option)), r.YN, r.Text, expect}, "|"))
	if err := fleet.Gate(b.prompt, expect); err != nil {
		return "", err
	}
	return "chose ok", nil
}

// run feeds a key and every message its commands return back into m.
func run(m *Model, k string) {
	var msg tea.Msg = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
	switch k {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "shift+enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEsc}
	case "down":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	case "backspace":
		msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
	case " ":
		msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	_, cmd := m.Update(msg)
	for cmd != nil {
		out := cmd()
		if out == nil {
			return
		}
		_, cmd = m.Update(out)
	}
}

func TestWaitsAnswerFlow(t *testing.T) {
	be := &waitsBE{prompt: fleet.Pending{Question: "Allow write to go.mod?", Options: []string{"1. Yes", "2. No"}}}
	zone.NewGlobal()
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	as, _ := be.Refresh()
	m.setAgents(as)

	run(m, "w")
	run(m, "T")
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "Waits on you  flat · newest first · oldest 2d") || strings.Index(v, "Teams thread") < strings.Index(v, "Approve?") || strings.Contains(v, "build it") {
		t.Fatalf("flat waits view, waiting only, newest first:\n%s", v)
	}
	run(m, "r")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Answer bravo") || !strings.Contains(v, "Allow write to go.mod?") || !strings.Contains(v, "2. No") {
		t.Fatalf("answer view must show the exact prompt and options:\n%s", v)
	}
	run(m, "2")
	if len(be.replies) != 0 || !strings.Contains(ansi.Strip(m.View().Content), `Send "2. No" to bravo?`) {
		t.Fatalf("a pick must ask to confirm before sending:\n%s", ansi.Strip(m.View().Content))
	}

	// The prompt changes before ⏎: the send is refused and the view shows the new one.
	be.prompt = fleet.Pending{Question: "Delete the branch?", Options: []string{"1. Yes", "2. No"}}
	run(m, "enter")
	if len(be.replies) != 1 || !strings.HasSuffix(be.replies[0], "|Allow write to go.mod? | 1. Yes | 2. No") {
		t.Fatalf("reply must carry the prompt the user saw as expect: %q", be.replies)
	}
	v = ansi.Strip(m.View().Content)
	if m.ans == nil || !strings.Contains(v, "prompt changed") || !strings.Contains(v, "Delete the branch?") {
		t.Fatalf("a changed prompt must be refused and shown:\n%s", v)
	}

	run(m, "1")
	run(m, "shift+enter") // a panel reads Shift+Enter as Enter
	if m.ans != nil || m.wv == nil || !strings.Contains(m.msg, "bravo: chose ok") {
		t.Fatalf("a confirmed answer closes back to the list: ans=%v msg=%q", m.ans, m.msg)
	}
	run(m, "esc")
	if m.wv != nil {
		t.Fatal("esc closes the list")
	}
}

// TestWaitsTree: the tree groups section, context and parent, folds
// Running and Quiet, and its keys act on the right rows.
func TestWaitsTree(t *testing.T) {
	be := &waitsBE{gone: map[string]bool{}}
	zone.NewGlobal()
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	as, _ := be.Refresh()
	m.setAgents(as)
	run(m, "w")
	v := ansi.Strip(m.View().Content)
	for _, want := range []string{"▾ WAITING ON YOU  2", "▾ work  2", "◆ bravo", "Approve?", "⏎ answer", "⏎ admiral", "▸ RUNNING  1   ⠋ alpha", "▸ QUIET  2", "■ 2 waiting on you", "[all 5]"} {
		if !strings.Contains(v, want) {
			t.Fatalf("tree misses %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "build it") || strings.Contains(v, "slides 6-9") {
		t.Fatalf("Running and Quiet start folded:\n%s", v)
	}

	// d on the ask completes it and the list reloads.
	m.wv.sel = rowOf(t, m, "reply to the Teams thread")
	run(m, "d")
	if len(be.acts) != 1 || be.acts[0] != "done aaaa1111" || strings.Contains(ansi.Strip(m.View().Content), "Teams thread") {
		t.Fatalf("d: acts %q\n%s", be.acts, ansi.Strip(m.View().Content))
	}

	// 4 opens Quiet; x marks both threads and L lets them go with one reason.
	run(m, "4")
	if !strings.Contains(ansi.Strip(m.View().Content), "slides 6-9") {
		t.Fatalf("4 jumps to Quiet and unfolds it:\n%s", ansi.Strip(m.View().Content))
	}
	for _, ask := range []string{"review the draft", "slides 6-9"} {
		m.wv.sel = rowOf(t, m, ask)
		run(m, "x")
	}
	for _, k := range []string{"L", "o", "l", "d", "enter"} {
		run(m, k)
	}
	if len(be.acts) != 3 || !strings.Contains(strings.Join(be.acts, ","), "letgo th-notes old") || !strings.Contains(strings.Join(be.acts, ","), "letgo th-deck old") {
		t.Fatalf("L: acts %q", be.acts)
	}

	// p on a row that is no thread says so and does nothing.
	m.wv.sel = rowOf(t, m, "Approve? [y/n]")
	run(m, "p")
	if len(be.acts) != 3 || !strings.Contains(m.msg, "thread rows") {
		t.Fatalf("p on a prompt row: acts %q msg %q", be.acts, m.msg)
	}

	// A filter keeps matching rows; G puts context first.
	for _, k := range []string{"/", "a", "p", "p", "r", "enter"} {
		run(m, k)
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Approve?") || strings.Contains(v, "RUNNING") || !strings.Contains(v, "/appr") {
		t.Fatalf("filter:\n%s", v)
	}
	run(m, "esc")
	run(m, "G")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "by context") || strings.Index(v, "work") > strings.Index(v, "WAITING ON YOU") {
		t.Fatalf("G groups by context first:\n%s", v)
	}
}

// TestWaitsSort: s cycles the order of the rows, within each group and in
// the flat list, and the next w opens with the same order.
func TestWaitsSort(t *testing.T) {
	be := &waitsBE{gone: map[string]bool{}}
	zone.NewGlobal()
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	run(m, "w")
	run(m, "4")
	order := func() string {
		var asks []string
		for _, r := range m.wv.rows {
			if r.item != nil && r.item.Section != waits.Running {
				asks = append(asks, r.item.Ask)
			}
		}
		return strings.Join(asks, ",")
	}
	steps := []struct{ name, want string }{
		{"newest first", "Approve? [y/n],reply to the Teams thread,review the draft,slides 6-9"},
		{"oldest first", "reply to the Teams thread,Approve? [y/n],review the draft,slides 6-9"},
		{"by context", "Approve? [y/n],reply to the Teams thread,review the draft,slides 6-9"},
		{"by source", "Approve? [y/n],reply to the Teams thread,review the draft,slides 6-9"},
	}
	for i, s := range steps {
		if i > 0 {
			run(m, "s")
		}
		v := ansi.Strip(m.View().Content)
		if got := order(); got != s.want || !strings.Contains(v, "tree · by section · "+s.name) || !strings.Contains(v, "s "+s.name) {
			t.Fatalf("%s: rows %s, want %s\n%s", s.name, got, s.want, v)
		}
	}
	run(m, "s")
	run(m, "s")
	run(m, "esc")
	run(m, "w")
	if m.wv.sort != 1 {
		t.Fatalf("w reopens with sort %d, want the last one (1)", m.wv.sort)
	}
	run(m, "T")
	if v := ansi.Strip(m.View().Content); strings.Index(v, "Teams thread") > strings.Index(v, "Approve?") {
		t.Fatalf("flat list follows the sort, oldest first:\n%s", v)
	}
}

func TestWaitSorts(t *testing.T) {
	t0 := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	items := []waits.Item{
		{Ask: "a", Source: "zed", Ctx: "work", Since: t0.Add(-3 * time.Hour)},
		{Ask: "b", Source: "amy", Ctx: "", Since: t0.Add(-time.Hour)},
		{Ask: "c", Source: "zed", Ctx: "home", Since: t0.Add(-2 * time.Hour)},
		{Ask: "d", Source: "amy", Ctx: "work", Since: t0},
	}
	want := map[string]string{"newest first": "dbca", "oldest first": "acbd", "by context": "cdab", "by source": "dbca"}
	for i, s := range waitSorts {
		v := &waitsView{all: items, sort: i}
		var got strings.Builder
		for _, it := range v.shown() {
			got.WriteString(it.Ask)
		}
		if got.String() != want[s.name] {
			t.Errorf("%s = %s, want %s", s.name, got.String(), want[s.name])
		}
	}
}

// TestWaitsPage: PgDn and PgUp move a whole page of rows.
func TestWaitsPage(t *testing.T) {
	m := New(&waitsBE{gone: map[string]bool{}}, "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 10})
	m.wv = &waitsView{rows: make([]wrow, 50)}
	for _, s := range []struct {
		key  rune
		want int
	}{{tea.KeyPgDown, 6}, {tea.KeyPgDown, 12}, {tea.KeyPgUp, 6}, {tea.KeyEnd, 49}, {tea.KeyHome, 0}} {
		m.Update(tea.KeyPressMsg{Code: s.key})
		if m.wv.sel != s.want {
			t.Fatalf("%v: sel %d, want %d", s.key, m.wv.sel, s.want)
		}
	}
}

// rowOf is the index of the item row whose ask is ask.
func rowOf(t *testing.T, m *Model, ask string) int {
	t.Helper()
	for i, r := range m.wv.rows {
		if r.item != nil && r.item.Ask == ask {
			return i
		}
	}
	t.Fatalf("no row %q", ask)
	return 0
}

func TestAnswerTypedReply(t *testing.T) {
	be := &waitsBE{prompt: fleet.Pending{Question: "Teal or blue?", Report: "question"}}
	zone.NewGlobal()
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	as, _ := be.Refresh()
	m.setAgents(as)
	m.sel = "echo"
	run(m, "r")
	run(m, "1") // no options: a number is not a pick
	if m.ans.confirm {
		t.Fatal("a number picked an option that is not there")
	}
	for _, k := range []string{"t", "t", "e", "a", "l", "enter", "enter"} {
		run(m, k)
	}
	if len(be.replies) != 1 || be.replies[0] != "echo|0||teal|Teal or blue?" {
		t.Fatalf("typed reply = %q", be.replies)
	}
}

func TestAnswerNeedsBackend(t *testing.T) {
	m := New(&fakeBE{}, "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	run(m, "w")
	run(m, "r")
	if m.wv != nil || m.ans != nil {
		t.Fatal("w and r opened without a backend for them")
	}
}

// viewSettled renders m and waits until the zone manager has stored that
// frame's zones. Zones register asynchronously and the global manager
// keeps earlier tests' zones until a scan replaces them: a sentinel zone
// from a scan before the view is dropped once the view's scan is stored.
func viewSettled(t *testing.T, m *Model) string {
	t.Helper()
	zone.Scan(zone.Mark("settle", "x"))
	until := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("zones never %s", what)
			}
			time.Sleep(time.Millisecond)
		}
	}
	until("took the sentinel", func() bool { return zone.Get("settle") != nil })
	v := m.View().Content
	until("took the view", func() bool { return zone.Get("settle") == nil })
	return v
}

// TestWaitsClicks: a click on a section unfolds it, a chip filters by
// context and a footer label is its key.
func TestWaitsClicks(t *testing.T) {
	be := &waitsBE{gone: map[string]bool{}}
	zone.NewGlobal()
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	run(m, "w")
	click := func(id string) {
		t.Helper()
		viewSettled(t, m)
		z := zone.Get(id)
		if z.IsZero() {
			t.Fatalf("no zone %s", id)
		}
		m.Update(tea.MouseReleaseMsg{X: z.StartX, Y: z.StartY, Button: tea.MouseLeft})
	}
	running := -1
	for i, r := range m.wv.rows {
		if r.level == lvlSection && r.name == waits.Running {
			running = i
		}
	}
	click("wrow" + strconv.Itoa(running))
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "build it") || m.wv.sel != running {
		t.Fatalf("a click on RUNNING selects and unfolds it:\n%s", v)
	}
	click("wchip:home")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "[home 1]") || strings.Contains(v, "Approve?") {
		t.Fatalf("the home chip shows only home:\n%s", v)
	}
	click("wkey:T")
	if !m.wv.flat {
		t.Fatal("the T label is a button")
	}
}

// TestWaitsEnter: ⏎ acts through the row's owner with no ▶ picked (ADR-177):
// an admiral ask is sent to the admiral and the row says so, an agent's
// prompt opens the answer input, and D clears the stale rows.
func TestWaitsEnter(t *testing.T) {
	be := &waitsBE{gone: map[string]bool{}, prompt: fleet.Pending{Question: "Approve?", Options: []string{"1. Yes", "2. No"}},
		extra: []waits.Item{{Kind: "followup", Source: "main", Ask: "user: now push", Since: time.Now().Add(-time.Minute), Ref: "ffff0000", Section: waits.Stale, Parent: "main"}}}
	zone.NewGlobal()
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	as, _ := be.Refresh()
	m.setAgents(as)
	run(m, "w")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "⏎ act (send to owner)") || !strings.Contains(v, "thread   ") || strings.Contains(v, "d done    2d") {
		t.Fatalf("the footer says what ⏎ does and rows carry no d done hint:\n%s", v)
	}

	m.wv.sel = rowOf(t, m, "reply to the Teams thread")
	run(m, "enter")
	if len(be.acts) != 1 || be.acts[0] != "send main reply to the Teams thread" {
		t.Fatalf("⏎ on an admiral ask: acts %q", be.acts)
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "→ sent to main") {
		t.Fatalf("the row shows where it went:\n%s", v)
	}

	run(m, "D")
	if len(be.acts) != 2 || be.acts[1] != "done ffff0000" || !strings.Contains(m.msg, "cleared 1 stale") {
		t.Fatalf("D clears stale: acts %q msg %q", be.acts, m.msg)
	}
	run(m, "D")
	if !strings.Contains(m.msg, "nothing stale") {
		t.Fatalf("D with nothing stale: %q", m.msg)
	}

	m.wv.sel = rowOf(t, m, "Approve? [y/n]")
	run(m, "enter")
	if m.ans == nil || len(be.acts) != 2 {
		t.Fatalf("⏎ on an agent's prompt opens the answer input: ans=%v acts %q", m.ans, be.acts)
	}
}

// The answer view shows the command a prompt approves; with the command cut
// off it takes no approve, only a deny (ADR-357).
func TestAnswerCutCommand(t *testing.T) {
	be := &waitsBE{prompt: fleet.Pending{Question: "Do you want to proceed?", Target: "rm -rf build && git push --fo…",
		Cut: true, Options: []string{"1. Yes", "2. No"}}}
	zone.NewGlobal()
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	as, _ := be.Refresh()
	m.setAgents(as)
	run(m, "w")
	run(m, "T")
	run(m, "r")
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "rm -rf build && git push --fo…") || !strings.Contains(v, "⏎ open the pane") {
		t.Fatalf("the command and the way to the pane must show:\n%s", v)
	}
	for _, k := range []string{"1", "y"} {
		run(m, k)
		if m.ans == nil || m.ans.confirm {
			t.Fatalf("%s must not offer to approve a cut-off command", k)
		}
	}
	run(m, "2")
	if !m.ans.confirm {
		t.Fatal("deny must still work")
	}
}
