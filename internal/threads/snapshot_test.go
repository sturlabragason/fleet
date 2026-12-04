package threads

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/taskcli"
)

var now = time.Date(2026, 11, 14, 16, 0, 0, 0, time.UTC)

// quiet sets every companion off and swaps the cass seams for fakes.
func quiet(t *testing.T, sessions []recall.Session, serr error) {
	t.Helper()
	t.Setenv("FLEET_CONFIG", "/nonexistent")
	t.Setenv("FLEET_TIMEW", "off")
	t.Setenv("FLEET_TASK", "off")
	t.Setenv("FLEET_CASS", "off")
	os0, ot, sf, ph, ck := sessionsFn, openTaskw, searchFn, persist, clock
	clock = func() time.Time { return now }
	sessionsFn = func(context.Context, time.Time) ([]recall.Session, error) { return sessions, serr }
	openTaskw = func() (*taskcli.Client, error) {
		return nil, &companion.Error{Spec: taskcli.Spec, Err: companion.ErrOff}
	}
	searchFn = func(context.Context, string, recall.Opts) recall.Result { return recall.Result{} }
	t.Cleanup(func() { sessionsFn, openTaskw, searchFn, persist, clock = os0, ot, sf, ph, ck })
}

func run(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// repo makes a main checkout with fleet branches: docs-pass merged, the
// others unmerged, each tip at its date.
func repo(t *testing.T) string {
	t.Helper()
	r := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(r, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, r, nil, "init", "-q", "-b", "main")
	commit := func(msg, at string) {
		env := []string{"GIT_AUTHOR_DATE=" + at, "GIT_COMMITTER_DATE=" + at}
		run(t, r, env, "commit", "-q", "--allow-empty", "-m", msg)
	}
	commit("init", "2026-11-01T09:00:00Z")
	for _, b := range []struct{ name, at string }{
		{"docs-pass", "2026-11-13T11:00:00Z"}, {"branch-left", "2026-11-12T09:00:00Z"}, {"deck-edit", "2026-11-14T09:00:00Z"},
		{"api-fix", "2026-11-14T15:00:00Z"}, {"stray", "2026-11-13T12:00:00Z"}, {"old-stray", "2026-10-01T12:00:00Z"},
		{"gone-merged", "2026-11-13T12:00:00Z"},
	} {
		run(t, r, nil, "checkout", "-q", "-b", "fleet/"+b.name, "main")
		commit(b.name, b.at)
		run(t, r, nil, "checkout", "-q", "main")
		if b.name == "gone-merged" {
			// pushed, merged and deleted remotely, then main was rewritten
			run(t, r, nil, "config", "branch.fleet/gone-merged.remote", "origin")
			run(t, r, nil, "config", "branch.fleet/gone-merged.merge", "refs/heads/fleet/gone-merged")
			run(t, r, nil, "config", "remote.origin.url", "/nonexistent")
			run(t, r, nil, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
		}
		if b.name == "docs-pass" {
			run(t, r, nil, "merge", "-q", "--ff-only", "fleet/docs-pass")
		}
	}
	return r
}

// home copies testdata/fleethome into a temp dir with @REPO@ set to repo.
func home(t *testing.T, repo string) string {
	t.Helper()
	h := t.TempDir()
	err := filepath.Walk("testdata/fleethome", func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(h, strings.TrimPrefix(p, "testdata/fleethome/"))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, []byte(strings.ReplaceAll(string(b), "@REPO@", repo)), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func outside(title, dir string, at time.Time, msgs int) recall.Session {
	return recall.Session{At: at, Tool: "copilot", Dir: dir, Title: title, Path: "/s/" + strings.ReplaceAll(title, " ", "") + ".jsonl", Messages: msgs}
}

func TestSnapshotFixture(t *testing.T) {
	r := repo(t)
	ss := []recall.Session{
		outside("Plan the garden shed", "/w/shed", now.Add(-8*time.Hour), 10),
		outside("Plan the garden shed roof", "/w/shed", now.Add(-2*time.Hour), 6),
		outside("hi", "/w/shed", now.Add(-time.Hour), 2),
		outside("Price the bike repair", "/w/bike", now.Add(-72*time.Hour), 12), // one quiet chat
		outside("# Fleet worker playbook\nYou are x", "/w/shed", now.Add(-time.Hour), 20),
		{At: now.Add(-20 * time.Hour), Dir: r + ".wt/docs-pass", Title: "x", Path: "/s/docs.jsonl", Messages: 30, Agent: "docs-pass"},
	}
	h := home(t, r)
	ss = append(ss, outside("what is the status of all agents", filepath.Join(h, "supervisor"), now.Add(-time.Hour), 40))
	quiet(t, ss, nil)
	v, err := snapshot(context.Background(), h, now, Config{}, openStore(h), false)
	if err != nil {
		t.Fatal(err)
	}
	if v.Store != "file" || len(v.Notes) != 0 {
		t.Errorf("store %q notes %v", v.Store, v.Notes)
	}
	want := map[string]struct {
		state                State
		next, resume, branch string
	}{
		"deck-edit":               {Paused, "slides 4-6", "fleet wake deck-edit", "fleet/deck-edit"},
		"api-fix":                 {Active, "", "", "fleet/api-fix"},
		"docs-pass":               {Done, "", "", "fleet/docs-pass"},
		"branch-left":             {Quiet, "", "fleet spawn branch-left copilot " + r + ".wt/branch-left", "fleet/branch-left"},
		"colour-pick":             {Quiet, "the user picks a colour", "", ""},
		"old-idea":                {Done, "", "", ""},
		"let-me-go":               {LetGo, "", "", ""},
		"stray":                   {Quiet, "", "", "fleet/stray"},
		"s-shed-plan-garden-shed": {Active, "", "fleet adopt Planthegardenshedroof", ""},
	}
	got := map[string]Thread{}
	for _, th := range v.Threads {
		got[th.ID] = th
	}
	for id, w := range want {
		th, ok := got[id]
		if !ok {
			t.Errorf("%s: missing", id)
			continue
		}
		if th.State != w.state || th.Next != w.next || th.Resume != w.resume || th.Branch != w.branch {
			t.Errorf("%s: state %q next %q resume %q branch %q", id, th.State, th.Next, th.Resume, th.Branch)
		}
	}
	if len(got) != len(want) {
		var ids []string
		for id := range got {
			ids = append(ids, id)
		}
		t.Errorf("threads: %v", ids)
	}
	if th := got["api-fix"]; th.Title != "Fix the API timeout" || th.Live != "api-fix" || th.Area != "proj" {
		t.Errorf("api-fix: %+v", th)
	}
	if th := got["docs-pass"]; th.Title != "Rewrite the install docs" || th.Stopped != "Install docs rewritten and merged" {
		t.Errorf("docs-pass: %q / %q", th.Title, th.Stopped)
	}
	if th := got["let-me-go"]; th.Reason != "the vendor ships one" {
		t.Errorf("let go reason: %q", th.Reason)
	}
	if th := got["s-shed-plan-garden-shed"]; th.Title != "Plan the garden shed roof" || th.Area != "shed" || len(th.Evidence) != 2 {
		t.Errorf("outside: %+v", th)
	}
	if v.Active != 2 || v.Quiet != 3 || v.Paused != 1 {
		t.Errorf("counts: %d active %d quiet %d paused", v.Active, v.Quiet, v.Paused)
	}
	for i, th := range v.Threads {
		if i > 0 && th.State.Open() && !v.Threads[i-1].State.Open() {
			t.Errorf("open thread %s after a closed one", th.ID)
		}
	}
	// old-idea closed with a next: and let-me-go was let go with the same
	// words: one idea, seen twice.
	if len(v.Ideas) != 1 || v.Ideas[0].Seen != 2 || !strings.EqualFold(strings.TrimSuffix(v.Ideas[0].Text, "."), "add an architecture diagram") {
		t.Errorf("ideas: %+v", v.Ideas)
	}
	lo := v.LeftOff(3)
	if len(lo) != 3 || lo[0].ID != "s-shed-plan-garden-shed" {
		t.Errorf("left off: %v", ids(lo))
	}
	for _, th := range lo {
		if th.ID == "api-fix" {
			t.Errorf("left off holds a working agent")
		}
	}
	if q := v.QuietOnes(5); len(q) != 3 || q[0].ID != "colour-pick" {
		t.Errorf("quiet: %v", ids(q))
	}
	if th, ok := v.Find("export button"); !ok || th.ID != "branch-left" {
		t.Errorf("find by title: %v %v", th.ID, ok)
	}
	if th, ok := v.Find("fleet/stray"); !ok || th.ID != "stray" {
		t.Errorf("find by branch: %v", th.ID)
	}
}

func ids(ts []Thread) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

func TestSnapshotSourcesMissing(t *testing.T) {
	cases := []struct {
		name     string
		serr     error
		board    string
		wantNote string
		wantErr  bool
	}{
		{"cass missing", recall.ErrNoCass, "", "sessions: cass is not installed", false},
		{"cass fails", errors.New("cass sessions: index locked"), "", "sessions: cass sessions: index locked", false},
		{"fresh fleet without cass", recall.ErrNoCass, "-", "sessions: cass is not installed", false},
		{"broken board", errors.New("cass down"), "{broken", "board:", false},
		{"nothing readable", errors.New("cass down"), "nohome", "reports:", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			quiet(t, nil, c.serr)
			h := t.TempDir()
			switch c.board {
			case "-":
			case "nohome":
				h = filepath.Join(h, "missing")
			case "":
				os.MkdirAll(filepath.Join(h, "mail", "a"), 0o755)
				os.WriteFile(filepath.Join(h, "mail", "a", "inbox.jsonl"), []byte(`{"id":"1","from":"x","kind":"report","text":"progress: y","t":"2026-11-14T10:00:00Z"}`+"\n"), 0o644)
			default:
				os.WriteFile(filepath.Join(h, "board.json"), []byte(c.board), 0o644)
			}
			v, err := snapshot(context.Background(), h, now, Config{}, openStore(h), false)
			if (err != nil) != c.wantErr {
				t.Fatalf("err: %v", err)
			}
			if !strings.Contains(strings.Join(v.Notes, "\n")+errString(err), c.wantNote) {
				t.Errorf("notes %v err %v, want %q", v.Notes, err, c.wantNote)
			}
		})
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestSnapshotTimeout(t *testing.T) {
	quiet(t, nil, nil)
	old := sourceTimeout
	sourceTimeout = 20 * time.Millisecond
	t.Cleanup(func() { sourceTimeout = old })
	block := make(chan struct{})
	defer close(block)
	sessionsFn = func(context.Context, time.Time) ([]recall.Session, error) { <-block; return nil, nil }
	h := home(t, "/nonexistent/proj")
	v, err := snapshot(context.Background(), h, now, Config{}, openStore(h), false)
	if err != nil || !strings.Contains(strings.Join(v.Notes, "\n"), "sessions: no answer") {
		t.Errorf("notes %v err %v", v.Notes, err)
	}
}

func TestUnpushed(t *testing.T) {
	ctx := t.Context()
	bare := filepath.Join(t.TempDir(), "origin.git")
	run(t, ".", nil, "init", "-q", "--bare", "-b", "main", bare)
	r := filepath.Join(t.TempDir(), "proj")
	run(t, ".", nil, "clone", "-q", bare, r)
	run(t, r, nil, "commit", "-q", "--allow-empty", "-m", "one")
	run(t, r, nil, "push", "-q", "-u", "origin", "main")
	if _, ok := unpushed(ctx, r, "main"); ok {
		t.Error("in step with origin, still unpushed")
	}
	run(t, r, nil, "commit", "-q", "--allow-empty", "-m", "two")
	if b, ok := unpushed(ctx, r, "main"); !ok || b.Ahead != 1 || b.Branch != "main" {
		t.Errorf("one ahead: %+v %v", b, ok)
	}
	local := filepath.Join(t.TempDir(), "local")
	run(t, ".", nil, "init", "-q", "-b", "main", local)
	run(t, local, nil, "commit", "-q", "--allow-empty", "-m", "one")
	if _, ok := unpushed(ctx, local, "main"); ok {
		t.Error("no upstream counts as unpushed")
	}
}
