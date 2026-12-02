package theme

// The vivid palettes: dark grounds with saturated accents, hand-tuned to
// fleet's roles like catppuccin rather than mapped by fromVSCode, which lifts
// faint hues toward white and so washes them out. Each takes its hexes from
// the upstream palette where the role exists there and adapts the rest
// (noted per role); every source is MIT-licensed (THEMES.md). palettes_test.go
// holds them to the same floors as every theme.

// Mocha Vivid: Catppuccin Mocha (https://catppuccin.com/palette, MIT, (c) 2021
// Catppuccin) one step darker, with Mocha's crust as the ground and every
// accent pushed toward full saturation. The inks are Mocha's own.
var mochaVivid = Palette{
	Name: "mocha-vivid", Label: "Mocha Vivid",
	Base: "#11111b", Mantle: "#0b0b12", Crust: "#06060b",
	Surface0: "#1e1e2e", Surface1: "#313244", Surface2: "#45475a",
	Text: "#cdd6f4", Subtext0: "#a6adc8", Overlay2: "#9399b2", Overlay1: "#7f849c", Overlay0: "#6c7086",
	Working: "#7cf29c", WorkingDim: "#3f7a52",
	Waiting: "#ffd97a", WaitingAlt: "#ffa26b",
	Error: "#ff6b9a", Stuck: "#ff9cb4",
	Idle: "#7f849c", Gone: "#45475a",
	Select: "#a8b4ff", Supervisor: "#d6a4ff",
	Team: []Swatch{
		{"blue", "#6fa8ff"}, {"pink", "#ff9ef0"}, {"teal", "#5cf2dc"},
		{"mauve", "#c08cff"}, {"sky", "#5fdcff"}, {"sapphire", "#4a9fff"},
	},
}

// Aura Dark (https://github.com/daltonmenezes/aura-theme, MIT, (c) 2021
// Dalton Menezes): purple, mint and pink on violet-black. The ground, inks
// and all six named hues are Aura's; the surfaces, dims and extra team
// shades are mixed from them.
var aura = Palette{
	Name: "aura", Label: "Aura Dark",
	Base: "#15141b", Mantle: "#0f0e14", Crust: "#08080c",
	Surface0: "#211f2b", Surface1: "#2d2a3a", Surface2: "#423e55",
	Text: "#edecee", Subtext0: "#bdbdbd", Overlay2: "#a19fa8", Overlay1: "#86848f", Overlay0: "#6d6d6d",
	Working: "#61ffca", WorkingDim: "#2f8a6c",
	Waiting: "#ffca85", WaitingAlt: "#ff9d6b",
	Error: "#ff6767", Stuck: "#ff9a9a",
	Idle: "#86848f", Gone: "#423e55",
	Select: "#a277ff", Supervisor: "#d7c4ff",
	Team: []Swatch{
		{"pink", "#f694ff"}, {"blue", "#82e2ff"}, {"orchid", "#d58cff"},
		{"azure", "#6fa4ff"}, {"rose", "#ff8fd0"}, {"aqua", "#a6fff0"},
	},
}

// Eldritch (https://github.com/eldritch-theme/eldritch.nvim, MIT, (c) 2024
// Eldritch): neon cyan, green and pink on deep indigo. Every hex is
// Eldritch's except stuck, the working dim and the blue and teal teams.
var eldritch = Palette{
	Name: "eldritch", Label: "Eldritch",
	Base: "#171928", Mantle: "#0f101a", Crust: "#08090f",
	Surface0: "#212337", Surface1: "#292e42", Surface2: "#414868",
	Text: "#ebfafa", Subtext0: "#abb4da", Overlay2: "#8e9ad6", Overlay1: "#7081d0", Overlay0: "#5866a2",
	Working: "#37f499", WorkingDim: "#1f8a57",
	Waiting: "#f1fc79", WaitingAlt: "#f7c67f",
	Error: "#f16c75", Stuck: "#f5a3b0",
	Idle: "#7081d0", Gone: "#414868",
	Select: "#04d1f9", Supervisor: "#d0c4ff",
	Team: []Swatch{
		{"pink", "#f265b5"}, {"purple", "#a48cf2"}, {"sky", "#39ddfd"},
		{"blue", "#7c9cff"}, {"lilac", "#c6b5ff"}, {"teal", "#4fe0d0"},
	},
}

// Cyberdream (https://github.com/scottmckendry/cyberdream.nvim, MIT, (c) 2023
// Scott McKendry): full-saturation neon on charcoal. The hues are
// Cyberdream's; the inks between its white and grey, stuck and the
// lavender and sky teams are mixed.
var cyberdream = Palette{
	Name: "cyberdream", Label: "Cyberdream",
	Base: "#16181a", Mantle: "#101214", Crust: "#0a0b0c",
	Surface0: "#1e2124", Surface1: "#2c3036", Surface2: "#3c4048",
	Text: "#ffffff", Subtext0: "#c8ccd4", Overlay2: "#a0a8b8", Overlay1: "#7b8496", Overlay0: "#5a6170",
	Working: "#5eff6c", WorkingDim: "#2e8a36",
	Waiting: "#f1ff5e", WaitingAlt: "#ffbd5e",
	Error: "#ff6e5e", Stuck: "#ffa094",
	Idle: "#7b8496", Gone: "#3c4048",
	Select: "#5ef1ff", Supervisor: "#e8e8ff",
	Team: []Swatch{
		{"blue", "#5ea1ff"}, {"magenta", "#ff5ef1"}, {"purple", "#bd5eff"},
		{"pink", "#ff5ea0"}, {"lavender", "#c9a8ff"}, {"sky", "#8fc8ff"},
	},
}

// Moonfly (https://github.com/bluz71/vim-moonfly-colors, MIT, (c)
// 2017-present vim-moonfly-colors authors): bright accents on near-black.
// Every hex is one of Moonfly's named colours; the working dim is mixed.
var moonfly = Palette{
	Name: "moonfly", Label: "Moonfly",
	Base: "#080808", Mantle: "#050505", Crust: "#000000",
	Surface0: "#1c1c1c", Surface1: "#2e2e2e", Surface2: "#4e4e4e",
	Text: "#e4e4e4", Subtext0: "#b2b2b2", Overlay2: "#9e9e9e", Overlay1: "#808080", Overlay0: "#626262",
	Working: "#36c692", WorkingDim: "#1d6b4f",
	Waiting: "#e3c78a", WaitingAlt: "#de935f",
	Error: "#ff5d5d", Stuck: "#ff5189",
	Idle: "#808080", Gone: "#4e4e4e",
	Select: "#ffffff", Supervisor: "#74b2ff",
	Team: []Swatch{
		{"blue", "#80a0ff"}, {"violet", "#cf87e8"}, {"purple", "#ae81ff"},
		{"turquoise", "#79dac8"}, {"lavender", "#adadf3"}, {"orchid", "#e196a2"},
	},
}

// Poimandres (https://github.com/drcmda/poimandres-theme, MIT, (c) 2023
// drcmda): ice blues, teal and pink on slate. Poimandres has no orange or
// bright red, so the second waiting frame, error and stuck are adapted
// from its yellow and pink, and the violet team is added.
var poimandres = Palette{
	Name: "poimandres", Label: "Poimandres",
	Base: "#1b1e28", Mantle: "#171922", Crust: "#0f1117",
	Surface0: "#252937", Surface1: "#303340", Surface2: "#42465a",
	Text: "#e4f0fb", Subtext0: "#c5cbe6", Overlay2: "#a6accd", Overlay1: "#868cad", Overlay0: "#767c9d",
	Working: "#5de4c7", WorkingDim: "#42675a",
	Waiting: "#fffac2", WaitingAlt: "#ffd8a8",
	Error: "#f07aa8", Stuck: "#ffb3c6",
	Idle: "#868cad", Gone: "#42465a",
	Select: "#ffffff", Supervisor: "#fae4fc",
	Team: []Swatch{
		{"blue", "#89ddff"}, {"ice", "#add7ff"}, {"steel", "#91b4d5"},
		{"teal", "#5fb3a1"}, {"pink", "#fcc5e9"}, {"violet", "#b8a1f0"},
	},
}

// Horizon (https://github.com/jolaleye/horizon-theme-vscode, MIT, (c) 2018
// Jonathan Olaleye): warm rose and cyan on dark slate. The ground, inks,
// green, peaches, reds, cyan, lavender and magenta are Horizon's; stuck and
// the violet, orchid and azure teams are added.
var horizon = Palette{
	Name: "horizon", Label: "Horizon",
	Base: "#1c1e26", Mantle: "#16161c", Crust: "#0e0f14",
	Surface0: "#232530", Surface1: "#2e303e", Surface2: "#44475d",
	Text: "#e0e2e4", Subtext0: "#bbbbbb", Overlay2: "#a0a2aa", Overlay1: "#878a94", Overlay0: "#6c6f93",
	Working: "#29d398", WorkingDim: "#17785a",
	Waiting: "#fab795", WaitingAlt: "#f09483",
	Error: "#ec6a88", Stuck: "#ff9fae",
	Idle: "#878a94", Gone: "#44475d",
	Select: "#6be4e6", Supervisor: "#fac29a",
	Team: []Swatch{
		{"blue", "#26bbd9"}, {"lavender", "#b877db"}, {"magenta", "#ee64ac"},
		{"violet", "#8f8cf0"}, {"orchid", "#e6a8ff"}, {"azure", "#5a9cff"},
	},
}

// Ultraviolet: fleet's own (no upstream), neon on violet-black for the
// purple end, in the spirit of neon-drive.
var ultraviolet = Palette{
	Name: "ultraviolet", Label: "Ultraviolet",
	Base: "#0f0a1a", Mantle: "#0a0612", Crust: "#05030a",
	Surface0: "#1c1430", Surface1: "#2a1f45", Surface2: "#3d2e63",
	Text: "#efe6ff", Subtext0: "#c9b8ec", Overlay2: "#a693d0", Overlay1: "#8672b3", Overlay0: "#5f4f88",
	Working: "#3dffa8", WorkingDim: "#1f8a5c",
	Waiting: "#ffd23f", WaitingAlt: "#ff9f43",
	Error: "#ff4f7b", Stuck: "#ff8fb1",
	Idle: "#8672b3", Gone: "#3d2e63",
	Select: "#e9d5ff", Supervisor: "#c9a7ff",
	Team: []Swatch{
		{"violet", "#9d7bff"}, {"magenta", "#f15cff"}, {"cyan", "#4de8ff"},
		{"blue", "#6b8cff"}, {"aqua", "#7dfff0"}, {"sky", "#8fc4ff"},
	},
}

var vividPalettes = []Palette{mochaVivid, aura, eldritch, cyberdream, moonfly, poimandres, horizon, ultraviolet}

func init() {
	for _, p := range vividPalettes {
		palettes[p.Name] = p
	}
}
