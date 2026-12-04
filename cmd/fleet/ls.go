package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/team"
)

func cmdSessions(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("sessions", flag.ContinueOnError)
	all := fs.Bool("all", false, "include sessions with no prompt and ones on the board")
	asJSON := fs.Bool("json", false, "JSON output")
	n := fs.Int("n", 20, "max sessions (0 = all)")
	words, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	ss, err := f.Sessions(sessions.Opts{Words: words, All: *all, Limit: *n})
	if err != nil {
		return err
	}
	if *asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		if ss == nil {
			ss = []sessions.Session{}
		}
		return e.Encode(ss)
	}
	home, _ := os.UserHomeDir()
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "AGE\tPROFILE\tDIR\tTITLE\tID\tFLAGS")
	for _, s := range ss {
		d := s.Dir
		if home != "" && (d == home || strings.HasPrefix(d, home+"/")) {
			d = "~" + d[len(home):]
		}
		if r := []rune(d); len(r) > 40 {
			d = "…" + string(r[len(r)-39:])
		}
		var flags []string
		if s.InUse {
			flags = append(flags, "in use")
		}
		if s.OnBoard {
			flags = append(flags, "on board")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", sessions.Age(time.Since(s.Updated)), s.Profile, d, sessions.OneLine(s.Title, 60), sessions.Short(s.ID), strings.Join(flags, ", "))
	}
	return w.Flush()
}

func cmdLs(f *fleet.Fleet, args []string) error {
	// `fleet ls` drains the queue and runs the memory guard too, so neither
	// waits for the overview TUI (§7, §7a). The launch runs in this
	// process: a goroutine would die with it.
	f.DrainQueue, f.DrainSync = true, true
	as, err := f.Refresh()
	if err != nil {
		return err
	}
	return writeLs(os.Stdout, as, f.Teams.ByAgent(), len(args) > 0 && args[0] == "--json")
}

// lsAgent adds the schema and team fields to the JSON of an agent without
// touching board.Agent. `fleet ls --json` stays a bare array, which scripts
// already parse, so the schema number (ADR-126) rides on each element.
type lsAgent struct {
	*board.Agent
	Team      string `json:"team,omitempty"`
	TeamColor string `json:"team_color,omitempty"`
}

// MarshalJSON splices the extra fields onto the agent's own JSON. board.Agent
// marshals itself (ADR-58), and an embedded type's marshaller would otherwise
// be promoted and swallow them.
func (l lsAgent) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(l.Agent)
	if err != nil {
		return nil, err
	}
	if len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		return b, nil
	}
	var extra []byte
	where := ""
	if l.Where == "" {
		where = l.WhereName() // "local"; a remote agent's own "where" is already in b (ADR-150)
	}
	for _, kv := range [][2]string{{"team", l.Team}, {"team_color", l.TeamColor}, {"where", where}} {
		if kv[1] == "" {
			continue
		}
		v, err := json.Marshal(kv[1])
		if err != nil {
			return nil, err
		}
		extra = append(append(extra, `,"`+kv[0]+`":`...), v...)
	}
	out := fmt.Appendf(nil, `{"schema":%d`, board.Schema)
	if len(b) > 2 {
		out = append(append(out, ','), b[1:len(b)-1]...)
	}
	return append(append(out, extra...), '}'), nil
}

// writeLs prints the agent table. The TEAM column appears only when a listed
// agent has a team, so the output without teams is unchanged.
func writeLs(out io.Writer, as []*board.Agent, teams map[string]team.Info, asJSON bool) error {
	if asJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		ls := make([]lsAgent, len(as))
		for i, a := range as {
			ls[i] = lsAgent{Agent: a, Team: teams[a.Name].Team, TeamColor: teams[a.Name].Color}
		}
		return e.Encode(ls)
	}
	withTeam, withWhere := false, false
	for _, a := range as {
		if teams[a.Name].Team != "" {
			withTeam = true
		}
		if a.Where != "" {
			withWhere = true
		}
	}
	where := func(a *board.Agent) string { return "" }
	if withWhere {
		where = func(a *board.Agent) string { return "\t" + a.WhereName() }
	}
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 2, 2, ' ', 0)
	if withTeam {
		fmt.Fprint(w, "NAME\tTEAM\tPROFILE\tDRIVER")
	} else {
		fmt.Fprint(w, "NAME\tPROFILE\tDRIVER")
	}
	if withWhere {
		fmt.Fprint(w, "\tWHERE")
	}
	fmt.Fprintln(w, "\tSTATUS\tFOR\tPANE\tLAST LINE")
	colors := []string{""}
	for _, a := range as {
		ll := a.LastLine
		if len(ll) > 60 {
			ll = ll[:60]
		}
		name := a.Name
		if withTeam {
			ti := teams[a.Name]
			cell := ""
			if ti.Team != "" {
				cell = teamMark + " " + ti.Team
			}
			name += "\t" + cell
			colors = append(colors, ti.Color)
		}
		fmt.Fprintf(w, "%s\t%s\t%s%s\t%s\t%s\t%s\t%s\n", name, a.Profile, a.DriverName(), where(a), a.Status, time.Since(a.StatusSince).Round(time.Second), a.PaneID, ll)
	}
	w.Flush()
	table := buf.String()
	if withTeam {
		table = colourMarks(table, strings.Index(table, "TEAM"), colors)
	}
	return printColoured(out, table)
}

func cmdPeek(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("peek", flag.ContinueOnError)
	fs.Bool("raw", true, "raw pane text (summaries come in slice 7)")
	n := fs.Int("n", 0, "lines of history")
	live := fs.Bool("live", false, "live colour view of the pane (the preview popup)")
	menu := fs.Bool("menu", false, "the right-click card menu (the overview opens it in a popup)")
	sum := fs.Bool("summary", false, "about 5 lines from a cheap model instead of the pane text")
	var name string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if name == "" && fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	if name == "" {
		return fmt.Errorf("usage: fleet peek <name> [--raw] [-n N] | fleet peek --live <name> | fleet peek --summary <name>")
	}
	if *live {
		return cmdPeekLive(f, name)
	}
	if *menu {
		return cmdPeekMenu(f, name)
	}
	if *sum {
		return cmdPeekSummary(f, name)
	}
	out, err := f.Peek(name, *n)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}
