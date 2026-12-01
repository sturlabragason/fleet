package harness

import (
	"strings"
	"testing"
)

func TestDetect(t *testing.T) {
	for _, c := range []struct{ name, path, method, update, rollback string }{
		{"copilot", "/h/.npm-global/lib/node_modules/@github/copilot/npm-loader.js", "npm", "npm install -g @github/copilot@latest", "npm install -g @github/copilot@{version}"},
		{"gemini", "/usr/lib/node_modules/gemini/bin/g.js", "npm", "npm install -g gemini@latest", "npm install -g gemini@{version}"},
		{"vibe", "/h/.local/share/uv/tools/mistral-vibe/bin/vibe", "uv", "uv tool upgrade mistral-vibe", "uv tool install --force mistral-vibe=={version}"},
		{"claude", "/h/.local/share/claude/versions/2.1.330", "self", "claude update", "claude install {version}"},
		{"copilot", "/h/.local/bin/copilot", "self", "copilot update", ""},
		{"mystery", "/opt/mystery/bin/mystery", "unknown", "", ""},
	} {
		got := Detect(c.name, c.path)
		if got.Method != c.method || strings.Join(got.Update, " ") != c.update || got.Rollback != c.rollback {
			t.Errorf("Detect(%s, %s) = %+v", c.name, c.path, got)
		}
	}
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"GitHub Copilot CLI 1.0.117.\nRun 'copilot update'": "1.0.117",
		"2.1.330 (Claude Code)":                             "2.1.330",
		"vibe 3.1.5":                                        "3.1.5",
		"fleet v1.90.0-2-ged8f5e43":                         "1.90.0",
		"no version":                                        "",
	} {
		if got := ParseVersion(in); got != want {
			t.Errorf("ParseVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSummary(t *testing.T) {
	if s := Summary([]Result{{Tool: "pi", Outcome: Current}, {Tool: "claude", Outcome: Skipped}}); s != "" {
		t.Errorf("nothing changed, got %q", s)
	}
	s := Summary([]Result{
		{Tool: "pi", Outcome: Updated, Before: "1.5.2", After: "1.7.0", Rollback: "npm install -g p@1.5.2"},
		{Tool: "agy", Outcome: Failed, Reason: "agy update: exit 1"},
	})
	for _, want := range []string{"pi 1.5.2 → 1.7.0", "npm install -g p@1.5.2", "agy update failed: agy update: exit 1"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary %q lacks %q", s, want)
		}
	}
}
