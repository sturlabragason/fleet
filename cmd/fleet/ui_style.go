package main

import (
	"fmt"
	"io"
	"strconv"

	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/ui"
)

// uiStyle is the overview's look from [ui] (ADR-342).
func uiStyle(p *prefs.Prefs) ui.Style {
	u := p.UI()
	return ui.Style{Ghost: u.Ghost, Motion: u.Motion, Cards: u.Cards, Boot: u.Boot}
}

const uiStyleUsage = "usage: fleet ui [ghost | classic | style | motion|cards|boot on|off]"

// cmdUIStyle is `fleet ui ghost|classic|style` and `fleet ui
// motion|cards|boot on|off`: it writes [ui] in config.toml, and a running
// overview, watcher and web board switch on their next reload, with no
// restart and no state lost (ADR-342).
func cmdUIStyle(w io.Writer, args []string) error {
	switch {
	case len(args) == 1 && (args[0] == prefs.StyleGhost || args[0] == prefs.StyleClassic):
		return setStyle(w, args[0])
	case len(args) == 1 && args[0] == "style":
		return showStyle(w)
	case len(args) == 2 && prefs.UIKeys[args[0]] != "" && (args[1] == "on" || args[1] == "off"):
		if err := prefs.SetUI(prefs.UIKeys[args[0]], strconv.FormatBool(args[1] == "on")); err != nil {
			return fmt.Errorf("save [ui] %s: %w", args[0], err)
		}
		fmt.Fprintf(w, "ghost %s %s; a running fleet picks it up in a few seconds\n", args[0], args[1])
		return nil
	}
	return fmt.Errorf("%s", uiStyleUsage)
}

func setStyle(w io.Writer, style string) error {
	if err := prefs.SetUI("style", strconv.Quote(style)); err != nil {
		return fmt.Errorf("save [ui] style: %w", err)
	}
	back := prefs.StyleClassic
	if style == prefs.StyleClassic {
		back = prefs.StyleGhost
	}
	fmt.Fprintf(w, "ui style %s; a running fleet switches in a few seconds (fleet ui %s switches back)\n", style, back)
	return nil
}

func showStyle(w io.Writer) error {
	p, err := prefs.Load()
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	u := p.UI()
	style := prefs.StyleClassic
	if u.Ghost {
		style = prefs.StyleGhost
	}
	onOff := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	fmt.Fprintf(w, "style %s\nmotion %s\ncards %s\nboot %s\n", style, onOff(u.Motion), onOff(u.Cards), onOff(u.Boot))
	return nil
}
