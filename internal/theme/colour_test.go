package theme

import "testing"

// The forms Claude Code's theme files take (ADR-219) all resolve to hex, so
// a palette copied from there needs no retyping.
func TestParseColour(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"#ffd75f", "#ffd75f"}, {"#FFD75F", "#ffd75f"}, // hex, case folded
		{" #ffd75f ", "#ffd75f"},        // padded
		{"#ff0", "#ffff00"},             // 3-digit expands
		{"rgb(255, 128, 0)", "#ff8000"}, // rgb with spaces
		{"rgb(215,119,87)", "#d77757"},  // Claude's own claude colour
		{"ansi256(196)", "#ff0000"},     // the cube
		{"ansi256(240)", "#585858"},     // the grey ramp
		{"ansi:green", "#00cd00"},       // basic 16 by name
		{"ansi:redBright", "#ff0000"},
	} {
		if got, err := ParseColour(tc.in); err != nil || got != tc.want {
			t.Errorf("ParseColour(%q) = %q %v, want %q", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{"", "red", "#ff", "#gggggg", "rgb(256,0,0)", "rgb(a,b,c)",
		"rgb(1,2)", "ansi256(256)", "ansi:teal", "ansi:", "hsl(1,2,3)"} {
		if got, err := ParseColour(in); err == nil {
			t.Errorf("ParseColour(%q) = %q, want an error", in, got)
		}
	}
}

// A user file may carry every form, and each lands on its role as hex.
func TestLoadDirColourForms(t *testing.T) {
	dir := writeThemes(t, map[string]string{"forms.toml": `[overrides]
working = "rgb(0, 255, 0)"
error = "ansi:greenBright"
stuck = "ansi256(218)"
idle = "#999"
`})
	probs, err := LoadDir(dir)
	if err != nil || len(probs["forms"]) != 0 {
		t.Fatalf("problems %v err %v", probs, err)
	}
	p, ok := Get("forms")
	if !ok {
		t.Fatal("forms not listed")
	}
	for role, want := range map[string]string{
		"working": "#00ff00", "error": Basic16[10], "stuck": Color256(218), "idle": "#999999",
	} {
		if got := p.Role(role); got != want {
			t.Errorf("role %s = %s, want %s", role, got, want)
		}
	}
}
