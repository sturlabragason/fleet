package supervisor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tools"
)

func writeEvents(t *testing.T, home, id, body string) {
	t.Helper()
	d := filepath.Join(home, "session-state", id)
	os.MkdirAll(d, 0o755)
	if err := os.WriteFile(filepath.Join(d, "events.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func usage(in, max int) string {
	return fmt.Sprintf(`{"type":"session.usage_record","data":{"usage":{"inputTokens":%d,"maxPromptTokens":%d}}}`+"\n", in, max)
}

func TestFillPicksLastUsageRecord(t *testing.T) {
	old := tailChunk
	tailChunk = 1 << 10
	t.Cleanup(func() { tailChunk = old })
	home := t.TempDir()
	var b strings.Builder
	b.WriteString(usage(1000, 200000))
	for i := range 2000 { // large prefix: more than one tail window
		fmt.Fprintf(&b, `{"type":"assistant.message","data":{"content":"line %d mentions session.usage_record"}}`+"\n", i)
	}
	writeEvents(t, home, "s1", b.String())
	// the only record is far from the end: the window has to widen
	if u, m, ok := Fill(home, "s1"); !ok || u != 1000 || m != 200000 {
		t.Fatalf("widen: %d %d %v", u, m, ok)
	}
	b.WriteString(usage(68000, 200000))
	b.WriteString(`{"type":"tool.execution_complete","data":{}}` + "\n")
	b.WriteString(usage(74000, 200000))
	b.WriteString(`{"type":"user.message","data":{"content":"hi"}}` + "\n")
	writeEvents(t, home, "s2", b.String())
	if u, m, ok := Fill(home, "s2"); !ok || u != 74000 || m != 200000 {
		t.Fatalf("last: %d %d %v", u, m, ok)
	}
}

func TestFillUnknown(t *testing.T) {
	home := t.TempDir()
	if _, _, ok := Fill(home, "missing"); ok {
		t.Error("missing file must be unknown")
	}
	if _, _, ok := Fill(home, ""); ok {
		t.Error("empty id must be unknown")
	}
	writeEvents(t, home, "s", `{"type":"session.start","data":{}}`+"\n")
	if _, _, ok := Fill(home, "s"); ok {
		t.Error("no usage yet must be unknown")
	}
}

func TestSessionIDFromCommand(t *testing.T) {
	for cmd, want := range map[string]string{
		`bash -lc 'exec copilot --session-id 3f2a91c0-1111-4222-8333-444455556666 --no-custom-instructions'`: "3f2a91c0-1111-4222-8333-444455556666",
		`copilot --session-id=abc`:                   "abc",
		`bash -lc 'exec /x/fleet fakeagent admiral'`: "",
	} {
		if got := SessionIDFromCommand(cmd); got != want {
			t.Errorf("%s: got %q want %q", cmd, got, want)
		}
	}
}

func TestSessionRoundTrip(t *testing.T) {
	home := t.TempDir()
	if _, ok := Load(home); ok {
		t.Fatal("missing must not load")
	}
	s := Session{SessionID: "a", Profile: "copilot", PaneID: "%1", Started: time.Now().Round(time.Second), Generation: 2, Previous: "z"}
	if err := Save(home, s); err != nil {
		t.Fatal(err)
	}
	got, ok := Load(home)
	if !ok || got.SessionID != "a" || got.Generation != 2 || got.Previous != "z" || !got.Started.Equal(s.Started) {
		t.Fatalf("%+v", got)
	}
}

func TestNotes(t *testing.T) {
	home := t.TempDir()
	now = func() time.Time { return time.Date(2026, 11, 4, 21, 40, 0, 0, time.Local) }
	t.Cleanup(func() { now = time.Now })
	AppendNote(home, "web-nav", "user wants a ping\nwhen done")
	AppendNote(home, "", "prefers short replies")
	if err := AppendNote(home, "", "  "); err == nil {
		t.Error("empty note must fail")
	}
	got := TailNotes(home, 30)
	want := []string{"2026-11-04T21:40 [web-nav] user wants a ping when done", "2026-11-04T21:40 prefers short replies"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", got)
	}
	if got := TailNotes(home, 1); len(got) != 1 || got[0] != want[1] {
		t.Errorf("tail 1: %q", got)
	}
}

func TestHandoffRotationKeeps20(t *testing.T) {
	home := t.TempDir()
	for i := range 25 {
		if err := WriteHandoffOf(home, Main, fmt.Sprintf("handoff %d", i)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	es, _ := os.ReadDir(filepath.Join(DirOf(home, Main), "handoffs"))
	if len(es) != 20 {
		t.Fatalf("kept %d", len(es))
	}
	b, _ := os.ReadFile(filepath.Join(DirOf(home, Main), "handoffs", es[len(es)-1].Name()))
	if strings.TrimSpace(string(b)) != "handoff 23" {
		t.Errorf("newest rotated: %q", b)
	}
	text, mt, ok := ReadHandoffOf(home, Main)
	if !ok || text != "handoff 24" || time.Since(mt) > time.Minute {
		t.Fatalf("read %q %v %v", text, mt, ok)
	}
	WriteHandoffOf(home, Main, strings.Repeat("x", 10000))
	if text, _, _ := ReadHandoffOf(home, Main); !strings.HasPrefix(text, strings.Repeat("x", HandoffCap())+"\n…[truncated: the whole handoff is ") || !strings.HasSuffix(text, "handoff.md]") {
		t.Errorf("cap: %d", len(text))
	}
}

func TestBandEdges(t *testing.T) {
	t.Setenv("FLEET_ADMIRAL_HANDOFF_PCT", "")
	t.Setenv("FLEET_SUP_HANDOFF_PCT", "")
	for pct, want := range map[int]string{0: theme.Working, 39: theme.Working, 40: theme.Waiting, 69: theme.Waiting, 70: theme.Error, 100: theme.Error} {
		if got := Band(pct); got != want {
			t.Errorf("%d: %s want %s", pct, got, want)
		}
	}
	t.Setenv("FLEET_SUP_HANDOFF_PCT", "60")
	if Band(59) != theme.Waiting || Band(60) != theme.Error || Threshold() != 60 {
		t.Error("threshold from env")
	}
}

func TestThresholdEnv(t *testing.T) {
	t.Setenv("FLEET_ADMIRAL_HANDOFF_PCT", "")
	t.Setenv("FLEET_SUP_HANDOFF_PCT", "55")
	if Threshold() != 55 {
		t.Errorf("deprecated env: %d", Threshold())
	}
	t.Setenv("FLEET_ADMIRAL_HANDOFF_PCT", "80")
	if Threshold() != 80 {
		t.Errorf("new env must win: %d", Threshold())
	}
	t.Setenv("FLEET_SUP_HANDOFF_PCT", "")
	if Threshold() != 80 {
		t.Errorf("new env alone: %d", Threshold())
	}
}

func TestFillCapsTail(t *testing.T) {
	oc, om := tailChunk, maxTail
	tailChunk, maxTail = 1<<10, 4<<10
	t.Cleanup(func() { tailChunk, maxTail = oc, om })
	home := t.TempDir()
	body := usage(1000, 200000) + strings.Repeat(`{"type":"assistant.message","data":{}}`+"\n", 500)
	writeEvents(t, home, "s", body)
	if _, _, ok := Fill(home, "s"); ok {
		t.Error("record beyond the max tail must be unknown")
	}
	writeEvents(t, home, "s", body+usage(5000, 200000))
	if u, _, ok := Fill(home, "s"); !ok || u != 5000 {
		t.Errorf("record in tail: %d %v", u, ok)
	}
}

func TestLockSerialises(t *testing.T) {
	home := t.TempDir()
	unlock, err := LockOf(home, Main)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{})
	go func() {
		u, _ := LockOf(home, Main)
		close(got)
		u()
	}()
	select {
	case <-got:
		t.Fatal("second lock must wait")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("second lock never acquired")
	}
}

func TestHandoffNamesSortByTime(t *testing.T) {
	home := t.TempDir()
	mt := time.Date(2026, 11, 4, 21, 0, 0, 0, time.Local)
	for i := range 3 { // same mtime every time: names collide
		WriteHandoffOf(home, Main, fmt.Sprintf("h%d", i))
		os.Chtimes(filepath.Join(DirOf(home, Main), "handoff.md"), mt, mt)
	}
	es, _ := os.ReadDir(filepath.Join(DirOf(home, Main), "handoffs"))
	var got []string
	for _, e := range es {
		b, _ := os.ReadFile(filepath.Join(DirOf(home, Main), "handoffs", e.Name()))
		got = append(got, strings.TrimSpace(string(b)))
	}
	if strings.Join(got, ",") != "h0,h1" {
		t.Errorf("lexical order %v", got)
	}
}

func TestLegacySupervisorDirMigrates(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, "supervisor")
	os.MkdirAll(old, 0o755)
	os.WriteFile(filepath.Join(old, "session.json"), []byte(`{"session_id":"s0","generation":3}`), 0o644)
	s, ok := Load(home)
	if !ok || s.SessionID != "s0" || s.Generation != 3 {
		t.Fatalf("load: %+v %v", s, ok)
	}
	if _, err := os.Stat(filepath.Join(home, "admiral", "session.json")); err != nil {
		t.Fatal("session.json not under admiral/:", err)
	}
	if st, err := os.Lstat(old); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("supervisor/ is not a symlink")
	}
	s.Generation = 4
	if err := Save(home, s); err != nil {
		t.Fatal(err)
	}
	if err := WriteHandoffOf(home, Main, "next"); err != nil {
		t.Fatal(err)
	}
	// an old binary reading the old path sees the new files
	if b, err := os.ReadFile(filepath.Join(old, "handoff.md")); err != nil || string(b) != "next\n" {
		t.Fatalf("handoff via old path: %q %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(old, "session.json")); !strings.Contains(string(b), `"generation": 4`) {
		t.Fatalf("session via old path: %s", b)
	}
}

func TestFreshAdmiralDirGetsLegacyLink(t *testing.T) {
	home := t.TempDir()
	if err := Save(home, Session{SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(filepath.Join(home, "admiral")); err != nil || !st.IsDir() {
		t.Fatal("admiral/ missing")
	}
	if dst, err := os.Readlink(filepath.Join(home, "supervisor")); err != nil || dst != "admiral" {
		t.Fatalf("legacy link: %q %v", dst, err)
	}
}

// A field a newer fleet adds to session.json survives Load and Save (ADR-62).
func TestSessionKeepsUnknownKeys(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(DirOf(home, Main), 0o755)
	os.WriteFile(filepath.Join(DirOf(home, Main), "session.json"), []byte(`{"session_id":"s1","generation":2,"k_sess":1}`), 0o644)
	s, ok := Load(home)
	if !ok {
		t.Fatal("not loaded")
	}
	s.Generation++
	if err := Save(home, s); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(DirOf(home, Main), "session.json"))
	if !strings.Contains(string(b), `"k_sess"`) || !strings.Contains(string(b), `"generation": 3`) {
		t.Fatalf("session.json: %s", b)
	}
}

// A pinned note is a standing rule: it is in decisions.log like any note and
// also in pinned.log, which the brief shows whole however many notes follow
// (ADR-62).
func TestPinnedNotes(t *testing.T) {
	home := t.TempDir()
	if err := AppendPinnedScoped(home, Main, "", "User rule: never push", PinScope{}); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		AppendNote(home, "", fmt.Sprintf("note %d", i))
	}
	pins := Pinned(home)
	if len(pins) != 1 || !strings.HasSuffix(pins[0], " User rule: never push") {
		t.Fatalf("pinned %q", pins)
	}
	if tail := TailNotes(home, 30); strings.Contains(strings.Join(tail, "\n"), "never push") {
		t.Fatal("test setup: the rule is still in the tail")
	}
	b, _ := os.ReadFile(filepath.Join(home, "decisions.log"))
	if !strings.Contains(string(b), "User rule: never push") {
		t.Error("a pinned note is not in decisions.log")
	}
}

func TestNotesTaggedByAdmiral(t *testing.T) {
	home := t.TempDir()
	now = func() time.Time { return time.Date(2026, 11, 7, 21, 40, 0, 0, time.Local) }
	t.Cleanup(func() { now = time.Now })
	AppendNote(home, "a1", "main note")
	AppendNoteBy(home, "print", "a2", "print note")
	AppendPinnedScoped(home, "print", "", "print rule", PinScope{})
	got := TailNotes(home, 30)
	want := []string{"2026-11-07T21:40 [a1] main note", "2026-11-07T21:40 @print [a2] print note", "2026-11-07T21:40 @print print rule"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", got)
	}
	if pins := Pinned(home); len(pins) != 1 || pins[0] != "2026-11-07T21:40 @print print rule" {
		t.Fatalf("pinned %q", pins)
	}
}

// A handoff is due at the percent threshold or, on a big window, at a fixed
// size: past about 80k tokens every wake re-reads a long, mostly stale
// context (ADR-93). 0 turns the size limit off.
func TestHandoffDue(t *testing.T) {
	t.Setenv("FLEET_ADMIRAL_HANDOFF_PCT", "")
	t.Setenv("FLEET_SUP_HANDOFF_PCT", "")
	t.Setenv("FLEET_ADMIRAL_HANDOFF_TOKENS", "")
	for _, c := range []struct {
		used, max int
		want      bool
	}{{79_999, 1_000_000, false}, {80_000, 1_000_000, true}, {69_000, 100_000, false}, {70_000, 100_000, true}} {
		if got := HandoffDue(c.used, c.max); got != c.want {
			t.Errorf("HandoffDue(%d, %d) = %v", c.used, c.max, got)
		}
	}
	if BandFill(80_000, 1_000_000) != theme.Error || BandFill(10_000, 1_000_000) != theme.Working {
		t.Error("the red band must match the handoff warning")
	}
	t.Setenv("FLEET_ADMIRAL_HANDOFF_TOKENS", "120000")
	if HandoffDue(100_000, 1_000_000) || !HandoffDue(120_000, 1_000_000) {
		t.Error("token limit from env")
	}
	t.Setenv("FLEET_ADMIRAL_HANDOFF_TOKENS", "0")
	if HandoffDue(500_000, 1_000_000) {
		t.Error("0 turns the token limit off")
	}
}

func TestFollowAfterClear(t *testing.T) {
	store, dir := t.TempDir(), "/adm/dir"
	proj := filepath.Join(store, "-adm-dir")
	os.MkdirAll(proj, 0o755)
	write := func(id string, at time.Time) {
		p := filepath.Join(proj, id+".jsonl")
		os.WriteFile(p, []byte(`{"type":"user","cwd":"`+dir+`","message":{"content":"hi"}}`+"\n"), 0o644)
		os.Chtimes(p, at, at)
	}
	p := tools.Profile{Name: "claude", SessionPath: store + "/*/{id}.jsonl"}
	start := time.Now().Add(-time.Hour)
	s := Session{SessionID: "11111111-old", Profile: "claude", Dir: dir, Started: start}
	write("00000000-before", start.Add(-time.Minute)) // an earlier generation: never followed
	write(s.SessionID, start.Add(time.Minute))
	if _, moved := Follow(p, s, nil); moved {
		t.Fatal("moved with no newer session")
	}
	write("22222222-new", start.Add(2*time.Minute))
	other := filepath.Join(store, "-elsewhere")
	os.MkdirAll(other, 0o755)
	for i := range 30 { // a busy store: newer sessions of other dirs
		w := filepath.Join(other, fmt.Sprintf("%08d-w.jsonl", i))
		os.WriteFile(w, []byte(`{"type":"user","cwd":"/elsewhere","message":{"content":"x"}}`+"\n"), 0o644)
	}
	ns, moved := Follow(p, s, nil)
	if !moved || ns.SessionID != "22222222-new" || ns.Previous != s.SessionID {
		t.Fatalf("follow %+v %v", ns, moved)
	}
	if _, moved := Follow(p, ns, nil); moved {
		t.Fatal("followed back to the previous session")
	}
	s.Dir = "/other"
	if _, moved := Follow(p, s, nil); moved {
		t.Fatal("followed a session in another dir")
	}
}

// A worker spawned in the admiral's dir writes a newer session there: it is
// not a /clear, so the admiral must not follow it, whether fleet knows it by
// its playbook prompt or by its id on the board.
func TestFollowSkipsWorkerInAdmiralDir(t *testing.T) {
	store, dir := t.TempDir(), "/home/u/.fleet/admiral"
	proj := filepath.Join(store, "-home-u--fleet-admiral")
	os.MkdirAll(proj, 0o755)
	write := func(id, prompt string, at time.Time) {
		p := filepath.Join(proj, id+".jsonl")
		b, _ := json.Marshal(map[string]any{"type": "user", "cwd": dir, "message": map[string]any{"content": prompt}})
		os.WriteFile(p, append(b, '\n'), 0o644)
		os.Chtimes(p, at, at)
	}
	p := tools.Profile{Name: "claude", SessionPath: store + "/*/{id}.jsonl"}
	start := time.Now().Add(-time.Hour)
	s := Session{SessionID: "11111111-adm", Profile: "claude", Dir: dir, Started: start}
	write(s.SessionID, BootPrompt, start.Add(time.Minute))
	write("22222222-worker", "# Fleet worker playbook (light)\n\nYou are one worker agent.\n\n## Your task\n\nmake a page", start.Add(2*time.Minute))
	write("33333333-agent", "make a page", start.Add(3*time.Minute))
	if ns, moved := Follow(p, s, map[string]bool{"33333333-agent": true}); moved {
		t.Fatalf("followed a fleet worker's session: %s", ns.SessionID)
	}
	write("44444444-clear", "next thing", start.Add(4*time.Minute))
	if ns, moved := Follow(p, s, map[string]bool{"33333333-agent": true}); !moved || ns.SessionID != "44444444-clear" {
		t.Fatalf("a real /clear after the worker must still be followed: %+v %v", ns, moved)
	}
}

// Fleet forces the handoff at FLEET_ADMIRAL_FORCE_PCT (75 when unset), past
// the 70% warning; 0 turns it off.
func TestForceDue(t *testing.T) {
	for _, c := range []struct {
		env  string
		used int
		want bool
	}{{"", 74_000, false}, {"", 75_000, true}, {"90", 85_000, false}, {"90", 90_000, true}, {"0", 99_000, false}} {
		t.Setenv("FLEET_ADMIRAL_FORCE_PCT", c.env)
		if got := ForceDue(c.used, 100_000); got != c.want {
			t.Errorf("FORCE_PCT=%q ForceDue(%d) = %v", c.env, c.used, got)
		}
	}
}
