package mcp

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/tmux"
)

func TestInstructionsCarryTimeRule(t *testing.T) {
	const timeRule = "Time matters here: do not spend time that can be avoided, and the earlier a correct result is obtained, the better."
	if !strings.Contains(Instructions, timeRule) {
		t.Fatal("admiral instructions lost the time rule")
	}
	if strings.Index(Instructions, timeRule) > strings.Index(Instructions, "\n## Tools\n") {
		t.Error("time rule must come before the Tools section")
	}
}

// Process review (docs/process-review.md): the three rules the admiral acts on.
func TestInstructionsCarryProcessRules(t *testing.T) {
	for _, want := range []string{
		"Merge order comes from branch state (`fleet touching`), not from the coordinator's reply",
		"Assign one ADR number per agent in the spawn prompt before the batch starts",
		"check the agent's unread reports and inbox before closing",
	} {
		if !strings.Contains(Instructions, want) {
			t.Errorf("admiral instructions lost: %s", want)
		}
	}
}

// Issue #3: the admiral delegated too little and drafted work inline.
func TestInstructionsDelegateByDefault(t *testing.T) {
	for _, want := range []string{
		"## Delegate by default",
		"Never draft the solution in this chat and then offer to spawn",
		"Answer inline only fleet operations, status, relaying reports and trivial facts",
		"the user must confirm the exact target",
	} {
		if !strings.Contains(Instructions, want) {
			t.Errorf("admiral instructions lost: %s", want)
		}
	}
	if strings.Index(Instructions, "## Delegate by default") > strings.Index(Instructions, "\n## Tools\n") {
		t.Error("delegation rule must come before the Tools section")
	}
}

// ADR-57: the admiral chooses the effort level, so its instructions and the
// fleet_spawn schema must both offer it.
func TestSpawnOffersEffortLevels(t *testing.T) {
	if !strings.Contains(Instructions, "`effort` sizes it per task") {
		t.Error("admiral instructions don't tell the admiral to pick an effort level")
	}
	for _, def := range toolDefs {
		if def.Name != "fleet_spawn" {
			continue
		}
		props, _ := def.InputSchema["properties"].(map[string]any)
		e, ok := props["effort"].(map[string]any)
		if !ok {
			t.Fatal("fleet_spawn has no effort argument")
		}
		levels, _ := e["enum"].([]string)
		if len(levels) != 3 || levels[0] != "light" || levels[2] != "pro" {
			t.Fatalf("effort enum %v", levels)
		}
		return
	}
	t.Fatal("no fleet_spawn tool")
}

// ADR-74: fleet_spawn and fleet_squad_spawn pass driver through to the spawn.
func TestSpawnPassesDriver(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "no-config.toml"))
	f, err := fleet.New(&tmux.Client{Socket: "fleet-test-unused", Config: "/dev/null"}, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	s := New(f, nil)
	_, err = s.call("fleet_spawn", json.RawMessage(`{"name":"c1","profile":"pi","dir":"`+home+`","driver":"acp"}`))
	if err == nil || !strings.Contains(err.Error(), "no ACP server") {
		t.Errorf("fleet_spawn pi driver=acp: %v", err)
	}
	for _, def := range append(append([]tool{}, toolDefs...), squadToolDefs...) {
		if def.Name == "fleet_spawn" || def.Name == "fleet_squad_spawn" {
			props, _ := def.InputSchema["properties"].(map[string]any)
			if _, ok := props["driver"]; !ok {
				t.Errorf("%s has no driver argument", def.Name)
			}
		}
	}
}

// ADR-242: the rulebook names no tool table; tool descriptions and
// fleet_help carry when to use each, the rulebook keeps the ✱ rule and
// the status-reply progress bars.
func TestInstructionsLeanRules(t *testing.T) {
	for _, want := range []string{
		"`fleet_help tool=<name>` gives the full text",
		"✱ tools (`fleet_answer`, `fleet_close`, `fleet_access_decide`",
		"a status reply adds one progress bar line per workstream or agent",
		"retiring stale pinned rules",
	} {
		if !strings.Contains(Instructions, want) {
			t.Errorf("admiral instructions lost: %s", want)
		}
	}
	if strings.Contains(Instructions, "| Job | Tools |") {
		t.Error("the tool table is back: tool descriptions carry it (ADR-242)")
	}
}

// A claude admiral has the rules in its system prompt; its server sends a
// pointer instead of cutting them at Claude's MCP instructions cap (ADR-86).
func TestRulesInPromptSendsPointer(t *testing.T) {
	s := &Server{}
	if s.instructions() != Instructions {
		t.Fatal("admiral without --rules-in-prompt lost the rules")
	}
	s.RulesInPrompt = true
	if got := s.instructions(); got != RulesPointer || len(got) > 4000 {
		t.Fatalf("%q", got)
	}
}

// ADR-129: a card `may` covering the step replaces the user's OK; CI and
// `fleet merge`'s checks are the gate. Infra and external trackers still ask.
func TestInstructionsGatesMergeOnCI(t *testing.T) {
	if strings.Contains(Instructions, "Ask before telling any agent to merge") {
		t.Error("admiral instructions still ask before every merge")
	}
	for _, want := range []string{"green CI", "one publisher", "infrastructure", "tracker"} {
		if !strings.Contains(Instructions, want) {
			t.Errorf("admiral instructions lack %q", want)
		}
	}
}

// ADR-234: the admiral rules carry the same ask policy as the playbook.
func TestInstructionsCarryTheAskPolicy(t *testing.T) {
	if !strings.Contains(Instructions, playbook.AskPolicy()) || strings.Contains(Instructions, playbook.AskMarker) {
		t.Fatal("admiral instructions don't carry the ask policy in place of its marker")
	}
	if strings.Index(Instructions, "## When to ask the user") > strings.Index(Instructions, "\n## Tools\n") {
		t.Error("ask policy must come before the Tools section")
	}
}
