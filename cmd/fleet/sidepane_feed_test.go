package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sturlabragason/fleet/internal/board"
)

func TestNamedAgentsAndLocalFiles(t *testing.T) {
	b := &board.Board{Agents: map[string]*board.Agent{"a1": {}, "sprint-dailies": {}, "x": {}}}
	body := "sprint-dailies is done; a1 merged (see a1). a10 and xy are no agents, nor is sprint-dailies-2."
	if got, want := namedAgents(b, body, []string{"a1"}), []string{"sprint-dailies"}; !slices.Equal(got, want) {
		t.Errorf("namedAgents = %q, want %q", got, want)
	}
	dir := t.TempDir()
	f := filepath.Join(dir, "result.md")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := localFiles([]string{f, filepath.Join(dir, "gone.md"), dir}); !slices.Equal(got, []string{f}) {
		t.Errorf("localFiles = %q, want only the file that exists", got)
	}
}
