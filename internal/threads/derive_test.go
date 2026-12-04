package threads

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/timew"
)

func rep(from, text string, ago time.Duration) recall.Msg {
	return recall.Msg{ID: from + text, From: from, Kind: "report", Text: text, T: now.Add(-ago)}
}

func TestDeriveStates(t *testing.T) {
	const repo = "/w/proj"
	h := time.Hour
	scanned := map[string]bool{repo: true}
	closed := func(name string, ago time.Duration) agentRec {
		return agentRec{Name: name, Repo: repo, Branch: "fleet/" + name, Dir: repo + ".wt/" + name, At: now.Add(-ago)}
	}
	cases := []struct {
		name  string
		in    inputs
		st    *stored
		want  State
		next  string
		check func(t *testing.T, th Thread)
	}{
		{name: "done: merged and last report done", in: inputs{Agents: []agentRec{closed("a", h)}, Reports: []recall.Msg{rep("a", "done: shipped", h)}, Scanned: scanned}, want: Done},
		{name: "done with next:, agent closed and merged: done, the next: is an idea", in: inputs{Agents: []agentRec{closed("a", h)}, Reports: []recall.Msg{rep("a", "done: shipped\nnext: tell the team", h)}, Scanned: scanned}, want: Done,
			check: func(t *testing.T, th Thread) {
				t.Helper()
				if th.Next != "" {
					t.Errorf("a done thread keeps next %q", th.Next)
				}
			}},
		{name: "done with next: and the agent idle: open but quiet", in: inputs{Agents: []agentRec{{Name: "a", Live: true, Status: "idle", At: now.Add(-h)}}, Reports: []recall.Msg{rep("a", "done: shipped\nnext: tell the team", h)}}, want: Quiet, next: "tell the team"},
		{name: "done with next: and unmerged stays open", in: inputs{Agents: []agentRec{closed("a", h)}, Reports: []recall.Msg{rep("a", "done: shipped\nnext: merge it", h)}, Branches: []branchRec{{Repo: repo, Branch: "fleet/a", At: now.Add(-h)}}, Scanned: scanned}, want: Quiet, next: "merge it"},
		{name: "fleet's no-report nudge after done keeps it done", in: inputs{Reports: []recall.Msg{rep("a", "done: shipped", 2*h), rep("a", "blocked: no report: the agent went idle", h)}}, want: Done},
		{name: "unmerged branch keeps it open", in: inputs{Agents: []agentRec{closed("a", h)}, Reports: []recall.Msg{rep("a", "done: shipped", h)}, Branches: []branchRec{{Repo: repo, Branch: "fleet/a", At: now.Add(-h)}}, Scanned: scanned}, want: Quiet},
		{name: "a branch named for another agent, unmerged, keeps it open", in: inputs{Agents: []agentRec{{Name: "a", Repo: repo, Branch: "fleet/b", At: now.Add(-h)}}, Reports: []recall.Msg{rep("a", "done: shipped", h)}, Branches: []branchRec{{Repo: repo, Branch: "fleet/b", At: now.Add(-h)}}, Scanned: scanned}, want: Quiet},
		{name: "unpushed commits on main are open work", in: inputs{Branches: []branchRec{{Repo: repo, Branch: "main", At: now.Add(-h), Ahead: 2}}, Scanned: scanned}, want: Quiet, next: "push main",
			check: func(t *testing.T, th Thread) {
				t.Helper()
				t.Helper()
				if th.ID != "unpushed-proj" || th.Dir != repo || !strings.Contains(th.Title, "2 commit(s) on main") {
					t.Errorf("id %q dir %q title %q", th.ID, th.Dir, th.Title)
				}
			}},
		{name: "repo not read: not taken as merged", in: inputs{Agents: []agentRec{closed("a", h)}, Reports: []recall.Msg{rep("a", "done: shipped", h)}, Scanned: map[string]bool{}}, want: Quiet},
		{name: "last report not done", in: inputs{Reports: []recall.Msg{rep("a", "done: one", 3*h), rep("a", "progress: two\nnext: three", h)}}, want: Quiet, next: "three"},
		{name: "quiet after QuietAfter", in: inputs{Reports: []recall.Msg{rep("a", "question: which?", 50*h)}}, want: Quiet},
		{name: "a live working agent is active however old", in: inputs{Agents: []agentRec{{Name: "a", Live: true, Status: "working", At: now.Add(-100 * h)}}}, want: Active,
			check: func(t *testing.T, th Thread) {
				t.Helper()
				if th.Live != "a" || th.Resume != "" {
					t.Errorf("live %q resume %q", th.Live, th.Resume)
				}
			}},
		{name: "a live idle agent goes quiet", in: inputs{Agents: []agentRec{{Name: "a", Live: true, Status: "idle", At: now.Add(-100 * h)}}}, want: Quiet},
		{name: "parked agent is paused", in: inputs{Agents: []agentRec{{Name: "a", Live: true, Parked: true, Status: "parked", At: now.Add(-h)}}}, want: Paused, next: "parked; fleet wake a resumes it",
			check: func(t *testing.T, th Thread) {
				t.Helper()
				if th.Resume != "fleet wake a" {
					t.Errorf("resume %q", th.Resume)
				}
			}},
		{name: "stored pause with its note", in: inputs{Reports: []recall.Msg{rep("a", "progress: x\nnext: old", 3*h)}}, st: &stored{Threads: map[string]*record{"a": {ID: "a", State: Paused, Next: "new note", At: now.Add(-2 * h)}}}, want: Paused, next: "new note"},
		{name: "new evidence after a pause lifts it", in: inputs{Reports: []recall.Msg{rep("a", "progress: x\nnext: go on", h)}}, st: &stored{Threads: map[string]*record{"a": {ID: "a", State: Paused, Next: "n", At: now.Add(-2 * h)}}}, want: Quiet, next: "go on"},
		{name: "let go stays let go", in: inputs{Reports: []recall.Msg{rep("a", "progress: x\nnext: y", h)}}, st: &stored{Threads: map[string]*record{"a": {ID: "a", State: LetGo, Reason: "not needed", At: now.Add(-2 * h)}}}, want: LetGo,
			check: func(t *testing.T, th Thread) {
				t.Helper()
				if th.Reason != "not needed" || th.Resume != "" {
					t.Errorf("reason %q resume %q", th.Reason, th.Resume)
				}
			}},
		{name: "a paused thread nothing derives still shows", st: &stored{Threads: map[string]*record{"a": {ID: "a", Title: "Old work", State: Paused, Next: "n", At: now.Add(-40 * 24 * h)}}}, want: Paused, next: "n"},
		{name: "a closed agent is quiet at once and resumes its session", in: inputs{Agents: []agentRec{{Name: "a", SessionID: "sid1", At: now.Add(-h)}}, Reports: []recall.Msg{rep("a", "progress: x", h)}}, want: Quiet,
			check: func(t *testing.T, th Thread) {
				t.Helper()
				if th.Resume != "fleet adopt --name a sid1" {
					t.Errorf("resume %q", th.Resume)
				}
			}},
		{name: "a report-only agent resumes through its cass session", in: inputs{Reports: []recall.Msg{rep("a", "progress: x", h)}, Sessions: []recall.Session{{Agent: "a", Dir: "/w/p.wt/a", Path: "/x/sid2.jsonl", At: now.Add(-h)}}}, want: Quiet,
			check: func(t *testing.T, th Thread) {
				t.Helper()
				if th.Resume != "fleet adopt --name a sid2" || th.Dir != "/w/p.wt/a" || th.Area != "p" {
					t.Errorf("resume %q dir %q area %q", th.Resume, th.Dir, th.Area)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := derive(c.in, c.st, Config{}, now)
			if len(v.Threads) != 1 {
				t.Fatalf("threads: %v", ids(v.Threads))
			}
			th := v.Threads[0]
			if th.State != c.want || th.Next != c.next {
				t.Errorf("state %q next %q, want %q %q", th.State, th.Next, c.want, c.next)
			}
			if c.check != nil {
				c.check(t, th)
			}
		})
	}
}

func TestDeriveWindowAndIDs(t *testing.T) {
	in := inputs{
		Reports: []recall.Msg{rep("old", "done: x", 20*24*time.Hour), rep("admiral", "progress: not a thread", time.Hour), rep("a b/c", "progress: y", time.Hour)},
		Agents:  []agentRec{{Name: "gone", At: now.Add(-20 * 24 * time.Hour)}},
	}
	v := derive(in, nil, Config{Days: 14}, now)
	if len(v.Threads) != 1 || v.Threads[0].ID != "a-b/c" {
		t.Errorf("threads: %v", ids(v.Threads))
	}
	for _, s := range []string{"a b", "ünïcode only", "!!!", strings.Repeat("x", 100)} {
		w := word(s)
		if w == "" || len(w) > 60 || nonWord.MatchString(w) {
			t.Errorf("word(%q) = %q", s, w)
		}
	}
}

func TestDeriveToday(t *testing.T) {
	mid := timew.Midnight(now)
	in := inputs{
		Reports: []recall.Msg{rep("a", "progress: x", time.Hour)},
		Timew:   []timew.Interval{{Start: mid.Add(time.Hour), End: mid.Add(2 * time.Hour), Tags: []string{"a"}}, {Start: mid.Add(3 * time.Hour), End: mid.Add(4 * time.Hour), Tags: []string{"other"}}},
	}
	if d := derive(in, nil, Config{}, now).Threads[0].Today; d != time.Hour {
		t.Errorf("today: %v", d)
	}
	in.Timew = nil
	if d := derive(in, nil, Config{}, now).Threads[0].Today; d != 0 {
		t.Errorf("today without timew: %v", d)
	}
}

func TestOutsideSessionsGroup(t *testing.T) {
	s := func(title, dir string, n int) recall.Session {
		return recall.Session{Title: title, Dir: dir, Path: "/x/" + title + ".jsonl", At: now.Add(-time.Hour), Messages: n}
	}
	in := inputs{Sessions: []recall.Session{
		s("Fix the printer queue", "/w/print", 9), s("fix printer queue again", "/w/print", 9),
		s("Fix the printer queue", "/w/other", 9), s("Fix the printer queue", "/tmp/x", 9), s("Fix the printer queue", "/w/print", 1),
	}}
	v := derive(in, nil, Config{}, now)
	if got := strings.Join(ids(v.Threads), ","); got != "s-other-fix-printer-queue,s-print-fix-printer-queue" {
		t.Errorf("groups: %s", got)
	}
}

// One line of work is one thread however many agents carried it: a
// second agent on the same branch or session, squad workers under their
// lead (the inbox they report to). fleet's own reports and an agent whose
// name only starts with "admiral" are not mistaken (2026-11-15 threads-qa).
// A closed thread's next: is a follow-up: it lands in the idea inbox.
func TestDeriveDoneNextIsIdea(t *testing.T) {
	a := agentRec{Name: "a", Repo: "/w/p", Branch: "fleet/a", At: now.Add(-time.Hour)}
	v := derive(inputs{Agents: []agentRec{a}, Reports: []recall.Msg{rep("a", "done: shipped\nnext: tell the team", time.Hour)}, Scanned: map[string]bool{"/w/p": true}}, nil, Config{}, now)
	if len(v.Ideas) != 1 || v.Ideas[0].Text != "tell the team" || v.Ideas[0].From != "a" {
		t.Fatalf("ideas: %+v", v.Ideas)
	}
}

// A squad's thread takes the lead's own fields and a working worker over a
// parked one, whatever the map order.
func TestDeriveSquadFieldsStable(t *testing.T) {
	h := time.Hour
	in := inputs{
		Agents: []agentRec{
			{Name: "w1", Dir: "/w/w1", Goal: "part one", Live: true, Parked: true, Status: "parked", Created: now.Add(-3 * h), At: now.Add(-h)},
			{Name: "lead", Dir: "/w/lead", Goal: "the whole job", Created: now.Add(-5 * h), At: now.Add(-2 * h)},
			{Name: "w2", Dir: "/w/w2", Goal: "part two", Live: true, Status: "working", Created: now.Add(-4 * h), At: now.Add(-h)},
		},
		Leads: map[string]string{"w1": "lead", "w2": "lead"},
	}
	for i := range 30 {
		v := derive(in, nil, Config{}, now)
		if len(v.Threads) != 1 {
			t.Fatalf("threads: %v", ids(v.Threads))
		}
		th := v.Threads[0]
		if th.Title != "the whole job" || th.Dir != "/w/lead" || th.Live != "w2" || th.State != Active {
			t.Fatalf("run %d: title %q dir %q live %q state %q", i, th.Title, th.Dir, th.Live, th.State)
		}
	}
}

// Squad membership comes from reports in the window; the newest lead wins.
func TestReadLeadsWindow(t *testing.T) {
	home := t.TempDir()
	put := func(box, lines string) {
		if err := os.MkdirAll(filepath.Join(home, "mail", box), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "mail", box, "inbox.jsonl"), []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("release", `{"from":"docs","kind":"report","text":"done: x","t":"2026-10-01T10:00:00Z"}`+"\n")
	put("site", `{"from":"web","kind":"report","text":"done: x","t":"2026-11-14T09:00:00Z"}`+"\n"+`{"from":"docs","kind":"report","text":"progress: y","t":"2026-11-14T10:00:00Z"}`+"\n")
	put("book", `{"from":"docs","kind":"report","text":"progress: z","t":"2026-11-14T08:00:00Z"}`+"\n")
	got, err := readLeads(home, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["docs"] != "site" || got["web"] != "site" {
		t.Fatalf("leads: %v", got)
	}
}

func TestDeriveDedup(t *testing.T) {
	const repo = "/w/proj"
	h := time.Hour
	in := inputs{
		Agents: []agentRec{
			{Name: "notes", Repo: repo, Branch: "fleet/notes", SessionID: "s1", Created: now.Add(-5 * h), At: now.Add(-4 * h)},
			{Name: "notes-2", Repo: repo, Branch: "fleet/notes", SessionID: "s9", Created: now.Add(-3 * h), At: now.Add(-2 * h)},
			{Name: "first", SessionID: "s2", Created: now.Add(-5 * h), At: now.Add(-4 * h)},
			{Name: "adopted", SessionID: "s2", Created: now.Add(-3 * h), At: now.Add(-2 * h)},
			// A second agent on the same branch and session that closed first.
			{Name: "redo", Repo: repo, Branch: "fleet/redo", SessionID: "s3", Created: now.Add(-9 * h), At: now.Add(-h)},
			{Name: "redo-2", Repo: repo, Branch: "fleet/redo", SessionID: "s3", Created: now.Add(-3 * h), At: now.Add(-2 * h)},
			{Name: "lead", Live: true, Status: "working", At: now.Add(-h)},
			{Name: "w1", Live: true, Status: "working", At: now.Add(-h)},
		},
		Reports: []recall.Msg{
			rep("w1", "done: part one", 2*h), rep("w2", "done: part two\nnext: wire it", h),
			rep("fleet", "progress: killed 2 leftover process(es) of w1", h),
			rep("admiral-tools", "progress: an agent with an admiral-like name", h),
			rep("admiral.second", "progress: an admiral", h),
		},
		Leads:    map[string]string{"w1": "lead", "w2": "lead"},
		Sessions: []recall.Session{{Title: "<local-command-caveat>Caveat: the messages below", Dir: "/w/print", Path: "/x/c.jsonl", At: now.Add(-h), Messages: 9}},
	}
	v := derive(in, nil, Config{}, now)
	got := ids(v.Threads)
	sort.Strings(got)
	if got := strings.Join(got, ","); got != "admiral-tools,first,lead,notes,redo" {
		t.Fatalf("threads: %s", got)
	}
	for _, th := range v.Threads {
		if th.ID == "lead" && (th.Live != "lead" || th.Stopped != "" || len(th.Agents) != 3 || th.Agents[0] != "lead") {
			t.Errorf("lead: live %q stopped %q agents %v", th.Live, th.Stopped, th.Agents)
		}
	}
}
