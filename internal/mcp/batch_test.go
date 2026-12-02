package mcp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/tmux"
)

func batchServer(t *testing.T) *Server {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "no-config.toml"))
	t.Setenv("FLEET_CASS", "off") // fleet_recall in a batch must not search the real sessions
	f, err := fleet.New(&tmux.Client{Socket: "fleet-test-unused", Config: "/dev/null"}, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	return New(f, nil)
}

func TestBatch(t *testing.T) {
	s := batchServer(t)
	for _, c := range []struct {
		name, args string
		want       []string // substrings of the reply, in order
		err        string
	}{
		{"reads in order", `{"ops":[{"tool":"fleet_access"},{"tool":"fleet_changes","args":{"limit":2}}]}`,
			[]string{"## fleet_access\n", "\n\n## fleet_changes\n"}, ""},
		{"error does not stop the rest", `{"ops":[{"tool":"fleet_info","args":{}},{"tool":"fleet_access"}]}`,
			[]string{"## fleet_info (error)\n", "## fleet_access\n"}, ""},
		{"writes refused per op", `{"ops":[{"tool":"fleet_note","args":{"text":"x"}},{"tool":"fleet_close","args":{"name":"a","confirmed":true}},{"tool":"fleet_batch","args":{"ops":[]}}]}`,
			[]string{"## fleet_note (error)\nnot read-only: call fleet_note on its own", "not read-only: call fleet_close on its own", "not read-only: call fleet_batch on its own"}, ""},
		{"write actions refused", `{"ops":[{"tool":"fleet_route","args":{"action":"rm","name":"x"}},{"tool":"fleet_team","args":{"action":"close","team":"t"}},{"tool":"fleet_adr"},{"tool":"fleet_worktrees","args":{"dir":"/tmp","prune":true}}]}`,
			[]string{"call fleet_route on its own", "call fleet_team on its own", "call fleet_adr on its own", "call fleet_worktrees on its own"}, ""},
		{"read actions allowed", `{"ops":[{"tool":"fleet_route","args":{"action":"list"}},{"tool":"fleet_team","args":{"action":"list"}}]}`,
			[]string{"## fleet_route\n", "## fleet_team\n"}, ""},
		{"unknown tool per op", `{"ops":[{"tool":"fleet_query"}]}`, []string{"## fleet_query"}, ""},
		{"empty", `{"ops":[]}`, nil, "ops is required"},
		{"too many", `{"ops":[` + strings.Repeat(`{"tool":"fleet_access"},`, 10) + `{"tool":"fleet_access"}]}`, nil, "at most 10 ops"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := s.call("fleet_batch", json.RawMessage(c.args))
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			rest := out
			for _, w := range c.want {
				i := strings.Index(rest, w)
				if i < 0 {
					t.Fatalf("missing %q in order in:\n%s", w, out)
				}
				rest = rest[i+len(w):]
			}
		})
	}
	if strings.Contains(mustBatch(t, s, `{"ops":[{"tool":"fleet_note","args":{"text":"x"}}]}`), "noted") {
		t.Error("fleet_note ran inside a batch")
	}
}

// An unknown admiral refuses identity-bound reads inside a batch too.
func TestBatchKeepsIdentityGate(t *testing.T) {
	s := batchServer(t)
	s.Admiral = Unknown
	out := mustBatch(t, s, `{"ops":[{"tool":"fleet_reports"},{"tool":"fleet_access"}]}`)
	if !strings.Contains(out, "## fleet_reports (error)\nadmiral identity unknown") || !strings.Contains(out, "## fleet_access\n") {
		t.Errorf("identity gate:\n%s", out)
	}
}

// TestBatchSizes logs calls and reply bytes for the two ADR-239 jobs, done
// as separate calls through the full tools/call path and as one fleet_batch.
func TestBatchSizes(t *testing.T) {
	s := batchServer(t)
	jobs := map[string][]map[string]any{
		"orient":         {{"tool": "fleet_brief"}, {"tool": "fleet_recall", "args": map[string]any{"query": "batch"}}, {"tool": "fleet_reports"}, {"tool": "fleet_status"}},
		"status+reports": {{"tool": "fleet_status"}, {"tool": "fleet_reports"}},
	}
	for name, ops := range jobs {
		sep := 0
		for _, op := range ops {
			a, _ := op["args"].(map[string]any)
			out, _ := callText(t, s, op["tool"].(string), a)
			sep += len(out)
		}
		out, isErr := callText(t, s, "fleet_batch", map[string]any{"ops": ops})
		if isErr {
			t.Fatalf("%s: %s", name, out)
		}
		t.Logf("%s: %d calls %d bytes; fleet_batch 1 call %d bytes", name, len(ops), sep, len(out))
	}
}

func mustBatch(t *testing.T, s *Server, args string) string {
	t.Helper()
	out, err := s.call("fleet_batch", json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	return out
}
