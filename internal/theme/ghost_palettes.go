package theme

// The ghost palettes (ADR-342): the operator-console look's three themes,
// with the exact hexes of the design's "Three themes" table. Netdive is the
// ghost style's default; they also show in `fleet theme` like any other.
// palettes_test.go holds them to the same floors as every theme.

// Netdive: P1 green phosphor for working, amber for "needs you", cyan
// vector for the cursor, red only for errors.
var netdive = Palette{
	Name: "netdive", Label: "Netdive",
	Base: "#020a06", Mantle: "#010704", Crust: "#000302",
	Surface0: "#0a1c12", Surface1: "#112c1f", Surface2: "#1b4431",
	Text: "#c4ffd6", Subtext0: "#8be8a8", Overlay2: "#68c486", Overlay1: "#4a9b68", Overlay0: "#33724c",
	Working: "#39ff7a", WorkingDim: "#1a8a42",
	Waiting: "#ffc23d", WaitingAlt: "#ff9330",
	Error: "#ff3d33", Stuck: "#ff8a6a",
	Idle: "#4a9b68", Gone: "#1b4431",
	Select: "#5cf2ff", Supervisor: "#a8ffe0",
	Team: []Swatch{
		{"lime", "#c2ff4d"}, {"teal", "#2ee0c4"}, {"blue", "#6ab8ff"},
		{"violet", "#b9a0ff"}, {"pink", "#ff82c0"}, {"sand", "#e6d79a"},
	},
}

// Amber Ops: a one-hue P3 amber terminal. Amber is normal, near-white means
// it needs you and is the brightest thing on screen, cyan is the cursor.
var amberOps = Palette{
	Name: "amber-ops", Label: "Amber Ops",
	Base: "#0d0700", Mantle: "#080400", Crust: "#040200",
	Surface0: "#1f1405", Surface1: "#2e1f08", Surface2: "#45300e",
	Text: "#ffd890", Subtext0: "#f0b65c", Overlay2: "#d49a45", Overlay1: "#a87a35", Overlay0: "#7d5a26",
	Working: "#ffb000", WorkingDim: "#8a5f00",
	Waiting: "#fff4dc", WaitingAlt: "#ffe0a0",
	Error: "#ff4b2b", Stuck: "#ff9c7a",
	Idle: "#a87a35", Gone: "#45300e",
	Select: "#5ee7ff", Supervisor: "#ffc9a0",
	Team: []Swatch{
		{"rust", "#e8844c"}, {"olive", "#c9c25e"}, {"pink", "#ff8fb4"},
		{"sky", "#7cc8ff"}, {"lilac", "#c8a8ff"}, {"mint", "#8ce8b8"},
	},
}

// Megacity '88: the 80s anime city at night. Indigo ground, mint working,
// yellow waiting, magenta cursor.
var megacity88 = Palette{
	Name: "megacity-88", Label: "Megacity '88",
	Base: "#0b0716", Mantle: "#07040f", Crust: "#030208",
	Surface0: "#1a1230", Surface1: "#271b47", Surface2: "#3a2a66",
	Text: "#f4ecff", Subtext0: "#d0c4ec", Overlay2: "#ad9fd2", Overlay1: "#8a7bb4", Overlay0: "#685a90",
	Working: "#3df5c8", WorkingDim: "#1c7a64",
	Waiting: "#ffe14d", WaitingAlt: "#ffa23a",
	Error: "#ff2b3a", Stuck: "#ff8a9a",
	Idle: "#8a7bb4", Gone: "#3a2a66",
	Select: "#ff4df0", Supervisor: "#c9b8ff",
	Team: []Swatch{
		{"pink", "#ff6fa8"}, {"azure", "#4fc3ff"}, {"violet", "#b388ff"},
		{"lime", "#c6ff4d"}, {"peach", "#ffb86b"}, {"blush", "#ffc8e8"},
	},
}

// DefaultGhost is the palette the ghost style draws in when [ui] theme is
// unset.
const DefaultGhost = "netdive"

func init() {
	for _, p := range []Palette{netdive, amberOps, megacity88} {
		palettes[p.Name] = p
	}
}
