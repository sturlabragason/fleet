package sidepane

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/feed"
)

func TestFeedBlock(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	if rows := feedBlock(home, "", now, 60); rows != nil {
		t.Fatalf("no cards draws nothing: %q", rowsText(rows))
	}
	cards := []feed.Card{
		{ID: "fyi", T: now.Add(-2 * time.Minute), Wake: true, Title: "Routine cleanup", Body: "Routine cleanup\nkilled 6 processes"},
		{ID: "ask", T: now.Add(-time.Minute), Wake: true, Title: "Three ingests are done", Body: "Three ingests are done",
			Actions: []string{"The follow-ups wait for your yes."}, Links: []feed.Link{{Label: "MCP registry", URL: "https://x.test/r/"}}},
	}
	if err := feed.Ingest(home, cards, now); err != nil {
		t.Fatal(err)
	}
	rows := feedBlock(home, "", now, 60)
	got := ansi.Strip(rowsText(rows))
	for _, want := range []string{"▸ For you · 2 new · x read", "● 09:59 Three ingests are done", "▶ The follow-ups wait for your yes.", "● 09:58 Routine cleanup"} {
		if !strings.Contains(got, want) {
			t.Errorf("block lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "killed 6") {
		t.Errorf("an FYI card stays one line until selected:\n%s", got)
	}
	head := rows[1]
	if head.ID != "feed:ask" || head.Keys['x'] != "feed:x:ask" || head.Keys[DelKey] != "feed:x:ask" || head.Buttons[0].Target != "feed:x:ask" {
		t.Errorf("card head: %+v", head)
	}
	if b := rows[3].Buttons; len(b) != 1 || b[0].Label != "MCP registry" || b[0].Target != "url:https://x.test/r/" {
		t.Errorf("an action card shows its links as buttons: %+v", rows[3])
	}
	fr := drawRows(rows, UI{Sel: -1}, 60)
	if hs := fr.hits[1]; len(hs) != 1 || hs[0].Target != "feed:x:ask" || !strings.Contains(ansi.Strip(fr.lines[1]), "[✕]") {
		t.Errorf("the card head draws its ✕ beside its target: %q %+v", ansi.Strip(fr.lines[1]), hs)
	}
	// Selecting a card opens its body and marks it read.
	got = ansi.Strip(rowsText(feedBlock(home, "feed:fyi", now, 60)))
	if !strings.Contains(got, "killed 6 processes") {
		t.Errorf("selected card shows its body:\n%s", got)
	}
	if got = ansi.Strip(rowsText(feedBlock(home, "", now, 60))); !strings.Contains(got, "1 new") || !strings.Contains(got, "○ 09:58") {
		t.Errorf("selected card is read now:\n%s", got)
	}
	if _, err := feed.Dismiss(home, "ask", now); err != nil {
		t.Fatal(err)
	}
	if got = ansi.Strip(rowsText(feedBlock(home, "", now, 60))); strings.Contains(got, "Three ingests") || !strings.Contains(got, "u undo") {
		t.Errorf("swiped card leaves, undo offered:\n%s", got)
	}
}
