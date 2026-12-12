package deliver

import (
	"strings"
	"testing"
	"time"
)

func TestLastCommand(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"none", "All done, merged as abc123.", ""},
		{"bash block", "Run this:\n\n```bash\nsudo dnf install -y wl-clipboard\n```\n\nThen retry.", "sudo dnf install -y wl-clipboard"},
		{"newest block wins", "```sh\necho one\n```\nand\n```\necho two\n```", "echo two"},
		{"non-shell block skipped", "```bash\nmake build\n```\n```go\nfunc main() {}\n```", "make build"},
		{"bang line", "Paste this into my prompt:\n\n! sudo systemctl restart foo\n", "! sudo systemctl restart foo"},
		{"bang in backticks in a list", "- `! sudo chown -R me ~/.fleet`", "! sudo chown -R me ~/.fleet"},
		{"inline sudo span", "Run `sudo dnf upgrade --refresh` when you have a minute.", "sudo dnf upgrade --refresh"},
		{"inline non-command span ignored", "See `cmd/fleet/copy.go` for it.", ""},
		{"console prompts", "```console\n$ git pull\nAlready up to date.\n$ make install\n```", "git pull\nmake install"},
		{"multi-line block dedented", "1. Do:\n   ```bash\n   cd ~/x\n   make\n   ```", "cd ~/x\nmake"},
		{"bang line after block", "```bash\necho old\n```\n! echo new", "! echo new"},
		{"tilde fence", "~~~\nls -la\n~~~", "ls -la"},
		{"unclosed block", "Here:\n```bash\nsudo reboot", "sudo reboot"},
		{"fence in block", "````md\n```bash\nnope\n```\n````", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := LastCommand(c.in); got != c.want {
				t.Errorf("LastCommand() = %q, want %q", got, c.want)
			}
		})
	}
}

// fleet copy delivers as md: the plain conversion would eat shell syntax.
func TestCopyCommandAsMDKeepsBytes(t *testing.T) {
	cmd := "# deps\npython -m a.__main__ && ls build/*/x/* `date`"
	var got []byte
	e := Env{Home: t.TempDir(), Now: time.Now, Copy: func(b []byte, _ string) error { got = b; return nil }}
	if _, _, err := Deliver(e, Request{Src: "-", Stdin: strings.NewReader(cmd), Copy: true, As: "md"}); err != nil {
		t.Fatal(err)
	}
	if string(got) != cmd {
		t.Errorf("clipboard = %q, want %q", got, cmd)
	}
}
