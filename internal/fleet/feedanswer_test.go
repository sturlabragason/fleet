package fleet

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/feed"
	"github.com/sturlabragason/fleet/internal/mail"
)

// An answer to a "For you" card goes, quoted under its [re …] header, to
// the agent whose turn made the card when it runs, else to the admiral as
// a for-you report that wakes it; either way the card is marked answered.
func TestFeedAnswerRoutes(t *testing.T) {
	at := time.Date(2026, 12, 17, 10, 4, 0, 0, time.Local)
	for _, tc := range []struct {
		name, from, wantTo string
	}{
		{"admiral card", "", "the admiral"},
		{"agent card", "a", "a"},
		{"agent gone", "gone", "the admiral"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, pasted := mailFleet(t)
			idle := true
			fakeAdm(f, pasted, &idle)
			c := feed.Card{ID: "c1", T: at, Title: "Draft ready", Actions: []string{"Merge it? default: yes"}, From: tc.from}
			if err := feed.Ingest(f.Home, []feed.Card{c}, at); err != nil {
				t.Fatal(err)
			}
			to, err := f.FeedAnswer(c, "  ship it ", at.Add(time.Minute))
			if err != nil || to != tc.wantTo {
				t.Fatalf("FeedAnswer = %q, %v; want %q", to, err, tc.wantTo)
			}
			ref := "[re For you card c1"
			if tc.from != "" {
				ref += " from " + tc.from
			}
			want := ref + ", 10:04]\n> ▶ Merge it? default: yes\n\nship it"
			var got string
			if tc.wantTo == "the admiral" {
				ms := f.Mail().Box(mail.Admiral)
				if len(ms) != 1 || ms[0].From != FeedFrom || ms[0].Kind != mail.KindReport {
					t.Fatalf("admiral box %+v, want one for-you report", ms)
				}
				got = ms[0].Text
				if w := strings.Join(*pasted, "\n"); !strings.Contains(w, "the user answered card c1: ship it") {
					t.Errorf("wake %q does not carry the answer", w)
				}
			} else {
				if ms := f.Mail().Box(mail.Admiral); len(ms) != 0 {
					t.Errorf("agent card answer also reached the admiral: %+v", ms)
				}
				got = agentScreen(t, f, tc.from, "ship it")
				want = ref + ", 10:04]"
			}
			if !strings.Contains(got, want) {
				t.Errorf("delivered %q, want it to hold %q", got, want)
			}
			cards, _, _ := feed.List(f.Home)
			if len(cards) != 1 || cards[0].Answer != "ship it" || cards[0].Answered.IsZero() || cards[0].Seen.IsZero() {
				t.Errorf("card not marked answered: %+v", cards)
			}
		})
	}
	f, _ := mailFleet(t)
	if _, err := f.FeedAnswer(feed.Card{ID: "c1"}, " ", at); err == nil {
		t.Error("an empty answer was sent")
	}
}

// agentScreen is agent name's screen once it shows text, polled with a
// deadline: steered text reaches the pane through tmux.
func agentScreen(t *testing.T, f *Fleet, name, text string) string {
	t.Helper()
	pane, err := f.Pane(name)
	if err != nil {
		t.Fatal(err)
	}
	var screen string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if screen, _ = f.T.Capture(pane, 0); strings.Contains(screen, text) {
			break
		}
		runtime.Gosched()
	}
	return screen
}
