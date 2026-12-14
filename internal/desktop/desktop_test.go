package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	theme := filepath.Join(dir, "icons", "hicolor")
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"icons/hicolor/16x16/apps/fleet.png",
		"icons/hicolor/48x48/apps/fleet.png",
		"icons/hicolor/scalable/apps/fleet.svg",
		"applications/fleet.desktop",
	} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}

	// A second run with nothing changed leaves the theme dir alone, so a
	// cache rebuilt after the first run stays valid.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(theme, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(theme); !st.ModTime().Equal(old) {
		t.Errorf("unchanged install touched the theme dir: %v", st.ModTime())
	}

	// A changed or missing icon is rewritten and bumps the theme dir, so a
	// stale icon-theme.cache stops hiding it.
	png := filepath.Join(theme, "16x16", "apps", "fleet.png")
	if err := os.WriteFile(png, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(theme); !st.ModTime().After(old) {
		t.Error("rewritten icon did not bump the theme dir mtime")
	}
	want, _ := icons.ReadFile("hicolor/16x16/apps/fleet.png")
	if got, _ := os.ReadFile(png); string(got) != string(want) {
		t.Error("changed icon was not rewritten")
	}
}

func TestDataHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct{ env, want string }{
		{"/x/data", "/x/data"},
		{"", filepath.Join(home, ".local", "share")},
		{"relative", filepath.Join(home, ".local", "share")},
	} {
		t.Setenv("XDG_DATA_HOME", tc.env)
		if got, err := DataHome(); err != nil || got != tc.want {
			t.Errorf("XDG_DATA_HOME=%q: got %q, %v; want %q", tc.env, got, err, tc.want)
		}
	}
}
