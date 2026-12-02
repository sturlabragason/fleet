package fleet

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/tmux"
)

// fakeArtifact is an artifact CLI with one live page, decide-x, nobody
// answered, and a decide-deck Send that picks b on card c1.
const fakeArtifact = `#!/bin/sh
case "$*" in
"list") printf 'decide-x\tprivate\t2026-12-01T12:00:00Z\thttps://example.invalid/decide-x/\n' ;;
"answer decide-x --peek --all") exit 3 ;;
"answer decide-deck") echo '{"page":"decide-deck","decision":"decide-deck-1","choices":{"c1":"b"},"text":{"c1":"after lunch"},"line":"x"}' ;;
*) exit 3 ;;
esac
`

// A decide-deck Send reaches the card's agent; one that is not running is
// handed to the admiral, and the deck forgets the card (ADR-245).
func TestDeckPageAnswerReachesAgentOrAdmiral(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "none.toml"))
	bin := filepath.Join(home, "artifact")
	if err := os.WriteFile(bin, []byte(fakeArtifact), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_ARTIFACT", bin)
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	f, err := New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	b := page.Brief{Page: "decide-x", Decisions: []page.Decision{{ID: "k", Question: "Ship it?",
		Options: []page.Option{{ID: "a", Label: "Now"}, {ID: "b", Label: "Later"}}, Recommend: "a"}}}
	if err := deck.SavePage(home, deck.Saved{Brief: b, Author: "gone", Published: time.Now()}); err != nil {
		t.Fatal(err)
	}
	cards, err := f.DeckCards(t.Context(), time.Now())
	if err != nil || len(cards) != 1 || cards[0].ID != "p/decide-x/k" {
		t.Fatalf("DeckCards = %+v, %v; want the saved page's card", cards, err)
	}
	if err := deck.Update(home, func(s *deck.State) { s.Keys = map[string]string{"c1": cards[0].ID} }); err != nil {
		t.Fatal(err)
	}
	if err := f.TakeDeckPage(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	msgs := f.Mail().Peek(mail.Admiral)
	if len(msgs) != 1 || msgs[0].From != "gone" {
		t.Fatalf("admiral inbox = %+v, want one report from gone", msgs)
	}
	for _, want := range []string{"decide-x", "b (Later)", `"after lunch"`, "not running"} {
		if !strings.Contains(msgs[0].Text, want) {
			t.Errorf("report %q lacks %q", msgs[0].Text, want)
		}
	}
	st, _ := deck.Load(home)
	if len(st.Keys) != 0 || st.Answered[cards[0].ID].IsZero() {
		t.Fatalf("state = %+v: keys spent, card answered", st)
	}
	if left, _ := f.DeckCards(t.Context(), time.Now()); len(left) != 0 {
		t.Fatalf("deck still shows %+v", left)
	}
}
