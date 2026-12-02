package main

import (
	"fmt"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/wall"
)

// wallUsage lists the `fleet wall` verbs.
const wallUsage = "fleet wall attach|apply|refresh|preset N|sup|side|chips|emphasis|show NAME|hide NAME|add NAME|next|prev|untarget|undo|pin NAME|hide-all|restore|toggle-all|admiral-show NAME|admiral-hide NAME [--keep-focus] [--notify]"

// pinMsg says what a pin toggle did (the overview's p says the same).
func pinMsg(name string, on bool) string {
	if on {
		return name + " pinned ⚑"
	}
	return name + " unpinned"
}

func cmdWall(f *fleet.Fleet, args []string) error {
	w := wall.New(f.T, fleet.Session)
	// --keep-focus (the right-click menu): show and add leave keyboard focus
	// where it is, as from the overview. --notify (also the menu): the result
	// line, or the error, goes to a tmux message instead of stdout/stderr.
	notify := false
	rest := args[:0:0]
	for _, a := range args {
		switch a {
		case "--keep-focus":
			w.KeepFocus = true
		case "--notify":
			notify = true
		default:
			rest = append(rest, a)
		}
	}
	args = rest
	if len(args) == 0 {
		return fmt.Errorf("usage: %s", wallUsage)
	}
	if args[0] == "attach" {
		return wallAttach(f)
	}
	say := func(msg string) {
		if msg == "" {
			return
		}
		if notify {
			f.T.Run("display-message", "-d", "3000", "-t", w.Target, msg)
			return
		}
		fmt.Println(msg)
	}
	msg, err := wallVerb(f, w, args)
	if err != nil && notify {
		say("wall " + args[0] + ": " + err.Error())
		return nil
	}
	say(msg)
	return err
}

// wallVerb runs one `fleet wall` verb and returns its result line ("" for
// the verbs the tmux key bindings run silently).
//
//nolint:gocyclo // verb switch moved as is from up.go; a handler table is a separate change
func wallVerb(f *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	named := func() (name, pane string, err error) {
		if len(args) < 2 {
			return "", "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
		}
		pane, err = f.Pane(args[1])
		return args[1], pane, err
	}
	// show and add wake a parked agent first (#45); woken prefixes the result.
	woken := ""
	waking := func() (name, pane string, err error) {
		if len(args) < 2 {
			return "", "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
		}
		pane, woke, err := f.PaneOrWake(args[1])
		if woke {
			woken = "woke " + args[1] + "; "
		}
		return args[1], pane, err
	}
	switch args[0] {
	case "apply":
		return "", w.Apply()
	case "refresh":
		// Cached: used by the pane-focus-in hook, which fires constantly.
		return "", w.ApplyCached()
	case "preset":
		if len(args) < 2 {
			return "", fmt.Errorf("usage: fleet wall preset 1|2|4|6|9|m")
		}
		return "", w.SetPreset(args[1])
	case "sup":
		return "", w.ToggleSup()
	case "admiral-show", "admiral-hide":
		if len(args) < 2 {
			return "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
		}
		if args[0] == "admiral-hide" {
			return wall.AdmiralMsg(args[1], false), w.HideAdmiral(args[1])
		}
		shown, err := w.ShowAdmiral(args[1])
		if err != nil {
			return "", err
		}
		if !shown {
			return wall.NoRoomMsg, nil
		}
		return wall.AdmiralMsg(args[1], true), nil
	case "side":
		return "", w.SwapSide()
	case "chips":
		return "", w.ToggleChips()
	case "emphasis":
		return "", w.ToggleEmphasis()
	case "hide-focused":
		return "", w.HideFocused()
	case "untarget":
		return "", w.Untarget()
	case "hide-all":
		n, err := w.HideAll()
		return wall.HiddenAllMsg(n), err
	case "restore":
		n, err := w.Restore()
		return wall.RestoredMsg(n), err
	case "toggle-all":
		return w.ToggleAll()
	case "undo":
		msg, _, err := w.Undo()
		return msg, err
	case "pin":
		name, p, err := named()
		if err != nil {
			return "", err
		}
		on, err := w.TogglePin(p)
		if err != nil {
			return "", err
		}
		return pinMsg(name, on), nil
	case "next", "prev":
		dir := 1
		if args[0] == "prev" {
			dir = -1
		}
		name, ok, err := w.Next(dir)
		switch {
		case err != nil:
			return "", err
		case name == "":
			return wall.NothingWaitingMsg, nil
		case !ok:
			return wall.FullMsg, nil
		}
		return "", nil
	case "add":
		name, p, err := waking()
		if err != nil {
			return "", err
		}
		wasOn := w.OnWall()[name]
		ok, err := w.Add(p)
		switch {
		case err != nil:
			return "", err
		case !ok:
			return woken + wall.AddFullMsg, nil
		case wasOn:
			return woken + name + " on wall", nil
		}
		return woken + name + " added to wall", nil
	case "hide":
		name, p, err := named()
		if err != nil {
			return "", err
		}
		return name + " off wall", w.Hide(p)
	case "show":
		name, p, err := waking()
		if err != nil {
			return "", err
		}
		before, wasOn := w.TargetAgent(), w.OnWall()[name]
		ok, err := w.Show(p)
		switch {
		case err != nil:
			return "", err
		case !ok:
			// display-message goes nowhere from a plain shell, so say it here too.
			return woken + wall.FullMsg, nil
		}
		return woken + wall.ShownMsg(name, before, wasOn, before != "" && w.OnWall()[before]), nil
	}
	return "", fmt.Errorf("unknown wall command %q", args[0])
}
