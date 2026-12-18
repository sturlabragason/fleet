package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// A PostToolUse hands the agent its unread mail once, in the tool's shape,
// and marks it read; a long batch gets a pointer once and stays unread; the
// config line turns it off (ADR-350).
func TestCmdHookMail(t *testing.T) {
	f := hookTestFleet(t)
	var out strings.Builder
	old := hookOut
	hookOut = &out
	t.Cleanup(func() { hookOut = old })
	post := func(payload string, args ...string) string {
		out.Reset()
		withStdin(t, payload, func() {
			if err := cmdHook(f, append([]string{"PostToolUse"}, args...)); err != nil {
				t.Fatal(err)
			}
		})
		return out.String()
	}
	box := mail.New(filepath.Join(f.Home, "mail"))
	box.Implicit = func(a, b string) bool { return true }
	send := func(to, text string) {
		if _, err := box.Send("lead", to, text); err != nil {
			t.Fatal(err)
		}
	}
	const claude, copilot = `{"permission_mode":"default","tool_name":"Bash"}`, `{"toolName":"bash"}`

	if got := post(claude, "--agent", "w1"); got != "" {
		t.Errorf("no mail: %q", got)
	}
	send("w1", "schema is v2")
	got := post(claude, "--agent", "w1")
	if !strings.HasPrefix(got, `{"hookSpecificOutput":{"additionalContext":"Messages from other fleet agents`) || !strings.Contains(got, `"hookEventName":"PostToolUse"`) || !strings.Contains(got, "schema is v2") {
		t.Errorf("Claude: %q", got)
	}
	if got := post(claude, "--agent", "w1"); got != "" {
		t.Errorf("delivered twice: %q", got)
	}

	send("w2", "rebase first")
	if got := post(copilot, "--agent", "w2", "--no-status"); !strings.HasPrefix(got, `{"additionalContext":"Messages`) || !strings.Contains(got, "rebase first") {
		t.Errorf("Copilot under acp: %q", got)
	}
	send("w2", "sub")
	if got := post(`{"agentId":"s1"}`, "--agent", "w2"); got != "" {
		t.Errorf("subagent got mail: %q", got)
	}

	send("w3", strings.Repeat("x", 6000))
	send("w3", strings.Repeat("y", 6000))
	if got := post(copilot, "--agent", "w3"); !strings.Contains(got, "2 unread, too long to show here: call fleet_inbox now.") {
		t.Errorf("long batch: %q", got)
	}
	if got := post(copilot, "--agent", "w3"); got != "" || f.Mail().Unread("w3") != 2 {
		t.Errorf("long batch pointed twice or marked read: %q, %d unread", got, f.Mail().Unread("w3"))
	}

	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("[defaults]\nhook_mail = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONFIG", cfg)
	p, err := prefs.Load()
	if err != nil {
		t.Fatal(err)
	}
	f.Prefs = p
	send("w4", "off")
	if got := post(claude, "--agent", "w4"); got != "" || f.Mail().Unread("w4") != 1 {
		t.Errorf("hook_mail = false: %q, %d unread", got, f.Mail().Unread("w4"))
	}
}
