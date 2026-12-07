package fleet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todo/todotest"
)

func TestNextLines(t *testing.T) {
	t.Parallel()
	got := nextLines("done: shipped\nnext: write the docs\n- next: add a test\nnext:\nrisks: none")
	if want := []string{"write the docs", "add a test"}; !slices.Equal(got, want) {
		t.Errorf("nextLines = %q, want %q", got, want)
	}
}

var memTodo *todotest.Mem

func init() {
	Register(Extension{Name: "memtodo", Todo: func() (todo.Store, error) {
		if memTodo == nil {
			return nil, todo.ErrNone
		}
		return memTodo, nil
	}})
}

// ADR-164: a spawn opens the agent's session; a steer the agent has had
// closes on done, a queued tweak it has not had yet refuses the done until
// the agent's stated exception; a close ends the session with its
// outcome and hands the undelivered queued tweaks to the admiral.
func TestQueueGateAndSession(t *testing.T) {
	memTodo = todotest.New()
	t.Cleanup(func() { memTodo = nil })
	f, _, told, _ := gateFleet(t, "pro")
	if _, ok, _ := memTodo.SessionOf(t.Context(), "w"); !ok {
		t.Fatal("spawn opened no session")
	}
	f.Tweak("w", todo.Steer, "use a tree")
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["w"].Status, b.Agents["w"].StatusSince = "working", time.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.Tweak("w", todo.Queued, "also add docs")
	note, err := f.Report("w", "done", "shipped")
	if err != nil || !Refused(note) || !strings.Contains(note, "also add docs") || len(*told) != 1 {
		t.Fatalf("open tweak: err %v note %q told %q", err, note, *told)
	}
	if is, _ := memTodo.Queue(t.Context(), "w"); len(is) != 1 || is[0].Kind != todo.Queued {
		t.Fatalf("queue after done: %+v", is)
	}
	if _, err := f.Report("w", "done", "stopped\nqueue: stop\nnext: write the docs"); err != nil || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("exception: err %v report %q", err, lastReport(t, f))
	}
	f.Tweak("w", todo.Steer, "late steer") // reached the agent: completed at close, not handed (ADR-188)
	if err := f.Close("w"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(memTodo.Ended["w"], "done: stopped") {
		t.Fatalf("outcome %q", memTodo.Ended["w"])
	}
	if is, _ := memTodo.Admiral(t.Context(), board.Main); len(is) != 1 || is[0].Description != "also add docs" || is[0].Kind != todo.Followup {
		t.Fatalf("hand-over: %+v", is)
	}
}

// ADR-266: closing an agent after its done report archives the admiral's
// items about it filed before the report; one filed after it stays.
func TestCloseAfterDoneArchivesItsItems(t *testing.T) {
	memTodo = todotest.New()
	t.Cleanup(func() { memTodo = nil })
	f, _, _, _ := gateFleet(t, "light")
	ctx := t.Context()
	if _, err := memTodo.Add(ctx, todo.Item{Admiral: board.Main, Kind: todo.Ask, Description: "w waits on the deck page"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Report("w", "done", "shipped"); err != nil || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("done: err %v report %q", err, lastReport(t, f))
	}
	later, err := memTodo.Add(ctx, todo.Item{Admiral: board.Main, Kind: todo.Ask, Description: "send the mail w drafted"})
	if err != nil {
		t.Fatal(err)
	}
	// The report is no later than the item filed after it.
	if err := f.Store.Update(func(b *board.Board) error { b.Agents["w"].Report.At = later.Entry; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := f.Close("w"); err != nil {
		t.Fatal(err)
	}
	if is, _ := memTodo.Admiral(ctx, board.Main); len(is) != 1 || is[0].Description != "send the mail w drafted" {
		t.Fatalf("open after close: %+v", is)
	}
	if recs, err := todo.ArchivedItems(f.ArchiveFile()); err != nil || len(recs) != 1 || recs[0].Reason != "agent closed: w reported done" {
		t.Fatalf("archive: %+v, %v", recs, err)
	}
}

// A finished agent's done goes through once its held tweak reached it
// (fleet 2026-11-26, 2026-11-30): fleet's refusal, sent back the way `fleet
// send --queue` does, is no new tweak; it lists the tweak's text, so the
// agent has had it and its next done in the same turn passes instead of
// bouncing to the admiral. A tweak queued after the refusal still refuses
// until the held prompt the ACP host sent at turn end shows it had,
// though the board never saw the agent go idle.
func TestRefusedDoneDoesNotGrowQueue(t *testing.T) {
	memTodo = todotest.New()
	t.Cleanup(func() { memTodo = nil })
	f, _, _, _ := gateFleet(t, "pro")
	f.Tell = func(n, text string) error { f.Tweak(n, todo.Queued, text); return nil }
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["w"].Status, b.Agents["w"].StatusSince = "working", time.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const fyi, late = "FYI: write the result file", "also link the page"
	for _, want := range []string{fyi, late} {
		f.Tweak("w", todo.Queued, want)
		note, err := f.Report("w", "done", "finished")
		if err != nil || !Refused(note) || strings.Count(note, "\n- ") != 1 || !strings.Contains(note, want) {
			t.Fatalf("done with %q open: err %v note %q", want, err, note)
		}
		if is, _ := memTodo.Queue(t.Context(), "w"); len(is) != 1 || is[0].Description != want {
			t.Fatalf("done with %q open: queue %+v", want, is)
		}
	}
	tx := acphost.TranscriptPath(f.Home, "w")
	if err := os.MkdirAll(filepath.Dir(tx), 0o755); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(acphost.Entry{At: time.Now(), Kind: acphost.KindUser, Text: late + "\n\n[fleet] Your done report was not accepted: ..."})
	if err := os.WriteFile(tx, append(line, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Report("w", "done", "finished"); err != nil || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("after delivery: err %v report %q", err, lastReport(t, f))
	}
	if is, _ := memTodo.Queue(t.Context(), "w"); len(is) != 0 {
		t.Fatalf("queue after accepted done: %+v", is)
	}
}

// The real flow of 2026-11-30: a queued tweak arrives while the agent works,
// its done is refused with the tweak listed, it does the tweak in the same
// turn and reports done again: that done passes and closes the tweak.
func TestRefusedTweakCountsAsHad(t *testing.T) {
	memTodo = todotest.New()
	t.Cleanup(func() { memTodo = nil })
	f, _, _, _ := gateFleet(t, "pro")
	f.Tell = func(string, string) error { return nil } // the ACP host holds it until the turn ends
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["w"].Status, b.Agents["w"].StatusSince = "working", time.Now()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.Tweak("w", todo.Queued, "put one clear answer at the top")
	if note, err := f.Report("w", "done", "sized all picks"); err != nil || !Refused(note) {
		t.Fatalf("first done: err %v note %q", err, note)
	}
	if _, err := f.Report("w", "done", "top answer added"); err != nil || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("second done: err %v report %q", err, lastReport(t, f))
	}
	if is, _ := memTodo.Queue(t.Context(), "w"); len(is) != 0 {
		t.Fatalf("handled tweak still queued: %+v", is)
	}
}

// ADR-184: an item carries the sessions that filed and closed it: the
// admiral's and the agent's, each once.
func TestTodoSessions(t *testing.T) {
	memTodo = todotest.New()
	t.Cleanup(func() { memTodo = nil })
	f, _, _, _ := gateFleet(t, "pro")
	if err := supervisor.Save(f.Home, supervisor.Session{SessionID: "adm00001-x", Profile: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["w"].SessionID = "agt00001-y"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	adm := todo.Contributor{Name: board.Main, Profile: "claude", Session: "adm00001-x"}
	w := todo.Contributor{Name: "w", Profile: "cat", Session: "agt00001-y"}
	it, ok, err := f.AddItem(board.Main, todo.Ask, "which repo?", "w", "")
	if err != nil || !ok || !slices.Equal(it.Sessions, []todo.Contributor{adm, w}) {
		t.Fatalf("admiral item: %+v ok %v err %v", it, ok, err)
	}
	if _, err := f.DoneItem(board.Main, "w", it.ID(), ""); err != nil {
		t.Fatal(err)
	}
	f.Tweak("w", todo.Steer, "use a tree")
	if is, _ := memTodo.Queue(t.Context(), "w"); len(is) != 1 || !slices.Equal(is[0].Sessions, []todo.Contributor{w}) {
		t.Fatalf("tweak: %+v", is)
	}
	if _, err := f.Report("w", "done", "shipped"); err != nil {
		t.Fatal(err)
	}
	if len(memTodo.Closed) != 2 {
		t.Fatalf("closed: %+v", memTodo.Closed)
	}
	for _, c := range memTodo.Closed {
		if !slices.Contains(c.Sessions, w) || len(c.Sessions) != len(slices.Compact(slices.Clone(c.Sessions))) {
			t.Errorf("closed %q sessions %+v", c.Description, c.Sessions)
		}
	}
}

func TestQueueException(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{"done\nqueue: stop": true, "- queue: urgent": true, "done, queue: x": false, "done": false} {
		if got := queueException(in); got != want {
			t.Errorf("queueException(%q) = %v", in, got)
		}
	}
}
