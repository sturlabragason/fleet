package fleet

import (
	"os"
	"path/filepath"
	"testing"
)

// A blank name must not reach paneOf (the admiral's pane) or PluginDir
// (every agent's plugins).
func TestCloseRefusesBlankName(t *testing.T) {
	f := &Fleet{Home: t.TempDir()}
	plugins := filepath.Join(f.Home, "plugins", "a1")
	if err := os.MkdirAll(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"", "  "} {
		if err := f.Close(n); err == nil {
			t.Fatalf("Close(%q) accepted", n)
		}
	}
	if _, err := os.Stat(plugins); err != nil {
		t.Fatalf("plugins removed: %v", err)
	}
}
