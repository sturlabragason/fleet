package main

import (
	"strings"
	"testing"
)

// Selections captured from fleet's tmux paste buffers after a drag in a
// Copilot CLI pane: its input box draws a ╹▀▀▀ row under the prompt and a ┃
// scrollbar at the right edge, and a copy took them along with the text.
func TestCleanCopyDropsTUIChrome(t *testing.T) {
	t.Parallel()
	bar := strings.Repeat("▀", 64)
	for _, c := range []struct{ name, in, want string }{
		{"input box frame only", "\n╹" + bar, ""},
		{"stray half block", "▀", ""},
		{"text then frame rows", "copilot, add a safeguard\n" + bar + "\n" + strings.Repeat("█", 64), "copilot, add a safeguard"},
		{"frame then status line", "\n╹" + bar + "\n Interactive · Manual Approval · ", ""},
		{"whole input box", " ~/git/fleet   [⎇ main]   \n╻" + strings.Repeat("▄", 64) + "\n┃ fix the clipboard\n╹" + bar + "\n Interactive · Manual Approval · @ files   \nctx ░░░░ 0%  pool ████░░░░ 54%", " ~/git/fleet   [⎇ main]\nfix the clipboard"},
		{"right scrollbar and padding", " The draft is ready,               ┃\n     on its own branch.  ┃\n     not merged yet.   ", " The draft is ready,\n     on its own branch.\n     not merged yet."},
		{"left input bar", "┃ fix the clipboard", "fix the clipboard"},
		{"rounded box at edges", "╭──────╮\n│ hi   │\n╰──────╯", "│ hi   │"},
		{"box inside kept", "x\n╭───╮\n│ hi │\n╰───╯\ny", "x\n╭───╮\n│ hi │\n╰───╯\ny"},
		{"padded table row kept", "│ Name     │ Value    │", "│ Name     │ Value    │"},
		{"tree kept", "cmd/\n├── fleet\n│   └── main.go", "cmd/\n├── fleet\n│   └── main.go"},
		{"table rule inside kept", "a │ b\n──┼──\nc │ d", "a │ b\n──┼──\nc │ d"},
		{"plain text untouched", "  hello it's", "  hello it's"},
		{"blank", " \n\t", ""},
	} {
		if got := cleanCopy(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
