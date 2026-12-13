package tmux

import (
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testClient returns a client on a throwaway socket, killed at cleanup.
func testClient(t *testing.T) *Client {
	t.Helper()
	c := &Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer() })
	return c
}

func TestSpawnPasteCapture(t *testing.T) {
	c := testClient(t)
	p, err := c.Spawn("s", "w1", "", nil, "cat")
	if err != nil || !strings.HasPrefix(p, "%") {
		t.Fatalf("spawn: %q %v", p, err)
	}
	if err := c.SetPaneOption(p, "@fleet_agent", "a1"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPaneOption(p, "@fleet_side_rows", "5"); err != nil {
		t.Fatal(err)
	}
	if err := c.Paste(p, "hello fleet", true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		out, _ := c.Capture(p, 0)
		if strings.Count(out, "hello fleet") >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("capture: %q", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
	ps, err := c.ListPanes("")
	if err != nil || len(ps) != 1 || ps[0].Agent != "a1" || ps[0].Window != "w1" || ps[0].SideRows != 5 {
		t.Fatalf("list: %+v %v", ps, err)
	}
	p2, _ := c.Spawn("s", "w2", "", nil, "cat")
	if _, err := c.Run("join-pane", "-d", "-s", p2, "-t", p); err != nil {
		t.Fatal(err)
	}
	ps, _ = c.ListPanes(p)
	if len(ps) != 2 {
		t.Fatalf("join: %+v", ps)
	}
}

// A command that exits at once still leaves its dead pane, whether SpawnKeep
// makes the session (w1) or a window in it (w2).
func TestListPanesDeadStatus(t *testing.T) {
	c := testClient(t)
	for _, w := range []string{"w1", "w2"} {
		p, err := c.SpawnKeep("s", w, "", nil, "exit 3")
		if err != nil {
			t.Fatal(err)
		}
		ps, _ := c.ListPanes(p)
		if len(ps) != 1 {
			t.Fatalf("%s: pane %s gone: %+v", w, p, ps)
		}
		// Dead comes when the pty closes, the status when tmux reaps the child.
		for end := time.Now().Add(3 * time.Second); len(ps) == 1 && ps[0].DeadStatus == "" && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			ps, _ = c.ListPanes(p)
		}
		if len(ps) != 1 || !ps[0].Dead || ps[0].DeadStatus != "3" || ps[0].DeadSignal != "" {
			t.Fatalf("%s: dead fields: %+v", w, ps)
		}
	}
	if h, _ := c.Run("show-hooks", "-t", "=s:"); strings.Contains(h, "after-new-window") {
		t.Fatalf("hook left set: %q", h)
	}
}

// TestCaptureDropsGhostText: Claude Code draws its next-prompt suggestion
// faint in the empty input box. Read as typed text, it kept every report
// wake out of the admiral pane and froze an idle agent at "working" until
// fleet called it stuck. The bytes are copied from real `capture-pane -e`
// lines (Claude's prompt, Copilot's transcript bar), text scrubbed. Faint text with normal text after it is content and stays.
func TestCaptureDropsGhostText(t *testing.T) {
	ghost := "\x1b[39m❯ \x1b[2mgo with the first option\x1b[0m"
	bar := "\x1b[2m\x1b[38;2;145;152;161m│\x1b[0m \x1b[3m\x1b[38;2;145;152;161mrunning ffprobe\x1b[0m"
	color := "\x1b[38;2;145;152;161mnot faint\x1b[0m"
	c := testClient(t)
	p, err := c.Spawn("s", "w1", "", nil, "printf '%s\\n%s\\n%s\\n' '"+ghost+"' '"+bar+"' '"+color+"'; sleep 30")
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for i := 0; i < 50 && !strings.Contains(got, "not faint"); i++ {
		time.Sleep(50 * time.Millisecond)
		got, _ = c.Capture(p, 0)
	}
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "❯" || lines[1] != "│ running ffprobe" || lines[2] != "not faint" {
		t.Fatalf("capture = %q", got)
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("escapes left in %q", got)
	}
}

// Without a UTF-8 locale the tmux client prints tabs in -F output as '_' (#21).
func TestListPanesWithoutUTF8Locale(t *testing.T) {
	for _, k := range []string{"LANG", "LC_ALL", "LC_CTYPE", "TMUX"} {
		t.Setenv(k, "") // restores the original value at cleanup
		os.Unsetenv(k)
	}
	c := testClient(t)
	p, err := c.Spawn("s", "w", "", nil, "cat")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetPaneOption(p, "@fleet_agent", "a1"); err != nil {
		t.Fatal(err)
	}
	ps, err := c.ListPanes("")
	if err != nil || len(ps) != 1 || ps[0].ID != p || ps[0].Agent != "a1" {
		t.Fatalf("list: %+v %v", ps, err)
	}
}

// tmux 3.8 refuses send-keys while the best attached client is read-only;
// SendKeys then writes the keys' bytes with paste-buffer instead.
func TestSendKeysWithReadOnlyClient(t *testing.T) {
	c := testClient(t)
	p, err := c.Spawn("s", "w", "", nil, "cat")
	if err != nil {
		t.Fatal(err)
	}
	ro := exec.Command("tmux", append(c.base(), "-C", "attach", "-r", "-t", "s")...)
	in, _ := ro.StdinPipe()
	// A control client whose output nobody reads falls behind and tmux
	// drops it; then send-keys is no longer refused and the end of this
	// test flaked on a loaded CI runner.
	ro.Stdout = io.Discard
	if err := ro.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); ro.Wait() })
	deadline := time.Now().Add(3 * time.Second)
	for {
		out, _ := c.Run("list-clients", "-F", "#{client_readonly}")
		if strings.Contains(out, "1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("read-only client never attached")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := c.SendKeys(p, "-l", "--", "abcx"); err != nil {
		t.Fatal(err)
	}
	if err := c.SendKeys(p, "BSpace", "Enter"); err != nil {
		t.Fatal(err)
	}
	for {
		out, _ := c.Capture(p, 0)
		if strings.Count(out, "abc\n") >= 2 || strings.Count(out, "abc") >= 2 {
			break
		}
		if time.Now().After(deadline.Add(2 * time.Second)) {
			t.Fatalf("capture: %q", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Older tmux (before 3.8) does not refuse send-keys here at all.
	if _, raw := c.Run("send-keys", "-t", p, "C-c"); raw != nil {
		if err := c.SendKeys(p, "C-c"); err == nil {
			ro, _ := c.Run("list-clients", "-F", "#{client_readonly}")
			t.Fatalf("a key with no byte form must still fail (refused before: %v; read-only clients now: %q)", raw, ro)
		}
	}
}

// A TMUX_TMPDIR that was removed must not let tmux fall back to the user's
// default socket dir, where -L fleet is the real fleet server (ADR-81).
func TestRunRefusesGoneTmpdir(t *testing.T) {
	t.Setenv("TMUX_TMPDIR", filepath.Join(t.TempDir(), "gone"))
	c := New("fleet-test-gone")
	if _, err := c.Run("set-option", "-gu", "@fleet_reports"); !errors.Is(err, ErrTmpdirGone) {
		t.Fatalf("err = %v, want ErrTmpdirGone", err)
	}
	if c.HasSession("fleet") {
		t.Error("HasSession through a gone TMUX_TMPDIR")
	}
}

// A test's tmux server must not write a utmp/wtmp login record per pane:
// thousands of them a run made accounts-daemon re-read wtmp nonstop. With
// no_new_privs the setgid utempter helper cannot open wtmp (testenv.Main).
func TestTestServerHasNoNewPrivs(t *testing.T) {
	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc")
	}
	c := testClient(t)
	if _, err := c.Spawn("s", "w1", "", nil, "cat"); err != nil {
		t.Fatal(err)
	}
	pid, err := c.Run("display-message", "-p", "#{pid}")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("/proc/" + strings.TrimSpace(pid) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "NoNewPrivs:\t1") {
		t.Fatalf("tmux server %s runs without no_new_privs, so each pane writes wtmp", strings.TrimSpace(pid))
	}
}

// A hung tmux call ends with an error instead of stalling its caller for
// good; a popup or menu, which waits on the user, is never cut short
// (ADR-113).
func TestHungCommandTimesOut(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexec sleep 0.6\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	c := &Client{Socket: "fleet-test-hang", Timeout: 100 * time.Millisecond}
	start := time.Now()
	_, err := c.Run("capture-pane", "-p")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("hung capture-pane: %v", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("timeout took %v", d)
	}
	if _, err := c.Run("display-popup", "-E", "true"); err != nil {
		t.Errorf("popup was cut short: %v", err)
	}
}

func TestNoServer(t *testing.T) {
	for msg, want := range map[string]bool{
		"tmux list-panes: exit status 1: no server running on /tmp/tmux-1/x":                     true,
		"tmux list-panes: exit status 1: error connecting to /tmp/x (No such file or directory)": true,
		"tmux list-panes: exit status 1: error connecting to /tmp/x (Permission denied)":         false,
		"tmux list-panes: context deadline exceeded: ":                                           false,
	} {
		if got := NoServer(errors.New(msg)); got != want {
			t.Errorf("NoServer(%q) = %v, want %v", msg, got, want)
		}
	}
}

// TestInteractive: a command that waits on the user gets no timeout, also
// when run-shell -C wraps it (a popup fitted to the client).
func TestInteractive(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"display-popup", "-E", "x"}, true},
		{[]string{"run-shell", "-C", "'display-popup' '-E' 'x'"}, true},
		{[]string{"run-shell", "-C", "display-menu -T x"}, true},
		{[]string{"run-shell", "-C", "'send-keys' 'x'"}, false},
		{[]string{"run-shell", "echo display-popup"}, false},
		{[]string{"list-panes"}, false},
		{nil, false},
	} {
		if got := Interactive(tc.args); got != tc.want {
			t.Errorf("Interactive(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

// A pane scrolled back is in copy mode, whose key table would swallow typed
// keys and Enter; SendKeys and Paste leave the mode first, so the text
// reaches the program.
func TestTypingLeavesCopyMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  func(c *Client, p string) error
	}{
		{"send-keys", func(c *Client, p string) error { return c.SendKeys(p, "-l", "--", "abc") }},
		{"paste", func(c *Client, p string) error { return c.Paste(p, "abc", false) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t)
			p, err := c.Spawn("s", "w", "", nil, "cat")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Run("copy-mode", "-t", p); err != nil {
				t.Fatal(err)
			}
			if err := tc.typ(c, p); err != nil {
				t.Fatal(err)
			}
			if err := c.SendKeys(p, "Enter"); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				out, _ := c.Capture(p, 0)
				if strings.Count(out, "abc") >= 2 {
					break
				}
				if time.Now().After(deadline) {
					mode, _ := c.Run("display-message", "-p", "-t", p, "#{pane_in_mode}")
					t.Fatalf("typed text lost; pane_in_mode=%s capture: %q", mode, out)
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
}
