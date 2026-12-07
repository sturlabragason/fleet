package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The link is read from the live Claude process file that names the pane on
// the fleet session; bridgeSessionId null means Remote Control is off.
func TestClaudeRemote(t *testing.T) {
	me := os.Getpid()
	for _, tc := range []struct {
		name, file string
		on, found  bool
	}{
		{"connected", fmt.Sprintf(`{"pid":%d,"tmux":"fleet:@3.%%1","bridgeSessionId":"session_x"}`, me), true, true},
		{"disconnected", fmt.Sprintf(`{"pid":%d,"tmux":"fleet:@3.%%1","bridgeSessionId":null}`, me), false, true},
		{"other pane", fmt.Sprintf(`{"pid":%d,"tmux":"fleet:@3.%%11","bridgeSessionId":"session_x"}`, me), false, false},
		{"other tmux session", fmt.Sprintf(`{"pid":%d,"tmux":"0:@0.%%1","bridgeSessionId":"session_x"}`, me), false, false},
		{"dead process", `{"pid":999999999,"tmux":"fleet:@3.%1","bridgeSessionId":"session_x"}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "sessions", "1.json"), []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			on, found := ClaudeRemote(dir, "fleet", "%1")
			if on != tc.on || found != tc.found {
				t.Errorf("got on=%v found=%v, want on=%v found=%v", on, found, tc.on, tc.found)
			}
		})
	}
}
