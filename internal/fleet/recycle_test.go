package fleet

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/spend"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tools"
)

// An agent past recycle_compactions gets one hint to its owner, never a
// second; one below every threshold gets none (ADR-71).
func TestRecycleTellsOwnerOnce(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	os.WriteFile(cfg, []byte("[defaults]\nrecycle_compactions = 2\nrecycle_aic = 0\n"), 0o644)
	t.Setenv("FLEET_CONFIG", cfg)
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	f, err := New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(home, "sessions")
	src, err := os.ReadFile("../spend/testdata/copilot-compaction.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// "big" refilled to 150k of the 162k it compacted at; "fresh" has just
	// compacted to 18k and is no dearer than a fresh agent (ADR-284).
	refill := `{"type": "session.usage_record", "data": {"usage": {"model": "claude-opus-5", "inputTokens": 150000, "outputTokens": 100, "cacheReadTokens": 140000, "maxPromptTokens": 200000, "copilotUsage": {"totalNanoAiu": 1000000000.0}}}, "id": "r9"}` + "\n"
	bodies := map[string][]byte{
		"big":   append(slices.Clone(src), refill...),
		"fresh": src,
		"small": src[:strings.Index(string(src), "session.compaction_complete")],
	}
	for id, body := range bodies {
		os.MkdirAll(filepath.Join(sessions, id), 0o755)
		os.WriteFile(filepath.Join(sessions, id, "events.jsonl"), body, 0o644)
	}
	f.Profiles["cp"] = tools.Profile{Name: "cp", Patterns: "copilot", SubagentLog: filepath.Join(sessions, "{id}", "events.jsonl")}
	f.Store.Update(func(b *board.Board) error {
		b.Agents["a1"] = &board.Agent{Name: "a1", Profile: "cp", SessionID: "big"}
		b.Agents["a2"] = &board.Agent{Name: "a2", Profile: "cp", SessionID: "small"}
		b.Agents["a3"] = &board.Agent{Name: "a3", Profile: "cp", SessionID: "fresh"}
		return nil
	})
	hints := func() (n int, text string) {
		for _, m := range f.Mail().Peek(mail.Admiral) {
			if strings.Contains(m.Text, "recycle:") {
				n++
				text = m.Text
			}
		}
		return n, text
	}
	scan := func() {
		var as []board.Agent
		for _, a := range f.Store.Load().Agents {
			if a.RecycleTold.IsZero() {
				as = append(as, *a)
			}
		}
		f.recycleScan(as, time.Now())
	}
	scan()
	n, text := hints()
	if n != 1 || !strings.Contains(text, "a1 has compacted 2 times") || !strings.Contains(text, "result.md") || strings.Contains(text, "⟲") {
		t.Fatalf("hints %d: %q", n, text)
	}
	if f.Store.Load().Agents["a1"].RecycleTold.IsZero() {
		t.Fatal("a1 not marked told")
	}
	b, _ := os.ReadFile(f.wakePath(mail.Admiral))
	if !strings.Contains(string(b), "hand over to a fresh agent") {
		t.Errorf("wake line: %q", b)
	}
	scan()
	if n, _ := hints(); n != 1 {
		t.Fatalf("told %d times, want once", n)
	}
}

// A compaction counts once the context refilled, the window is half full and
// the tool did not compact at fleet's --autocompact cap; a working agent
// waits for its next idle (ADR-284, ADR-285).
func TestRecycleCounts(t *testing.T) {
	t.Parallel()
	claude := tools.Profile{ContextArgs: map[string][]string{"light": {"--effort", "low", "--autocompact", "250000"}, "pro": {"--autocompact=250000"}}}
	limit := autocompactAt(claude)
	if limit != 250_000 || autocompactAt(tools.Profile{}) != 0 {
		t.Fatalf("autocompactAt = %d", limit)
	}
	for _, c := range []struct {
		name  string
		sp    spend.Spend
		limit int64
		want  int
	}{
		{"unknown sizes", spend.Spend{Compactions: 1}, 0, 1},
		{"just compacted", spend.Spend{Compactions: 1, Prompt: 23_000, CompactedAt: 222_000}, limit, 0},
		// A live false wake: compacted at 222k under the 250k cap on a
		// 1M window, refilled to 191k.
		{"refilled at the autocompact cap", spend.Spend{Compactions: 1, Prompt: 191_000, CompactedAt: 222_000}, limit, 0},
		{"refilled, compacted at a smaller window", spend.Spend{Compactions: 1, Prompt: 150_000, CompactedAt: 167_000}, limit, 1},
		{"refilled but window under half", spend.Spend{Compactions: 1, Prompt: 150_000, CompactedAt: 162_000, Context: 30}, 0, 0},
		{"refilled and full", spend.Spend{Compactions: 2, Prompt: 150_000, CompactedAt: 162_000, Context: 75}, 0, 2},
	} {
		if got := recycleCompactions(c.sp, c.limit); got != c.want {
			t.Errorf("%s: recycleCompactions = %d, want %d", c.name, got, c.want)
		}
	}
	for _, c := range []struct {
		a    board.Agent
		want bool
	}{
		{board.Agent{SessionID: "s", Status: "idle"}, true},
		{board.Agent{SessionID: "s", Status: "working"}, false},
		{board.Agent{SessionID: "s", Status: "idle", RecycleTold: time.Now()}, false},
		{board.Agent{Status: "idle"}, false},
	} {
		if got := recycleCandidate(&c.a); got != c.want {
			t.Errorf("recycleCandidate(%+v) = %v, want %v", c.a, got, c.want)
		}
	}
}

func TestRecycleLine(t *testing.T) {
	t.Parallel()
	got := RecycleLine("w1", spend.Spend{AIC: 1200, HasAIC: true}, "")
	if !strings.HasPrefix(got, "[fleet] w1 has spent 1200 AIC: hand over") {
		t.Fatal(got)
	}
	got = RecycleLine("w2", spend.Spend{Compactions: 1, Calls: 30, Input: 60, Output: 50_000, CacheRead: 1_900_000, CacheWrite: 50_000}, "")
	if !strings.HasPrefix(got, "[fleet] w2 has compacted once / spent 2.0M tok (1.9M of it cache reads): hand over") {
		t.Fatal(got)
	}
}

func TestSendAdvice(t *testing.T) {
	for _, c := range []struct {
		name string
		pct  int
		cold bool
		want string // substring; "" = no advice
	}{
		{"unknown", 0, true, ""},
		{"low", 20, false, ""},
		{"full", 61, false, "at 61% context"},
		{"at the line", 60, false, ""},
		{"cold and used", 40, true, "idled over an hour"},
		{"cold but small", 25, true, ""},
		{"full wins over cold", 80, true, "at 80% context"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := sendAdvice("a1", c.pct, c.cold)
			if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
				t.Errorf("sendAdvice(%d, %v) = %q, want %q", c.pct, c.cold, got, c.want)
			}
		})
	}
}
