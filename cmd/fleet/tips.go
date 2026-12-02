package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/tmux"
)

const tipsUsage = "usage: fleet tips [--json] | hide <id|current> | unhide <id>"

// Registered here, not in statelessCmds' literal, to keep that table's alignment.
func init() { statelessCmds["tips"] = cmdTips }

// cmdTips lists fleet's tips grouped, or hides and unhides one (ADR-259).
func cmdTips(args []string) error {
	home := logx.Home()
	switch {
	case len(args) == 0:
		return printTips(os.Stdout, home)
	case len(args) == 1 && args[0] == "--json":
		return printJSON(os.Stdout, tips.Catalogue)
	case len(args) == 2 && args[0] == "hide":
		id, err := fleet.HideTip(tmux.New(fleet.Socket), home, args[1])
		if err != nil {
			return fmt.Errorf("hide tip: %w", err)
		}
		fmt.Printf("tip %s hidden · fleet tips unhide %s brings it back\n", id, id)
		return nil
	case len(args) == 2 && args[0] == "unhide":
		return tips.Unhide(home, args[1])
	}
	return errors.New(tipsUsage)
}

// printTips writes every tip under its group as what to say to the admiral,
// with the CLI command or key behind it, marking the one on show, hidden
// ones and features already used.
func printTips(w io.Writer, home string) error {
	cfg, err := prefs.LoadTips()
	if err != nil {
		return err
	}
	st := tips.Load(home)
	used := st.AllUsed(home)
	if cfg.Off {
		fmt.Fprintln(w, "tips are off ([tips] enabled = false in config.toml)")
	}
	cur := ""
	if t, ok := tips.Showing(home, cfg, time.Now()); ok {
		cur = t.ID
	}
	for _, g := range tips.Groups {
		fmt.Fprintf(w, "\n%s\n", g)
		for _, t := range tips.Catalogue {
			if t.Group != g {
				continue
			}
			mark := ""
			switch {
			case t.ID == cur:
				mark = "  (on show)"
			case st.Hidden[t.ID]:
				mark = "  (hidden)"
			case t.Feature != "" && used[t.Feature]:
				mark = "  (you use it)"
			}
			t = t.Fill("")
			fmt.Fprintf(w, "  %-12s %s%s\n  %-12s   by hand: %s\n", t.ID, t.Text(), mark, "", t.Use)
		}
	}
	fmt.Fprintln(w, "\nSay these to the admiral. fleet tips hide <id> stops one; [tips] enabled = false stops all.")
	return nil
}

// noteUse records a feature the user ran, for the tips (ADR-259).
func noteUse(name string) { fleet.NoteUse(logx.Home(), name) }
