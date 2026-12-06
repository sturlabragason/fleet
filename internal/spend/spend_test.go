package spend

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/tools"
)

// timeZero is a modification time no test file can share by accident.
var timeZero = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

func TestMissingAndUnknown(t *testing.T) {
	c := NewCache()
	if _, ok := c.File("testdata/nope.jsonl", Copilot); ok {
		t.Fatal("missing file reported ok")
	}
	if _, ok := c.File("testdata/copilot-events.jsonl", Kind("agy")); ok {
		t.Fatal("unknown kind reported ok")
	}
	if _, ok := c.File("", Copilot); ok {
		t.Fatal("empty path reported ok")
	}
}

// A growing log is read incrementally: only the appended bytes are scanned,
// and a half-written last line is not counted until its newline arrives.
func TestIncremental(t *testing.T) {
	src, err := os.ReadFile("testdata/copilot-events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	half := len(src) / 2
	for src[half] != '\n' {
		half++
	}
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, src[:half+1], 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewCache()
	first, _ := c.File(path, Copilot)
	if first.Calls == 0 || first.Calls == 3 {
		t.Fatalf("first half has %d calls", first.Calls)
	}
	// Append the rest without its final newline: the last record is pending.
	rest := src[half+1:]
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.Write(rest[:len(rest)-1])
	f.Close()
	pending, _ := c.File(path, Copilot)
	if pending.Calls != 2 {
		t.Fatalf("pending line counted: %d calls", pending.Calls)
	}
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.Write([]byte("\n"))
	f.Close()
	full, _ := c.File(path, Copilot)
	whole, _ := NewCache().File(path, Copilot)
	if full != whole {
		t.Fatalf("incremental %+v != whole-file %+v", full, whole)
	}
	if full.Calls != 3 {
		t.Fatalf("calls %d", full.Calls)
	}
}

// A replaced (shorter) file is re-read from the start rather than double-counted.
func TestTruncated(t *testing.T) {
	src, _ := os.ReadFile("testdata/copilot-events.jsonl")
	path := filepath.Join(t.TempDir(), "events.jsonl")
	os.WriteFile(path, src, 0o644)
	c := NewCache()
	if s, _ := c.File(path, Copilot); s.Calls != 3 {
		t.Fatalf("calls %d", s.Calls)
	}
	one := src[:0]
	for i, b := range src {
		if b == '\n' {
			one = src[:i+1]
			break
		}
	}
	os.WriteFile(path, one, 0o644)
	os.Chtimes(path, timeZero, timeZero)
	if s, _ := c.File(path, Copilot); s.Calls != 0 {
		t.Fatalf("after truncation: %d calls", s.Calls)
	}
}

func TestAddAndFormat(t *testing.T) {
	// A fleet of both kinds: credits and tokens are different units, so the
	// total must show both rather than hiding the uncredited agents.
	var mixed Spend
	mixed.Add(Spend{Calls: 3, Input: 200, AIC: 12.8, HasAIC: true})
	mixed.Add(Spend{Calls: 2, Input: 30850, Uncredited: 30850})
	if g := mixed.Short(); g != "12.8 AIC + 30k tok" {
		t.Fatalf("mixed total: %q", g)
	}

	var all Spend
	all.Add(Spend{Calls: 2, Input: 5, Output: 7, AIC: 1.5, HasAIC: true})
	all.Add(Spend{Calls: 1, Input: 3, CacheRead: 2_000_000})
	if all.Calls != 3 || all.Input != 8 || all.AIC != 1.5 || !all.HasAIC {
		t.Fatalf("add: %+v", all)
	}
	for _, c := range []struct {
		n    int64
		want string
	}{{913, "913"}, {2345, "2.3k"}, {41_000, "41k"}, {1_200_000, "1.2M"}, {12_000_000, "12M"}} {
		if g := Tokens(c.n); g != c.want {
			t.Errorf("Tokens(%d) = %q want %q", c.n, g, c.want)
		}
	}
	if g := Credits(9.26); g != "9.3" {
		t.Errorf("Credits(9.26) = %q", g)
	}
	if g := Credits(1325.4); g != "1325" {
		t.Errorf("Credits(1325.4) = %q", g)
	}
	if g := (Spend{}).Short(); g != "" {
		t.Errorf("empty Short = %q", g)
	}
	if g := (Spend{}).Long(); g != "" {
		t.Errorf("empty Long = %q", g)
	}
	if g := (Spend{Calls: 1, Output: 5}).Long(); g != "5 tok (1 call, 5 tokens)" {
		t.Errorf("one call Long = %q", g)
	}
}

func TestSourceByProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "nonexistent.toml"))
	ps, err := tools.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	path, k := Source(ps["copilot"], "SID")
	if k != Copilot || filepath.Base(path) != "events.jsonl" {
		t.Fatalf("copilot source %q %q", path, k)
	}
	if _, k := Source(ps["copilot"], ""); k != "" {
		t.Fatal("empty session id resolved")
	}
	// claude's session file is a glob: nothing matches here, so no source.
	if p, _ := Source(ps["claude"], "SID"); p != "" {
		t.Fatalf("claude matched %q", p)
	}
	if p, _ := Source(ps["agy"], "SID"); p != "" {
		t.Fatalf("agy has no usage records, got %q", p)
	}
}

// A resumed Claude session appends new records past the last running total,
// so the snapshot may only be trusted for what came before it.
func TestSnapshotThenResume(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.jsonl")
	snap := `{"type":"cost-state","totalCostUSD":0.1,"modelUsage":{"claude-sonnet-5":` +
		`{"inputTokens":10,"outputTokens":190,"cacheReadInputTokens":0,"cacheCreationInputTokens":0}}}`
	later := `{"type":"assistant","message":{"id":"msg_L","model":"claude-sonnet-5",` +
		`"usage":{"input_tokens":1000,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`
	if err := os.WriteFile(path, []byte(snap+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewCache()
	got, _ := c.File(path, Claude)
	if got.Total() != 200 || got.Calls != 0 {
		t.Fatalf("snapshot alone: %+v", got)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(later + "\n")
	f.Close()
	os.Chtimes(path, timeZero, time.Now().Add(time.Second))
	got, _ = c.File(path, Claude)
	if got.Total() != 1200 || got.Calls != 1 {
		t.Fatalf("after resume: %+v, want 1200 tokens in 1 call", got)
	}
	// A cold read of the whole file must agree with the incremental one.
	if cold, _ := NewCache().File(path, Claude); cold.Total() != got.Total() || cold.Calls != got.Calls {
		t.Fatalf("cold %+v != incremental %+v", cold, got)
	}
}

// The same session id can sit under two project directories after the agent
// changes directory; the file written to most recently is the live one.
func TestSourcePicksNewestMatch(t *testing.T) {
	home := t.TempDir()
	data := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "nonexistent.toml"))
	var paths []string
	for _, proj := range []string{"proj-old", "proj-new"} {
		if err := os.MkdirAll(filepath.Join(data, proj), 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(data, proj, "SID.jsonl")
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	os.Chtimes(paths[0], timeZero, time.Now().Add(-time.Hour))
	os.Chtimes(paths[1], timeZero, time.Now())
	cfg := filepath.Join(home, "tools.toml")
	if err := os.WriteFile(cfg, []byte("[claude]\nsession_path = \""+data+"/*/{id}.jsonl\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONFIG", cfg)
	ps, err := tools.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if got, k := Source(ps["claude"], "SID"); got != paths[1] || k != Claude {
		t.Fatalf("source %q %q, want %q", got, k, paths[1])
	}
}

// The spend parser follows the family, not the patterns (ADR-126).
func TestSourceByFamily(t *testing.T) {
	data := t.TempDir()
	path := filepath.Join(data, "SID.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p := tools.Profile{Patterns: "mytool", FamilyKey: tools.FamilyClaude, SessionPath: filepath.Join(data, "{id}.jsonl")}
	if got, k := Source(p, "SID"); got != path || k != Claude {
		t.Errorf("source %q %q, want %q claude", got, k, path)
	}
	p.FamilyKey = ""
	if got, _ := Source(p, "SID"); got != "" {
		t.Errorf("no family: source %q", got)
	}
}

// Pi keeps a session as <timestamp>_<id>.jsonl under a per-directory dir.
func TestSourcePi(t *testing.T) {
	data := t.TempDir()
	path := filepath.Join(data, "--tmp-x--", "2026-11-16T15-07-20-471Z_SID.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p := tools.Profile{FamilyKey: tools.FamilyPi, SessionPath: filepath.Join(data, "*", "*_{id}.jsonl")}
	if got, k := Source(p, "SID"); got != path || k != Pi {
		t.Errorf("source %q %q, want %q pi", got, k, path)
	}
}

func appendFile(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}
