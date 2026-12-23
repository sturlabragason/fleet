package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// cmdGraph builds or locates the repo's code graph (DESIGN §6.15, ADR-128).
func cmdGraph(args []string) error {
	ctx := context.Background()
	if len(args) > 0 && (args[0] == "find" || args[0] == "show") {
		return cmdGraphQuery(ctx, args[0], args[1:])
	}
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	dir := fs.String("C", ".", "directory inside the repo")
	force := fs.Bool("force", false, "rebuild everything, not just what changed")
	path := fs.Bool("path", false, "print the graph's directory (built or not) and stop")
	asJSON := fs.Bool("json", false, "print the stamp of the built graph as JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errors.New("usage: fleet graph [-C dir] [--force] [--path] [--json] | fleet graph find|show [-C dir] <words|file>")
	}
	root, err := graph.Root(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fleet graph:", err)
		return exitCode(1)
	}
	home := logx.Home()
	if *path {
		fmt.Println(graph.Dir(home, root))
		return nil
	}
	start := time.Now()
	st, err := graph.Build(ctx, home, root, *force)
	switch {
	case errors.Is(err, graph.ErrBusy):
		fmt.Println("a build is running; it will run again when it ends")
		return nil
	case err != nil:
		fmt.Fprintln(os.Stderr, "fleet graph:", err)
		var ce *companion.Error
		if errors.As(err, &ce) && ce.Spec.Hint != "" {
			fmt.Fprintln(os.Stderr, "fleet graph: to get it:", ce.Spec.Hint)
		}
		return exitCode(1)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	commit := st.Commit
	if len(commit) > 7 {
		commit = commit[:7]
	}
	fmt.Printf("graph of %s: %d nodes, %d edges, from %s, in %s (%.1fs)\n",
		st.Root, st.Nodes, st.Edges, commit, graph.Dir(home, root), time.Since(start).Seconds())
	return nil
}

// cmdGraphQuery is `fleet graph find|show`: the floorplan's query.mjs for
// the repo holding -C, or $GRAPHIFY_OUT outside one, recorded as a code-map
// read for the done gate (ADR-282). A graph behind the main checkout is
// said on stderr; stdout and the exit code stay the query's own.
func cmdGraphQuery(ctx context.Context, verb string, args []string) error {
	fs := flag.NewFlagSet("graph "+verb, flag.ContinueOnError)
	dir := fs.String("C", ".", "directory inside the repo")
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
		return fmt.Errorf("usage: fleet graph %s [-C dir] <words|file>", verb)
	}
	home := logx.Home()
	st, out, ok := graph.Find(home, *dir)
	if !ok {
		out = os.Getenv("GRAPHIFY_OUT")
	}
	if out == "" {
		fmt.Fprintln(os.Stderr, "fleet graph:", graph.ErrNoGraph)
		return exitCode(1)
	}
	res, err := graph.Query(ctx, home, out, verb, fs.Args())
	fmt.Print(string(res))
	if ok && prefs.GraphStaleNote() {
		fmt.Fprint(os.Stderr, graph.StaleNote(ctx, st, *dir, res))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fleet graph:", err)
		return exitCode(1)
	}
	return nil
}
