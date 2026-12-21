package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ClaudeConfigDir is the profile's CLAUDE_CONFIG_DIR, else ~/.claude.
func (p Profile) ClaudeConfigDir() string {
	home, _ := os.UserHomeDir()
	dir := strings.TrimSpace(os.ExpandEnv(p.Env["CLAUDE_CONFIG_DIR"]))
	if dir == "" {
		return filepath.Join(home, ".claude")
	}
	dir = strings.TrimPrefix(dir, "~/")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home, dir)
	}
	return dir
}

// claudeAuthEnv are the variables that let Claude Code run without the login
// in its config dir.
var claudeAuthEnv = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"}

// ClaudeLoggedOut reports whether a Claude profile's stored login is dead, so
// an agent on it would stop at its first request. It reads the config dir's
// .credentials.json and asks no server: Claude Code blanks the tokens there
// when a login ends. Only a login that is there and over counts; no file (a
// keychain holds it, or the dir is new) or an unreadable one is not evidence.
func (p Profile) ClaudeLoggedOut(now time.Time) bool {
	if p.Family() != FamilyClaude {
		return false
	}
	for _, k := range claudeAuthEnv {
		if os.ExpandEnv(p.Env[k]) != "" || os.Getenv(k) != "" {
			return false
		}
	}
	var set struct {
		APIKeyHelper string            `json:"apiKeyHelper"`
		Env          map[string]string `json:"env"`
	}
	if b, err := os.ReadFile(filepath.Join(p.ClaudeConfigDir(), "settings.json")); err == nil && json.Unmarshal(b, &set) == nil {
		if set.APIKeyHelper != "" || slices.ContainsFunc(claudeAuthEnv, func(k string) bool { return set.Env[k] != "" }) {
			return false
		}
	}
	b, err := os.ReadFile(filepath.Join(p.ClaudeConfigDir(), ".credentials.json"))
	if err != nil {
		return false
	}
	var c struct {
		OAuth *struct {
			AccessToken           string `json:"accessToken"`
			ExpiresAt             int64  `json:"expiresAt"`
			RefreshToken          string `json:"refreshToken"`
			RefreshTokenExpiresAt int64  `json:"refreshTokenExpiresAt"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(b, &c) != nil || c.OAuth == nil {
		return false
	}
	o, ms := c.OAuth, now.UnixMilli()
	access := o.AccessToken != "" && (o.ExpiresAt == 0 || o.ExpiresAt > ms)
	refresh := o.RefreshToken != "" && (o.RefreshTokenExpiresAt == 0 || o.RefreshTokenExpiresAt > ms)
	return !access && !refresh
}
