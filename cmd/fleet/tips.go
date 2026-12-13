package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	aifleet "github.com/sturlabragason/fleet"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/tooluse"
)

const tipsUsage = "usage: fleet tips [--json] | features [--unused] [--json] | hide <id|current> | unhide <id>"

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
	case len(args) >= 1 && args[0] == "features":
		return cmdFeatures(os.Stdout, home, args[1:])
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

// cmdFeatures lists the feature registry with each feature's adoption
// state (ADR-335); --unused keeps those not used yet.
func cmdFeatures(w io.Writer, home string, args []string) error {
	asJSON, unused := false, false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--unused":
			unused = true
		default:
			return errors.New(tipsUsage)
		}
	}
	var rows []tips.Row
	for _, r := range tips.Adoption(home, tips.ChangelogADRs(aifleet.Changelog)) {
		if !unused || r.State != tips.Used {
			rows = append(rows, r)
		}
	}
	if asJSON {
		return printJSON(w, rows)
	}
	for _, r := range rows {
		fmt.Fprintf(w, "%-10s %-9s %-6s %-10s %s: say %q (%s)\n", r.ID, r.State, r.Default, r.Since, r.Name, r.Say, r.Tool)
	}
	fmt.Fprintln(w, "\nfleet tips hide <id> declines one: the admiral stops suggesting it.")
	return nil
}

// noteUse records a feature the user ran, for the tips (ADR-259).
func noteUse(name string) { fleet.NoteUse(logx.Home(), name) }

// autoRun is a fleet call tmux or fleet itself makes, not the user: the
// pane-focus and resize hooks and a side pane's own process (ADR-335).
func autoRun(cmd string, rest []string) bool {
	switch cmd {
	case "away":
		return slices.Contains(rest, "--seen")
	case "wall":
		return slices.Contains(rest, "--notify")
	case "sidepane":
		return len(rest) > 0 && rest[0] == "run"
	}
	return false
}

// useName is the feature name a command's use records: `fleet up
// --monitors` is the two-monitor feature, not every start (ADR-335).
func useName(cmd string, rest []string) string {
	if cmd == "up" && slices.ContainsFunc(rest, func(a string) bool { return strings.HasPrefix(a, "--monitors") }) {
		return "up+monitors"
	}
	return commandName(cmd)
}

// checkFeatures is doctor's feature adoption line (ADR-335): how many
// registry features nobody has used, naming the first few. Skipped before
// the tool-use ledger exists, as on a new machine.
func checkFeatures(home string) (doctorCheck, bool) {
	if _, err := os.Stat(filepath.Join(home, tooluse.File)); err != nil {
		return doctorCheck{}, false
	}
	var unused []string
	rows := tips.Adoption(home, tips.ChangelogADRs(aifleet.Changelog))
	for _, r := range rows {
		if r.State == tips.Never || r.State == tips.Suggested {
			unused = append(unused, r.ID)
		}
	}
	c := doctorCheck{Name: "features", Level: levelInfo, Detail: fmt.Sprintf("%d of %d never used", len(unused), len(rows))}
	if len(unused) > 0 {
		c.Detail += ": " + strings.Join(unused[:min(6, len(unused))], ", ")
		c.Fix = "fleet tips features --unused lists them with what to say to the admiral"
	}
	return c, true
}
