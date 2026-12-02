package todo

import (
	"maps"
	"slices"
	"testing"
	"time"
)

// ADR-184: an item's sessions are deduplicated by name and session, and a
// name seen before its tool told fleet the session id gets the id filled in.
func TestContribute(t *testing.T) {
	a := Contributor{Name: "a", Profile: "copilot", Session: "11111111-aaaa"}
	a2 := Contributor{Name: "a", Profile: "copilot", Session: "22222222-bbbb"}
	bare := Contributor{Name: "a", Profile: "copilot"}
	b := Contributor{Name: "b"}
	for _, tc := range []struct {
		name string
		in   []Contributor
		add  Contributor
		want []Contributor
	}{
		{"first", nil, a, []Contributor{a}},
		{"same again", []Contributor{a}, a, []Contributor{a}},
		{"no name", []Contributor{a}, Contributor{Session: "x"}, []Contributor{a}},
		{"id filled in", []Contributor{bare, b}, a, []Contributor{a, b}},
		{"no id after one", []Contributor{a}, bare, []Contributor{a}},
		{"resumed in a new session", []Contributor{a}, a2, []Contributor{a, a2}},
		{"another name", []Contributor{a}, b, []Contributor{a, b}},
	} {
		if got := Contribute(slices.Clone(tc.in), tc.add); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestLineSessions(t *testing.T) {
	it := Item{UUID: "0123456789ab", Kind: Ask, Description: "which repo?"}
	if got, want := it.Line(), "[01234567] ask: which repo?"; got != want {
		t.Errorf("no sessions: %q, want %q", got, want)
	}
	it.Sessions = []Contributor{{Name: "main", Profile: "copilot", Session: "86f75789-5d05"}, {Name: "w"}}
	if got, want := it.Line(), "[01234567] ask: which repo?; sessions: main (copilot 86f75789), w"; got != want {
		t.Errorf("sessions: %q, want %q", got, want)
	}
}

// ADR-241: the near-duplicate text drops leading tags, times and a short
// "who (HH:MM):" prefix, case and punctuation.
func TestNorm(t *testing.T) {
	for _, tc := range []struct{ a, b string }{
		{"Sturla (10:27): pause the harness work.", "pause the harness work"},
		{"user 12:20: revisit the sessions", "Revisit the sessions!"},
		{"[fleet] Your done report was not accepted", "your done report, was not accepted"},
		{"14:02 relay the summary [d402e645]", "relay the summary"},
	} {
		if Norm(tc.a) != Norm(tc.b) {
			t.Errorf("Norm(%q) = %q, Norm(%q) = %q", tc.a, Norm(tc.a), tc.b, Norm(tc.b))
		}
	}
	for _, tc := range []struct{ a, b string }{
		{"Sturla to review the proposals draft", "review the proposals draft"},
		{"auth-fix: merge to main?", "ui-tweak: merge to main?"},
		{"PR 123: approve?", "PR 124: approve?"},
		{"1.25 upgrade done?", "1.26 upgrade done?"},
	} {
		if Norm(tc.a) == Norm(tc.b) {
			t.Errorf("%q and %q are different items, both %q", tc.a, tc.b, Norm(tc.a))
		}
	}
}

// ADR-241: a newer item that cites an older one's [id], or says it again
// in the same kind, supersedes it; an item past its kind's age limit is
// stale, an ask too (ADR-266); session and queue items are left alone.
func TestTidy(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	it := func(id, kind, text string, age time.Duration) Item {
		return Item{UUID: id + "-0000", Kind: kind, Description: text, Entry: now.Add(-age), Admiral: "main"}
	}
	for _, tc := range []struct {
		name string
		in   []Item
		want map[string]string // uuid prefix -> reason
	}{
		{"fresh items stay", []Item{
			it("aaaa0001", Ask, "which repo for the fix?", day),
			it("aaaa0002", Followup, "merge order for web-nav", 2*day),
		}, map[string]string{}},
		{"stale after three days, asks too", []Item{
			it("bbbb0001", Followup, "check the relay logs", 8*day),
			it("bbbb0002", Promise, "tell the user when web-nav merges", 8*day),
			it("bbbb0003", Request, "relay the reply from the peer", 4*day),
			it("bbbb0004", Ask, "rename the duplicate user?", 30*day),
			it("bbbb0005", SessionKind, "agent session", 30*day),
			it("bbbb0006", Queued, "a tweak", 30*day),
		}, map[string]string{"bbbb0001": "stale: open over 3 days", "bbbb0002": "stale: open over 3 days", "bbbb0003": "stale: open over 3 days", "bbbb0004": "stale: open over 3 days"}},
		{"cited by a newer item", []Item{
			it("cccc0001", Ask, "Sturla to add the claim document to the file", 2*day),
			it("cccc0002", Ask, "Sturla to add the pre-bankruptcy claim document to the file [cccc0001]", day),
			it("cccc0003", Request, "a newer item [cccc0004] cites a newer one", 3*day),
			it("cccc0004", Request, "the cited one", day),
		}, map[string]string{"cccc0001": "superseded by cccc0002"}},
		{"said again in the same kind", []Item{
			it("dddd0001", Followup, "user: <task-notification>", 3*day),
			it("dddd0002", Followup, "user: <task-notification>", 2*day),
			it("dddd0003", Followup, "User: <task-notification>", day),
			it("dddd0004", Ask, "Sturla (10:16): which repo?", 2*day),
			it("dddd0005", Ask, "which repo", day),
			it("dddd0006", Promise, "which repo", 0),
		}, map[string]string{"dddd0001": "superseded by dddd0002", "dddd0002": "superseded by dddd0003", "dddd0004": "superseded by dddd0005"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := map[string]string{}
			for _, a := range Tidy(tc.in, now) {
				got[a.Item.ID()] = a.Reason
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// ADR-266: an agent's done report answers the admiral items that name it
// and came before it; later items, other agents' and queue items stay.
func TestAbout(t *testing.T) {
	done := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	it := func(id, kind, text string, at time.Duration) Item {
		return Item{UUID: id, Kind: kind, Description: text, Entry: done.Add(at), Admiral: "main"}
	}
	open := []Item{
		it("a", Ask, "xmas-deals waits on Sturla's Submit.", -time.Hour),
		it("b", Promise, "relay the xmas-deals result", -time.Minute),
		it("c", Ask, "Sturla sends the reply xmas-deals drafted", time.Minute),
		it("d", Ask, "xmas-deals-2 waits on the page", -time.Hour),
		it("e", Queued, "xmas-deals: also check prices", -time.Hour),
	}
	var got []string
	for _, a := range About(open, "xmas-deals", done) {
		got = append(got, a.Item.UUID)
	}
	if want := []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("About = %v, want %v", got, want)
	}
}
