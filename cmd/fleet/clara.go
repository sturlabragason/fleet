package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/sturlabragason/fleet/internal/clara"
)

const claraUsage = "usage: fleet clara [ls] [-C dir] [--all] [--json] | fleet clara init [-C dir] [--key KEY] [--name NAME] | fleet clara rules"

// claraCmds are fleet clara's subcommands (ADR-310).
var claraCmds = map[string]func(args []string) error{
	"ls":    claraLs,
	"init":  claraInit,
	"rules": func([]string) error { fmt.Print(clara.Conventions); return nil },
}

// cmdClara runs "fleet clara": a repo's Clara board, read by fleet, set up
// through the clara CLI.
func cmdClara(args []string) error {
	sub := "ls"
	if len(args) > 0 && claraCmds[args[0]] != nil {
		sub, args = args[0], args[1:]
	} else if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		return fmt.Errorf("%s", claraUsage)
	}
	return claraCmds[sub](args)
}

func claraLs(args []string) error {
	fs := flag.NewFlagSet("clara ls", flag.ContinueOnError)
	dir := fs.String("C", ".", "a directory in the repo (a worktree reads the main checkout's board)")
	all := fs.Bool("all", false, "show backlog and done cards too")
	asJSON := fs.Bool("json", false, "print the board as JSON")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, claraUsage)
	}
	b, err := clara.Load(*dir)
	if err != nil {
		return fmt.Errorf("%w; set one up with fleet clara init", err)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(b)
	}
	fmt.Print(clara.Render(b, *all, 0))
	return nil
}

func claraInit(args []string) error {
	fs := flag.NewFlagSet("clara init", flag.ContinueOnError)
	dir := fs.String("C", ".", "the repo's root")
	var o clara.InitOpts
	fs.StringVar(&o.Key, "key", "", "card id prefix, 2 to 8 capitals (default: Clara's pick)")
	fs.StringVar(&o.Name, "name", "", "the board's name (default: the folder name)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, claraUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	did, err := clara.Init(ctx, *dir, o)
	for _, d := range did {
		fmt.Println(d)
	}
	if err != nil {
		return err
	}
	fmt.Println("Next: git add .clara AGENTS.md && git commit -m \"chore: set up the Clara board\" && git push")
	return nil
}
