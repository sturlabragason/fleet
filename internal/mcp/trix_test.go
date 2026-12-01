package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fleet_query select=tricks ranks the configured catalog (ADR-240).
func TestQueryTricks(t *testing.T) {
	f := mailHome(t)
	dir := filepath.Join(t.TempDir(), "MixedCase")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pb := filepath.Join(dir, "PLAY.md")
	md := "## Retry flaky tests\n\nCI flakes on timing.\n\nRerun once.\n\n" +
		"## Cache builds\n\nSlow builds.\n\nCache them.\n\n## Cache go builds\n\nSlow builds. Run go test and go vet.\n\nCache them.\n"
	cfg := filepath.Join(dir, "config.toml")
	toml := "[trix]\nplaybooks = [\"" + pb + "\"]\nskills = [\"" + filepath.Join(dir, "none") + "\"]\n"
	for p, s := range map[string]string{pb: md, cfg: toml, filepath.Join(dir, "go.mod"): "module x\n"} {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FLEET_CONFIG", cfg)
	s := New(f, nil)
	out := queryOf(t, s, map[string]any{"select": "tricks", "where": "retry flaky ci"})
	if !strings.HasPrefix(out, "tricks:\n1. Retry flaky tests  [playbook-play-retry-flaky-tests]") || strings.Contains(out, "Cache") {
		t.Errorf("tricks query:\n%s", out)
	}
	// The repo's go.mod ranks the Go-tagged entry first; the path keeps its case.
	for where, first := range map[string]string{"slow builds": "1. Cache builds  [", "slow builds repo=" + dir: "1. Cache go builds  ["} {
		if out := queryOf(t, s, map[string]any{"select": "tricks", "where": where}); !strings.Contains(out, first) {
			t.Errorf("%q:\n%s", where, out)
		}
	}
	if out := queryOf(t, s, map[string]any{"select": "tricks"}); !strings.Contains(out, "give the task's words") {
		t.Errorf("no words: %q", out)
	}
}
