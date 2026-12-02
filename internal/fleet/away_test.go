package fleet

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/mail"
)

func TestBuildAway(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	look := now.Add(-time.Hour)
	rep := func(at time.Time, text string) mail.Msg {
		return mail.Msg{From: "api", Kind: mail.KindReport, Text: text, T: at}
	}
	done := rep(now.Add(-30*time.Minute), "done: merged the cache fix\nnext: tune the TTL")
	tests := []struct {
		name               string
		agent              board.Agent
		box                []mail.Msg
		th                 ThreadRef
		since              time.Time
		new                bool
		landed, wait, next string
	}{
		{"report since the look", board.Agent{Status: "idle"}, []mail.Msg{rep(look.Add(-time.Hour), "progress: old"), done},
			ThreadRef{}, look, true, "done: merged the cache fix", "nothing", "tune the TTL"},
		{"a report's next beats the thread's", board.Agent{Status: "idle"}, []mail.Msg{done}, ThreadRef{ID: "t1", Next: "ship it"},
			look, true, "done: merged", "nothing", "tune the TTL"},
		{"the thread's next before the goal", board.Agent{Status: "working", Goal: "cache"}, nil, ThreadRef{ID: "t1", Title: "cache", Next: "pick a TTL"},
			look, false, "nothing new", "nothing", "pick a TTL"},
		{"two reports count the earlier", board.Agent{Status: "idle"}, []mail.Msg{rep(look.Add(time.Minute), "progress: half"), done},
			ThreadRef{}, look, true, "(+1 earlier)", "nothing", "tune the TTL"},
		{"nothing since the look", board.Agent{Status: "working", Goal: "cache"}, []mail.Msg{rep(look.Add(-time.Minute), "progress: old")},
			ThreadRef{}, look, false, "nothing new", "nothing", "working on cache"},
		{"open question waits", board.Agent{Status: "idle", Report: &board.Report{State: "question", Summary: "which TTL?", At: now.Add(-time.Minute)}},
			[]mail.Msg{rep(now.Add(-time.Minute), "question: which TTL?")}, ThreadRef{}, look, true, "question: which TTL?", "question: which TTL?", "—"},
		{"a mail from someone else is not landed", board.Agent{Status: "idle"}, []mail.Msg{{From: "web", Kind: mail.KindReport, Text: "done: x", T: now}},
			ThreadRef{}, look, false, "nothing new", "nothing", "—"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := tt.agent
			a.Name, a.StatusSince = "api", look.Add(-time.Hour)
			r := BuildAway(&a, tt.box, tt.th, tt.since, now)
			if r.New != tt.new || !strings.Contains(r.Landed, tt.landed) || r.Waits != tt.wait || r.Next != tt.next {
				t.Fatalf("got new=%v landed=%q waits=%q next=%q", r.New, r.Landed, r.Waits, r.Next)
			}
			if wantTh := tt.th.ID != ""; (r.Thread != "") != wantTh || wantTh && !strings.HasPrefix(r.Lines()[0], "Thread "+tt.th.ID+": ") {
				t.Fatalf("thread %q, lines %q", r.Thread, r.Lines())
			}
		})
	}
}
