package rounds

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/page"
)

func lt(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestDue(t *testing.T) {
	times := []Clock{{9, 0}, {15, 0}}
	mon := Weekly{Day: time.Monday, At: Clock{8, 0}, On: true}
	cases := []struct {
		name string
		c    Config
		last map[string]time.Time
		now  string
		want []Job
	}{
		{"off", Config{}, nil, "2026-12-04 15:01", nil},
		{"round due", Config{Times: times}, map[string]time.Time{JobRound: lt("2026-12-04 09:00")}, "2026-12-04 15:01",
			[]Job{{Name: JobRound, Slot: lt("2026-12-04 15:00")}}},
		{"round done", Config{Times: times}, map[string]time.Time{JobRound: lt("2026-12-04 15:00")}, "2026-12-04 16:00", nil},
		{"slept through, stale", Config{Times: times}, map[string]time.Time{JobRound: lt("2026-12-03 15:00")}, "2026-12-04 14:30",
			[]Job{{Name: JobRound, Slot: lt("2026-12-04 09:00"), Stale: true}}},
		{"weekly due", Config{Weekly: mon}, map[string]time.Time{JobWeekly: lt("2026-11-30 08:00")}, "2026-12-07 08:05",
			[]Job{{Name: JobWeekly, Slot: lt("2026-12-07 08:00")}}},
		{"first slot recorded", Config{Times: times}, nil, "2026-12-04 11:00",
			[]Job{{Name: JobRound, Slot: lt("2026-12-04 09:00"), Stale: true}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Due(c.c, State{Last: c.last}, lt(c.now))
			if len(got) != len(c.want) {
				t.Fatalf("Due = %+v, want %+v", got, c.want)
			}
			for i := range got {
				if got[i].Name != c.want[i].Name || !got[i].Slot.Equal(c.want[i].Slot) || got[i].Stale != c.want[i].Stale {
					t.Errorf("job %d = %+v, want %+v", i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestDueTrial(t *testing.T) {
	c := Config{Times: []Clock{{15, 0}, {9, 0}}, TrialUntil: lt("2026-12-11 00:00")}
	if got := Due(c, State{}, lt("2026-12-04 11:00")); len(got) == 0 || got[0].Name != JobTrialStart {
		t.Errorf("no trial: Due = %+v, want trial-start first", got)
	}
	if got := Due(c, State{}, lt("2026-12-12 11:00")); len(got) > 0 && got[0].Name == JobTrialStart {
		t.Errorf("past the trial day: a trial must not start")
	}
	st := State{Trial: &Trial{Start: lt("2026-12-04 11:00")}, Last: map[string]time.Time{JobRound: lt("2026-12-11 09:00")}}
	if got := Due(c, st, lt("2026-12-11 09:01")); len(got) != 1 || got[0].Name != JobTrial || !got[0].Slot.Equal(lt("2026-12-11 09:00")) {
		t.Errorf("trial day: Due = %+v, want the trial at 09:00", got)
	}
}

func TestParseWeekly(t *testing.T) {
	cases := []struct {
		in   string
		want Weekly
		err  bool
	}{
		{"", Weekly{}, false},
		{"Mon 08:00", Weekly{Day: time.Monday, At: Clock{8, 0}, On: true}, false},
		{"friday 7:30", Weekly{Day: time.Friday, At: Clock{7, 30}, On: true}, false},
		{"Mon", Weekly{}, true},
		{"Xyz 08:00", Weekly{}, true},
	}
	for _, c := range cases {
		got, err := ParseWeekly(c.in)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("ParseWeekly(%q) = %+v, %v; want %+v, err %v", c.in, got, err, c.want, c.err)
		}
	}
}

func TestLogCalls(t *testing.T) {
	home := t.TempDir()
	log := `2026-12-01T10:00 [a1] decision: kept the old flag name (undo: rename it back in config.go)
2026-12-01T11:00 decision: Sturla picked option B
2026-12-01T11:10 decision: Sturla 27.11 11:07: invite owners with a Basic licence
2026-12-01T11:20 decision: deferred a1's recycle because the user is presenting
2026-12-01T12:00 @main [a2] decision: deleted the stale branch
2026-12-01T13:00 [a1] done: shipped
2026-11-20T10:00 [a1] decision: too old
`
	if err := os.WriteFile(filepath.Join(home, "decisions.log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LogCalls(home, lt("2026-11-30 08:00"), lt("2026-12-07 08:00"), "Sturla", func(a string) string {
		if a == "a1" || a == "a2" {
			return "ctx-" + a
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Call{
		{Who: "a1", Ctx: "ctx-a1", Text: "kept the old flag name", Undo: "rename it back in config.go"},
		{Who: "admiral", Ctx: "ctx-a1", Text: "deferred a1's recycle because the user is presenting"},
		{Who: "a2", Ctx: "ctx-a2", Text: "deleted the stale branch"},
	}
	if len(got) != len(want) {
		t.Fatalf("LogCalls = %+v, want %d calls", got, len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Who != w.Who || g.Ctx != w.Ctx || g.Text != w.Text || g.Undo != w.Undo {
			t.Errorf("call %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestBriefCallsAndPage(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "decisions", "fleet")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := `{"at":"2026-12-02T10:00:00+01:00","ctx":"fleet","project":"rounds","title":"Timer","pick":"one unit [x]","decided_by":"agent:a1","undo":"fleet rounds uninstall"}
{"at":"2026-12-02T11:00:00+01:00","ctx":"fleet","title":"Asked","pick":"yes","decided_by":"user"}
`
	if err := os.WriteFile(filepath.Join(dir, "rounds.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	from, to := lt("2026-11-30 08:00"), lt("2026-12-07 08:00")
	calls, err := BriefCalls(home, from, to)
	if err != nil || len(calls) != 1 || calls[0].Who != "a1" || calls[0].Undo != "fleet rounds uninstall" {
		t.Fatalf("BriefCalls = %+v, %v; want the agent's one call", calls, err)
	}
	b := CallsBrief("fleet", calls, from, to)
	if p := page.Check(b); len(p) > 0 {
		t.Errorf("CallsBrief fails the page check: %v", p)
	}
}

func TestCountAsks(t *testing.T) {
	at := lt("2026-12-02 10:00")
	msgs := []mail.Msg{
		{From: "a1", Kind: mail.KindReport, Text: "question: which name?", T: at},
		{From: "a2", Kind: mail.KindReport, Text: "blocked: no token", T: at},
		{From: "a1", Kind: mail.KindReport, Text: "done: shipped", T: at},
		{From: "a1", Kind: mail.KindReport, Text: "question: resurface: a1 has waited 2h", T: at},
		{From: "decide-x", Kind: mail.KindReport, Text: "question: answer", T: at},
		{From: "a3", Kind: mail.KindReport, Text: "question: too old", T: lt("2026-11-01 10:00")},
	}
	m := Metrics{From: lt("2026-11-30 00:00"), To: lt("2026-12-07 00:00")}
	m.CountAsks(msgs)
	if m.Asks != 2 {
		t.Errorf("Asks = %d, want 2", m.Asks)
	}
}

func TestCountPages(t *testing.T) {
	log := "2026-12-02 09:00:00\tu\tallow\t/decide-a/\n" +
		"2026-12-02 09:04:00\tu\tallow\t/decide-a/index.html\n" +
		"2026-12-02 09:10:00\tu\tallow\t/_answer/decide-a sent\n" +
		"2026-12-02 10:00:00\tu\tallow\t/decide-b/\n" +
		"2026-12-02 12:00:00\tu\tallow\t/_answer/decide-b sent\n" +
		"2026-12-02 12:00:00\tu\tDENY\t/decide-c/\n" +
		"2026-12-02 12:00:00\tu\tallow\t/viz-d/\n"
	m := Metrics{From: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)}
	m.CountPages(log)
	if m.Opens != 3 || m.Answers != 2 || m.PageMinutes != 10 {
		t.Errorf("CountPages = %+v, want 3 opens, 2 answers, 10 min (b's open is past the cap)", m)
	}
}

func TestTrialBriefChecks(t *testing.T) {
	day := 24 * time.Hour
	start := lt("2026-12-04 11:00")
	before := Metrics{From: start.Add(-7 * day), To: start, Asks: 40, Opens: 30, Answers: 20, PageMinutes: 120}
	after := Metrics{From: start, To: start.Add(7 * day), Asks: 35, Opens: 12, Answers: 18, PageMinutes: 70}
	b := TrialBrief(Trial{Start: start, Baseline: before}, after)
	if p := page.Check(b); len(p) > 0 {
		t.Errorf("TrialBrief fails the page check: %v", p)
	}
	if b.Decisions[0].Recommend != "keep" {
		t.Errorf("fewer minutes and opens: recommend %q, want keep", b.Decisions[0].Recommend)
	}
}

func TestOld(t *testing.T) {
	list := "decide-old\tprivate\t2026-11-20T10:00:00Z\thttps://x/decide-old/\n" +
		"decide-new\tprivate\t2026-12-03T10:00:00Z\thttps://x/decide-new/\n" +
		"decide-deck\tprivate\t2026-11-20T10:00:00Z\thttps://x/decide-deck/\n" +
		"report-old\tprivate\t2026-11-20T10:00:00Z\thttps://x/report-old/\n"
	got := Old(list, time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC), "decide-deck")
	if len(got) != 1 || got[0].Name != "decide-old" {
		t.Errorf("Old = %+v, want decide-old only", got)
	}
}
