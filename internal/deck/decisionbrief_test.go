package deck

import (
	"strings"
	"testing"
)

func TestParseDecisionBrief(t *testing.T) {
	const opts = `{"schema":"decision-brief/1","id":"c4-style","round":2,"title":"T","question":"Which style?",
		"recommendation":"A: simpler","recommend":"A","why":"W",
		"options":[{"id":"A","label":"Plain","line":"a"},{"id":"B","label":"Rich","line":"b"}]}`
	const yesno = `{"schema":"decision-brief/1","id":"homelab-cleanup","title":"T","question":"Q?","recommendation":"R",
		"decisions":[{"id":"cache","question":"Clear?","yes":"freed","no":"full","recommend":"yes"},
		{"id":"updates","question":"Auto?","yes":"nightly","no":"manual","recommend":"no"}]}`
	tests := []struct {
		name, in, err string
		page          string
		keys          []string
		recs          []string
	}{
		{name: "options", in: opts, page: "decide-c4-style", keys: []string{PickKey}, recs: []string{"A"}},
		{name: "yes/no", in: yesno, page: "decide-homelab-cleanup", keys: []string{"cache", "updates"}, recs: []string{"yes", "no"}},
		{name: "decided", in: strings.Replace(opts, `"why":"W"`, `"decided":{"by":"x"}`, 1), err: "decided"},
		{name: "other schema", in: `{"schema":"x","id":"abc","options":[{"id":"A"}]}`, err: "schema"},
		{name: "bad id", in: `{"schema":"decision-brief/1","id":"A B","options":[{"id":"A"}]}`, err: "id"},
		{name: "neither", in: `{"schema":"decision-brief/1","id":"abc"}`, err: "options or decisions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := ParseDecisionBrief([]byte(tt.in))
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cards := PageCards(Saved{Brief: b, Author: "a1"})
			if b.Page != tt.page || len(cards) != len(tt.keys) {
				t.Fatalf("page %q, %d cards; want %q, %d", b.Page, len(cards), tt.page, len(tt.keys))
			}
			for i, c := range cards {
				if c.Key != tt.keys[i] || c.Recommend != tt.recs[i] || c.Agent != "a1" || c.Page != tt.page {
					t.Errorf("card %d = %+v", i, c)
				}
				// y takes the recommendation; n the other of two options.
				y, _ := Pick(c, "y")
				n, _ := Pick(c, "n")
				if y != tt.recs[i] || n == y || n == "" {
					t.Errorf("card %d: y=%q n=%q", i, y, n)
				}
				// A yes/no card's own "no" is a plain no, not a request to ask again.
				if want := n + " ("; !strings.Contains(Reply(c, n, ""), want) {
					t.Errorf("card %d: reply to %q = %q, want %q in it", i, n, Reply(c, n, ""), want)
				}
			}
		})
	}
}
