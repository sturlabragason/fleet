package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

func cmdSpawn(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("spawn", flag.ContinueOnError)
	isFake := fs.Bool("fake", false, "use the fake agent profile")
	wt := fs.Bool("worktree", false, "give the agent its own git worktree, whatever config.toml says")
	noWT := fs.Bool("no-worktree", false, "spawn straight into dir, with no worktree of its own")
	goal := fs.String("goal", "", "task card: the goal in one line")
	check := fs.String("check", "", "task card: done-check command, run in the agent's dir when it reports done (default: done_check, else merge_check, in the repo's .fleet/repo.toml; \"none\" for no check)")
	checkExit := fs.Int("check-exit", 0, "task card: exit code the done-check must return")
	result := fs.String("result", "", "task card: result file the agent writes, relative to its dir (default "+fleet.DefaultResult+", or result-<name>.md without a worktree of its own; result.md given explicitly is renamed the same way)")
	leader := fs.Bool("leader", false, "make it a leader: it may spawn a squad of its own and its agents report to it")
	interactive := fs.Bool("interactive", false, "the user talks to it directly: never auto-closed, reports progress until the user ends the session")
	effort := fs.String("effort", "", "worker playbook level: light, standard or pro (default: pro with a worktree, light without)")
	driver := fs.String("driver", "", "tmux or acp: how fleet runs the agent (default: driver in config.toml, else tmux)")
	model := fs.String("model", "", "model the agent runs: any id the profile's tool offers (fleet models <profile>; default: the profile's)")
	mode := fs.String("mode", "", "starting mode the profile knows, e.g. autopilot or interactive (default: mode in config.toml, else the profile's default_mode)")
	owner := fs.String("admiral", "", "admiral that owns the agent and gets its reports (default main)")
	first := fs.Bool("first", false, "if it has to queue, queue it at the top (--position top)")
	position := fs.String("position", "", "its place if it has to queue: "+fleet.QueuePlaces)
	route := fs.String("route", "", "fill dir, profile, effort, model, check, worktree, may, interactive and the prompt template from this route in routes.toml (flags win); args are then <name> [\"task\"]")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *owner != "" && *owner != supervisor.Main && !supervisor.Exists(f.Home, *owner) {
		return fmt.Errorf("no admiral %q (fleet admiral ls)", *owner)
	}
	var o fleet.SpawnOpts
	o.Role = fleet.Role{Leader: *leader, Interactive: *interactive, Admiral: *owner}
	o.Effort = *effort
	o.Driver = *driver
	o.Model = *model
	o.Mode = *mode
	o.Place = *position
	if *first && o.Place == "" {
		o.Place = "top"
	}
	o.Card = fleet.NormalizeCard(&board.Card{Goal: *goal, Check: *check, Want: *checkExit, Result: *result})
	var set []string
	var interactiveSet *bool
	// Read which flag was passed, not just its value, so --worktree=false and
	// --no-worktree=false mean what they say.
	fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "worktree":
			set, o.Worktree = append(set, fl.Name), wt
		case "no-worktree":
			v := !*noWT
			set, o.Worktree = append(set, fl.Name), &v
		case "interactive":
			interactiveSet = interactive
		}
	})
	if len(set) > 1 {
		return fmt.Errorf("--worktree and --no-worktree are opposites; pass one")
	}
	name, profile, dir, prompt, err := spawnTarget(f, *route, *isFake, fs.Args(), &o, interactiveSet)
	if err != nil {
		return err
	}
	spawn, squadNote, err := spawnFunc(f, *leader)
	if err != nil {
		return err
	}
	ag, err := spawn(o, name, profile, dir, prompt)
	if err != nil {
		return err
	}
	if n := fleet.BasisNote(ag, prompt); n != "" {
		fmt.Fprintln(os.Stderr, strings.TrimPrefix(n, "\n"))
	}
	printSpawned(f, ag, squadNote)
	return nil
}

// spawnTarget reads the name, profile, dir and prompt of a spawn from its
// positional args, or from --route.
func spawnTarget(f *fleet.Fleet, route string, isFake bool, a []string, o *fleet.SpawnOpts, interactiveSet *bool) (name, profile, dir, prompt string, err error) {
	switch {
	case route != "":
		if isFake {
			return "", "", "", "", fmt.Errorf("--route and --fake don't mix: the route names the profile")
		}
		return spawnRoute(context.Background(), f, route, a, o, interactiveSet)
	case isFake:
		if len(a) < 1 {
			return "", "", "", "", fmt.Errorf("usage: fleet spawn --fake <name> [dir]")
		}
		name, profile = a[0], "fake"
		if len(a) > 1 {
			dir = a[1]
		}
		return name, profile, dir, "", nil
	}
	if len(a) < 2 {
		return "", "", "", "", fmt.Errorf("usage: fleet spawn <name> <profile> [dir] [\"prompt\"]")
	}
	name, profile = a[0], a[1]
	if len(a) > 2 {
		dir = a[2]
	}
	if len(a) > 3 {
		prompt = strings.Join(a[3:], " ")
	}
	return name, profile, dir, prompt, nil
}

// spawnFunc picks how the CLI spawns. A leader that reaches for the CLI
// instead of fleet_squad_spawn used to get a sibling: not in its squad, not
// in its team, reporting to the admiral. Give it the squad member it meant
// (ADR-58). squadNote is the line that tells it so.
func spawnFunc(f *fleet.Fleet, leader bool) (spawn func(fleet.SpawnOpts, string, string, string, string) (*board.Agent, error), squadNote string, err error) {
	me := f.Whoami("")
	if a, ok := f.Store.Load().Agents[me]; ok && me != "" && a.LeadBy != "" && leader {
		// A top-level leader started from inside a squad would step
		// around max_depth (ADR-59).
		return nil, "", fmt.Errorf("you are in %s's squad; your agents may not lead squads. Report to your leader instead", a.LeadBy)
	}
	if me == "" || !f.IsLeader(me) {
		return f.SpawnWith, "", nil
	}
	if leader {
		return nil, "", fmt.Errorf("you lead a squad; your agents may not lead squads of their own. Spawn with the fleet_squad_spawn tool")
	}
	spawn = func(o fleet.SpawnOpts, name, profile, dir, prompt string) (*board.Agent, error) {
		return f.SquadSpawn(me, o, name, profile, dir, prompt)
	}
	return spawn, "in your squad: it reports to you, not to the admiral. Spawn with the fleet_squad_spawn tool, not the CLI\n", nil
}

// printSpawned says where a spawned agent went, or where it queued.
func printSpawned(f *fleet.Fleet, ag *board.Agent, squadNote string) {
	if ag.Status == string(status.Queued) {
		sp := f.Spot(ag.Name)
		fmt.Printf("queued %s (%s): %d ahead of it, %d busy, %s %d\n", ag.Name, f.SpawnLabel(ag), sp.Ahead, sp.Busy, sp.Key, sp.Limit)
		if ag.LastLine != "" {
			fmt.Println(ag.LastLine)
		}
		return
	}
	fmt.Printf("spawned %s (%s) in %s pane %s%s\n", ag.Name, f.SpawnLabel(ag), ag.Dir, ag.PaneID, dirNote(f, ag.Dir))
	fmt.Print(squadNote)
	if w := ag.Worktree; w != nil {
		fmt.Printf("worktree %s on branch %s (of %s)\n", w.Path, w.Branch, w.Repo)
	}
	if ag.Leader {
		fmt.Printf("leader: it has squad tools, and its agents' reports go to it\n")
	}
	if c := ag.Card; c != nil {
		fmt.Printf("task card: result file %s\n", c.Result)
		if c.Check != "" {
			fmt.Printf("done-check on report done: %s (want exit %d)\n", c.Check, c.Want)
		}
	}
}

// leaderScope keeps the CLI run from inside a leader's pane to that
// leader's own squad, the same scope its fleet_squad_* tools have: it may
// close, send to, park and wake its members and nobody else, and it may not
// type into a member's prompt (ADR-53, ADR-59). Outside an agent pane, or
// in a plain agent's, nothing changes.
func leaderScope(f *fleet.Fleet, cmd string, rest []string) error {
	switch cmd {
	case "close", "kill", "send", "park", "wake", "takeover":
	default:
		return nil
	}
	me := f.Whoami("")
	if me == "" || !f.IsLeader(me) {
		return nil
	}
	// The target is the first non-flag argument: none of these commands
	// has a flag that takes a value. One that does must be skipped here.
	target := ""
	for _, a := range rest {
		if !strings.HasPrefix(a, "-") {
			target = a
			break
		}
	}
	if target == "" {
		return nil // the command's own usage error says what is missing
	}
	m, err := f.SquadMember(me, target)
	if err != nil {
		return fmt.Errorf("you lead a squad, so fleet %s acts only on your own agents: %w", cmd, err)
	}
	if cmd == "send" && m.Status == string(status.Waiting) {
		return fmt.Errorf("%s is on a prompt; report it to the admiral, you may not answer prompts", target)
	}
	return nil
}

func cmdAdopt(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	name := fs.String("name", "", "agent name (default: base name of dir)")
	dir := fs.String("dir", "", "working dir (default: the session's)")
	force := fs.Bool("force", false, "skip the session-exists and in-use checks")
	driver := fs.String("driver", "", "tmux or acp: how fleet runs the agent (default as for spawn)")
	a, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(a) == 0 {
		return fmt.Errorf("usage: fleet adopt [--name N] [--dir D] [--force] [--driver tmux|acp] [profile] <id | words...>")
	}
	ag, err := f.AdoptArgs(fleet.AdoptOpts{Name: *name, Dir: *dir, Force: *force, Driver: *driver}, a)
	if err != nil {
		return err
	}
	fmt.Printf("adopted %s (%s) session %s in %s pane %s%s\n", ag.Name, ag.Profile, ag.SessionID, ag.Dir, ag.PaneID, dirNote(f, ag.Dir))
	return nil
}

// dirNote tells the user when fleet did not start the agent where it was
// asked to: a home-directory spawn goes to a scratch dir of its own (ADR-47).
func dirNote(f *fleet.Fleet, dir string) string {
	if !f.InScratch(dir) {
		return ""
	}
	return "\n  " + fleet.RedirectNote()
}
