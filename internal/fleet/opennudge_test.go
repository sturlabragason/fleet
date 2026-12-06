package fleet

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// openNudgeText nudges only with open items, at most MaxOpenNudges times per
// task, and starts counting again for a new task (ADR-300).
func TestOpenNudgeTextCapsPerTask(t *testing.T) {
	open := todolist.Parse("- [x] read\n- [ ] build\n  - [ ] test\n")
	task1 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := &board.Agent{Name: "a1", TaskAt: task1}
	tests := []struct {
		name string
		open todolist.List
		task time.Time
		want string
	}{
		{"nothing open", nil, task1, ""},
		{"first", open.Open(), task1, "[fleet] Open items: build; test. Continue, or report blocked."},
		{"second", open.Open(), task1, "build; test"},
		{"third", open.Open(), task1, "build; test"},
		{"capped", open.Open(), task1, ""},
		{"new task", open.Open(), task1.Add(time.Hour), "build; test"},
	}
	for _, tc := range tests {
		a.TaskAt = tc.task
		got := openNudgeText(a, tc.open)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if a.OpenNudges != 1 {
		t.Errorf("count after a new task: %d, want 1", a.OpenNudges)
	}
}

// An agent that goes idle with no report and open todo items gets them sent
// back MaxOpenNudges times; only then is its owner told (ADR-300).
func TestRefreshNudgesOpenItemsThenTellsOwner(t *testing.T) {
	old := board.NoReportAfter
	board.NoReportAfter = 0
	t.Cleanup(func() { board.NoReportAfter = old })

	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	os.WriteFile(cfg, []byte("[defaults]\nplaybook = false\nworktree = false\n"), 0o644)
	t.Setenv("FLEET_CONFIG", cfg)
	os.WriteFile(filepath.Join(home, "tools.toml"), []byte(`[quiet]
command = "sh"
args = ["-c", "printf '> \n'; sleep 600"]
patterns = "fake"
`), 0o644)
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	f, err := New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	f.DrainQueue, f.Housekeeping = true, true
	f.SupPane = func() AdmiralView { return AdmiralView{} }
	if _, err := f.Spawn("a1", "quiet", home, ""); err != nil {
		t.Fatal(err)
	}
	if err := todolist.Seed(f.TodoPath("a1"), "a1", "ship it"); err != nil {
		t.Fatal(err)
	}
	f.notePrompt("a1")

	notes := func() int {
		n := 0
		for _, m := range f.Mail().Peek(mail.Admiral) {
			if strings.Contains(m.Text, "no report:") {
				n++
			}
		}
		return n
	}
	deadline := time.Now().Add(15 * time.Second)
	for notes() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("owner never told: %+v", f.Store.Load().Agents["a1"])
		}
		f.Refresh()
		time.Sleep(50 * time.Millisecond)
	}
	if n := f.Store.Load().Agents["a1"].OpenNudges; n != MaxOpenNudges {
		t.Errorf("nudges before the owner was told: %d, want %d", n, MaxOpenNudges)
	}
	screen, _ := f.Peek("a1", 50)
	if got := strings.Count(screen, "Open items: ship it."); got != MaxOpenNudges {
		t.Errorf("pane shows %d nudges, want %d:\n%s", got, MaxOpenNudges, screen)
	}
}
