# Themes from VS Code

fleet ships 20 palettes taken from the 20 most-installed colour themes on the VS Code Marketplace
(ranking read 2026-11-19, icon packs and non-theme extensions left out). Set one with
`theme = "<name>"` under `[defaults]` in `~/.config/fleet/config.toml` and run `fleet up` again, or
press `T` in the overview to preview each theme live and save one with Enter (ADR-175).

fleet uses each theme's published colours: the editor background and foreground, the terminal
ANSI colours, and a token colour where the terminal set has none (`internal/theme/vscode_palettes.go`).
Where a colour is too faint for its job on the theme's own background, fleet lightens it (dark
themes) or darkens it (light themes) only as far as that role's contrast floor (ADR-174). The
`▶` target uses the theme's accent, except where the accent is the theme's yellow, which means
"waiting" in fleet; those themes say which colour they use instead.

Every theme below is MIT-licensed. The copyright notices are the authors'; the MIT licence text
follows the table and applies to each.

| fleet name | Theme | Extension | Copyright |
|---|---|---|---|
| `github-dark`, `github-light` | GitHub Theme | `GitHub.github-vscode-theme` | (c) 2020 Primer |
| `one-dark-pro` | One Dark Pro | `zhuangtongfa.Material-theme` | (c) 2013-2022 Binaryify |
| `dracula` | Dracula Official | `dracula-theme.theme-dracula` | (c) 2016 Dracula Theme |
| `atom-one-dark` | Atom One Dark | `akamud.vscode-theme-onedark` | (c) 2015 Mahmoud Ali |
| `ayu` | Ayu (Dark) | `teabyii.ayu` | (c) 2016 Ike Kurghinyan |
| `winter-is-coming` | Winter is Coming (Dark Blue) | `johnpapa.winteriscoming` | (c) 2015-2017 JohnPapa.net, LLC |
| `night-owl` | Night Owl | `sdras.night-owl` | (c) 2018 Sarah Drasner |
| `tokyo-night` | Tokyo Night | `enkia.tokyo-night` | (c) 2018-present Enkia |
| `one-monokai` | One Monokai | `azemoh.one-monokai` | (c) 2018 Joshua Azemoh |
| `palenight` | Palenight | `whizkydee.material-palenight-theme` | (c) 2017-present Olaolu Olawuyi |
| `synthwave-84` | SynthWave '84 | `RobbOwen.synthwave-vscode` | (c) 2019 Robb Owen |
| `shades-of-purple` | Shades of Purple | `ahmadawais.shades-of-purple` | (c) 2015-∞ Ahmad Awais |
| `cobalt2` | Cobalt2 | `wesbos.theme-cobalt2` | (c) 2018 Wes Bos, Roberto Achar |
| `andromeda` | Andromeda | `EliverLara.andromeda` | (c) 2017 Eliver Lara |
| `catppuccin` | Catppuccin (Mocha) | `Catppuccin.catppuccin-vsc` | (c) 2021 Catppuccin |
| `atom-one-light` | Atom One Light | `akamud.vscode-theme-onelight` | (c) 2015 Mahmoud Ali |
| `noctis` | Noctis | `liviuschera.noctis` | (c) 2018 Liviu Schera |
| `nord` | Nord | `arcticicestudio.nord-visual-studio-code` | (c) 2017-present Arctic Ice Studio, Sven Greb |
| `gruvbox` | Gruvbox (Dark Medium) | `jdinhlife.gruvbox` | © 2017 JD |
| `material` | Sublime Material Theme | `jprestidge.theme-material-theme` | (c) 2016 Jarvis Prestidge |

`catppuccin` was already in fleet, hand-tuned from the Catppuccin palette (ADR-55). Shades of
Purple's licence asks that anything built with it is MIT-licensed as well; fleet is.

Left out of the top 20, and why:

- Monokai Pro: a commercial licence, no source repository.
- Material Theme (Equinusocio): deprecated by its author.
- Bearded Theme: GPL-3.0, which fleet's MIT licence cannot carry.
- Panda Theme: no licence published.
- "Theme" (`tal7aouy.theme`): its colours are the same as One Dark Pro's.
- C/C++ Themes (`ms-vscode.cpptools-themes`): installed as a dependency of the C/C++ extension,
  not chosen as a theme.

The next themes by installs took their places.

## Vivid themes

Eight more dark themes with saturated accents, hand-tuned to fleet's roles like `catppuccin`
rather than mapped by `fromVSCode`, which lifts faint hues toward white and washes them out
(`internal/theme/vivid_palettes.go`). Each uses the upstream palette's hexes where the role
exists there; the file says per theme which roles are adapted. `ultraviolet` is fleet's own.
`fleet theme` lists every theme by number and sets one; `fleet theme preview page.html` draws
them all on a mock wall.

| fleet name | Theme | Source | Copyright |
|---|---|---|---|
| `mocha-vivid` | Catppuccin Mocha, darker and more saturated | `catppuccin/catppuccin` | (c) 2021 Catppuccin |
| `aura` | Aura Dark | `daltonmenezes/aura-theme` | (c) 2021 - * Dalton Menezes |
| `eldritch` | Eldritch | `eldritch-theme/eldritch.nvim` | (c) 2024 Eldritch |
| `cyberdream` | Cyberdream | `scottmckendry/cyberdream.nvim` | (c) 2023 Scott McKendry |
| `moonfly` | Moonfly | `bluz71/vim-moonfly-colors` | (c) 2017-present vim-moonfly-colors authors |
| `poimandres` | Poimandres | `drcmda/poimandres-theme` | (c) 2023 drcmda |
| `horizon` | Horizon | `jolaleye/horizon-theme-vscode` | (c) 2018 Jonathan Olaleye |
| `ultraviolet` | fleet's own | - | - |

All seven sources are MIT-licensed; the licence text below applies to each.

## Neon themes

Fifteen more dark themes in purples, hot pinks, electric yellow and neon green, hand-tuned the
same way (`internal/theme/neon_palettes.go`, which says per theme which roles are adapted to reach
fleet's contrast floors). `synthwave-glow` is SynthWave '84 hand-tuned beside the imported
`synthwave-84`, and `tokyo-night-storm` is the storm variant beside the imported `tokyo-night`.
`neon-acid`, `cyberpunk`, `outrun`, `hotline` and `bubblegum` are fleet's own: Cyberpunk-Neon is
CC-BY-SA-4.0 and the Outrun VS Code theme has no licence, so neither's colours are copied. Panda
was left out for the same reason (no licence).

| fleet name | Theme | Source | Copyright | Licence |
|---|---|---|---|---|
| `laserwave` | LaserWave | `Jaredk3nt/laserwave` | (c) 2019 Jared Jones | MIT |
| `fairy-floss` | Fairy Floss, on a deeper ground | `sailorhg/fairyfloss` | (c) 2015 sailorhg | MIT |
| `vaporwave` | Vaporwave | `this-fifo/vaporwave-theme-vscode` | (c) 2019 this-fifo | MIT |
| `tokyo-night-storm` | Tokyo Night Storm | `folke/tokyonight.nvim` | (c) Folke Lemaitre | Apache-2.0 |
| `rose-pine-moon` | Rosé Pine Moon | `rose-pine/rose-pine-theme` | (c) 2023 Rosé Pine | MIT |
| `moonlight` | Moonlight II | `atomiks/moonlight-vscode-theme` | (c) 2018 atomiks | MIT |
| `spaceduck` | Spaceduck | `pineapplegiant/spaceduck` | (c) 2020 Guillermo Rodriguez | MIT |
| `challenger-deep` | Challenger Deep | `challenger-deep-theme/vim` | (c) 2016 Challenger Deep | MIT |
| `fluoromachine` | Fluoromachine | `maxmx03/fluoromachine.nvim` | (c) 2023 maxmx03 | MIT |
| `synthwave-glow` | SynthWave '84, glow colours | `robb0wen/synthwave-vscode` | (c) 2019 Robb Owen | MIT |
| `neon-acid` | fleet's own | - | - | - |
| `cyberpunk` | fleet's own | - | - | - |
| `outrun` | fleet's own | - | - | - |
| `hotline` | fleet's own | - | - | - |
| `bubblegum` | fleet's own | - | - | - |

`netdive`, `amber-ops` and `megacity-88` are fleet's own palettes for the ghost look (ADR-342), tuned
to P1 green and P3 amber CRT phosphors and an 80s anime night city. They have no upstream.

The MIT text below applies to the MIT sources. Tokyo Night is under the Apache License 2.0
(https://www.apache.org/licenses/LICENSE-2.0); fleet uses its colour values only, with this
attribution.

## MIT licence

Permission is hereby granted, free of charge, to any person obtaining a copy of this software and
associated documentation files (the "Software"), to deal in the Software without restriction,
including without limitation the rights to use, copy, modify, merge, publish, distribute,
sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all copies or
substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT
NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND
NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES
OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
