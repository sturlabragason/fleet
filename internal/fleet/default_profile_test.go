package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/tools"
)

// A spawn without a profile takes its dir's context profile, else the
// default, which moves to a fallback while its login is dead (ADR-353).
func TestDefaultProfileFollowsContextAndLogin(t *testing.T) {
	f := accountFleet(t)
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		t.Setenv(k, "")
	}
	work, seat := t.TempDir(), filepath.Join(t.TempDir(), "seat")
	cfg := "[defaults]\nmax_working = 0\nprofile = \"seat\"\nfallback = [\"gone\", \"cat2\"]\ncontext_profiles = { work = \"cat1\" }\n\n[integrations.task.contexts]\nwork = \"" + work + "\"\n"
	if err := os.WriteFile(os.Getenv("FLEET_CONFIG"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(seat, 0o700); err != nil {
		t.Fatal(err)
	}
	f.Profiles["seat"] = tools.Profile{Command: "sh", Patterns: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": seat}}
	check := func(dir, want, note string) {
		t.Helper()
		p, n := f.DefaultProfile(dir)
		if p != want || (note == "") != (n == "") || !strings.Contains(n, note) {
			t.Errorf("DefaultProfile(%s) = %q %q, want %q %q", dir, p, n, want, note)
		}
	}
	check(filepath.Join(work, "repo.wt", "a1"), "cat1", "")
	check(t.TempDir(), "seat", "")

	if err := os.WriteFile(filepath.Join(seat, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"","refreshToken":"","expiresAt":0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	check(t.TempDir(), "cat2", "steered from seat to cat2: account seat: logged out, needs /login")
	check(work, "cat1", "")
	f.Profiles["keyed"] = tools.Profile{Command: "sh", Patterns: "claude", Env: map[string]string{"CLAUDE_CONFIG_DIR": seat, "ANTHROPIC_API_KEY": "k"}}
	if why, held := f.AccountHeld("keyed"); held {
		t.Errorf("a profile with its own key is held by the account's dead login: %s", why)
	}
	a, err := f.Spawn("s1", "seat", "", "")
	if err != nil || a.Status != "queued" || a.LastLine != "account seat: logged out, needs /login" {
		t.Errorf("spawn on a dead login not queued: %v %+v", err, a)
	}
}
