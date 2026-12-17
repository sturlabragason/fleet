package feed

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/status"
)

var t0 = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

func turn(prompt string, at time.Time, texts ...string) []status.Reply {
	var rs []status.Reply
	for i, s := range texts {
		rs = append(rs, status.Reply{Text: s, T: at.Add(time.Duration(i+1) * time.Second), Prompt: prompt, PromptT: at})
	}
	return rs
}

func TestFromReplies(t *testing.T) {
	ingest := "Three more ingests are done:\n- **[MCP registry](https://x.test/ingest-registry/):** adapt.\n" +
		"- defenders: https://x.test/ingest-defenders/\n\nThe proposed follow-ups wait for your yes."
	var rs []status.Reply
	rs = append(rs, turn("[fleet] report from old: done", t0.Add(-13*time.Hour), "too old")...)
	rs = append(rs, turn("[fleet] 3 new reports: ingest-registry (done)", t0, "Checking.", ingest)...)
	rs = append(rs, turn("what is the weather", t0.Add(time.Minute), "Sunny, nothing for you to do.")...)
	rs = append(rs, turn("start an agent", t0.Add(2*time.Minute), "Started.\n▶ Touch the fingerprint reader.\nIt waits on your yes too.")...)
	rs = append(rs, turn("[fleet] report from fleet: progress", t0.Add(3*time.Minute), "Routine cleanup, nothing for you.")...)

	cs := FromReplies(rs, t0.Add(-12*time.Hour))
	if len(cs) != 3 {
		t.Fatalf("cards = %d, want 3 (the ingest wake, the ▶ ask, the FYI wake): %+v", len(cs), cs)
	}
	ing, ask, fyi := cs[0], cs[1], cs[2]
	if !ing.Wake || ing.Title != "Checking." || !slices.Equal(ing.Actions, []string{"The proposed follow-ups wait for your yes."}) {
		t.Errorf("ingest card: %+v", ing)
	}
	if want := []Link{{"MCP registry", "https://x.test/ingest-registry/"}, {"ingest-defenders", "https://x.test/ingest-defenders/"}}; !slices.Equal(ing.Links, want) {
		t.Errorf("links = %+v, want %+v", ing.Links, want)
	}
	if ask.Wake || !slices.Equal(ask.Actions, []string{"Touch the fingerprint reader."}) {
		t.Errorf("a ▶ line is the only action when one is marked: %+v", ask)
	}
	if !fyi.Wake || len(fyi.Actions) != 0 {
		t.Errorf("routine wake is an FYI card: %+v", fyi)
	}
	if again := FromReplies(rs, t0.Add(-12*time.Hour)); again[0].ID != ing.ID || ing.ID == ask.ID {
		t.Errorf("card ids must be stable per turn and distinct")
	}
}

func TestActionsSkipListHeading(t *testing.T) {
	if got := Links("see the [page](https://x.test/ingest-sf/) now"); len(got) != 1 || got[0].Label != "ingest-sf" {
		t.Errorf("a generic label takes the URL's last part: %+v", got)
	}
	if got := Actions("What needs you:\n- the deck"); len(got) != 0 {
		t.Errorf("a list heading is no ask: %q", got)
	}
}

func TestSwipeUndo(t *testing.T) {
	home := t.TempDir()
	cs := FromReplies(append(turn("[fleet] a", t0, "one"), turn("[fleet] b", t0.Add(time.Minute), "two")...), time.Time{})
	if err := Ingest(home, cs, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := Dismiss(home, cs[1].ID, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// A later read of the same log must not bring a swiped card back.
	if err := Ingest(home, cs, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	open, swiped, err := List(home)
	if err != nil || len(open) != 1 || open[0].ID != cs[0].ID || swiped != 1 {
		t.Fatalf("after swipe: open %+v swiped %d err %v", open, swiped, err)
	}
	if c, err := Undo(home); err != nil || c.ID != cs[1].ID {
		t.Fatalf("undo = %+v, %v", c, err)
	}
	if open, _, _ := List(home); len(open) != 2 || open[0].ID != cs[1].ID || open[0].Seen.IsZero() {
		t.Errorf("undone card is back, newest first and read: %+v", open)
	}
	if _, err := Undo(home); !errors.Is(err, ErrGone) {
		t.Errorf("second undo = %v, want ErrGone", err)
	}
	if err := Ingest(home, nil, t0.Add(DismissedFor+3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := Dismiss(home, "nope", t0); !errors.Is(err, ErrGone) {
		t.Errorf("unknown id = %v, want ErrGone", err)
	}
}

func TestWakeAgents(t *testing.T) {
	tests := []struct{ prompt, want string }{
		{"[fleet] report from sig-2: done: merged it. Full text: call fleet_reports.", "sig-2"},
		{"[fleet] 3 new reports: a1 (done), b.2 (blocked), a1 (progress). Full text: call fleet_reports.", "a1,b.2"},
		{"[fleet] 2 new items: a1 (done), admiral-x (message). Read them with fleet_reports and fleet_inbox.", "a1,admiral-x"},
		{"[fleet] lead handed you w3. Read the handover with fleet_mail action=inbox, reports with fleet_reports.", "w3"},
		{"[fleet] Open items: x; y. Continue, or report blocked.", ""},
	}
	for _, tc := range tests {
		if got := strings.Join(WakeAgents(tc.prompt), ","); got != tc.want {
			t.Errorf("WakeAgents(%q) = %q, want %q", tc.prompt, got, tc.want)
		}
	}
	cs := FromReplies(turn("[fleet] report from a1: done: x. Full text: call fleet_reports.", t0, "a1 merged."), t0.Add(-time.Hour))
	if len(cs) != 1 || !slices.Equal(cs[0].Agents, []string{"a1"}) {
		t.Errorf("a report wake's card names its agent: %+v", cs)
	}
}

func TestIngestRefreshesSources(t *testing.T) {
	home := t.TempDir()
	c := Card{ID: "c1", T: t0, Wake: true, Title: "x", Body: "x"}
	if err := Ingest(home, []Card{c}, t0); err != nil {
		t.Fatal(err)
	}
	if err := Seen(home, "c1", t0); err != nil {
		t.Fatal(err)
	}
	c.Files, c.Links = []string{"/w/result.md"}, []Link{{"r", "https://x.test/r"}}
	if err := Ingest(home, []Card{c}, t0); err != nil {
		t.Fatal(err)
	}
	cs, _, err := List(home)
	if err != nil || len(cs) != 1 || len(cs[0].Files) != 1 || len(cs[0].Links) != 1 || cs[0].Seen.IsZero() {
		t.Errorf("a result file written later reaches the card, read mark kept: %+v %v", cs, err)
	}
}

func TestDefaultAndPaths(t *testing.T) {
	for _, tc := range []struct {
		ask  string
		want bool
	}{
		{"Merge the branch, default: yes", true},
		{"The follow-ups wait for your yes.", true},
		{"Ship it today?", true},
		{"Sign in at the shop page.", false},
	} {
		if got := (Card{Actions: []string{tc.ask}}).Default(); got != tc.want {
			t.Errorf("Default(%q) = %v, want %v", tc.ask, got, tc.want)
		}
	}
	body := "See [result-sprint.md](/w/a1/result-sprint.md) and ~/notes/plan.md, also `/tmp/x.log`.\n" +
		"Page: https://x.test/a/b.html and/or /w/a1/result-sprint.md again."
	if got, want := Paths(body), []string{"/w/a1/result-sprint.md", "~/notes/plan.md", "/tmp/x.log"}; !slices.Equal(got, want) {
		t.Errorf("Paths = %q, want %q", got, want)
	}
}

// An answer stays when the turn behind the card is read again.
func TestAnswerSurvivesIngest(t *testing.T) {
	home := t.TempDir()
	c := Card{ID: "c1", T: t0, Title: "x", Body: "x", Actions: []string{"ok?"}}
	if err := Ingest(home, []Card{c}, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := Answer(home, "c1", "yes", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	c.Body = "x grew"
	if err := Ingest(home, []Card{c}, t0); err != nil {
		t.Fatal(err)
	}
	cs, _, _ := List(home)
	if len(cs) != 1 || cs[0].Answer != "yes" || cs[0].Answered.IsZero() || cs[0].Seen.IsZero() || cs[0].Body != "x grew" {
		t.Errorf("after re-ingest: %+v", cs)
	}
	if _, err := Answer(home, "nope", "yes", t0); !errors.Is(err, ErrGone) {
		t.Errorf("answer to a gone card: %v", err)
	}
}
