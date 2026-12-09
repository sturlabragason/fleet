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
func wallVerb(f *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	h, ok := wallVerbs[args[0]]
	if !ok {
		return "", fmt.Errorf("unknown wall command %q", args[0])
	}
	return h(f, w, args)
}

// wallHandler runs one `fleet wall` verb; args[0] is the verb.
type wallHandler func(f *fleet.Fleet, w *wall.Wall, args []string) (string, error)

// wallVerbs is the `fleet wall` handler table (attach is run by cmdWall).
var wallVerbs = map[string]wallHandler{
	"apply": func(f *fleet.Fleet, w *wall.Wall, _ []string) (string, error) {
		if orphanedMonitors(f) {
			return "", joinMonitors(f)
		}
		err := w.Apply()
		layoutMonitors(f)
		return "", err
	},
	// Cached: used by the pane-focus-in hook, which fires constantly.
	"refresh": silent((*wall.Wall).ApplyCached),
	"preset":  wallPreset,
	"sup": func(f *fleet.Fleet, w *wall.Wall, _ []string) (string, error) {
		if twoMonitors(f) {
			return "", toggleMonitorAdmirals(f)
		}
		return "", w.ToggleSup()
	},
	"admiral-show": wallAdmiral,
	"admiral-hide": wallAdmiral,
	"side":         silent((*wall.Wall).SwapSide),
	"chips":        silent((*wall.Wall).ToggleChips),
	"emphasis":     silent((*wall.Wall).ToggleEmphasis),
	"hide-focused": silent((*wall.Wall).HideFocused),
	"untarget":     silent((*wall.Wall).Untarget),
	"hide-all": func(_ *fleet.Fleet, w *wall.Wall, _ []string) (string, error) {
		n, err := w.HideAll()
		return wall.HiddenAllMsg(n), err
	},
	"restore": func(_ *fleet.Fleet, w *wall.Wall, _ []string) (string, error) {
		n, err := w.Restore()
		return wall.RestoredMsg(n), err
	},
	"toggle-all": func(_ *fleet.Fleet, w *wall.Wall, _ []string) (string, error) { return w.ToggleAll() },
	"undo": func(_ *fleet.Fleet, w *wall.Wall, _ []string) (string, error) {
		msg, _, err := w.Undo()
		return msg, err
	},
	"pin":  wallPin,
	"next": wallNext,
	"prev": wallNext,
	"add":  wallAdd,
	"hide": wallHide,
	"show": wallShow,
}

// silent is a verb that prints nothing.
func silent(fn func(*wall.Wall) error) wallHandler {
	return func(_ *fleet.Fleet, w *wall.Wall, _ []string) (string, error) { return "", fn(w) }
}

// wallNamed is the agent NAME a verb names, and its pane.
func wallNamed(f *fleet.Fleet, args []string) (name, pane string, err error) {
	if len(args) < 2 {
		return "", "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
	}
	pane, err = f.Pane(args[1])
	return args[1], pane, err
}

// wallWaking is wallNamed for show and add, which wake a parked agent
// first (#45); woken prefixes the result.
func wallWaking(f *fleet.Fleet, args []string) (name, pane, woken string, err error) {
	if len(args) < 2 {
		return "", "", "", fmt.Errorf("usage: fleet wall %s NAME", args[0])
	}
	pane, woke, err := f.PaneOrWake(args[1])
	if woke {
		woken = "woke " + args[1] + "; "
	}
	return args[1], pane, woken, err
}

func wallPreset(_ *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	if len(args) < 2 {
		return "", fmt.Errorf("usage: fleet wall preset 1|2|4|6|9|m")
	}
	return "", w.SetPreset(args[1])
}

func wallAdmiral(_ *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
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
}

func wallPin(f *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	name, p, err := wallNamed(f, args)
	if err != nil {
		return "", err
	}
	on, err := w.TogglePin(p)
	if err != nil {
		return "", err
	}
	return pinMsg(name, on), nil
}

func wallNext(_ *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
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
}

func wallAdd(f *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	name, p, woken, err := wallWaking(f, args)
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
}

func wallHide(f *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	name, p, err := wallNamed(f, args)
	if err != nil {
		return "", err
	}
	return name + " off wall", w.Hide(p)
}

func wallShow(f *fleet.Fleet, w *wall.Wall, args []string) (string, error) {
	name, p, woken, err := wallWaking(f, args)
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
