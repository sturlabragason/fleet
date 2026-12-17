package tools

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Capabilities come from the profile keys, its capabilities list, else its
// family's defaults (ADR-254).
func TestCaps(t *testing.T) {
	dir := t.TempDir()
	toml := "[lister]\ncommand = \"x\"\nfamily = \"copilot\"\ncapabilities = [\"subagents\", \"acp\", \"bogus\"]\n" +
		"[none]\ncommand = \"y\"\nfamily = \"claude\"\ncapabilities = []\n" +
		"[cp-work]\ncommand = \"copilot\"\npatterns = \"cp-work\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tools.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	ps, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		profile string
		want    []string
	}{
		{"copilot", []string{CapACP, CapAdmiralACP, CapAdmiralMCP, CapContextFill, CapKeyring, CapMCP, CapModelSelect, CapPlanMode, CapResume, CapSessionEvents, CapSubagents}},
		{"claude", []string{CapACP, CapAdmiralMCP, CapMCP, CapModelSelect, CapPlanMode, CapResume, CapSubagents}},
		{"agy", []string{CapACP, CapModelSelect, CapPlanMode, CapResume}},
		{"vibe", []string{CapACP, CapMCP, CapResume}},
		{"pi", []string{CapMCP, CapModelSelect, CapResume}},
		// A list replaces the family's defaults; acp there is not its keys.
		{"lister", []string{CapSubagents}},
		{"none", nil},
		// Copilot's session events and keyring follow the command too
		// (ADR-74 (i), ADR-347); it also takes copilot's acp and peer keys.
		{"cp-work", []string{CapACP, CapKeyring, CapMCP, CapModelSelect, CapSessionEvents}},
	} {
		if got := ps[c.profile].Caps(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: caps %v, want %v", c.profile, got, c.want)
		}
	}
	// A keyring profile's pane waits for the unlock first (ADR-347).
	if got := KeyringWait(ps["cp-work"], "/f", []string{"copilot"}); !reflect.DeepEqual(got, []string{"/f", "keyring-wait", "--", "copilot"}) {
		t.Errorf("KeyringWait(cp-work) = %v", got)
	}
	if got := KeyringWait(ps["claude"], "/f", []string{"claude"}); !reflect.DeepEqual(got, []string{"claude"}) {
		t.Errorf("KeyringWait(claude) = %v", got)
	}
	if !ps["claude"].HasACP() || ps["lister"].HasACP() || ps["pi"].HasACP() {
		t.Error("HasACP does not follow the acp capability")
	}
}
