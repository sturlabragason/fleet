package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// exitCode makes run end the process with this status and no error text.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit %d", int(e)) }

// cmdPlaybook prints the worker playbook text for a directory at one effort
// level (ADR-57). The level is the flag's, not the one a spawn into that dir
// would pick: --effort shows any of them, and the default is pro. --profile
// adds what that profile's agents get after it: the tool family's layer and
// the prompt_note (ADR-194); a lean profile's brief replaces the level's
// playbook (ADR-352).
func cmdPlaybook(args []string) error {
	fs := flag.NewFlagSet("playbook", flag.ContinueOnError)
	effort := fs.String("effort", string(playbook.Pro), "effort level: light, standard or pro")
	profile := fs.String("profile", "", "tool profile whose layers to add, e.g. agy")
	if err := fs.Parse(args); err != nil {
		return err
	}
	lvl, err := playbook.ParseLevel(*effort)
	if err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) > 1 {
		return fmt.Errorf("usage: fleet playbook [--effort light|standard|pro] [--profile NAME] [dir]")
	}
	dir := "."
	if len(rest) == 1 {
		dir = rest[0]
	}
	text, src := playbook.Resolve(lvl, logx.Home(), dir)
	if *profile != "" {
		tl, lean, err := profileLayers(*profile)
		if err != nil {
			return err
		}
		if lean {
			text, src = playbook.ResolveLean(logx.Home(), dir)
		}
		if tl != "" {
			text = strings.TrimRight(text, "\n") + "\n\n" + tl
			src = append(src, "profile "+*profile)
		}
	}
	fmt.Fprintf(os.Stderr, "# sources: %s\n", strings.Join(src, ", "))
	fmt.Print(text)
	if text != "" && !strings.HasSuffix(text, "\n") {
		fmt.Println()
	}
	return nil
}

// profileLayers is fleet.ToolLayers for the named profile as tools.toml and
// config.toml define it, and whether the profile gets the lean brief, which
// replaces the level's playbook (ADR-352).
func profileLayers(name string) (layers string, lean bool, err error) {
	pr, err := prefs.Load()
	if err != nil {
		return "", false, fmt.Errorf("config.toml: %w", err)
	}
	ps, err := tools.LoadWith(logx.Home(), pr.ToolsDoc())
	if err != nil {
		return "", false, fmt.Errorf("tools.toml: %w", err)
	}
	p, ok := ps[name]
	if !ok {
		return "", false, fmt.Errorf("unknown profile %q (have %v)", name, tools.Names(ps))
	}
	return fleet.ToolLayers(p, ps), p.Brief == tools.BriefLean, nil
}

// resultFiles are the task-card result files of every agent on the board.
func resultFiles() []string { return fleet.ResultFiles(board.NewStore(logx.Home()).Load()) }

// cmdTouching lists the files other worktrees of this repo change; with file
// arguments it reports only overlaps. Exit 0: no overlap, 1: overlap, 2: error
// (so a failed check never reads as all-clear).
func cmdTouching(args []string) error {
	code, err := touchingWithLeases(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fleet touching:", err)
		return exitCode(2)
	}
	if code != 0 {
		return exitCode(code)
	}
	return nil
}

// touchingWithLeases is touching plus the live leases other worktrees hold
// (ADR-348): listed after the overlaps, and with files a leased one is an
// overlap for the exit code. --json keeps its shape; the leases go to stderr.
func touchingWithLeases(args []string) (int, error) {
	code, err := touching(args)
	if err != nil {
		return code, err
	}
	fs := flag.NewFlagSet("touching", flag.ContinueOnError)
	dir := fs.String("C", ".", "")
	asJSON := fs.Bool("json", false, "")
	fs.Bool("all", false, "")
	fs.Bool("graph", false, "")
	_ = fs.Parse(args) // touching parsed the same flags without error
	ls, err := touchingLeases(context.Background(), *dir, fs.Args())
	if err != nil {
		return 0, fmt.Errorf("leases: %w", err)
	}
	if len(ls) == 0 {
		return code, nil
	}
	w := os.Stdout
	if *asJSON {
		w = os.Stderr
	}
	fmt.Fprint(w, "leased by other worktrees:\n"+leaseText(ls))
	if fs.NArg() > 0 {
		return 1, nil
	}
	return code, nil
}

func touching(args []string) (int, error) {
	fs := flag.NewFlagSet("touching", flag.ContinueOnError)
	dir := fs.String("C", ".", "directory inside the repo")
	asJSON := fs.Bool("json", false, "JSON output")
	all := fs.Bool("all", false, "also list worktrees whose work is already in main")
	withGraph := fs.Bool("graph", false, "also code dependencies between the files, from the code graph (default with files and text output: on when the graph is fresh)")
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return 0, err
	}
	files := fs.Args()
	ctx := context.Background()
	var asked *bool
	if flagSet(fs, "graph") || *asJSON {
		asked = withGraph // JSON keeps its shape unless --graph is given
	}
	use, note := graph.Auto(ctx, logx.Home(), *dir, files, asked)
	if note != "" {
		fmt.Fprintln(os.Stderr, "fleet touching:", note)
	}
	if use {
		return touchingGraph(ctx, *dir, cwd, files, *asJSON, asked == nil)
	}
	ws, overlap, left, err := worktree.Touching(ctx, *dir, cwd, files, resultFiles(), *all)
	if err != nil {
		return 0, err
	}
	if *asJSON {
		if ws == nil {
			ws = []worktree.Worktree{}
		}
		b, _ := json.MarshalIndent(ws, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Print(worktree.TouchingText(ws, len(files) > 0, left))
	}
	if overlap {
		return 1, nil
	}
	return 0, nil
}

// touchingGraph is `fleet touching --graph` (ADR-136): the other worktrees
// whose changes overlap the files, or are one code dependency away from
// them, with the merge order that follows. Without files it checks this
// worktree's own changes. The exit code stays the file-overlap answer. auto:
// fleet chose the graph itself (ADR-165).
func touchingGraph(ctx context.Context, dir, cwd string, files []string, asJSON, auto bool) (int, error) {
	cs, err := graph.Touching(ctx, logx.Home(), dir, cwd, files, resultFiles(), "touching", auto)
	if err != nil {
		return 0, err
	}
	if asJSON {
		if cs == nil {
			cs = []graph.Coupling{}
		}
		b, _ := json.MarshalIndent(cs, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Print(graph.CouplingText(cs))
	}
	if graph.Overlaps(cs) {
		return 1, nil
	}
	return 0, nil
}
