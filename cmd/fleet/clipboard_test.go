package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// runCopy feeds sel to the guarded copy-command the way tmux's copy-pipe does.
func runCopy(t *testing.T, cc, sel string, env ...string) {
	t.Helper()
	c := exec.Command("sh", "-c", cc)
	c.Stdin = strings.NewReader(sel)
	c.Env = append(os.Environ(), env...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("copy-command: %v: %s", err, out)
	}
}

// A clip-clean that cannot run (binary moved, older fleet) must not turn
// every copy into a no-op: the raw selection is copied instead.
func TestGuardedCopyFallsBackWhenCleanFails(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "clip")
	runCopy(t, guardedCopyCommand(filepath.Join(t.TempDir(), "gone"), "tee "+out), "fix it\n")
	if got, _ := os.ReadFile(out); string(got) != "fix it\n" {
		t.Errorf("clipboard got %q, want the raw selection", got)
	}
}

// A click into a pane runs copy-command with an empty or blank selection;
// passing that on wiped the user's clipboard.
func TestGuardedCopySkipsBlankSelections(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "clip")
	cc := guardedCopyCommand(os.Args[0], "tee "+out)
	for _, c := range []struct{ name, sel, want string }{
		{"empty", "", ""},
		{"whitespace", " \n\t \n", ""},
		{"normal", "  hello it's\n\n", "  hello it's"},
		{"TUI chrome only", "\n╹▀▀▀▀▀▀▀▀", ""},
		{"text and chrome", "fix it\n████████", "fix it"},
	} {
		os.Remove(out)
		runCopy(t, cc, c.sel)
		got, err := os.ReadFile(out)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: copy-command ran with %q", c.name, got)
			}
			continue
		}
		if string(got) != c.want {
			t.Errorf("%s: clipboard got %q, want %q", c.name, got, c.want)
		}
	}
}

// Each wl-copy fleet starts replaces the previous one, so one that never got
// the selection (GNOME without data-control) does not linger.
func TestGuardedWlCopyReplacesThePreviousOne(t *testing.T) {
	bin, run := t.TempDir(), t.TempDir()
	fake := "#!/bin/sh\ntrap 'kill $!; exit 0' TERM\ncat >\"$0.out\"\nsleep 30 & wait\n"
	if err := os.WriteFile(filepath.Join(bin, "wl-copy"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "XDG_RUNTIME_DIR=" + run}
	cc := guardedCopyCommand(os.Args[0], "wl-copy")
	pidOf := func() int {
		var p int
		for range 100 {
			b, _ := os.ReadFile(filepath.Join(run, "fleet-wl-copy.pid"))
			if p, _ = strconv.Atoi(strings.TrimSpace(string(b))); p > 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		return p
	}
	alive := func(p int) bool { return syscall.Kill(p, 0) == nil }
	runCopy(t, cc, "one", env...)
	first := pidOf()
	if first <= 0 {
		t.Fatal("no pidfile after the first copy")
	}
	t.Cleanup(func() { syscall.Kill(first, syscall.SIGTERM) })
	runCopy(t, cc, "two", env...)
	second := pidOf()
	if second <= 0 {
		t.Fatal("no pidfile after the second copy")
	}
	t.Cleanup(func() { syscall.Kill(second, syscall.SIGTERM) })
	if second == first {
		t.Fatalf("pidfile still names the first wl-copy %d", first)
	}
	gone := false
	for i := 0; i < 100 && !gone; i++ {
		var ws syscall.WaitStatus
		syscall.Wait4(first, &ws, syscall.WNOHANG, nil)
		gone = !alive(first)
		time.Sleep(20 * time.Millisecond)
	}
	if !gone {
		syscall.Kill(first, syscall.SIGTERM)
		t.Errorf("the first wl-copy %d still runs after the second copy", first)
	}
	runCopy(t, cc, "  ", env...)
	if p := pidOf(); p != second || !alive(second) {
		t.Errorf("a blank copy replaced the wl-copy holding the clipboard (pid %d, was %d)", p, second)
	}
}

// VTE terminals (Ptyxis, GNOME Terminal) drop tmux's OSC 52, so a copy in a
// fleet pane never reached the system clipboard. copy-command must name the
// session's clipboard tool.
func TestCopyCommand(t *testing.T) {
	t.Parallel()
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	look := func(have ...string) func(string) (string, error) {
		return func(b string) (string, error) {
			if slices.Contains(have, b) {
				return "/usr/bin/" + b, nil
			}
			return "", exec.ErrNotFound
		}
	}
	for _, c := range []struct {
		name string
		env  func(string) string
		look func(string) (string, error)
		goos string
		want string
	}{
		{"wayland", env("WAYLAND_DISPLAY", "wayland-0", "DISPLAY", ":0"), look("wl-copy", "xclip"), "linux", "wl-copy"},
		{"gnome wayland prefers xclip", env("WAYLAND_DISPLAY", "wayland-0", "DISPLAY", ":0", "XDG_CURRENT_DESKTOP", "ubuntu:GNOME"), look("wl-copy", "xclip"), "linux", "xclip -selection clipboard -in"},
		{"gnome wayland without xclip", env("WAYLAND_DISPLAY", "wayland-0", "DISPLAY", ":0", "XDG_CURRENT_DESKTOP", "GNOME"), look("wl-copy", "xsel"), "linux", "wl-copy"},
		{"gnome wayland without Xwayland", env("WAYLAND_DISPLAY", "wayland-0", "XDG_CURRENT_DESKTOP", "GNOME"), look("wl-copy", "xclip"), "linux", "wl-copy"},
		{"wayland without wl-copy falls back to X", env("WAYLAND_DISPLAY", "wayland-0", "DISPLAY", ":0"), look("xclip"), "linux", "xclip -selection clipboard -in"},
		{"x11 xsel", env("DISPLAY", ":0"), look("xsel", "wl-copy"), "linux", "xsel --clipboard --input"},
		{"macos", env(), look("pbcopy"), "darwin", "pbcopy"},
		{"headless", env(), look("wl-copy", "xclip"), "linux", ""},
	} {
		if got := copyCommand(c.env, c.look, c.goos); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
