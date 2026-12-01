package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/harness"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
)

const harnessUsage = "usage: fleet harness [ls [--json] | update [--dry-run] [--tick]]"

// cmdHarness lists and updates the agent CLIs the profiles run (ADR-236).
func cmdHarness(f *fleet.Fleet, args []string) error {
	if len(args) == 0 {
		args = []string{"ls"}
	}
	ctx := context.Background()
	switch args[0] {
	case "ls":
		return harnessLs(ctx, f, args[1:])
	case "update":
		return harnessUpdate(ctx, f, args[1:])
	}
	return errors.New(harnessUsage)
}

// harnessNames are the tools behind every profile, plus cass, which fleet
// reads sessions with. fleet itself updates through fleet update.
func harnessNames(f *fleet.Fleet) []string {
	seen := map[string]bool{"cass": true}
	for _, p := range f.Profiles {
		if n := filepath.Base(p.Command); n != "" && n != "." && n != "fleet" && n != "{fleet}" {
			seen[n] = true
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func harnessTools(f *fleet.Fleet) []harness.Tool {
	var ts []harness.Tool
	for _, n := range harnessNames(f) {
		if t, ok := harness.Find(n); ok {
			ts = append(ts, t)
		}
	}
	return ts
}

func harnessLs(ctx context.Context, f *fleet.Fleet, args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return errors.New("usage: fleet harness ls [--json]")
	}
	ts := harnessTools(f)
	if asJSON {
		b, err := json.MarshalIndent(ts, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TOOL\tVERSION\tMETHOD\tPATH")
	for _, t := range ts {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", t.Name, harness.Version(ctx, t.Name), t.Method, t.Path)
	}
	return w.Flush()
}

// harnessBusy maps a tool to why it must not be updated now: an agent on
// it is mid-turn or being launched, or an admiral on it is mid-turn.
func harnessBusy(f *fleet.Fleet) map[string]string {
	busy := map[string]string{}
	tool := func(profile, fallback string) string {
		if p, ok := f.Profiles[profile]; ok && p.Command != "" {
			return filepath.Base(p.Command)
		}
		return fallback
	}
	if _, err := f.Refresh(); err != nil {
		fmt.Fprintf(os.Stderr, "fleet harness: warning: board refresh: %v\n", err)
	}
	for _, a := range f.Store.Load().Agents {
		if s := status.Status(a.Status); s == status.Working || s == status.Starting {
			busy[tool(a.Profile, a.Patterns)] = "agent " + a.Name + " is " + a.Status
		}
	}
	for _, n := range f.AdmiralNames() {
		if !f.AdmiralWorking(n) {
			continue
		}
		prof := supervisor.CurrentOf(f.Home, f.T, fleet.Session+":main", n).Profile
		if prof == "" {
			prof = "copilot" // the admiral's default, as admiralView reads it
		}
		busy[tool(prof, prof)] = "admiral " + n + " is mid-turn"
	}
	return busy
}

func harnessUpdate(ctx context.Context, f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("harness update", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show what would run, change nothing")
	tick := fs.Bool("tick", false, "from the timer: tell the admiral what changed or failed")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New("usage: fleet harness update [--dry-run] [--tick]")
	}
	now := time.Now()
	var rs []harness.Result
	var err error
	for _, t := range harnessTools(f) {
		// read before each tool: an update can take minutes, and an agent
		// may start meanwhile.
		why := harnessBusy(f)[t.Name]
		if *dry {
			fmt.Printf("%s (%s): %v %s\n", t.Name, t.Method, t.Update, why)
			continue
		}
		r := harness.Run(ctx, t, why, now)
		fmt.Printf("%s: %s %s → %s %s\n", r.Tool, r.Outcome, r.Before, r.After, r.Reason)
		rs = append(rs, r)
		err = errors.Join(err, harness.Append(f.Home, []harness.Result{r}))
	}
	if *dry {
		return nil
	}
	text := harness.Summary(rs)
	if !*tick || text == "" {
		return err
	}
	if e := supervisor.AppendNoteBy(f.Home, supervisor.Main, "", text); e != nil {
		return errors.Join(err, e)
	}
	if slices.ContainsFunc(rs, func(r harness.Result) bool { return r.Outcome == harness.Failed }) {
		_, _, e := f.AddItem(supervisor.Main, todo.Request, text, "", "")
		err = errors.Join(err, e)
	}
	return err
}
