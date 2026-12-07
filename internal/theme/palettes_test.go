package theme

import (
	"fmt"
	"html/template"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var hexRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// Every palette fills every role, so switching themes can never leave a role
// empty and render as the terminal's default colour.
func TestPalettesAreComplete(t *testing.T) {
	for _, name := range Names() {
		p := palettes[name]
		if p.Name != name || p.Label == "" {
			t.Errorf("%s: name %q label %q", name, p.Name, p.Label)
		}
		v := reflect.ValueOf(p)
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if f.Type.Kind() != reflect.String || f.Name == "Name" || f.Name == "Label" {
				continue
			}
			if got := v.Field(i).String(); !hexRe.MatchString(got) {
				t.Errorf("%s.%s = %q, want #rrggbb", name, f.Name, got)
			}
		}
		if len(p.Team) != 6 {
			t.Errorf("%s: %d team colours, want 6 (DESIGN §5c)", name, len(p.Team))
		}
		seen := map[string]bool{}
		for _, sw := range p.Team {
			if sw.Name == "" || !hexRe.MatchString(sw.Hex) {
				t.Errorf("%s: team swatch %+v", name, sw)
			}
			if seen[sw.Hex] {
				t.Errorf("%s: team colour %s used twice", name, sw.Hex)
			}
			seen[sw.Hex] = true
			// A team mark must never be mistaken for a status or the ▶ target.
			// Supervisor is deliberately not in this list: Mocha has shipped
			// mauve as both since §5c, and the admiral pane is named, not
			// marked with a ◆.
			for role, hex := range map[string]string{"working": p.Working, "waiting": p.Waiting, "error": p.Error, "stuck": p.Stuck, "select": p.Select} {
				if sw.Hex == hex {
					t.Errorf("%s: team %q is the %s colour", name, sw.Name, role)
				}
			}
		}
	}
}

// Contrast on each theme's own pane background: every role keeps its floor
// (file.go floors, docs/style.md §4).
func TestPaletteContrast(t *testing.T) {
	for _, name := range Names() {
		p := palettes[name]
		for _, prob := range contrastProblems(p) {
			t.Errorf("%s: %s", name, prob)
		}
		// Gone must stay below Idle, and Idle below Text: lightness carries
		// the hierarchy, so it survives any colour vision.
		if Contrast(p.Gone, p.Base) >= Contrast(p.Idle, p.Base) {
			t.Errorf("%s: gone is not dimmer than idle", name)
		}
		if Contrast(p.Idle, p.Base) >= Contrast(p.Text, p.Base) {
			t.Errorf("%s: idle is not dimmer than text", name)
		}
		// Unfocused panes dim exactly one step: Overlay2 sits between the
		// resting Overlay1 and Text (ADR-37).
		if c2, c1, ct := Contrast(p.Overlay2, p.Base), Contrast(p.Overlay1, p.Base), Contrast(p.Text, p.Base); !(c1 < c2 && c2 < ct) {
			t.Errorf("%s: overlay1 %.1f, overlay2 %.1f, text %.1f: not one step apart", name, c1, c2, ct)
		}
	}
}

// Every theme has six team accents a ◆ mark can show (WCAG 1.4.11 non-text
// contrast, 3:1), no two of which pass for one, and its four main statuses
// are told apart by eye (DESIGN §5c, docs/style.md §4).
func TestPaletteAccentsAreDistinct(t *testing.T) {
	// RGB distance: a near-duplicate is a bug; the hand-tuned themes keep
	// Mocha's teal and sky (25 apart) and Nord's working and idle (50).
	const minTeam, minStatus = 20, 45
	for _, name := range Names() {
		p := palettes[name]
		for i, a := range p.Team {
			if c := Contrast(a.Hex, p.Base); c < 3 {
				t.Errorf("%s: team %q %s is %.1f:1 on base, below 3:1", name, a.Name, a.Hex, c)
			}
			for _, b := range p.Team[i+1:] {
				if d := distance(a.Hex, b.Hex); d < minTeam {
					t.Errorf("%s: teams %q and %q are %.0f apart, want %d", name, a.Name, b.Name, d, minTeam)
				}
			}
		}
		st := []Swatch{{"working", p.Working}, {"waiting", p.Waiting}, {"error", p.Error}, {"idle", p.Idle}}
		for i, a := range st {
			for _, b := range st[i+1:] {
				if d := distance(a.Hex, b.Hex); d < minStatus {
					t.Errorf("%s: %s %s and %s %s are %.0f apart, want %d", name, a.Name, a.Hex, b.Name, b.Hex, d, minStatus)
				}
			}
		}
	}
}

// The select colour is the ▶ target and nothing else (ADR-37), so no status
// may share it.
func TestSelectIsItsOwnColour(t *testing.T) {
	for _, name := range Names() {
		p := palettes[name]
		for role, hex := range map[string]string{"working": p.Working, "waiting": p.Waiting, "error": p.Error, "stuck": p.Stuck, "idle": p.Idle, "gone": p.Gone} {
			if p.Select == hex {
				t.Errorf("%s: select is also %s", name, role)
			}
		}
	}
}

func TestLoad(t *testing.T) {
	t.Cleanup(func() { apply(palettes[Default]) })
	if err := Load("bogus"); err == nil {
		t.Error("an unknown theme must be an error, not a silent fallback")
	}
	if Select != palettes[Default].Select {
		t.Error("a failed Load must leave the palette alone")
	}
	for _, name := range Names() {
		if err := Load(name); err != nil {
			t.Fatalf("Load(%q): %v", name, err)
		}
		if Active().Name != name || Select != palettes[name].Select || Muted != palettes[name].Overlay1 {
			t.Errorf("Load(%q): roles not applied", name)
		}
		if TeamHex(TeamPalette[0].Name) != TeamPalette[0].Hex {
			t.Errorf("Load(%q): TeamHex disagrees with TeamPalette", name)
		}
	}
	if err := Load(""); err != nil || Active().Name != Default {
		t.Errorf(`Load("") = %v, active %q, want the default`, err, Active().Name)
	}
}

// A cached colour (a lipgloss style, a tmux format string) must be rebuilt
// when the theme changes.
func TestOnChange(t *testing.T) {
	t.Cleanup(func() { apply(palettes[Default]) })
	var got string
	n := len(hooks)
	OnChange(func() { got = Select })
	t.Cleanup(func() { hooks = hooks[:n] })
	if got != palettes[Default].Select {
		t.Errorf("OnChange did not run once on registration: %q", got)
	}
	if err := Load("phosphor"); err != nil {
		t.Fatal(err)
	}
	if got != phosphor.Select {
		t.Errorf("hook saw %q, want %q", got, phosphor.Select)
	}
}

func TestStatus(t *testing.T) {
	d := palettes[Default]
	cases := map[string]string{"working": d.Working, "waiting": d.Waiting, "error": d.Error, "stuck": d.Stuck, "bogus": d.Idle}
	for st, want := range cases {
		if got := Status(st); got != want {
			t.Errorf("Status(%q) = %s, want %s", st, got, want)
		}
	}
}

// The admiral colour slots are distinct from each other, from Select (the
// target) and from every status colour, in every palette (DESIGN §6.12).
func TestAdmiralSlotsAreDistinct(t *testing.T) {
	defer Load(Active().Name)
	for _, name := range Names() {
		Load(name)
		p := palettes[name]
		taken := map[string]string{p.Select: "Select", p.Working: "Working", p.Waiting: "Waiting",
			p.Error: "Error", p.Stuck: "Stuck", p.Idle: "Idle", p.Gone: "Gone"}
		seen := map[string]int{}
		for slot := range 3 {
			c := AdmiralColor(slot)
			if prev, dup := seen[c]; dup {
				t.Errorf("%s: slots %d and %d share %s", name, prev, slot, c)
			}
			seen[c] = slot
			if what, bad := taken[c]; bad {
				t.Errorf("%s: slot %d (%s) equals %s", name, slot, c, what)
			}
		}
	}
}

// The preview draws every theme, numbered as `fleet theme` lists them, and
// marks the one in use.
func TestPreviewHTML(t *testing.T) {
	names := Names()
	page := PreviewHTML(names, "aura")
	for i, n := range names {
		p, _ := Get(n)
		if !strings.Contains(page, fmt.Sprintf(`<span class="num">%d</span><span class="lbl">%s</span>`, i+1, template.HTMLEscapeString(p.Label))) {
			t.Errorf("preview has no card %d for %s", i+1, n)
		}
	}
	if strings.Count(page, `class="card cur"`) != 1 {
		t.Error("preview must mark exactly the theme in use")
	}
}

// The claude theme keeps Claude Code's exact published success and warning
// values; everything else is Claude's hue on fleet's contrast floor (ADR-219).
func TestClaudePalette(t *testing.T) {
	p, ok := Get("claude")
	if !ok {
		t.Fatal("claude not listed")
	}
	if p.Working != "#4eba65" || p.Waiting != "#ffc107" {
		t.Errorf("claude working/waiting %s/%s", p.Working, p.Waiting)
	}
	if p.Base != "#131313" || p.Text != "#ffffff" {
		t.Errorf("claude ground %s text %s", p.Base, p.Text)
	}
}
