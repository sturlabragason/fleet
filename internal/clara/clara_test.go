package clara

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Main(m)) }

// testdata/board holds ticket files clara-ipm 9ed268c wrote, plus one whose
// id does not match its file name, and a hand-written card with a block list
// that depends on an archived done card.
func TestLoad(t *testing.T) {
	b, err := Load("testdata/board")
	if err != nil {
		t.Fatal(err)
	}
	if b.Key != "DEMO" || len(b.Cards) != 5 || len(b.Problems) != 1 {
		t.Fatalf("board = %s, %d cards, problems %v", b.Key, len(b.Cards), b.Problems)
	}
	got := map[string]Card{}
	var order []string
	for _, c := range b.Cards {
		got[c.ID] = c
		order = append(order, c.ID)
	}
	for _, tc := range []struct {
		id, status string
		ready      bool
	}{
		{"DEMO-1", "blocked", false}, // held, with a question
		{"DEMO-2", "todo", true},
		{"DEMO-3", "todo", false}, // waits on DEMO-2
		{"DEMO-4", "todo", false}, // an epic
		{"DEMO-7", "todo", true},  // its dependency is archived done
	} {
		if c := got[tc.id]; c.Status != tc.status || c.Ready != tc.ready {
			t.Errorf("%s: status %q ready %v, want %q %v", tc.id, c.Status, c.Ready, tc.status, tc.ready)
		}
	}
	if got["DEMO-1"].Question != "How long should a link live?" || got["DEMO-3"].DependsOn[0] != "DEMO-2" {
		t.Errorf("fields: %+v %+v", got["DEMO-1"], got["DEMO-3"])
	}
	if order[0] != "DEMO-1" || !got[order[1]].Ready || !got[order[2]].Ready {
		t.Errorf("order %v: want blocked first, then the ready card", order)
	}
	out := Render(b, false, 0)
	for _, want := range []string{"2 ready", "DEMO-2    READY", "? How long", "(after DEMO-2)", "DEMO-5.md: id DEMO-9", "claim <ID>"} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q:\n%s", want, out)
		}
	}
}

func TestLoadNoBoard(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil || !strings.Contains(err.Error(), "no Clara board") {
		t.Fatalf("err = %v", err)
	}
}

// Init on a repo that already has a board adds the rules and the AGENTS.md
// section once, keeps what AGENTS.md had, and runs no CLI.
func TestInitExistingBoard(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".clara"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".clara", "config.json"), []byte(`{"key":"X"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# Mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CLARA", "off")
	for range 2 {
		if _, err := Init(t.Context(), dir, InitOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	agents, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if !strings.HasPrefix(string(agents), "# Mine\n") || strings.Count(string(agents), "## Clara board") != 1 {
		t.Errorf("AGENTS.md:\n%s", agents)
	}
	if conv, _ := os.ReadFile(filepath.Join(dir, ".clara", "docs", "conventions.md")); string(conv) != Conventions {
		t.Error("conventions.md not written")
	}
}
