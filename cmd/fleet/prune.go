package main

import (
	"errors"
	"flag"
	"fmt"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// cmdPrune lists what a prune of an admiral's memory would retire (ADR-344
// b): todo lines that name only closed tasks or repeat a newer line's ids,
// and pins a newer pin repeats word for word. --apply ticks the lines and
// archives the pins; without it nothing changes.
func cmdPrune(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	adm := fs.String("admiral", supervisor.Main, "admiral whose todo list and pins to prune")
	apply := fs.Bool("apply", false, "tick the todo lines and archive the pins (default: only list them)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	open, ok := f.OpenItems(*adm)
	if !ok {
		return errors.New("prune needs the todo store, which this build does not have or could not read")
	}
	path := todolist.AdmiralPath(f.Home, *adm)
	ticks, err := todolist.Tidy(path, open.Has, "", *apply)
	if err != nil {
		return err
	}
	pins, err := supervisor.DuplicatePins(f.Home, *adm, *apply)
	if err != nil {
		return err
	}
	verb := map[bool]string{false: "would tick", true: "ticked"}[*apply]
	fmt.Printf("%s %d of the todo lines in %s:\n", verb, len(ticks), path)
	for _, t := range ticks {
		fmt.Printf("- %s  (%s)\n", t.Text, t.Why)
	}
	verb = map[bool]string{false: "would retire", true: "retired"}[*apply]
	fmt.Printf("%s %d duplicate pins:\n", verb, len(pins))
	for _, p := range pins {
		fmt.Println("- " + p)
	}
	if !*apply && len(ticks)+len(pins) > 0 {
		fmt.Println("nothing changed; fleet prune --apply does it (undo: untick the lines, pin the archived lines again)")
	}
	return nil
}
