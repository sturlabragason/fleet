package sidepane

import (
	"slices"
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
		{ID: "agent", T: now.Add(-26 * time.Hour), Wake: true, Title: "a1 merged", Body: "a1 merged", Agents: []string{"a1"},
			Files: []string{"/w/a1/result.md"}},
		{ID: "old", T: now.Add(-4 * 24 * time.Hour), Wake: true, Title: "ancient news", Body: "ancient news"},
	}
	if err := feed.Ingest(home, cards, now); err != nil {
		t.Fatal(err)
	}
	rows := feedBlock(home, "", now, 60)
	got := ansi.Strip(rowsText(rows))
	for _, want := range []string{"▸ For you · 4 new · x read", "● 09:59 · admiral · Three ingests are done", "▶ The follow-ups wait for your yes.",
		"● 09:58 · admiral · Routine cleanup", "● Dec 11 08:00 · admiral ← a1 · a1 merged", "… 1 older than 3 days"} {
		if !strings.Contains(got, want) {
			t.Errorf("block lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "killed 6") || strings.Contains(got, "ancient") {
		t.Errorf("an FYI card stays one line until selected:\n%s", got)
	}
	head := rows[1]
	if head.ID != "feed:ask" || head.Target != "feed:go:ask" || head.Keys['x'] != "feed:x:ask" || head.Keys[DelKey] != "feed:x:ask" || head.Buttons[0].Target != "feed:x:ask" {
		t.Errorf("card head: %+v", head)
	}
	if b := rows[3].Buttons; len(b) != 4 || b[0].Label != "↩ reply" || b[3].Label != "MCP registry" || b[3].Target != "url:https://x.test/r/" {
		t.Errorf("an action card shows its links as buttons: %+v", rows[3])
	}
	var files []Button
	for _, r := range rows {
		if len(r.Buttons) > 0 && r.Buttons[0].Label == "result.md" {
			files = r.Buttons
		}
	}
	if len(files) != 1 || files[0].Target != "feed:f0:agent" {
		t.Errorf("a card with a result file links it, even when routine: %+v", files)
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
	if got = ansi.Strip(rowsText(feedBlock(home, "", now, 60))); !strings.Contains(got, "3 new") || !strings.Contains(got, "○ 09:58") {
		t.Errorf("selected card is read now:\n%s", got)
	}
	if _, err := feed.Dismiss(home, "ask", now); err != nil {
		t.Fatal(err)
	}
	if got = ansi.Strip(rowsText(feedBlock(home, "", now, 60))); strings.Contains(got, "Three ingests") || !strings.Contains(got, "u undo") {
		t.Errorf("swiped card leaves, undo offered:\n%s", got)
	}
}

// An ask card offers reply, and yes and no when it takes a default; open,
// its links, files and agents are rows j/k reach; answered, it shows the
// answer and offers no yes or no.
func TestFeedAnswerRows(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	c := feed.Card{ID: "ask", T: now.Add(-time.Minute), Title: "Draft ready", Body: "Draft ready", Actions: []string{"Merge it? default: yes"},
		Links: []feed.Link{{Label: "page", URL: "https://x.test/p/"}}, Files: []string{"/w/a1/result.md"}, Agents: []string{"a1"}, Mentions: []string{"b2"}}
	if err := feed.Ingest(home, []feed.Card{c}, now); err != nil {
		t.Fatal(err)
	}
	rows := feedBlock(home, "", now, 60)
	head := rows[1]
	if head.Keys['r'] != "input:feed:r:ask" || head.Keys['y'] != "feed:y:ask" || head.Keys['n'] != "feed:n:ask" {
		t.Errorf("head keys %+v", head.Keys)
	}
	var labels []string
	for _, b := range rows[3].Buttons {
		labels = append(labels, b.Label+"="+b.Target)
	}
	if want := []string{"↩ reply=input:feed:r:ask", "yes=feed:y:ask", "no=feed:n:ask", "page=url:https://x.test/p/", "result.md=feed:f0:ask"}; !slices.Equal(labels, want) {
		t.Errorf("closed card buttons %q, want %q", labels, want)
	}
	var targets []string
	for _, r := range feedBlock(home, "feed:ask#1", now, 60) {
		if strings.HasPrefix(r.ID, "feed:ask#") {
			targets = append(targets, r.ID+"="+r.Target)
		}
	}
	if want := []string{"feed:ask#0=url:https://x.test/p/", "feed:ask#1=feed:f0:ask", "feed:ask#2=agent:a1", "feed:ask#3=agent:b2"}; !slices.Equal(targets, want) {
		t.Errorf("a link row selected keeps the card open with its link rows %q, want %q", targets, want)
	}
	if _, err := feed.Answer(home, "ask", "no, wait", now); err != nil {
		t.Fatal(err)
	}
	rows = feedBlock(home, "", now, 60)
	got := ansi.Strip(rowsText(rows))
	if !strings.Contains(got, "0 new") || !strings.Contains(got, "✓ 09:59") || !strings.Contains(got, "✓ you, 10:00: no, wait") || strings.Contains(got, "[yes]") {
		t.Errorf("answered card:\n%s", got)
	}
	if _, ok := rows[1].Keys['y']; ok {
		t.Error("an answered card still takes y")
	}
}
