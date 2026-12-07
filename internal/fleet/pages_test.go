package fleet

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/tmux"
)

func pagesFleet(t *testing.T) *Fleet {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "none.toml"))
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	setUntaken(t, true)
	f, err := New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// An answer whose page has no known agent lands in the admiral's inbox as
// a question with the picks and how to close it, and stays open (ADR-163,
// ADR-268).
func TestPageAnswerReachesAdmiral(t *testing.T) {
	f := pagesFleet(t)
	now := time.Now()
	f.takeAnswers(t.Context(), []pages.Answer{{Page: "decide-x", Decision: "decide-x-1", Line: "decide-x: style A", T: float64(now.Unix())}}, now)
	msgs := f.Mail().Peek(mail.Admiral)
	if len(msgs) != 1 || msgs[0].From != "decide-x" {
		t.Fatalf("admiral inbox = %+v, want one report from decide-x", msgs)
	}
	for _, want := range []string{"question: answer from page decide-x", `"decide-x: style A"`, "artifact answer decide-x", "done=page:decide-x"} {
		if !strings.Contains(msgs[0].Text, want) {
			t.Errorf("report %q lacks %q", msgs[0].Text, want)
		}
	}
	open, err := pages.OpenAnswers(f.Home)
	if err != nil || len(open) != 1 || open[0].How != "admiral" || open[0].Tells != 1 {
		t.Fatalf("open answers = %+v, %v; want decide-x with the admiral, told once", open, err)
	}
}

// Close without action takes the answer off the page, closes the page's
// open answer and tells no one (ADR-278).
func TestDismissedAnswerClosesQuietly(t *testing.T) {
	f := pagesFleet(t)
	var took []string
	old := pageTake
	pageTake = func(_ context.Context, p string) (pages.Taken, bool, error) {
		took = append(took, p)
		return pages.Taken{}, true, nil
	}
	t.Cleanup(func() { pageTake = old })
	now := time.Now()
	f.saveAnswer(pages.Open{Answer: pages.Answer{Page: "decide-x", Line: "decide-x: style A", T: 1}, How: "admiral"})
	f.takeAnswers(t.Context(), []pages.Answer{{Page: "decide-x", Decision: "decide-x-2", T: float64(now.Unix()),
		Line: `decide-x: dismiss "not needed", style reject`, Text: map[string]string{page.Dismiss: "not needed"}}}, now)
	if msgs := f.Mail().Peek(mail.Admiral); len(msgs) != 0 {
		t.Errorf("admiral inbox = %+v, want nothing", msgs)
	}
	if open, err := pages.OpenAnswers(f.Home); err != nil || len(open) != 0 {
		t.Errorf("open answers = %+v, %v; want none", open, err)
	}
	if len(took) != 1 || took[0] != "decide-x" {
		t.Errorf("taken off pages %v, want [decide-x]", took)
	}
}

// followAnswers on one open answer: closed when its agent reported done
// after getting it, handed to the admiral when its agent closed without
// that and its routes are spent, told again only once the wait is over.
func TestFollowAnswers(t *testing.T) {
	now := time.Now()
	sent := float64(now.Add(-time.Hour).Unix())
	routed := now.Add(-30 * time.Minute)
	cases := []struct {
		name      string
		open      pages.Open
		report    *board.Report // the closed publisher's last report
		taken     bool          // the page holds no untaken answer
		wantOpen  bool
		wantHow   string
		wantTells int
		wantMail  int
	}{
		{"closed publisher reported done", pages.Open{To: "pub", How: "author", RoutedAt: routed, Routes: 1},
			&board.Report{State: "done", Summary: "did it", At: now.Add(-10 * time.Minute)}, false, false, "", 0, 0},
		{"closed publisher, done from before", pages.Open{To: "pub", How: "author", RoutedAt: routed, Routes: answerRoutes},
			&board.Report{State: "done", At: routed.Add(-time.Minute)}, false, true, "admiral", 1, 1},
		{"admiral, wait over", pages.Open{How: "admiral", RoutedAt: routed, Told: now.Add(-16 * time.Minute), Tells: 1},
			nil, false, true, "admiral", 2, 1},
		{"admiral, still waiting", pages.Open{How: "admiral", RoutedAt: routed, Told: now.Add(-20 * time.Minute), Tells: 2},
			nil, false, true, "admiral", 2, 0},
		{"admiral, taken off the page", pages.Open{How: "admiral", RoutedAt: routed, Told: now.Add(-16 * time.Minute), Tells: 1},
			nil, true, false, "", 0, 0},
		{"author, taken but not done", pages.Open{To: "pub", How: "author", RoutedAt: routed, Routes: answerRoutes},
			nil, true, true, "admiral", 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := pagesFleet(t)
			setUntaken(t, !c.taken)
			if err := f.Store.Update(func(b *board.Board) error {
				b.AddClosed(&board.Agent{Name: "pub", Dir: t.TempDir(), Report: c.report}, "", now.Add(-time.Minute))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			c.open.Answer = pages.Answer{Page: "decide-y", Line: "decide-y: B", T: sent}
			f.saveAnswer(c.open)
			f.followAnswers(t.Context(), now)
			open, err := pages.OpenAnswers(f.Home)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(open) == 1; got != c.wantOpen {
				t.Fatalf("open = %+v, want open %v", open, c.wantOpen)
			}
			if c.wantOpen && (open[0].How != c.wantHow || open[0].Tells != c.wantTells) {
				t.Errorf("open = %+v, want how %s tells %d", open[0], c.wantHow, c.wantTells)
			}
			if n := len(f.Mail().Peek(mail.Admiral)); n != c.wantMail {
				t.Errorf("admiral got %d reports, want %d", n, c.wantMail)
			}
		})
	}
}

// setUntaken makes every page report an untaken answer, or none.
func setUntaken(t *testing.T, untaken bool) {
	t.Helper()
	old := pageUntaken
	pageUntaken = func(context.Context, string) (bool, error) { return untaken, nil }
	t.Cleanup(func() { pageUntaken = old })
}

func TestAgainAfterDoubles(t *testing.T) {
	t.Parallel()
	for tells, want := range map[int]time.Duration{0: answerAgain, 1: answerAgain, 2: 2 * answerAgain, 3: 4 * answerAgain, 20: answerAgainMax} {
		if got := againAfter(tells); got != want {
			t.Errorf("againAfter(%d) = %v, want %v", tells, got, want)
		}
	}
}

// A closed answer stays closed when a follow-up of its old copy saves it.
func TestUpdateAnswerKeepsClosed(t *testing.T) {
	f := pagesFleet(t)
	o := pages.Open{Answer: pages.Answer{Page: "decide-z", Line: "decide-z: A", T: 1}, How: "admiral"}
	f.saveAnswer(o)
	if _, ok, err := pages.CloseOpen(f.Home, o.Key()); !ok || err != nil {
		t.Fatalf("close = %v, %v", ok, err)
	}
	o.Tells++
	f.updateAnswer(o)
	if open, _ := pages.OpenAnswers(f.Home); len(open) != 0 {
		t.Fatalf("open = %+v, want the closed answer to stay closed", open)
	}
}

// With the author's closed record pruned, a fresh agent still starts where
// the author ran, from what the saved page kept, and is given the brief
// off the deck.
func TestAnswerSpawnFromSavedPage(t *testing.T) {
	f := pagesFleet(t)
	dir := t.TempDir()
	b := page.Brief{Page: "decide-s", Decisions: []page.Decision{{ID: "k", Question: "Ship it?"}}}
	card := &board.Card{May: []string{"merge-local"}, Route: "r"}
	if err := deck.SavePage(f.Home, deck.Saved{Brief: b, Author: "gone", Published: time.Now(), Dir: dir, Profile: "fake", Card: card}); err != nil {
		t.Fatal(err)
	}
	rec, brief, err := f.answerSpawnFrom(f.Store.Load(), "gone", "decide-s")
	if err != nil || rec.Dir != dir || rec.Profile != "fake" || rec.Card == nil || rec.Card.Route != "r" {
		t.Fatalf("answerSpawnFrom = %+v, %v", rec, err)
	}
	if _, p, ok := deck.FindPage(f.Home, "decide-s"); !ok || p != brief {
		t.Fatalf("brief = %q, saved page at %q (%v)", brief, p, ok)
	}
	if got, _ := deck.Pages(f.Home); len(got) != 0 {
		t.Fatalf("deck still shows %+v", got)
	}
}

// fleet_note done=<agent> closes the agent's open question when the admiral
// acted on it without a send: it no longer waits on the user and reads as
// answered (ADR-90 (f)); an agent with nothing open is refused.
func TestCloseItemClosesAgentAsk(t *testing.T) {
	f := pagesFleet(t)
	asked := time.Now().Add(-time.Hour)
	if err := f.Store.Update(func(b *board.Board) error {
		b.Agents["asker"] = &board.Agent{Name: "asker", Status: "idle", TurnAt: asked.Add(-time.Minute), Report: &board.Report{State: "question", Summary: "Admiral: please apply 1 route + 1 pin", At: asked}}
		b.Agents["quiet"] = &board.Agent{Name: "quiet", Status: "idle"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	line, err := f.CloseItem("main", "", "asker", "route and pin applied")
	if err != nil || line != "closed asker's open question" {
		t.Fatalf("CloseItem = %q, %v", line, err)
	}
	if a := f.Store.Load().Agents["asker"]; a.OpenAsk() || !a.Answered() || a.Shown() != "idle" {
		t.Errorf("after close: open=%v answered=%v shown=%q", a.OpenAsk(), a.Answered(), a.Shown())
	}
	if _, err := f.CloseItem("main", "", "quiet", ""); err == nil || !strings.Contains(err.Error(), "no open question") {
		t.Errorf("close of an agent with nothing open: %v", err)
	}
}

// An untaken answer goes to the agent that published its page while that
// agent is on the board, and to the admiral only when it is gone with no
// record of where it ran (issue 62, ADR-268).
func TestAnswerGoesToLivePublisher(t *testing.T) {
	cases := []struct {
		name, author, wantTo, wantHow string
		wantMail                      int
	}{
		{"publisher alive", "a", "a", "author", 0},
		{"publisher gone", "gone", "", "admiral", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, _ := mailFleet(t)
			setUntaken(t, true)
			b := page.Brief{Page: "decide-p", Decisions: []page.Decision{{ID: "k", Question: "Ship it?"}}}
			if err := deck.SavePage(f.Home, deck.Saved{Brief: b, Author: c.author, Published: time.Now()}); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			f.takeAnswers(t.Context(), []pages.Answer{{Page: "decide-p", Decision: "decide-p-1", Line: "decide-p: ship", T: float64(now.Unix())}}, now)
			open, err := pages.OpenAnswers(f.Home)
			if err != nil || len(open) != 1 || open[0].To != c.wantTo || open[0].How != c.wantHow {
				t.Fatalf("open answers = %+v, %v; want to %q how %s", open, err, c.wantTo, c.wantHow)
			}
			if n := len(f.Mail().Peek(mail.Admiral)); n != c.wantMail {
				t.Errorf("admiral got %d reports, want %d", n, c.wantMail)
			}
			screen, err := f.T.Capture(f.Store.Load().Agents["a"].PaneID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(screen, "decide-p: ship"); got != (c.wantHow == "author") {
				t.Errorf("answer on the publisher's screen = %v:\n%s", got, screen)
			}
		})
	}
}
