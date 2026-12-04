package threads

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/timew"
)

var updateGolden = flag.Bool("update", false, "rewrite testdata/derive/*.golden")

// renderView prints everything derive decides, the scratch fields included,
// so a refactor that changes any of it shows in the golden diff.
func renderView(v View) string {
	var b strings.Builder
	fmt.Fprintf(&b, "now=%s focus=%q active=%d quiet=%d paused=%d parked=%d notes=%q\n", v.Now.Format(time.RFC3339), v.Focus, v.Active, v.Quiet, v.Paused, v.Parked, v.Notes)
	for _, t := range v.Threads {
		fmt.Fprintf(&b, "thread %+v\n", t)
	}
	for _, i := range v.Ideas {
		fmt.Fprintf(&b, "idea %+v\n", i)
	}
	return b.String()
}

// TestDeriveGolden pins derive's whole output for scenarios that between
// them take every branch of derive, state, resume and aliases.
func TestDeriveGolden(t *testing.T) {
	const repo = "/w/proj"
	h := time.Hour
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	scanned := map[string]bool{repo: true}
	mid := timew.Midnight(now)
	cases := []struct {
		name string
		in   inputs
		st   *stored
		cfg  Config
	}{
		{name: "empty"},
		{name: "agent-records", in: inputs{Agents: []agentRec{
			// the same name twice: live beats closed, then the newer record
			{Name: "dup", Dir: "/w/old", Goal: "old goal", At: at(h)},
			{Name: "dup", Dir: "/w/live", Goal: "live goal", Live: true, Status: "working", Created: at(30 * h), At: at(2 * h)},
			{Name: "dup", Dir: "/w/live2", Live: true, Status: "idle", At: at(3 * h)},
			{Name: "newer", Dir: "/w/n1", At: at(5 * h)},
			{Name: "newer", Dir: "/w/n2", At: at(4 * h)},
			// closed and out of the window: dropped; created before the window
			{Name: "gone", At: at(20 * 24 * h)},
			{Name: "oldspawn", Live: true, Status: "waiting", Created: at(20 * 24 * h), At: at(h)},
			// no dir, but a session names it
			{Name: "nodir", Profile: "copilot", Created: at(6 * h), At: at(5 * h)},
			// a profile and dir: spawn is the resume
			{Name: "spawnable", Profile: "claude", Dir: "/w/sp", At: at(70 * h)},
			{Name: "adoptable", SessionID: "sid-1", At: at(71 * h)},
			// its only session is older than the window: the dir still comes from it
			{Name: "olddir", At: at(6 * h)},
			{Name: "parkedone", Live: true, Parked: true, Status: "parked", Dir: "/w/pk", At: at(h)},
		}, Sessions: []recall.Session{
			{Agent: "nodir", Dir: "/w/from-session", Path: "/s/nodir.jsonl", At: at(8 * 24 * h)},
			{Agent: "nodir", Dir: "/w/from-session-old", Path: "/s/nodir-old.jsonl", At: at(9 * 24 * h)},
			{Agent: "olddir", Dir: "/w/olddir", Path: "/s/olddir.jsonl", At: at(15 * 24 * h)},
			{Agent: "byses", Dir: "/w/byses", Path: "/s/byses/events.jsonl", At: at(80 * h)},
		}, Reports: []recall.Msg{rep("byses", "question: still there?", 80*h)}}},
		{name: "squad-and-live", in: inputs{Agents: []agentRec{
			{Name: "lead", Dir: "/w/lead", Branch: "fleet/lead", Repo: repo, Goal: "lead goal", Live: true, Parked: true, Status: "parked", Created: at(9 * h), At: at(2 * h)},
			{Name: "w1", Dir: "/w/w1", Branch: "fleet/w1", Repo: repo, Goal: "w1 goal", Live: true, Status: "working", Created: at(8 * h), At: at(h)},
			{Name: "w2", Dir: "/w/w2", Goal: "w2 goal", Live: true, Parked: true, Status: "parked", Created: at(7 * h), At: at(h)},
			{Name: "w3", Live: true, Status: "idle", Created: at(6 * h), At: at(3 * h)},
		}, Leads: map[string]string{"w1": "lead", "w2": "lead", "w3": "lead", "self": "self", "x": "admiral"},
			Reports: []recall.Msg{rep("w1", "done: part\nnext: a worker next", 2*h), rep("lead", "progress: halfway\n- next: finish", 90*time.Minute), rep("x", "progress: on its own", h)}}},
		{name: "reports", in: inputs{Reports: []recall.Msg{
			rep("old", "done: out of the window", 20*24*h),
			rep("", "progress: nobody", h), rep("fleet", "progress: fleet", h), rep("user", "progress: user", h),
			rep("supervisor", "progress: sup", h), rep("admiral.b", "progress: adm", h),
			rep("a", "recycle: before any report", 9*h),
			rep("a", "progress: first\nnext: one", 8*h),
			rep("a", "blocked: no report: idle", 7*h),
			rep("a", "a line with no colon", 6*h),
			rep("b", "done: finished\n* Next:   tidy up  \nnext:", 5*h),
			rep("c", "done: closed\nnext: a follow-up", 4*h),
		}, Notes: []noteRec{
			{At: at(h), Who: "a", Text: "a note\nsecond line"},
			{At: at(h), Who: "", Text: "nobody"},
			{At: at(20 * 24 * h), Who: "a", Text: "too old"},
			{At: at(h), Who: "stranger", Text: "no thread"},
		}}},
		{name: "branches", in: inputs{Agents: []agentRec{
			{Name: "own", Repo: repo, Branch: "fleet/own", Dir: "/w/own", At: at(h)},
			{Name: "reuser", Repo: repo, Branch: "fleet/borrowed", At: at(2 * h)},
			{Name: "other", Repo: repo, Branch: "fleet/other-x", At: at(3 * h)},
		}, Branches: []branchRec{
			{Repo: repo, Branch: "fleet/own", At: at(h)},
			{Repo: repo, Branch: "fleet/borrowed", At: at(2 * h)},
			{Repo: repo, Branch: "fleet/stray", At: at(4 * h)},
			{Repo: repo, Branch: "fleet/old-stray", At: at(20 * 24 * h)},
			{Repo: "/w/second", Branch: "fleet/other", At: at(5 * h)},
		}, Scanned: scanned}},
		{name: "outside-sessions", in: inputs{Home: "/home/u/.fleet", Sessions: []recall.Session{
			outside("Plan the garden shed", "/w/shed", at(8*h), 10),
			outside("Plan the garden shed roof", "/w/shed", at(2*h), 6),
			outside("Plan the garden shed again", "/w/shed", at(9*h), 6),
			outside("hi", "/w/shed", at(h), 2),
			outside("Price the bike repair", "/w/bike", at(72*h), 12),
			outside("Price the car repair", "/w/car", at(72*h), 12),
			outside("Paused chat about boats", "/w/boat", at(72*h), 12),
			outside("# Fleet worker playbook\nYou are x", "/w/shed", at(h), 20),
			outside("<command>x</command>", "/w/shed", at(h), 20),
			outside("   ", "/w/shed", at(h), 20),
			outside("a an the", "/w/shed", at(h), 20),
			outside("Temp work here", "/tmp/x", at(h), 20),
			outside("Admiral home", "/home/u/.fleet/admiral", at(h), 20),
			outside("Too old chat", "/w/shed", at(20*24*h), 20),
		}}, st: &stored{Threads: map[string]*record{"s-boat-paused-chat-boats": {ID: "s-boat-paused-chat-boats"}}}},
		{name: "store", in: inputs{
			Agents: []agentRec{
				{Name: "letgo", Dir: "/w/lg", At: at(h)},
				{Name: "paused", Dir: "/w/p", At: at(3 * h)},
				{Name: "touched", Dir: "/w/t", At: at(h)},
				{Name: "uuid", Dir: "/w/u", At: at(h)},
			},
			Reports: []recall.Msg{rep("letgo", "progress: going\nnext: maybe later", h)},
			Timew:   []timew.Interval{{Start: mid.Add(h), End: mid.Add(3 * h), Tags: []string{"uuid"}}},
		}, st: &stored{
			Focus: "uuid",
			Threads: map[string]*record{
				"letgo":   {ID: "letgo", State: LetGo, Reason: "not needed", At: at(2 * h)},
				"paused":  {ID: "paused", State: Paused, Next: "pick up", At: at(2 * h)},
				"touched": {ID: "touched", State: Paused, Next: "stale park", At: at(5 * h)},
				"uuid":    {ID: "uuid", UUID: "u-1", At: at(h)},
				"shelf":   {ID: "shelf", State: Paused, Title: "on the shelf", Area: "proj", At: at(30 * 24 * h)},
				"gone":    {ID: "gone", State: LetGo, At: at(h)},
				"noat":    {ID: "noat", State: Paused, Title: "no time, no evidence"},
			},
			Ideas: []Idea{{ID: "i1", Text: "stored idea text", From: "admiral", First: at(10 * h), Last: at(10 * h), Seen: 1}},
		}, cfg: Config{QuietAfter: 2 * time.Hour}},
		{name: "done-rules", in: inputs{Agents: []agentRec{
			{Name: "merged", Repo: repo, Branch: "fleet/merged", At: at(h)},
			{Name: "liveidle", Live: true, Status: "idle", At: at(h)},
			{Name: "liveworking", Live: true, Status: "working", At: at(h)},
			{Name: "unscanned", Repo: "/w/unscanned", Branch: "fleet/unscanned", At: at(h)},
			{Name: "followup", Repo: repo, Branch: "fleet/followup", At: at(2 * h)},
			{Name: "followlive", Live: true, Status: "idle", At: at(2 * h)},
		}, Reports: []recall.Msg{
			rep("merged", "done: a", h), rep("liveidle", "done: b", h), rep("liveworking", "done: c", h),
			rep("unscanned", "done: d", h), rep("followup", "done: e\nnext: tell them", 2*h), rep("followlive", "done: f\nnext: wait", 2*h),
		}, Scanned: scanned}},
		{name: "aliases", in: inputs{Agents: []agentRec{
			{Name: "owner", Repo: repo, Branch: "fleet/owner", SessionID: "s1", Created: at(10 * h), At: at(9 * h)},
			{Name: "second", Repo: repo, Branch: "fleet/owner", Created: at(8 * h), At: at(7 * h)},
			{Name: "nobranchowner", Repo: repo, Branch: "fleet/ghost", Created: at(10 * h), At: at(9 * h)},
			{Name: "ghost2", Repo: repo, Branch: "fleet/ghost", Created: at(8 * h), At: at(7 * h)},
			{Name: "sess2", SessionID: "s1", Created: at(6 * h), At: at(5 * h)},
			{Name: "loopa", SessionID: "s7", Created: at(5 * h), At: at(4 * h)},
			{Name: "loopb", SessionID: "s7", Created: at(5 * h), At: at(4 * h)},
			{Name: "same", Repo: repo, Branch: "fleet/same", SessionID: "s5", Created: at(4 * h), At: at(3 * h)},
		}, Leads: map[string]string{"loopa": "loopb"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := renderView(derive(c.in, c.st, c.cfg, now))
			for range 20 {
				if again := renderView(derive(c.in, c.st, c.cfg, now)); again != got {
					t.Fatalf("derive is not deterministic:\n%s\nvs\n%s", got, again)
				}
			}
			path := filepath.Join("testdata", "derive", c.name+".golden")
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("derive changed (go test -update rewrites the golden):\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
