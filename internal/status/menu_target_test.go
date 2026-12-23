package status

import (
	"strings"
	"testing"
)

// The command a prompt approves is read with it (ADR-357), so the same
// question over another command is a different prompt, and a prompt whose
// command is not all on screen is marked Cut.
func TestMenuTarget(t *testing.T) {
	sets := Load(t.TempDir())
	claude := capture(t, "claude", "waiting-approval.txt")
	tests := []struct {
		name, set, text, target string
		cut                     bool
	}{
		{"claude framed", "claude", claude, "git log --oneline -5 && make test", false},
		{"copilot inner box", "copilot", capture(t, "copilot", "waiting-approval.txt"), "cd ~/git/fleet.wt/teams && make test", false},
		{"copilot dirs", "copilot", capture(t, "copilot", "waiting-dirs.txt"), "/home/user/src/web-ui.wt/nav", false},
		{"agy", "agy", capture(t, "agy", "waiting-approval.txt"), "Requesting permission for:\ndate", false},
		{"copilot no command on screen", "copilot", capture(t, "copilot", "waiting-approval-no-footer.txt"), "", true},
		{"claude command cut off", "claude", strings.Replace(claude, "\n git log --oneline -5 && make test\n", "\n git log --oneline -5 && make te…\n", 1), "git log --oneline -5 && make te…", true},
		{"claude box top scrolled off", "claude", claude[strings.Index(claude, " list recent commits"):], "git log --oneline -5 && make test", true},
		{"claude imports needs none", "claude", capture(t, "claude", "waiting-imports.txt"), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, ok := sets[tt.set].Menu(tt.text)
			if !ok {
				t.Fatal("no menu")
			}
			if m.Target != tt.target || m.Cut != tt.cut {
				t.Errorf("target %q cut %v, want %q cut %v", m.Target, m.Cut, tt.target, tt.cut)
			}
		})
	}
}

// The reproduced gap: `ls -la` and `rm -rf build` both read as "Do you want
// to proceed? 1. Yes 2. No"; with the target their texts differ and an
// expect for one is not bound to the other.
func TestMenuBound(t *testing.T) {
	s := Load(t.TempDir())["claude"]
	screen := func(cmd string) string {
		return "────────────────────────────────────────\n Bash command\n\n   " + cmd +
			"\n   Run it\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel\n"
	}
	ls, ok1 := s.Menu(screen("ls -la"))
	rm, ok2 := s.Menu(screen("rm -rf build"))
	if !ok1 || !ok2 || ls.Question != rm.Question {
		t.Fatalf("menus: %+v %+v", ls, rm)
	}
	if ls.Text() == rm.Text() {
		t.Fatalf("same text for two commands: %q", ls.Text())
	}
	if !ls.Bound(ls.Text()) || rm.Bound(ls.Text()) {
		t.Error("an expect for ls -la must bind ls -la and only it")
	}
	if rm.Bound("Do you want to proceed?") {
		t.Error("the question alone must not bind a command")
	}
	if !rm.Bound("Do you want to proceed? |  Bash command ⏎ rm -rf build\n  run it") {
		t.Error("spacing, case and a ⏎ for a newline must not matter")
	}
	cache, _ := s.Menu(screen("rm -rf build/cache"))
	if rm.Bound(cache.Text()) {
		t.Error("a yes for a longer command must not bind a shorter one")
	}
	other := rm
	other.Question = "Do you want to make this edit?"
	if other.Bound(rm.Text()) {
		t.Error("the same target under another question must not bind")
	}
}

func TestApproves(t *testing.T) {
	for opt, want := range map[string]bool{
		"1. Yes": true, "2. Yes, and don't ask again": true, "1. Allow once": true,
		"3. No, and tell Copilot": false, "4. Deny": false, "2. Reject": false, "4. No, cancel": false,
	} {
		if Approves(opt) != want {
			t.Errorf("Approves(%q) = %v", opt, !want)
		}
	}
}
