package mcp

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/rules"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/todolist"
	"github.com/sturlabragason/fleet/internal/wall"
)

func memServer(t *testing.T) (*Server, *int, *int) {
	t.Helper()
	t.Setenv("FLEET_ADMIRAL_HANDOFF_PCT", "")
	t.Setenv("FLEET_SUP_HANDOFF_PCT", "")
	t.Setenv("FLEET_ADMIRAL_HANDOFF_TOKENS", "0")
	home := t.TempDir()
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	f, err := fleet.New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	s := New(f, wall.New(tc, fleet.Session))
	pct, resets := new(int), new(int)
	*pct = -1 // unknown
	s.Fill = func() (int, int, bool) {
		if *pct < 0 {
			return 0, 0, false
		}
		return *pct * 2000, 200000, true
	}
	s.Reset = func() error { *resets++; return nil }
	return s, pct, resets
}

func callText(t *testing.T, s *Server, name string, a map[string]any) (string, bool) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"name": name, "arguments": a})
	res, rerr := s.handle(request{Method: "tools/call", Params: raw})
	if rerr != nil {
		t.Fatalf("%s: %v", name, rerr.Message)
	}
	m := res.(map[string]any)
	return m["content"].([]map[string]any)[0]["text"].(string), m["isError"].(bool)
}

const warnTail = "save anything pending with fleet_note, then call fleet_admiral action=handoff]"

func TestContextWarning(t *testing.T) {
	s, pct, _ := memServer(t)
	for _, c := range []struct {
		pct  int
		want bool
	}{{-1, false}, {69, false}, {70, true}, {74, true}} {
		*pct = c.pct
		out, _ := callText(t, s, "fleet_profiles", nil)
		if n := strings.Count(out, warnTail); (n == 1) != c.want || n > 1 {
			t.Errorf("pct %d: %d warnings in %q", c.pct, n, out)
		}
	}
	*pct = 74
	out, _ := callText(t, s, "fleet_peek", map[string]any{"name": "nobody"})
	if !strings.HasSuffix(out, "\n\n[admiral context 74%, 148k tokens: "+warnTail) {
		t.Errorf("error result needs the warning too: %q", out)
	}
	out, _ = callText(t, s, "fleet_handoff", map[string]any{"summary": "x"})
	if strings.Contains(out, warnTail) {
		t.Errorf("fleet_handoff must not carry the warning: %q", out)
	}
	s.SwapProfile = func(string) error { return nil }
	out, _ = callText(t, s, "fleet_admiral_profile", map[string]any{"profile": "copilot"})
	if strings.Contains(out, warnTail) {
		t.Errorf("fleet_admiral_profile must not carry the warning: %q", out)
	}
}

// On a big window the warning comes at a fixed size, well below the
// percent threshold (ADR-93).
func TestContextWarningByTokens(t *testing.T) {
	s, _, _ := memServer(t)
	t.Setenv("FLEET_ADMIRAL_HANDOFF_TOKENS", "")
	used := 0
	s.Fill = func() (int, int, bool) { return used, 1_000_000, true }
	for _, c := range []struct {
		used int
		want bool
	}{{79_000, false}, {80_000, true}} {
		used = c.used
		out, _ := callText(t, s, "fleet_profiles", nil)
		if strings.Contains(out, warnTail) != c.want {
			t.Errorf("%d tokens: warning %v in %q", c.used, !c.want, out)
		}
	}
	if out, _ := callText(t, s, "fleet_profiles", nil); !strings.Contains(out, "[admiral context 8%, 80k tokens: ") {
		t.Errorf("warning must name the size: %q", out)
	}
}

func TestNoteBriefHandoff(t *testing.T) {
	s, _, resets := memServer(t)
	home := s.F.Home
	if _, isErr := callText(t, s, "fleet_note", map[string]any{"text": "tell user when web-nav is done", "agent": "web-nav"}); isErr {
		t.Fatal("note failed")
	}
	b, _ := os.ReadFile(filepath.Join(home, "decisions.log"))
	if !strings.HasSuffix(string(b), " [web-nav] tell user when web-nav is done\n") {
		t.Errorf("decisions.log %q", b)
	}
	if _, isErr := callText(t, s, "fleet_note", map[string]any{"text": " "}); !isErr {
		t.Error("empty note must fail")
	}

	if _, isErr := callText(t, s, "fleet_handoff", map[string]any{"summary": "asked user about deploy; waiting"}); isErr {
		t.Fatal("handoff failed")
	}
	if *resets != 1 {
		t.Errorf("resets %d", *resets)
	}
	if h, _, ok := supervisor.ReadHandoffOf(home, supervisor.Main); !ok || h != "asked user about deploy; waiting" {
		t.Errorf("handoff.md %q", h)
	}
	if _, isErr := callText(t, s, "fleet_handoff", map[string]any{}); !isErr || *resets != 1 {
		t.Error("handoff without summary must fail and not reset")
	}

	out, isErr := callText(t, s, "fleet_brief", nil)
	for _, want := range []string{"## Handoff (", "asked user about deploy", "## Notes", "[web-nav] tell user", "## Agents", "no agents"} {
		if isErr || !strings.Contains(out, want) {
			t.Errorf("brief missing %q:\n%s", want, out)
		}
	}
}

// fleet_note rule=true makes the note a standing rule in the user layer, so
// the next spawn's playbook carries it at every level (ADR-131).
func TestNoteRuleReachesPlaybook(t *testing.T) {
	s, _, _ := memServer(t)
	out, isErr := callText(t, s, "fleet_note", map[string]any{"text": `user 12 Dec: "never send into a session I am typing in"`, "rule": true, "pin": true})
	if isErr || !strings.Contains(out, "now in every new spawn") {
		t.Fatalf("note rule: %q", out)
	}
	for _, l := range playbook.Levels {
		if text, _ := playbook.Resolve(l, s.F.Home, t.TempDir()); !strings.Contains(text, "\"never send into a session I am typing in") {
			t.Errorf("%s: playbook lacks the rule", l)
		}
	}
	if p := supervisor.Pinned(s.F.Home); len(p) != 1 {
		t.Errorf("pinned %q", p)
	}
	if out, _ := callText(t, s, "fleet_note", map[string]any{"text": `User 12 Dec: "Never send into a session I am typing in"`, "rule": true}); !strings.Contains(out, "already") {
		t.Errorf("duplicate rule: %q", out)
	}
}

// A rule=true note without the user's words in quotes is refused before it
// is logged, so a misread cannot become every worker's rule (ADR-331).
func TestNoteRuleNeedsUserWords(t *testing.T) {
	s, _, _ := memServer(t)
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{"never read his chat transcripts", false},
		{`user said "" about it`, false},
		{`user said "" about ""`, false},
		{`user 2 Dec 11:20: "don't read the transcripts aloud"; reading: summarise only`, true},
		{"user 2 Dec: “keep the stripes”", true},
	} {
		_, isErr := callText(t, s, "fleet_note", map[string]any{"text": tc.text, "rule": true})
		if isErr == tc.ok {
			t.Errorf("%q: refused=%v, want %v", tc.text, isErr, !tc.ok)
		}
	}
	if n := supervisor.TailNotes(s.F.Home, 50); strings.Contains(strings.Join(n, "\n"), "chat transcripts") {
		t.Errorf("refused rule was logged: %q", n)
	}
}

// A pinned note stays in the brief after more than 30 later notes, and is
// not repeated in the recent notes (ADR-62).
func TestBriefShowsPinnedNotes(t *testing.T) {
	s, _, _ := memServer(t)
	if _, isErr := callText(t, s, "fleet_note", map[string]any{"text": "User rule: ask before merging", "pin": true}); isErr {
		t.Fatal("pinned note failed")
	}
	for i := range 31 {
		callText(t, s, "fleet_note", map[string]any{"text": fmt.Sprintf("note %d", i)})
	}
	out, _ := callText(t, s, "fleet_brief", nil)
	if !strings.Contains(out, "## Pinned\n") || strings.Count(out, "ask before merging") != 1 {
		t.Fatalf("brief:\n%s", out)
	}
	callText(t, s, "fleet_note", map[string]any{"text": "User rule: two", "pin": true})
	out, _ = callText(t, s, "fleet_brief", nil)
	if strings.Count(out, "User rule: two") != 1 {
		t.Fatalf("a recent pinned note was shown twice:\n%s", out)
	}
}

// fleet_note retire= takes a pin out of the brief, alone or replaced by a
// new pin in the same call, and leaves its undo in the decisions log
// (ADR-344).
func TestNoteRetiresPin(t *testing.T) {
	s, _, _ := memServer(t)
	callText(t, s, "fleet_note", map[string]any{"text": "Billing cap lifted", "pin": true})
	callText(t, s, "fleet_note", map[string]any{"text": "Acme demo Tuesday", "pin": true})
	if out, isErr := callText(t, s, "fleet_note", map[string]any{"text": "Billing cap is 100 h", "pin": true, "retire": "cap lifted"}); isErr || !strings.Contains(out, "retired") {
		t.Fatalf("replace: %q", out)
	}
	if out, isErr := callText(t, s, "fleet_note", map[string]any{"retire": "acme demo"}); isErr || !strings.Contains(out, "retired") {
		t.Fatalf("retire: %q", out)
	}
	if _, isErr := callText(t, s, "fleet_note", map[string]any{"text": "x", "retire": "100 h"}); !isErr {
		t.Fatal("retire with text and no pin should fail")
	}
	if _, isErr := callText(t, s, "fleet_note", map[string]any{"text": "Billing cap is 90 h", "pin": true, "retire": "100 h", "until": "2026-13-40"}); !isErr {
		t.Fatal("a bad until should fail before the retire")
	}
	if _, isErr := callText(t, s, "fleet_note", map[string]any{"retire": "nothing like this"}); !isErr {
		t.Fatal("retire with no match should fail")
	}
	pins := strings.Join(supervisor.Pinned(s.F.Home), "\n")
	if strings.Contains(pins, "lifted") || strings.Contains(pins, "Acme") || !strings.Contains(pins, "100 h") {
		t.Fatalf("pins:\n%s", pins)
	}
	notes := strings.Join(supervisor.TailNotes(s.F.Home, 10), "\n")
	if !strings.Contains(notes, `replaced by "Billing cap is 100 h"; undo:`) || !strings.Contains(notes, "Billing cap lifted") {
		t.Fatalf("decision notes:\n%s", notes)
	}
}

// A rule added with fleet_note rule=true and no pin reaches the admiral's
// brief whole, not only every worker's playbook; past briefRulesMax the
// newest rules stay and the older ones are counted (ADR-304, issue 58).
func TestBriefShowsStandingRules(t *testing.T) {
	s, _, _ := memServer(t)
	const rule = `user 12 Dec: "Present yes/no decisions as one numbered list and restate each in full"`
	if out, isErr := callText(t, s, "fleet_note", map[string]any{"text": rule, "rule": true}); isErr || !strings.Contains(out, "standing rule") {
		t.Fatalf("note rule: %q", out)
	}
	out, _ := callText(t, s, "fleet_brief", nil)
	if !strings.Contains(out, "## Standing user rules") || !strings.Contains(out, "- "+rule+"\n") || strings.Contains(out, "older rules") {
		t.Fatalf("brief lacks the rule:\n%s", out)
	}
	for i := range 15 {
		if _, _, err := rules.Add(rules.UserFile(s.F.Home), fmt.Sprintf("RULE-%02d %s", i, strings.Repeat("z", 280)), rules.Ceiling{}); err != nil {
			t.Fatal(err)
		}
	}
	out, _ = callText(t, s, "fleet_brief", nil)
	start := strings.Index(out, "## Standing user rules")
	end := start + strings.Index(out[start:], "\n\n")
	if sec := out[start:end]; len(sec) > briefRulesMax || !strings.Contains(sec, "RULE-14 ") || strings.Contains(sec, rule) ||
		!strings.Contains(sec, "older rules not shown: read them with fleet_brief file=rules") {
		t.Errorf("rules section (%d bytes):\n%s", len(sec), sec)
	}
	if len(out) > briefBudget {
		t.Errorf("brief is %d bytes, budget %d", len(out), briefBudget)
	}
}

// A large state still gives a brief under briefBudget with the handoff
// whole; cut sections name the tool with the rest.
func TestBriefStaysUnderBudget(t *testing.T) {
	s, _, _ := memServer(t)
	home := s.F.Home
	handoff := "HANDOFF-START " + strings.Repeat("plan ", 780) + "HANDOFF-END"
	if err := supervisor.WriteHandoffOf(home, s.Me(), handoff); err != nil {
		t.Fatal(err)
	}
	for i := range 80 {
		callText(t, s, "fleet_route", map[string]any{"action": "set", "name": fmt.Sprintf("route%02d", i), "fields": map[string]any{
			"triggers": []any{strings.Repeat("a long trigger phrase ", 5)}, "dir": home}})
	}
	for i := range 8 {
		callText(t, s, "fleet_note", map[string]any{"text": fmt.Sprintf("PIN-%d %s", i, strings.Repeat("rule ", 50)+"end"), "pin": true})
	}
	for i := range 200 {
		callText(t, s, "fleet_note", map[string]any{"text": fmt.Sprintf("note-%03d %s", i, strings.Repeat("x", 300))})
	}
	out, err := s.brief()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > briefBudget {
		t.Errorf("brief is %d bytes, budget %d", len(out), briefBudget)
	}
	if !strings.HasPrefix(out, "## Handoff (") || !strings.Contains(out, handoff+"\n") {
		t.Error("handoff not whole and first")
	}
	for i := range 8 {
		if !strings.Contains(out, fmt.Sprintf("PIN-%d %s\n", i, strings.Repeat("rule ", 50)+"end")) {
			t.Errorf("pinned note %d cut", i)
		}
	}
	for _, want := range []string{"note-199 ", "fleet_recall", "fleet_route list"} {
		if !strings.Contains(out, want) {
			t.Errorf("brief missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "note-150 ") {
		t.Error("older notes should have been cut")
	}

	// Pinned notes past what fits are cut oldest first (ADR-188), with a
	// warning and a pointer to fleet_brief file=pinned, which has them all.
	for i := range 30 {
		callText(t, s, "fleet_note", map[string]any{"text": fmt.Sprintf("BIG-%d %s", i, strings.Repeat("y", 300)), "pin": true})
	}
	out, _ = callText(t, s, "fleet_brief", nil)
	if len(out) > briefBudget {
		t.Errorf("big pinned brief is %d bytes, budget %d", len(out), briefBudget)
	}
	if strings.Contains(out, "PIN-0 ") || !strings.Contains(out, "BIG-29 ") || !strings.Contains(out, "retire stale or superseded ones with fleet_note retire=") ||
		!strings.Contains(out, "## Agents\nno agents\n") || !strings.Contains(out, "note-199 ") {
		t.Errorf("big pinned brief:\n%s", out)
	}
	if !strings.Contains(out, "older pinned notes") || !strings.Contains(out, "fleet_brief file=pinned") {
		t.Fatalf("no pointer to the cut pinned notes:\n%s", out)
	}
	more, _ := callText(t, s, "fleet_brief", map[string]any{"file": "pinned"})
	if !strings.Contains(more, "PIN-0 ") {
		t.Errorf("file=pinned misses the oldest note:\n%s", more)
	}
}

// A topic pin shows with its route, the brief only counts it; topic and
// until need pin (ADR-241).
func TestBriefCountsTopicPins(t *testing.T) {
	s, _, _ := memServer(t)
	callText(t, s, "fleet_route", map[string]any{"action": "set", "name": "billing", "fields": map[string]any{"dir": s.F.Home}})
	for _, c := range []struct {
		args  map[string]any
		isErr bool
	}{
		{map[string]any{"text": "GLOBAL rule", "pin": true}, false},
		{map[string]any{"text": "BILLING one", "pin": true, "topic": "billing"}, false},
		{map[string]any{"text": "BILLING two", "pin": true, "topic": "billing", "until": "2999-01-01"}, false},
		{map[string]any{"text": "unpinned topic", "topic": "billing"}, true},
		{map[string]any{"text": "bad date", "pin": true, "until": "soon"}, true},
	} {
		if _, isErr := callText(t, s, "fleet_note", c.args); isErr != c.isErr {
			t.Fatalf("%v: isErr=%v", c.args, isErr)
		}
	}
	out, _ := callText(t, s, "fleet_brief", nil)
	if !strings.Contains(out, "GLOBAL rule") || strings.Contains(out, "BILLING") ||
		!strings.Contains(out, "2 pins for billing: fleet_route show billing") {
		t.Fatalf("brief:\n%s", out)
	}
	out, _ = callText(t, s, "fleet_route", map[string]any{"action": "show", "name": "billing"})
	if !strings.Contains(out, "## Pinned for billing") || !strings.Contains(out, "BILLING one") ||
		!strings.Contains(out, "BILLING two") || strings.Contains(out, "GLOBAL") {
		t.Fatalf("route show:\n%s", out)
	}
}

// An open page answer survives a handoff and reset: the fresh admiral's
// brief lists it above the handoff until fleet_note done=page:<page>
// closes it (ADR-268).
func TestBriefPinsOpenAnswers(t *testing.T) {
	s, _, _ := memServer(t)
	now := time.Now()
	if err := pages.UpdateOpen(s.F.Home, func(m map[string]pages.Open) error {
		m["decide-z"] = pages.Open{Answer: pages.Answer{Page: "decide-z", Line: "decide-z: go with B", T: float64(now.Unix())}, How: "admiral", RoutedAt: now}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := supervisor.WriteHandoffOf(s.F.Home, s.Me(), "HANDOFF-TEXT"); err != nil {
		t.Fatal(err)
	}
	out, _ := callText(t, s, "fleet_brief", nil)
	a, h := strings.Index(out, "[page:decide-z]"), strings.Index(out, "HANDOFF-TEXT")
	if a < 0 || h < 0 || a > h || !strings.Contains(out, "go with B") {
		t.Fatalf("open answer not pinned above the handoff:\n%s", out)
	}
	if got, _ := callText(t, s, "fleet_note", map[string]any{"done": "page:decide-z", "text": "built B"}); !strings.Contains(got, "closed answer [page:decide-z]") {
		t.Fatalf("done reply = %q", got)
	}
	if out, _ := callText(t, s, "fleet_brief", nil); strings.Contains(out, "Page answers still open") {
		t.Fatalf("closed answer still in the brief:\n%s", out)
	}
}

// The main admiral's brief lists registry features nobody has used yet,
// and a declined feature drops out of it (ADR-335).
func TestBriefShowsFeaturesToUse(t *testing.T) {
	s, _, _ := memServer(t)
	out, _ := callText(t, s, "fleet_brief", nil)
	_, sec, ok := strings.Cut(out, "## Features you should be using")
	if !ok {
		t.Fatalf("no features section:\n%s", out)
	}
	first := tips.Features[0]
	for _, f := range tips.Features {
		if strings.Contains(sec, "\n- "+f.Name+" (") {
			first = f
			break
		}
	}
	if !strings.Contains(sec, "\n- "+first.Name+" (") {
		t.Fatalf("no registry feature listed:\n%s", sec)
	}
	if _, err := tips.Hide(s.F.Home, first.ID); err != nil {
		t.Fatal(err)
	}
	out, _ = callText(t, s, "fleet_brief", nil)
	if strings.Contains(out, "\n- "+first.Name+" (") {
		t.Fatalf("declined feature %s is still listed:\n%s", first.ID, out)
	}
}

// Every MCP tool a registry feature counts as a use is a real tool, so
// the feature can turn "used" (ADR-335).
func TestFeatureUsesNameRealTools(t *testing.T) {
	names := map[string]bool{}
	for _, n := range ToolNames() {
		names[n] = true
	}
	for _, f := range tips.Features {
		for _, u := range f.Uses {
			if !strings.HasPrefix(u, "fleet_") {
				continue
			}
			if tool, _, _ := strings.Cut(strings.SplitN(u, "+", 2)[0], "."); !names[tool] {
				t.Errorf("feature %s: %s is not an MCP tool", f.ID, u)
			}
		}
	}
}

// The brief shows the admiral's open todo lines newest first, not the
// file's oldest 25 (ADR-344 b).
func TestBriefTodoNewestFirst(t *testing.T) {
	s, _, _ := memServer(t)
	var b strings.Builder
	b.WriteString("# Todo: admiral main\n\n- [ ] Area\n")
	for i := range 30 {
		fmt.Fprintf(&b, "  - [ ] item %02d\n", i)
	}
	path := todolist.AdmiralPath(s.F.Home, s.Me())
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out := s.listBrief()
	if !strings.Contains(out, "Newest first:\n- [ ] item 29\n") || strings.Contains(out, "item 04") || !strings.Contains(out, "… 5 more") || strings.Contains(out, "- [ ] Area") {
		t.Fatalf("brief:\n%s", out)
	}
}
