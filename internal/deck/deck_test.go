package deck

import (
	"cmp"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/waits"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func pageCard(rec string, opts ...string) Card {
	c := Card{ID: "p/decide-x/k", Kind: Page, Page: "decide-x", Key: "k", Ask: "Ship it?", Recommend: rec}
	for _, o := range opts {
		c.Options = append(c.Options, page.Option{ID: o, Label: strings.ToUpper(o)})
	}
	return c
}

func TestPick(t *testing.T) {
	q := Card{Kind: Question}
	tests := []struct {
		name string
		c    Card
		key  string
		want string
		err  bool
	}{
		{"question yes", q, "y", "yes", false},
		{"question no", q, "n", "no", false},
		{"question option number", q, "1", "", true},
		{"page y is the recommendation", pageCard("b", "a", "b"), "y", "b", false},
		{"page n is the other of two", pageCard("b", "a", "b"), "n", "a", false},
		{"page n of three says no", pageCard("b", "a", "b", "c"), "n", "no", false},
		{"page number", pageCard("b", "a", "b", "c"), "3", "c", false},
		{"page number out of range", pageCard("b", "a", "b"), "3", "", true},
		{"page option id", pageCard("", "a", "b"), "b", "b", false},
		{"no recommendation: y refused", pageCard("", "a", "b"), "y", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Pick(tt.c, tt.key)
			if tt.err != errors.Is(err, ErrPick) || got != tt.want {
				t.Fatalf("Pick(%q) = %q, %v; want %q, err %v", tt.key, got, err, tt.want, tt.err)
			}
		})
	}
}

func TestOrderSkipsGoToTheBackAnsweredDrop(t *testing.T) {
	items := []waits.Item{
		{Kind: waits.Question, Agent: "a", Ask: "a?", Since: t0.Add(2 * time.Minute)},
		{Kind: waits.Blocked, Agent: "b", Ask: "b?", Since: t0},
		{Kind: waits.Question, Agent: "c", Ask: "c?", Since: t0.Add(time.Minute)},
		{Kind: waits.Question, Agent: "d", Ask: "d?", Since: t0.Add(3 * time.Minute)},
		{Kind: waits.Question, Agent: "f", Ask: "f?", Since: t0.Add(4 * time.Minute)},
		{Kind: waits.Report, Agent: "e", Ask: "done", Since: t0},
		{Kind: Ask, Ask: "old admiral ask", Ref: "r1", Since: t0.Add(-time.Hour)},
	}
	cards := Questions(items)
	id := func(agent string) string {
		for _, c := range cards {
			if c.Agent == agent {
				return c.ID
			}
		}
		t.Fatalf("no card for %s", agent)
		return ""
	}
	st := State{
		Skipped:  map[string]time.Time{id("b"): t0.Add(time.Hour), id("c"): t0.Add(30 * time.Minute)},
		Answered: map[string]time.Time{id("d"): t0},
	}
	var got []string
	for _, c := range Order(cards, st) {
		got = append(got, cmp.Or(c.Agent, c.Ref))
	}
	if strings.Join(got, ",") != "f,a,r1,c,b" {
		t.Fatalf("order = %v, want f,a,r1,c,b (unskipped agents newest first, then admiral asks, then skipped in skip order; answered and reports out)", got)
	}
}

func TestStateSkipAnsweredPrune(t *testing.T) {
	home := t.TempDir()
	if err := Skip(home, "x", t0); err != nil {
		t.Fatal(err)
	}
	if err := Skip(home, "y", t0); err != nil {
		t.Fatal(err)
	}
	if err := Answered(home, "x", t0); err != nil {
		t.Fatal(err)
	}
	st, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Skipped["x"]; ok || st.Answered["x"].IsZero() || st.Skipped["y"].IsZero() {
		t.Fatalf("state = %+v: an answer clears the skip", st)
	}
	st.Prune(map[string]bool{"y": true})
	if len(st.Answered) != 0 || len(st.Skipped) != 1 {
		t.Fatalf("prune kept %+v, want only y's skip", st)
	}
}

func TestSavePageRoundTrip(t *testing.T) {
	home := t.TempDir()
	b := page.Brief{Page: "decide-x", Decisions: []page.Decision{{ID: "k", Question: "Ship it?"}}}
	if err := SavePage(home, Saved{Brief: b, Author: "a1", Published: t0, Dir: "/w"}); err != nil {
		t.Fatal(err)
	}
	if err := SavePage(home, Saved{Brief: page.Brief{Page: PageName, Decisions: b.Decisions}, Published: t0}); err != nil {
		t.Fatal(err)
	}
	got, err := Pages(home)
	if err != nil || len(got) != 1 || got[0].Author != "a1" || !got[0].Published.Equal(t0) {
		t.Fatalf("Pages = %+v, %v; want decide-x only (the deck's own page is not kept)", got, err)
	}
	cards := PageCards(got[0])
	if len(cards) != 1 || cards[0].ID != "p/decide-x/k" || cards[0].Agent != "a1" {
		t.Fatalf("PageCards = %+v", cards)
	}
	to, err := DropPage(home, "decide-x", t0)
	if err != nil || to == "" {
		t.Fatalf("DropPage = %q, %v", to, err)
	}
	if got, _ := Pages(home); len(got) != 0 {
		t.Fatalf("after DropPage: %+v", got)
	}
	// Off the deck, the page is still found for its answer's agent.
	if s, p, ok := FindPage(home, "decide-x"); !ok || p != to || s.Author != "a1" || s.Dir != "/w" {
		t.Fatalf("FindPage after drop = %+v, %q, %v", s, p, ok)
	}
	if _, err := DropPage(home, "decide-y", t0.Add(AnsweredKeep+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := FindPage(home, "decide-x"); ok {
		t.Fatal("an answered page past AnsweredKeep is still kept")
	}
}

// The deck page must pass the page lint whatever the agents wrote: long
// asks, [n] that would read as cites, cards without a recommendation, and
// more cards than one page takes.
func TestBriefPassesCheck(t *testing.T) {
	long := strings.Repeat("word ", 120) + "see [3]"
	var cards []Card
	for range 20 {
		cards = append(cards, Card{ID: "q", Kind: Question, Agent: "a", Ask: long})
	}
	cited := pageCard("a", "a", "b")
	cited.Options[1].Risk = "loses history [2]"
	cards = append([]Card{pageCard("", "a", "b"), cited}, cards...)
	b, keys := Brief(cards, 7)
	if p := page.Check(b); len(p) > 0 {
		t.Fatalf("deck brief fails the page lint:\n%s", strings.Join(p, "\n"))
	}
	if len(b.Decisions) != MaxPageCards || len(keys) != MaxPageCards || keys["c1"] != cards[0].ID || b.Round != 7 {
		t.Fatalf("brief has %d cards, keys %v, round %d", len(b.Decisions), keys, b.Round)
	}
}

func TestReplyNamesTheCard(t *testing.T) {
	got := Reply(pageCard("b", "a", "b"), "b", "but later")
	for _, want := range []string{"card k", "decide-x", "b (B)", `"but later"`} {
		if !strings.Contains(got, want) {
			t.Errorf("Reply = %q, missing %q", got, want)
		}
	}
}

// ADR-260: an admiral's open ask is a card for that admiral; a followup, a
// question with no agent and a queue item are not.
func TestQuestionsTakeAdmiralAsks(t *testing.T) {
	cs := Questions([]waits.Item{
		{Kind: Ask, Admiral: "main", Ref: "ab12cd34", Ask: "send the reply?", Since: t0},
		{Kind: "followup", Admiral: "main", Ref: "ee12cd34", Ask: "later", Since: t0},
		{Kind: waits.Question, Ask: "no agent", Since: t0},
		{Kind: waits.Queue, Agent: "a1", Ref: "ff12cd34", Ask: "next: x", Since: t0},
	})
	if len(cs) != 1 || cs[0].ID != "a/ab12cd34" || cs[0].Admiral != "main" || cs[0].Agent != "" {
		t.Fatalf("cards: %+v", cs)
	}
	if r := Reply(cs[0], "yes", ""); !strings.Contains(r, "[ab12cd34]") || !strings.Contains(r, "closed the item") {
		t.Errorf("reply: %q", r)
	}
}
