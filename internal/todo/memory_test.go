package todo

import (
	"strings"
	"testing"
	"time"
)

// TestOutdatedReplay replays the 15 Dec handoff (ADR-339): ask ff80090b was
// filed at 11:47 "after the call"; the user wrote to the admiral from 12:05
// on; the 12:18 handoff listed it again and the fresh admiral relayed
// "after your call, sign in to Teams". The user's times and words are from
// the old admiral's session log.
func TestOutdatedReplay(t *testing.T) {
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	said := []Said{
		{at("2026-12-15T10:34:04Z"), "plan story related to the network change"},
		{at("2026-12-15T11:05:38Z"), "wave1 wstatus whast wiating on my"},
		{at("2026-12-15T11:15:59Z"), "wave 1 bug is fixed"},
		{at("2026-12-15T11:17:35Z"), "lets stop complicateing the wave1 stuff and just get it done please!"},
	}
	teams := Item{UUID: "ff80090b", Kind: Ask, Entry: at("2026-12-15T10:47:57Z"),
		Description: "after the call: click the saved work-account entry on the Teams 'Sign in to your account' picker in the agent Brave tab, then transcripts-daily-1215 retries the 15 Dec transcript"}
	refiled := Item{UUID: "6fec202d", Kind: Ask, Entry: at("2026-12-15T11:18:33Z"),
		Description: "[ff80090b] after call: Sturla signs in to Teams in agent Brave so transcripts-daily-1215 files 15 Dec transcript"}
	doc := Item{UUID: "e074c833", Kind: Ask, Entry: at("2026-12-15T11:00:00Z"), Description: "location of the platform v1.2 docx"}
	wave := Item{UUID: "fb6a176d", Kind: Promise, Entry: at("2026-12-15T11:00:00Z"), Description: "relay wave1-lead3 done/blocked: app IaC-backed"}
	brief := at("2026-12-15T11:18:40Z")
	longDone := Said{at("2026-12-15T11:20:00Z"), "after your call, wtf im already long done"}
	for _, tc := range []struct {
		name  string
		it    Item
		said  []Said
		now   time.Time
		want  string // evidence prefix; "" = still holds
		quote string
	}{
		{"the 12:18 brief drops the after-call ask", teams, said, brief, "expired: \"after the call\" filed ", "wave1 wstatus"},
		{"while on the call it holds", teams, said[:1], at("2026-12-15T11:00:00Z"), "", ""},
		{"a message inside the grace fits the call", teams, []Said{{at("2026-12-15T10:55:00Z"), "start another agent"}}, at("2026-12-15T11:00:00Z"), "", ""},
		{"no message for four hours expires it", teams, nil, at("2026-12-15T14:48:00Z"), "expired: \"after the call\" filed ", "over 4h"},
		{"the refiled copy holds only until the user writes", refiled, said, brief, "", ""},
		{"the copy expires on the user's next message after the grace", refiled, append(said, longDone, Said{at("2026-12-15T11:40:00Z"), "lets close agents we arent using"}), at("2026-12-15T11:41:00Z"), "expired: \"after call\" filed ", "close agents"},
		{"an ask with no time bound stays", doc, append(said, longDone), brief, "", ""},
		{"get it done is not done", wave, said, brief, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := Outdated(tc.it, tc.said, tc.now)
			if ok != (tc.want != "") || !strings.HasPrefix(ev, tc.want) {
				t.Errorf("Outdated = %q, %v; want prefix %q", ev, ok, tc.want)
			}
			if tc.quote != "" && !strings.Contains(ev, tc.quote) {
				t.Errorf("evidence %q does not quote %q", ev, tc.quote)
			}
		})
	}
}

func TestSaidDone(t *testing.T) {
	filed := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ask := Item{Kind: Ask, Entry: filed, Description: "sign in to Teams so the transcript job runs"}
	for _, tc := range []struct {
		text string
		at   time.Time
		want bool
	}{
		{"the teams transcript is done", filed.Add(time.Minute), true},
		{"already signed in to teams, transcript runs", filed.Add(time.Minute), true},
		{"the teams transcript is done", filed.Add(-time.Minute), false}, // said before the ask
		{"teams is done", filed.Add(time.Minute), false},                 // one shared word
		{"the deck is done", filed.Add(time.Minute), false},
		{"open teams for me", filed.Add(time.Minute), false},
	} {
		if _, got := SaidDone(ask, []Said{{tc.at, tc.text}}); got != tc.want {
			t.Errorf("SaidDone(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}
