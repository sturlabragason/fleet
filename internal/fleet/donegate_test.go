package fleet

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/runs"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// gateFleet is mailFleet with one more agent, "w", alone in a fresh repo
// with a spawn baseline, the given effort and may, and Tell recorded.
func gateFleet(t *testing.T, effort string, may ...string) (f *Fleet, dir string, told *[]string, pasted *[]string) {
	t.Helper()
	f, pasted = mailFleet(t)
	fakeAdm(f, pasted, new(true))
	f.CloseLater = func(string) error { return nil }
	var tl []string
	f.Tell = func(name, text string) error { tl = append(tl, name+": "+text); return nil }
	dir = repo(t)
	if _, err := f.Spawn("w", "cat", dir, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Store.Update(func(b *board.Board) error {
		a := b.Agents["w"]
		a.Dir, a.Effort, a.Worktree, a.Baseline = dir, effort, nil, Baseline(dir)
		if len(may) > 0 {
			a.Card = &board.Card{May: may, Result: "result.md"}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return f, dir, &tl, pasted
}

func lastReport(t *testing.T, f *Fleet) string {
	t.Helper()
	ms := f.Mail().Peek(mail.Admiral)
	if len(ms) == 0 {
		return ""
	}
	return ms[len(ms)-1].Text
}

// ADR-160: a done with the agent's own work left behind goes back to the
// agent, twice at most, then to the admiral as blocked.
func TestDoneGateBouncesLeftWorkThenEscalates(t *testing.T) {
	f, dir, told, pasted := gateFleet(t, "pro")
	os.WriteFile(filepath.Join(dir, "g"), []byte("mine"), 0o644)
	for i := 1; i <= MaxDoneBounces; i++ {
		note, err := f.Report("w", "done", "shipped")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(note, "uncommitted changes by the agent: g") || !strings.Contains(note, "fleet merge") {
			t.Fatalf("bounce %d note: %q", i, note)
		}
		if len(*told) != i || !strings.HasPrefix((*told)[i-1], "w: ") {
			t.Fatalf("bounce %d told: %q", i, *told)
		}
		if r := f.Store.Load().Agents["w"].Report; r.State != "progress" {
			t.Fatalf("bounce %d board state %q", i, r.State)
		}
		if len(*pasted) != 0 {
			t.Fatalf("admiral woken by a bounce: %q", *pasted)
		}
	}
	if _, err := f.Report("w", "done", "shipped"); err != nil {
		t.Fatal(err)
	}
	if got := lastReport(t, f); !strings.HasPrefix(got, "blocked: ") || !strings.Contains(got, "uncommitted changes by the agent: g") {
		t.Fatalf("escalation: %q", got)
	}
	if len(*told) != MaxDoneBounces || len(*pasted) != 1 {
		t.Fatalf("after escalation told %d pasted %q", len(*told), *pasted)
	}
}

func TestDoneGatePassesCleanSupersededAndShared(t *testing.T) {
	// Committed and merged: done as usual.
	f, dir, told, _ := gateFleet(t, "pro")
	os.WriteFile(filepath.Join(dir, "g"), []byte("mine"), 0o644)
	git(t, dir, "add", "g")
	git(t, dir, "commit", "-q", "-m", "g")
	if _, err := f.Report("w", "done", "shipped"); err != nil || len(*told) != 0 || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("clean: err %v told %q report %q", err, *told, lastReport(t, f))
	}

	// Superseded: passes the gate, the admiral sees the left work.
	f, dir, told, _ = gateFleet(t, "pro")
	os.WriteFile(filepath.Join(dir, "g"), []byte("mine"), 0o644)
	if _, err := f.Report("w", "done", "superseded by d2-legend"); err != nil || len(*told) != 0 || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("superseded: err %v told %q", err, *told)
	}

	// A checkout shared with another agent: fleet can't tell whose files.
	f, dir, told, _ = gateFleet(t, "light")
	if _, err := f.Spawn("x", "cat", dir, ""); err != nil {
		t.Fatal(err)
	}
	f.Store.Update(func(b *board.Board) error { b.Agents["x"].Dir, b.Agents["x"].Worktree = dir, nil; return nil })
	os.WriteFile(filepath.Join(dir, "g"), []byte("whose"), 0o644)
	if _, err := f.Report("w", "done", "reviewed"); err != nil || len(*told) != 0 || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("shared: err %v told %q", err, *told)
	}
}

// A standard agent without merge-local commits but can't merge: its done is
// filed as done, awaiting merge by its reader (ADR-351), the reader is
// woken, no bounce asks it to merge and the agent stays open.
func TestDoneGateUnmergedWithoutMergeRightAwaitsMerge(t *testing.T) {
	for _, tc := range []struct {
		name, effort string
		may          []string
		bounce       bool
	}{
		{"standard", "standard", nil, false},
		{"standard with merge-local", "standard", []string{"merge-local"}, true},
		{"pro", "pro", nil, true},
		{"review-only pro", "pro", []string{ReviewOnly}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, dir, told, pasted := gateFleet(t, tc.effort, tc.may...)
			closed := false
			f.CloseLater = func(string) error { closed = true; return nil }
			cfg := filepath.Join(t.TempDir(), "config.toml")
			os.WriteFile(cfg, []byte("[defaults]\nauto_close_done = true\n"), 0o644)
			t.Setenv("FLEET_CONFIG", cfg)
			pr, err := prefs.Load()
			if err != nil {
				t.Fatal(err)
			}
			f.Prefs = pr
			git(t, dir, "checkout", "-q", "-b", "feat")
			os.WriteFile(filepath.Join(dir, "g"), []byte("mine"), 0o644)
			git(t, dir, "add", "g")
			git(t, dir, "commit", "-q", "-m", "g")
			if _, err := f.Report("w", "done", "shipped"); err != nil {
				t.Fatal(err)
			}
			if bounced := len(*told) == 1; bounced != tc.bounce {
				t.Fatalf("bounced %v, want %v (%q)", bounced, tc.bounce, *told)
			}
			if slices.Contains(tc.may, ReviewOnly) {
				if got := lastReport(t, f); !strings.HasPrefix(got, "done: ") {
					t.Fatalf("review-only done: %q", got)
				}
				return
			}
			if !tc.bounce {
				got := lastReport(t, f)
				if !strings.HasPrefix(got, "done: "+AwaitingMerge+": ") || !strings.Contains(got, "not merged into main") || !strings.HasSuffix(got, "shipped") {
					t.Fatalf("awaiting merge: %q", got)
				}
				if st := f.Store.Load().Agents["w"].Report.State; st != "done" || len(*pasted) != 1 || closed {
					t.Fatalf("state %q pasted %q closed %v", st, *pasted, closed)
				}
			}
		})
	}
}

// ADR-187: a clean done after a refusal keeps the run's lifetime refusals,
// by reason, on its run record.
func TestDoneGateRefusalsReachRunRecord(t *testing.T) {
	f, dir, _, _ := gateFleet(t, "pro")
	os.WriteFile(filepath.Join(dir, "g"), []byte("mine"), 0o644)
	if _, err := f.Report("w", "done", "shipped"); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "g")
	git(t, dir, "commit", "-q", "-m", "g")
	if _, err := f.Report("w", "done", "shipped\nretro: slow build"); err != nil {
		t.Fatal(err)
	}
	created := f.Store.Load().Agents["w"].Created
	if err := f.Close("w"); err != nil {
		t.Fatal(err)
	}
	rs, err := runs.Read(f.Home, created)
	if err != nil || len(rs) != 1 {
		t.Fatalf("runs %+v err %v", rs, err)
	}
	r := rs[0]
	if r.DoneBounces != 1 || r.DoneRefusals["uncommitted"] != 1 || !r.HasRetro || r.Exit != "closed" {
		t.Fatalf("record %+v", r)
	}
}

// ADR-190: a review-only spawn that gets no worktree is refused, never run
// in the dir itself.
func TestSpawnReviewOnlyNeedsWorktree(t *testing.T) {
	f, _ := mailFleet(t)
	yes := true
	_, err := f.SpawnWith(SpawnOpts{Worktree: &yes, Card: &board.Card{May: []string{ReviewOnly}}}, "burn-x", "cat", t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "review-only") {
		t.Fatalf("want review-only refusal, got %v", err)
	}
	if _, ok := f.Store.Load().Agents["burn-x"]; ok {
		t.Fatal("refused spawn left a board entry")
	}
}

// ADR-282: a code change on the agent's branch with no code-map read since
// spawn goes back once, naming the changed files; a read on record, a
// docs-only change or no graph lets the done through, and the second done,
// once merged, passes.
func TestDoneGateCodeMapRead(t *testing.T) {
	for _, tc := range []struct {
		name, file  string
		graph, read bool
		bounce      bool
	}{
		{"code, no read", "main.go", true, false, true},
		{"code, read", "main.go", true, true, false},
		{"docs only", "notes.md", true, false, false},
		{"no graph", "main.go", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, dir, told, _ := gateFleet(t, "pro")
			if tc.graph {
				root, _ := graph.Root(dir)
				out := graph.Dir(f.Home, root)
				os.MkdirAll(out, 0o755)
				os.WriteFile(filepath.Join(out, "graph.json"), nil, 0o644)
				b, _ := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
				head := strings.TrimSpace(string(b))
				os.WriteFile(filepath.Join(out, "fleet-graph.json"), []byte(`{"root":"`+root+`","commit":"`+head+`","schema_version":1}`), 0o644)
			}
			if tc.read {
				t.Setenv(sysx.OwnerEnv, OwnerTag(f.Home, "w"))
				graph.Record(f.Home, "recall", false, 1)
			}
			git(t, dir, "checkout", "-q", "-b", "work")
			os.WriteFile(filepath.Join(dir, tc.file), []byte("package x"), 0o644)
			git(t, dir, "add", tc.file)
			git(t, dir, "commit", "-q", "-m", "x")
			note, err := f.Report("w", "done", "shipped")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(note, "code map"); got != tc.bounce {
				t.Fatalf("code-map refusal = %v, want %v: %q", got, tc.bounce, note)
			}
			if !tc.bounce {
				return
			}
			if a := f.Store.Load().Agents["w"]; !strings.Contains(note, "fleet recall "+tc.file) || len(*told) != 1 || a.DoneBounces != 0 || !a.MapNudged {
				t.Fatalf("reply %q told %q bounces %d nudged %v", note, *told, a.DoneBounces, a.MapNudged)
			}
			git(t, dir, "checkout", "-q", "main")
			git(t, dir, "merge", "-q", "--ff-only", "work")
			if note, _ := f.Report("w", "done", "shipped"); Refused(note) || !strings.HasPrefix(lastReport(t, f), "done: ") {
				t.Fatalf("second done: %q / %q", note, lastReport(t, f))
			}
			if f.Store.Load().Agents["w"].MapNudged {
				t.Fatal("nudge not reset by the done that passed")
			}
		})
	}
}

// ADR-283: a spawn seeds the agent's todo list with its goal, and a done
// is refused while any box on it is open, then passes once all are ticked;
// the seeded goal itself is ticked by the done (#65).
func TestDoneGateRefusesOpenTodoList(t *testing.T) {
	f, dir, told, _ := gateFleet(t, "pro")
	// cat never looks ready: without a short ready_timeout the prompt waits 15s.
	os.WriteFile(os.Getenv("FLEET_CONFIG"), []byte("[defaults]\nready_timeout = \"100ms\"\n"), 0o600)
	pr, err := prefs.Load()
	if err != nil {
		t.Fatal(err)
	}
	f.Prefs = pr
	if _, err := f.Spawn("y", "cat", dir, "build the thing\nmore"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(f.TodoPath("y")); err != nil || !strings.Contains(string(b), "- [ ] build the thing\n") {
		t.Fatalf("seeded list %q err %v", b, err)
	}
	path := f.TodoPath("w")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("- [x] plan\n  - [ ] edit the gate\n"), 0o600)
	note, err := f.Report("w", "done", "shipped")
	if err != nil {
		t.Fatal(err)
	}
	if !Refused(note) || !strings.Contains(note, "- [ ] edit the gate") || len(*told) != 1 {
		t.Fatalf("open list: note %q told %q", note, *told)
	}
	if r := f.Store.Load().Agents["w"].Report; r.State != "progress" {
		t.Fatalf("board state %q", r.State)
	}
	if _, err := f.Report("w", "done", "stopped\nqueue: stop"); err != nil || len(*told) != 1 {
		t.Fatalf("queue: exception refused: err %v told %q", err, *told)
	}
	os.WriteFile(path, []byte("- [x] plan\n  - [x] edit the gate\n"), 0o600)
	if _, err := f.Report("w", "done", "shipped"); err != nil || len(*told) != 1 || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("ticked: err %v told %q report %q", err, *told, lastReport(t, f))
	}
	// #65: the done ticks the seeded goal itself; only the goal open is no bounce.
	f.Store.Update(func(b *board.Board) error { b.Agents["w"].Goal = "the goal\nmore"; return nil })
	os.WriteFile(path, []byte("- [ ] the goal\n  - [x] edit the gate\n"), 0o600)
	if _, err := f.Report("w", "done", "shipped"); err != nil || len(*told) != 1 || !strings.HasPrefix(lastReport(t, f), "done: ") {
		t.Fatalf("seed open: err %v told %q report %q", err, *told, lastReport(t, f))
	}
}

// tickTodo marks every box on name's todo list done, as an agent does before
// it reports done (ADR-283).
func tickTodo(t *testing.T, f *Fleet, name string) {
	t.Helper()
	if err := os.WriteFile(f.TodoPath(name), []byte("- [x] done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
