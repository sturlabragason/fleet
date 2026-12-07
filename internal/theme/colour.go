package theme

// Colour values, as a theme file may write them (ADR-219): the forms
// Claude Code's own theme files take, so a palette copied from there needs
// no retyping. Every value resolves to the #rrggbb hex the palettes hold,
// so the contrast floors are measured on what will actually draw.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	colourHex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$|^#[0-9a-fA-F]{3}$`)
	colourRGB = regexp.MustCompile(`^rgb\(\s?(\d{1,3}),\s?(\d{1,3}),\s?(\d{1,3})\s?\)$`)
)

// colourANSI256 matches ansi256(n); n is 0-255 as Claude Code accepts it.
var colourANSI256 = regexp.MustCompile(`^ansi256\((\d{1,3})\)$`)

// Basic16 are the 16 standard terminal colours (xterm defaults). They are
// what an ansi:<name> value and the low slots of the 256-colour cube draw;
// web/ansi.go paints captured panes with the same numbers.
var Basic16 = [16]string{
	"#000000", "#cd0000", "#00cd00", "#cdcd00", "#0000ee", "#cd00cd", "#00cdcd", "#e5e5e5",
	"#7f7f7f", "#ff0000", "#00ff00", "#ffff00", "#5c5cff", "#ff00ff", "#00ffff", "#ffffff",
}

// ansiSlot maps the name part of an ansi:<name> value onto its basic-16
// slot (xterm order).
var ansiSlot = map[string]int{
	"black": 0, "red": 1, "green": 2, "yellow": 3, "blue": 4, "magenta": 5, "cyan": 6, "white": 7,
	"blackBright": 8, "redBright": 9, "greenBright": 10, "yellowBright": 11,
	"blueBright": 12, "magentaBright": 13, "cyanBright": 14, "whiteBright": 15,
}

// ANSINames lists the names an ansi: value may carry, for a problem line.
func ANSINames() []string {
	out := make([]string, 0, len(ansiSlot))
	for n := range ansiSlot {
		out = append(out, "ansi:"+n)
	}
	return out
}

// Color256 turns a 256-colour palette index into its hex, "" beyond 255.
// Slots 16-231 are the 6x6x6 cube, 232-255 the grey ramp (xterm).
func Color256(n int) string {
	switch {
	case n < 0 || n > 255:
		return ""
	case n < 16:
		return Basic16[n]
	case n < 232:
		n -= 16
		lv := func(v int) int {
			if v == 0 {
				return 0
			}
			return 55 + v*40
		}
		return fmt.Sprintf("#%02x%02x%02x", lv(n/36), lv(n/6%6), lv(n%6))
	}
	g := 8 + (n-232)*10
	return fmt.Sprintf("#%02x%02x%02x", g, g, g)
}

// ParseColour turns one theme-file colour value into lowercase #rrggbb. It
// takes #rrggbb or #rgb, rgb(r,g,b), ansi256(n) and ansi:<name>; anything
// else is an error saying what a colour looks like here.
func ParseColour(v string) (string, error) {
	s := strings.TrimSpace(v)
	want := "want #rrggbb, #rgb, rgb(r,g,b), ansi256(n) or ansi:<name>"
	switch {
	case colourHex.MatchString(s):
		if len(s) == 4 { // #rgb expands each digit twice
			s = "#" + s[1:2] + s[1:2] + s[2:3] + s[2:3] + s[3:4] + s[3:4]
		}
		return strings.ToLower(s), nil
	case colourRGB.MatchString(s):
		m := colourRGB.FindStringSubmatch(s)
		r, g, b := atoi(m[1]), atoi(m[2]), atoi(m[3])
		if r > 255 || g > 255 || b > 255 { // the pattern admits 999; a real slot is 8-bit
			return "", fmt.Errorf("rgb(%d,%d,%d) is out of range; %s", r, g, b, want)
		}
		return fmt.Sprintf("#%02x%02x%02x", r, g, b), nil
	case colourANSI256.MatchString(s):
		m := colourANSI256.FindStringSubmatch(s)
		n := atoi(m[1])
		if n > 255 {
			return "", fmt.Errorf("ansi256(%d) is above the palette's 255; %s", n, want)
		}
		return Color256(n), nil
	case strings.HasPrefix(s, "ansi:"):
		slot, ok := ansiSlot[s[5:]]
		if !ok {
			return "", fmt.Errorf("%q is not one of black..white and their Bright forms; %s", s[5:], want)
		}
		return Basic16[slot], nil
	}
	return "", fmt.Errorf("%s", want)
}

// atoi parses a component the patterns already matched: digits with maybe
// spaces around them.
func atoi(s string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(s))
	return v
}
