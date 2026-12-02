package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unicode"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/tools"
)

// copyCommand picks the program tmux's copy-pipe sends a copy-mode selection
// to, so a mouse or keyboard copy in a fleet pane reaches the system
// clipboard. tmux's own OSC 52 path stays on, but VTE terminals (GNOME
// Terminal, Ptyxis) ignore OSC 52. Empty means no known tool: leave tmux's
// default. See DESIGN.md ADR-28.
func copyCommand(getenv func(string) string, lookPath func(string) (string, error), goos string) string {
	has := func(bin string) bool { _, err := lookPath(bin); return err == nil }
	if goos == "darwin" && has("pbcopy") {
		return "pbcopy"
	}
	const xclip = "xclip -selection clipboard -in"
	if getenv("WAYLAND_DISPLAY") != "" && has("wl-copy") {
		// Mutter has no data-control protocol, so wl-copy maps a window to get
		// focus (it shows as "wl-clipboard" in Alt-Tab). xclip through
		// Xwayland reaches the same clipboard with no window (ADR-28).
		if isGNOME(getenv("XDG_CURRENT_DESKTOP")) && getenv("DISPLAY") != "" && has("xclip") {
			return xclip
		}
		return "wl-copy"
	}
	if getenv("DISPLAY") != "" {
		if has("xclip") {
			return xclip
		}
		if has("xsel") {
			return "xsel --clipboard --input"
		}
	}
	return ""
}

func isGNOME(desktop string) bool {
	for d := range strings.SplitSeq(desktop, ":") {
		if strings.EqualFold(d, "GNOME") {
			return true
		}
	}
	return false
}

// guardedCopyCommand wraps cmd so tmux's copy-command never hands it an empty
// or whitespace-only selection: a click into a pane runs copy-command with
// nothing selected, and passing that on wiped the clipboard. The selection
// goes through `exe clip-clean` (cleanCopy) first, so one that held only TUI
// chrome counts as empty too; if that filter fails (binary gone or too old)
// the raw selection is copied instead of nothing. It runs under sh
// explicitly because tmux uses default-shell, which may be fish. The selection
// is held in a variable (the x keeps trailing newlines), so no temp file is
// left behind. wl-copy runs in the foreground with its PID in a file, and the
// next copy stops the previous one, so a wl-copy that never got focus does
// not linger (ADR-28).
func guardedCopyCommand(exe, cmd string) string {
	script := `s=$(cat; echo x); s=${s%x}
c=$(printf %s "$s" | ` + tools.Quote(exe) + ` clip-clean 2>/dev/null; r=$?; echo x; exit $r) && s=${c%x}
case $s in *[![:space:]]*) ;; *) exit 0;; esac
`
	if cmd == "wl-copy" {
		script += `p=${XDG_RUNTIME_DIR:-${TMPDIR:-/tmp}}/fleet-wl-copy.pid
o=$(cat "$p" 2>/dev/null)
printf %s "$s" | wl-copy --foreground >/dev/null 2>&1 &
echo $! >"$p"
case $o in ''|*[!0-9]*) exit 0;; esac
case $(tr '\0' ' ' <"/proc/$o/cmdline" 2>/dev/null) in *'wl-copy --foreground'*) kill "$o" 2>/dev/null;; esac
exit 0`
	} else {
		script += `printf %s "$s" | ` + cmd + ` >/dev/null 2>&1`
	}
	return "sh -c " + tools.Quote(script)
}

// clipboardSpec is the clipboard as a companion (ADR-126): [integrations.clipboard]
// path = "off" stops fleet setting copy-pipe, a path makes it pipe there.
var clipboardSpec = companion.Register(companion.Spec{
	Name:    "clipboard",
	Bins:    []string{"pbcopy", "wl-copy", "xclip", "xsel"},
	Feature: "copying a tmux selection to the system clipboard",
	Hint:    "install wl-clipboard (Wayland) or xclip (X11)",
})

func hostCopyCommand(exe string) string {
	t, err := companion.Find(clipboardSpec)
	var cmd string
	switch {
	case errors.Is(err, companion.ErrOff):
		return ""
	case err == nil && t.Source != "PATH":
		cmd = tools.ShellCommand(t.Argv())
	default:
		cmd = copyCommand(os.Getenv, exec.LookPath, runtime.GOOS)
	}
	if cmd == "" {
		return ""
	}
	return guardedCopyCommand(exe, cmd)
}

// chromeRunes are glyphs TUIs draw as chrome and text never needs: heavy
// bars, rounded corners and the block elements (U+2580–U+259F).
const chromeRunes = "┃━╹╻╸╺┏┓┗┛╭╮╯╰"

func isChrome(r rune) bool { return r >= 0x2580 && r <= 0x259F || strings.ContainsRune(chromeRunes, r) }

// isBar is chrome a TUI draws at a line's edge (an input bar, a scrollbar):
// block elements and heavy verticals. Corners and light borders are left
// alone there, so boxes and tables keep their shape.
func isBar(r rune) bool { return r >= 0x2580 && r <= 0x259F || strings.ContainsRune("┃╹╻", r) }

// isFrame is any box-drawing or block glyph (U+2500–U+259F).
func isFrame(r rune) bool { return r >= 0x2500 && r <= 0x259F }

// only reports whether s holds at least one rune and every non-space rune
// passes is.
func only(s string, is func(rune) bool) bool {
	t := strings.TrimSpace(s)
	return t != "" && strings.IndexFunc(t, func(r rune) bool { return !is(r) && !unicode.IsSpace(r) }) < 0
}

// cleanCopy strips the TUI chrome a mouse selection in an agent pane picks up
// along with the text (ADR-28): rows of block glyphs (Copilot's input box),
// a bar at the start of a line, a scrollbar after the padding at its end,
// and the padding itself. Light box-drawing that is text (trees,
// table rules) stays, except whole rule lines at the selection's edges. A
// row of upper half blocks is the bottom of an input box (Copilot's
// ╹▀▀▀): only the mode/status bar is below it, so the copy ends there.
func cleanCopy(s string) string {
	var lines []string
	for l := range strings.SplitSeq(s, "\n") {
		if only(l, isChrome) {
			if strings.Count(l, "▀") >= 8 {
				break
			}
			continue
		}
		if t := strings.TrimLeft(l, " "); t != "" && isBar([]rune(t)[0]) {
			l = strings.TrimPrefix(strings.TrimLeftFunc(t, isBar), " ")
		}
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		if t := strings.TrimRightFunc(l, isBar); t != l && strings.HasSuffix(t, "  ") {
			l = strings.TrimRightFunc(t, unicode.IsSpace)
		}
		lines = append(lines, l)
	}
	edge := func(l string) bool { return strings.TrimSpace(l) == "" || only(l, isFrame) }
	for len(lines) > 0 && edge(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && edge(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// cmdClipClean is the filter the copy-command runs a selection through
// before it reaches the clipboard tool (stdin to stdout).
func cmdClipClean([]string) error {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("read selection: %w", err)
	}
	_, err = io.WriteString(os.Stdout, cleanCopy(string(b)))
	return err
}
