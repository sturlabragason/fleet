package keys

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/theme"
)

// descMax keeps every description to one short line (no wall of text).
const descMax = 48

func TestHelpSectionsAndRows(t *testing.T) {
	h := Help()
	if strings.Contains(h, "\x1b") {
		t.Error("plain Help contains ANSI")
	}
	var heads []string
	for l := range strings.SplitSeq(h, "\n") {
		if l != "" && !strings.HasPrefix(l, " ") {
			heads = append(heads, l)
		}
	}
	want := "Essentials,Panes,Wall,Admiral,Overview,Waits list (w),Panels side pane,Help"
	if got := strings.Join(heads, ","); got != want {
		t.Errorf("sections %s, want %s", got, want)
	}
	for _, b := range Bindings {
		line := ""
		for l := range strings.SplitSeq(h, "\n") {
			if strings.HasPrefix(l, indent+b.Label(All)+"  ") && strings.HasSuffix(l, b.Desc) {
				line = l
			}
		}
		if line == "" {
			t.Errorf("no line with key %q and its description %q side by side", b.Label(All), b.Desc)
		}
		if w := ansi.StringWidth(b.Desc); w > descMax {
			t.Errorf("%s: description is %d cells, keep it to %d: %q", b.Key, w, descMax, b.Desc)
		}
	}
	if n := strings.Count(h, "Alt-X / X"); n != 1 {
		t.Errorf("an Essentials key is listed %d times, want once", n)
	}
}

// Each view lists only the keys that work there, duplicates folded.
func TestHelpContext(t *testing.T) {
	cases := []struct {
		v        View
		has, not []string
	}{
		{View{Tmux: true}, []string{"Alt-g ", "Alt-X ", "Alt-s "}, []string{"Space", "Waits list", "Alt-g / g", "\n  right-click"}},
		{View{Overview: true}, []string{"  g ", "  X ", "Space", "Waits list"}, []string{"Alt-"}},
		{All, []string{"Alt-g / g", "Alt-X / X", "Alt-R / R", "Space", "Alt-s "}, []string{"\n  g "}},
	}
	for _, c := range cases {
		h := strings.Join(Lines(c.v, 0, "", Plain()), "\n")
		for _, s := range c.has {
			if !strings.Contains(h, s) {
				t.Errorf("%+v: missing %q", c.v, s)
			}
		}
		for _, s := range c.not {
			if strings.Contains(h, s) {
				t.Errorf("%+v: should not list %q", c.v, s)
			}
		}
	}
}

func TestHelpWidths(t *testing.T) {
	one := Lines(All, 0, "", Plain())
	two := Lines(All, 220, "", Plain())
	if len(two) >= len(one) {
		t.Errorf("a wide pane should get two columns: %d lines vs %d", len(two), len(one))
	}
	for _, w := range []int{40, 60, 100, 220} {
		for _, l := range Lines(All, w, "", Plain()) {
			if ansi.StringWidth(l) > w {
				t.Errorf("width %d: line is %d wide: %q", w, ansi.StringWidth(l), l)
			}
		}
	}
}

func TestHelpFilter(t *testing.T) {
	got := strings.Join(Lines(All, 0, "ZOOM", Plain()), "\n")
	if !strings.Contains(got, "Alt-z") || strings.Contains(got, "Alt-s") || !strings.HasPrefix(got, Essentials) {
		t.Errorf("filter zoom:\n%s", got)
	}
	if got := strings.Join(Lines(All, 0, "admiral", Plain()), "\n"); !strings.Contains(got, "Alt-S") || !strings.Contains(got, "Alt-s") {
		t.Errorf("a group name matches its rows:\n%s", got)
	}
	if l := Lines(All, 0, "no such key", Plain()); len(l) != 0 {
		t.Errorf("no match: %q", l)
	}
}

// TestPopupFitsHelp: at the popup's inner width the help wraps nothing.
func TestPopupFitsHelp(t *testing.T) {
	inner := PopupWidth() - 2 - 2*PopupMargin
	if got, want := Lines(Popup, inner, "", Plain()), Lines(Popup, 0, "", Plain()); !slices.Equal(got, want) {
		t.Errorf("help wraps at popup inner width %d:\n%s", inner, strings.Join(got, "\n"))
	}
	if PopupHeight() != len(Lines(Popup, 0, "", Plain()))+3 {
		t.Error("popup height must be the help lines, the status line and the border")
	}
}

// Every theme draws the help at WCAG 2.2 AA contrast or better.
func TestHelpContrastEveryTheme(t *testing.T) {
	for _, n := range theme.Names() {
		p, _ := theme.Get(n)
		for role, c := range map[string]string{"text": p.Text, "heading": p.Readable(p.Supervisor),
			"description": p.Readable(p.Subtext0), "status": p.Readable(p.Overlay2)} {
			if r := theme.Contrast(c, p.Base); r < theme.MinContrast {
				t.Errorf("%s: %s %s on %s is %.2f:1", n, role, c, p.Base, r)
			}
		}
	}
}

func TestViewer(t *testing.T) {
	v := &Viewer{View: All}
	v.Render(80, 10, Plain())
	v.Key("pgdown")
	if v.Offset() == 0 {
		t.Fatal("PgDn did not scroll")
	}
	v.Key("end")
	last := v.Render(80, 10, Plain())
	if s := last[len(last)-1]; !strings.Contains(s, "↑ more") || strings.Contains(s, "↓ more") {
		t.Errorf("at the end the status says only ↑ more: %q", s)
	}
	for _, k := range []string{"/", "z", "o", "o", "m"} {
		v.Key(k)
	}
	if !v.Typing || v.Filter != "zoom" || v.Offset() != 0 {
		t.Fatalf("typing: %+v", v)
	}
	if out := strings.Join(v.Render(80, 10, Plain()), "\n"); !strings.Contains(out, "Alt-z") || !strings.Contains(out, "/zoom▏") {
		t.Errorf("filtered view:\n%s", out)
	}
	v.Key("enter")
	if v.Key("esc") || v.Filter != "" {
		t.Error("the first Esc clears the filter and keeps the list open")
	}
	if !v.Key("esc") {
		t.Error("Esc with no filter closes")
	}
	v.Key("/")
	if !v.Key("ctrl+c") {
		t.Error("Ctrl-C closes even while typing a filter")
	}
}
