package prefs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUI(t *testing.T) {
	cases := []struct {
		name, toml string
		want       UI
		theme      string
		bad        bool
	}{
		{name: "missing is classic", toml: "[defaults]\ntheme = \"lane\"\n", want: DefaultUI(), theme: "lane"},
		{name: "ghost uses its theme", toml: "[defaults]\ntheme = \"lane\"\n[ui]\nstyle = \"ghost\"\ntheme = \"Netdive\"\n", want: UI{Ghost: true, Theme: "netdive", Motion: true, Cards: true, Boot: true}, theme: "netdive"},
		{name: "classic keeps defaults theme", toml: "[defaults]\ntheme = \"lane\"\n[ui]\nstyle = \"classic\"\ntheme = \"netdive\"\n", want: UI{Theme: "netdive", Motion: true, Cards: true, Boot: true}, theme: "lane"},
		{name: "ghost without its theme is netdive", toml: "[defaults]\ntheme = \"lane\"\n[ui]\nstyle = \"ghost\"\n", want: UI{Ghost: true, Motion: true, Cards: true, Boot: true}, theme: "netdive"},
		{name: "sub-switches", toml: "[ui]\nstyle = \"ghost\"\nmotion = false\ntitle_cards = false\nboot = false\n", want: UI{Ghost: true}, theme: "netdive"},
		{name: "typo", toml: "[ui]\nstyle = \"gost\"\n", bad: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("FLEET_CONFIG", path)
			p, err := Load()
			if tc.bad {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.UI() != tc.want || p.Theme() != tc.theme {
				t.Errorf("UI %+v theme %q, want %+v %q", p.UI(), p.Theme(), tc.want, tc.theme)
			}
		})
	}
}

// A theme picked while the ghost style is on goes to [ui], so classic keeps
// its own theme.
func TestSetThemeFollowsStyle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("FLEET_CONFIG", path)
	if err := os.WriteFile(path, []byte("[defaults]\ntheme = \"lane\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []func() error{
		func() error { return SetUI("style", `"ghost"`) },
		func() error { return SetTheme("aura") },
		func() error { return SetUI("style", `"classic"`) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if p.Theme() != "lane" || p.UI().Theme != "aura" || p.UI().Ghost {
		t.Errorf("theme %q, ui %+v; want lane, [ui] theme aura, classic", p.Theme(), p.UI())
	}
}
