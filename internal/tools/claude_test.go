package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClaudeLoggedOut(t *testing.T) {
	for _, k := range claudeAuthEnv {
		t.Setenv(k, "")
	}
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	past, ahead := now.Add(-time.Hour).UnixMilli(), now.Add(time.Hour).UnixMilli()
	login := func(access string, exp int64, refresh string, rexp int64) string {
		return fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"expiresAt":%d,"refreshToken":%q,"refreshTokenExpiresAt":%d}}`, access, exp, refresh, rexp)
	}
	tests := []struct {
		name, file string
		p          Profile
		want       bool
	}{
		{"ended login has blank tokens", login("", 0, "", 0), Profile{Patterns: "claude"}, true},
		{"both tokens over", login("a", past, "r", past), Profile{Patterns: "claude"}, true},
		{"access over, refresh live", login("a", past, "r", ahead), Profile{Patterns: "claude"}, false},
		{"access over, refresh without expiry", login("a", past, "r", 0), Profile{Patterns: "claude"}, false},
		{"access live, no refresh", login("a", ahead, "", 0), Profile{Patterns: "claude"}, false},
		{"no login entry", `{"mcpOAuth":{}}`, Profile{Patterns: "claude"}, false},
		{"torn file", `{"claudeAi`, Profile{Patterns: "claude"}, false},
		{"no file", "", Profile{Patterns: "claude"}, false},
		{"API key set", login("", 0, "", 0), Profile{Patterns: "claude", Env: map[string]string{"ANTHROPIC_API_KEY": "x"}}, false},
		{"another tool", login("", 0, "", 0), Profile{Patterns: "copilot"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.p.Env == nil {
				tc.p.Env = map[string]string{}
			}
			tc.p.Env["CLAUDE_CONFIG_DIR"] = dir
			if got := tc.p.ClaudeLoggedOut(now); got != tc.want {
				t.Errorf("ClaudeLoggedOut = %v, want %v", got, tc.want)
			}
			if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"apiKeyHelper":"get-key"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.p.ClaudeLoggedOut(now) {
				t.Error("logged out although an apiKeyHelper signs in")
			}
		})
	}
}
