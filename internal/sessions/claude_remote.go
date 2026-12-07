package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// claudeProc is the part of Claude Code's per-process file
// (<config dir>/sessions/<pid>.json) that Remote Control state is read from.
type claudeProc struct {
	PID       int    `json:"pid"`
	Tmux      string `json:"tmux"` // "<session>:@<window>.%<pane>"
	Bridge    string `json:"bridgeSessionId"`
	UpdatedAt int64  `json:"updatedAt"`
}

// ClaudeRemote reports whether the live Claude Code process in tmux pane
// (%N) of session has Remote Control connected: its sessions/<pid>.json
// carries a bridgeSessionId, which Claude clears when the link is turned
// off (ADR-309). found is false when no live process file names the pane.
func ClaudeRemote(configDir, session, pane string) (on, found bool) {
	files, _ := filepath.Glob(filepath.Join(configDir, "sessions", "*.json"))
	var best claudeProc
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var p claudeProc
		if json.Unmarshal(b, &p) != nil || !strings.HasPrefix(p.Tmux, session+":") || !strings.HasSuffix(p.Tmux, "."+pane) {
			continue
		}
		if p.PID <= 0 || !alive(p.PID) || (found && p.UpdatedAt < best.UpdatedAt) {
			continue
		}
		best, found = p, true
	}
	return found && best.Bridge != "", found
}
