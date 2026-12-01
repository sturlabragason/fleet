package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
)

// cmdAway prints the "while you were away" recap (ADR-246): one agent's
// three lines, or every live agent with something new since its last look.
// --seen NAME is the pane-focus-in hook: show the recap if new, stamp the look.
func cmdAway(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("away", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "the recaps as JSON")
	seen := fs.String("seen", "", "the user focused this agent's pane (the tmux hook)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	now := time.Now()
	if *seen != "" {
		return f.LookedAt(*seen, now)
	}
	if fs.NArg() > 1 {
		return errors.New("usage: fleet away [NAME] [--json]")
	}
	var out []fleet.Away
	if fs.NArg() == 1 {
		r, err := f.AwayOf(fs.Arg(0), now)
		if err != nil {
			return err
		}
		out = append(out, r)
	} else {
		for _, a := range f.Store.Load().Sorted() {
			if r, err := f.AwayOf(a.Name, now); err == nil && r.New {
				out = append(out, r)
			}
		}
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	if len(out) == 0 {
		fmt.Println("nothing new since you last looked")
		return nil
	}
	for i, r := range out {
		if i > 0 {
			fmt.Println()
		}
		since := "never looked"
		if !r.Since.IsZero() {
			since = "since " + r.Since.Format("15:04")
		}
		fmt.Printf("%s (%s)\n", r.Agent, since)
		for _, l := range r.Lines() {
			fmt.Println("  " + l)
		}
	}
	return nil
}
