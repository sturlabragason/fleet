package theme

// The neon palettes: purples, hot pinks, electric yellow and neon green on
// dark grounds, hand-tuned to fleet's roles like the vivid ones. Upstream
// themes are MIT except Tokyo Night (Apache-2.0); sources and licences are in
// THEMES.md. Each comment says which roles are adapted; the rest are the
// upstream hexes. The fleet originals have no upstream. palettes_test.go
// holds them to the same floors as every theme.

// LaserWave (https://github.com/Jaredk3nt/laserwave, MIT, (c) 2019 Jared
// Jones): hot pink and teal on plum. The surfaces, error (lifted to 5:1),
// stuck and the azure, orchid and mint teams are added.
var laserwave = Palette{
	Name: "laserwave", Label: "LaserWave",
	Base: "#27212e", Mantle: "#211c27", Crust: "#1a1620",
	Surface0: "#2f2838", Surface1: "#3e3549", Surface2: "#544a63",
	Text: "#ffffff", Subtext0: "#d0c8da", Overlay2: "#b0a7bb", Overlay1: "#91889b", Overlay0: "#7b6995",
	Working: "#74dfc4", WorkingDim: "#3a7a6b",
	Waiting: "#ffe261", WaitingAlt: "#ffb85b",
	Error: "#ff5a8f", Stuck: "#ff8fb0",
	Idle: "#91889b", Gone: "#544a63",
	Select: "#b4dce7", Supervisor: "#e0c8ff",
	Team: []Swatch{
		{"pink", "#eb64b9"}, {"teal", "#40b4c4"}, {"purple", "#b381c5"},
		{"azure", "#6f9bff"}, {"orchid", "#ff7ee0"}, {"mint", "#9ff5e0"},
	},
}

// Fairy Floss (https://github.com/sailorhg/fairyfloss, MIT, (c) 2015 sailorhg):
// candy pastels. Its own ground #5a5475 is too light for AA with pastel
// accents, so the ground is deepened and #5a5475 becomes the top surface;
// the inks between, error (lifted to 5:1), stuck, select and the rose, sky
// and mauve teams are adapted.
var fairyFloss = Palette{
	Name: "fairy-floss", Label: "Fairy Floss",
	Base: "#2a2438", Mantle: "#221d2e", Crust: "#1a1624",
	Surface0: "#3a3350", Surface1: "#4a4363", Surface2: "#5a5475",
	Text: "#f8f8f2", Subtext0: "#d8d0ec", Overlay2: "#b8aed6", Overlay1: "#9a8fc0", Overlay0: "#8077a8",
	Working: "#c2ffdf", WorkingDim: "#5f8a75",
	Waiting: "#fff352", WaitingAlt: "#e6c000",
	Error: "#ff5a8c", Stuck: "#ff857f",
	Idle: "#9a8fc0", Gone: "#5a5475",
	Select: "#e6e0ff", Supervisor: "#e0c8ff",
	Team: []Swatch{
		{"pink", "#ffb8d1"}, {"purple", "#c5a3ff"}, {"violet", "#ae81ff"},
		{"rose", "#ff8fc8"}, {"sky", "#8fd8ff"}, {"mauve", "#e59bff"},
	},
}

// Vaporwave (https://github.com/this-fifo/vaporwave-theme-vscode, MIT, (c)
// 2019 this-fifo): mint, pink and pale yellow on slate. The second waiting
// frame, error (lifted to 5:1), idle and the violet and azure teams are added.
var vaporwave = Palette{
	Name: "vaporwave", Label: "Vaporwave",
	Base: "#1a1c24", Mantle: "#16161c", Crust: "#0f1014",
	Surface0: "#232530", Surface1: "#2e303e", Surface2: "#44475d",
	Text: "#eeffff", Subtext0: "#d5d8da", Overlay2: "#bbbbbb", Overlay1: "#8a8daf", Overlay0: "#6c6f93",
	Working: "#09f7a0", WorkingDim: "#0a7a52",
	Waiting: "#fffb96", WaitingAlt: "#f8b55f",
	Error: "#ff5a72", Stuck: "#ec6a88",
	Idle: "#8a8daf", Gone: "#44475d",
	Select: "#94d0ff", Supervisor: "#f075b5",
	Team: []Swatch{
		{"pink", "#ff71ce"}, {"cyan", "#59e1e3"}, {"blue", "#26bbd9"},
		{"magenta", "#ee64ac"}, {"violet", "#b98cff"}, {"azure", "#7aa2ff"},
	},
}

// Tokyo Night Storm (https://github.com/folke/tokyonight.nvim, Apache-2.0,
// (c) Folke Lemaitre): the storm variant, lighter navy than the imported
// tokyo-night. Text, idle and stuck are lightened to fleet's floors; the
// working dim and the supervisor are mixed; the rest are Tokyo Night's.
var tokyoNightStorm = Palette{
	Name: "tokyo-night-storm", Label: "Tokyo Night Storm",
	Base: "#24283b", Mantle: "#1f2335", Crust: "#1b1e2d",
	Surface0: "#292e42", Surface1: "#3b4261", Surface2: "#414868",
	Text: "#dde3ff", Subtext0: "#a9b1d6", Overlay2: "#9aa5ce", Overlay1: "#737aa2", Overlay0: "#565f89",
	Working: "#9ece6a", WorkingDim: "#4f6a35",
	Waiting: "#e0af68", WaitingAlt: "#ff9e64",
	Error: "#f7768e", Stuck: "#ff9eb1",
	Idle: "#7f87b0", Gone: "#414868",
	Select: "#7dcfff", Supervisor: "#c8b4ff",
	Team: []Swatch{
		{"blue", "#7aa2f7"}, {"purple", "#9d7cd8"}, {"teal", "#73daca"},
		{"sky", "#2ac3de"}, {"magenta", "#ff007c"}, {"lavender", "#bb9af7"},
	},
}

// Rosé Pine Moon (https://github.com/rose-pine/rose-pine-theme, MIT, (c) 2023
// Rosé Pine): muted rose, gold and iris on dusk. Rosé Pine has no green, so
// working takes foam; stuck, the overlay between subtle and text, and the
// lilac, sky, mint and pink teams are adapted.
var rosePineMoon = Palette{
	Name: "rose-pine-moon", Label: "Rosé Pine Moon",
	Base: "#232136", Mantle: "#1f1d30", Crust: "#191724",
	Surface0: "#2a273f", Surface1: "#393552", Surface2: "#44415a",
	Text: "#e0def4", Subtext0: "#c5c2dc", Overlay2: "#a9a5c4", Overlay1: "#908caa", Overlay0: "#6e6a86",
	Working: "#9ccfd8", WorkingDim: "#4d6a70",
	Waiting: "#f6c177", WaitingAlt: "#ea9a97",
	Error: "#eb6f92", Stuck: "#f5a3bc",
	Idle: "#908caa", Gone: "#56526e",
	Select: "#c4a7e7", Supervisor: "#ebbcba",
	Team: []Swatch{
		{"pine", "#3e8fb0"}, {"rose", "#ea9a97"}, {"lilac", "#a68be0"},
		{"sky", "#7fb8e6"}, {"mint", "#8fe3c8"}, {"pink", "#f08fc0"},
	},
}

// Moonlight II (https://github.com/atomiks/moonlight-vscode-theme, MIT, (c)
// 2018 atomiks): pastel neon on deep blue. Text is lightened to 11:1; the
// inks between, stuck, the supervisor and the indigo team are adapted.
var moonlight = Palette{
	Name: "moonlight", Label: "Moonlight",
	Base: "#222436", Mantle: "#1e2030", Crust: "#191a2a",
	Surface0: "#2f334d", Surface1: "#3b4261", Surface2: "#444a73",
	Text: "#dde4ff", Subtext0: "#b4c2f0", Overlay2: "#a9b8e8", Overlay1: "#7a88cf", Overlay0: "#636da6",
	Working: "#c3e88d", WorkingDim: "#5f7a40",
	Waiting: "#ffc777", WaitingAlt: "#ff966c",
	Error: "#ff757f", Stuck: "#ff98a4",
	Idle: "#7a88cf", Gone: "#444a73",
	Select: "#86e1fc", Supervisor: "#e2a4ff",
	Team: []Swatch{
		{"blue", "#82aaff"}, {"purple", "#c099ff"}, {"pink", "#fca7ea"},
		{"teal", "#4fd6be"}, {"sky", "#b4f9f8"}, {"indigo", "#7f85ff"},
	},
}

// Spaceduck (https://github.com/pineapplegiant/spaceduck, MIT, (c) 2020
// Guillermo Rodriguez): purple, green and yellow in deep space. Error is
// lifted to 5:1; the overlay between grey and text, the supervisor and the rose, sky, teal and magenta
// teams are adapted.
var spaceduck = Palette{
	Name: "spaceduck", Label: "Spaceduck",
	Base: "#0f111b", Mantle: "#0b0c14", Crust: "#07080d",
	Surface0: "#16172d", Surface1: "#1b1c36", Surface2: "#30365f",
	Text: "#ecf0c1", Subtext0: "#c1c3cc", Overlay2: "#a0a3b8", Overlay1: "#818596", Overlay0: "#686f9a",
	Working: "#5ccc96", WorkingDim: "#2e664b",
	Waiting: "#f2ce00", WaitingAlt: "#e39400",
	Error: "#ff5a33", Stuck: "#ce6f8f",
	Idle: "#818596", Gone: "#30365f",
	Select: "#00a3cc", Supervisor: "#c9b8ff",
	Team: []Swatch{
		{"purple", "#7a5ccc"}, {"lilac", "#b3a1e6"}, {"rose", "#e07fa3"},
		{"sky", "#5fc8ff"}, {"teal", "#4fd9c8"}, {"magenta", "#d45cff"},
	},
}

// Challenger Deep (https://github.com/challenger-deep-theme/vim, MIT, (c)
// 2016 Challenger Deep): bright pastels on ink. The surfaces between, the
// inks between, the supervisor and the pink team are adapted.
var challengerDeep = Palette{
	Name: "challenger-deep", Label: "Challenger Deep",
	Base: "#1e1c31", Mantle: "#191729", Crust: "#100e23",
	Surface0: "#2b2943", Surface1: "#3a3856", Surface2: "#565575",
	Text: "#cbe3e7", Subtext0: "#b0c4d0", Overlay2: "#a6b3cc", Overlay1: "#8a889d", Overlay0: "#767494",
	Working: "#95ffa4", WorkingDim: "#4a8052",
	Waiting: "#ffe9aa", WaitingAlt: "#ffb378",
	Error: "#ff8080", Stuck: "#ff5458",
	Idle: "#8a889d", Gone: "#565575",
	Select: "#aaffe4", Supervisor: "#d4bfff",
	Team: []Swatch{
		{"blue", "#91ddff"}, {"purple", "#c991e1"}, {"cyan", "#63f2f1"},
		{"azure", "#65b2ff"}, {"violet", "#906cff"}, {"pink", "#ff8ae0"},
	},
}

// Fluoromachine (https://github.com/maxmx03/fluoromachine.nvim, MIT, (c) 2023
// maxmx03): fluorescent pink and purple on synthwave plum. Its foreground
// #8ba7a7 is too dim for text, so it becomes the resting overlay and the
// inks above it are lightened; error (lifted to 5:1), stuck, the top surface, the supervisor and
// the magenta, sky, blue, orchid and mint teams are adapted.
var fluoromachine = Palette{
	Name: "fluoromachine", Label: "Fluoromachine",
	Base: "#241b2f", Mantle: "#1d1626", Crust: "#15101c",
	Surface0: "#262335", Surface1: "#463465", Surface2: "#5a4a7a",
	Text: "#e6f0f0", Subtext0: "#bcd0d0", Overlay2: "#a5bcbc", Overlay1: "#8ba7a7", Overlay0: "#6a74b0",
	Working: "#72f1b8", WorkingDim: "#3a7a5d",
	Waiting: "#ffcc00", WaitingAlt: "#ff8b39",
	Error: "#ff5a63", Stuck: "#ff8a93",
	Idle: "#8ba7a7", Gone: "#5a4a7a",
	Select: "#61e2ff", Supervisor: "#c49bff",
	Team: []Swatch{
		{"pink", "#fc199a"}, {"purple", "#af6df9"}, {"sky", "#8fd0ff"},
		{"blue", "#5c8cff"}, {"orchid", "#ff7ae6"}, {"mint", "#a6ffe0"},
	},
}

// SynthWave Glow: SynthWave '84 (https://github.com/robb0wen/synthwave-vscode,
// MIT, (c) 2019 Robb Owen) hand-tuned with its neon-glow colours rather
// than through fromVSCode like synthwave-84. Error is lifted to 5:1;
// subtext, the working dim and the violet and lavender teams are adapted.
var synthwaveGlow = Palette{
	Name: "synthwave-glow", Label: "SynthWave Glow",
	Base: "#262335", Mantle: "#241b2f", Crust: "#1a1524",
	Surface0: "#2a2139", Surface1: "#34294f", Surface2: "#463465",
	Text: "#ffffff", Subtext0: "#d6d1e6", Overlay2: "#b6b1b1", Overlay1: "#848bbd", Overlay0: "#6d77b3",
	Working: "#72f1b8", WorkingDim: "#3a7a5d",
	Waiting: "#fede5d", WaitingAlt: "#ff8b39",
	Error: "#ff5f6b", Stuck: "#f97e72",
	Idle: "#848bbd", Gone: "#495495",
	Select: "#36f9f6", Supervisor: "#f4eee4",
	Team: []Swatch{
		{"pink", "#ff7edb"}, {"sky", "#03edf9"}, {"purple", "#b893ce"},
		{"magenta", "#f92aad"}, {"violet", "#8b74ff"}, {"lavender", "#d7c4ff"},
	},
}

// Neon Acid: fleet's own. Acid green, hot pink, electric yellow and purple
// on black.
var neonAcid = Palette{
	Name: "neon-acid", Label: "Neon Acid",
	Base: "#0a0a0a", Mantle: "#050505", Crust: "#000000",
	Surface0: "#161616", Surface1: "#242424", Surface2: "#3a3a3a",
	Text: "#f4f4f4", Subtext0: "#c8c8c8", Overlay2: "#a8a8a8", Overlay1: "#858585", Overlay0: "#626262",
	Working: "#39ff14", WorkingDim: "#1c7a0a",
	Waiting: "#ffe600", WaitingAlt: "#ff9500",
	Error: "#ff3b3b", Stuck: "#ff8080",
	Idle: "#858585", Gone: "#3a3a3a",
	Select: "#00f0ff", Supervisor: "#d9b3ff",
	Team: []Swatch{
		{"pink", "#ff2bd6"}, {"purple", "#b967ff"}, {"cyan", "#2be0ff"},
		{"lime", "#c6ff1a"}, {"blue", "#4d7cff"}, {"orchid", "#ff7af0"},
	},
}

// Cyberpunk: fleet's own, neon pink, cyan and yellow on night blue.
// Cyberpunk-Neon is CC-BY-SA-4.0, so its hexes are not copied.
var cyberpunk = Palette{
	Name: "cyberpunk", Label: "Cyberpunk",
	Base: "#0b0c1a", Mantle: "#07080f", Crust: "#030308",
	Surface0: "#161833", Surface1: "#23264d", Surface2: "#363a6b",
	Text: "#eaf6ff", Subtext0: "#bccbe6", Overlay2: "#9aa8cc", Overlay1: "#7a86ad", Overlay0: "#5b6690",
	Working: "#00ff9f", WorkingDim: "#00804f",
	Waiting: "#fcee0a", WaitingAlt: "#ff9a00",
	Error: "#ff2a55", Stuck: "#ff6b8b",
	Idle: "#7a86ad", Gone: "#363a6b",
	Select: "#00f0ff", Supervisor: "#d1a3ff",
	Team: []Swatch{
		{"pink", "#ff2a6d"}, {"cyan", "#05d9e8"}, {"magenta", "#ff00ff"},
		{"purple", "#a35cff"}, {"blue", "#4f6dff"}, {"lilac", "#c4b5ff"},
	},
}

// Outrun: fleet's own sunset grid, magenta and cyan on violet night. The
// Outrun VS Code theme has no licence, so its hexes are not copied.
var outrun = Palette{
	Name: "outrun", Label: "Outrun",
	Base: "#120b22", Mantle: "#0d0719", Crust: "#070410",
	Surface0: "#1f1438", Surface1: "#2d1f50", Surface2: "#422f70",
	Text: "#fdeaff", Subtext0: "#d9c2e8", Overlay2: "#b8a0d0", Overlay1: "#9479b5", Overlay0: "#6c568f",
	Working: "#2de2a6", WorkingDim: "#177a5a",
	Waiting: "#ffd319", WaitingAlt: "#ff901f",
	Error: "#ff2975", Stuck: "#ff7aa8",
	Idle: "#9479b5", Gone: "#422f70",
	Select: "#00e5ff", Supervisor: "#e0a6ff",
	Team: []Swatch{
		{"magenta", "#f222ff"}, {"pink", "#ff6ec7"}, {"violet", "#a35cff"},
		{"blue", "#4d8bff"}, {"cyan", "#3fe9ff"}, {"peach", "#ff9e7a"},
	},
}

// Hotline: fleet's own, hot pink and cyan on near-black magenta in the
// spirit of Hotline Miami.
var hotline = Palette{
	Name: "hotline", Label: "Hotline",
	Base: "#140814", Mantle: "#0e050e", Crust: "#070207",
	Surface0: "#241226", Surface1: "#361b3a", Surface2: "#4d2753",
	Text: "#ffeefc", Subtext0: "#e6c3e0", Overlay2: "#c89fc2", Overlay1: "#a37a9d", Overlay0: "#7a5776",
	Working: "#4dffb4", WorkingDim: "#22805a",
	Waiting: "#fff04d", WaitingAlt: "#ffa62b",
	Error: "#ff3355", Stuck: "#ff8a9b",
	Idle: "#a37a9d", Gone: "#4d2753",
	Select: "#2ee6ff", Supervisor: "#ffb3ec",
	Team: []Swatch{
		{"hotpink", "#ff2e97"}, {"cyan", "#00c2ff"}, {"purple", "#b55cff"},
		{"lime", "#b6ff3b"}, {"blue", "#5a8cff"}, {"orchid", "#f07aff"},
	},
}

// Bubblegum: fleet's own, candy pinks and grape on dark plum.
var bubblegum = Palette{
	Name: "bubblegum", Label: "Bubblegum",
	Base: "#1a0f1f", Mantle: "#140a18", Crust: "#0c0510",
	Surface0: "#2a1a31", Surface1: "#3b2645", Surface2: "#53365f",
	Text: "#ffe8f6", Subtext0: "#efc3dd", Overlay2: "#d6a3c4", Overlay1: "#b080a0", Overlay0: "#855e7a",
	Working: "#7dffc8", WorkingDim: "#3a8065",
	Waiting: "#fff27a", WaitingAlt: "#ffb86b",
	Error: "#ff4d6d", Stuck: "#ff9fb2",
	Idle: "#b080a0", Gone: "#53365f",
	Select: "#9fe8ff", Supervisor: "#e0b3ff",
	Team: []Swatch{
		{"bubblegum", "#ff6fcf"}, {"candy", "#ff9de2"}, {"grape", "#b98cff"},
		{"sky", "#7cc8ff"}, {"mint", "#9cffe9"}, {"lilac", "#d6b8ff"},
	},
}

var neonPalettes = []Palette{
	laserwave, fairyFloss, vaporwave, tokyoNightStorm, rosePineMoon, moonlight, spaceduck, challengerDeep,
	fluoromachine, synthwaveGlow, neonAcid, cyberpunk, outrun, hotline, bubblegum,
}

func init() {
	for _, p := range neonPalettes {
		palettes[p.Name] = p
	}
}
