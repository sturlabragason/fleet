package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/trix"
	"github.com/sturlabragason/fleet/internal/worktree"
)

const trixUsage = `usage: fleet trix [-C dir] [-n 3] [--json] <task words...>   best-matching tricks for a task
       fleet trix show <id> | ls [--tag T] [--json] | refresh | set <id> <field> <value>
       fleet trix add --proven "<report, commit or PR>" [--problem P] [--when W] [--when-not X] [--tags a,b] <name> <how>
       fleet trix page [-o file.html] [--publish]`

// trixPage is the artifact name the catalog page is published under.
const trixPage = "bag-o-trix"

// trixSubs are fleet trix's subcommands; any other first word is a query.
var trixSubs = map[string]func(ctx context.Context, home string, args []string) error{
	"show":    trixShow,
	"ls":      trixList,
	"refresh": trixRefresh,
	"set":     trixSet,
	"add":     trixAdd,
	"page":    trixPageCmd,
}

// cmdTrix is `fleet trix` (bag-o-trix, ADR-240).
func cmdTrix(f *fleet.Fleet, args []string) error {
	ctx := context.Background()
	if len(args) > 0 {
		if sub, ok := trixSubs[args[0]]; ok {
			return sub(ctx, f.Home, args[1:])
		}
	}
	fs := flag.NewFlagSet("trix", flag.ContinueOnError)
	dir := fs.String("C", ".", "the repo you work in; its stack (go.mod, *.tf, CI files) breaks ties")
	n := fs.Int("n", trix.DefaultN, "how many tricks")
	asJSON := fs.Bool("json", false, "print JSON")
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return errors.New(trixUsage)
	}
	c, err := openTrix(ctx, f.Home, false)
	if err != nil {
		return err
	}
	top, err := worktree.TopLevel(*dir)
	if err != nil {
		top = *dir
	}
	hits := c.Query(strings.Join(words, " "), trix.RepoTags(top), *n)
	if *asJSON {
		for i := range hits {
			hits[i].Text = ""
		}
		return printJSON(os.Stdout, hits)
	}
	fmt.Print(trix.Brief(hits))
	return nil
}

// openTrix loads the catalog, rebuilding it when a source changed. A failed
// rebuild with an old catalog on disk only warns.
func openTrix(ctx context.Context, home string, force bool) (trix.Catalog, error) {
	c, err := trix.OpenConfigured(ctx, home, force)
	if err != nil && len(c.Tricks) > 0 {
		fmt.Fprintln(os.Stderr, "fleet trix:", err)
		return c, nil
	}
	return c, err
}

func trixShow(ctx context.Context, home string, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: fleet trix show <id>")
	}
	c, err := openTrix(ctx, home, false)
	if err != nil {
		return err
	}
	t, ok := c.Find(args[0])
	if !ok {
		return fmt.Errorf("no trick %q: fleet trix ls lists the ids", args[0])
	}
	fmt.Print(trix.Show(t))
	return nil
}

func trixList(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("trix ls", flag.ContinueOnError)
	tag := fs.String("tag", "", "only tricks with this tag")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := openTrix(ctx, home, false)
	if err != nil {
		return err
	}
	var out []trix.Trick
	for _, t := range c.Tricks {
		if *tag == "" || trix.HasTag(t, *tag) {
			t.Text = ""
			out = append(out, t)
		}
	}
	if *asJSON {
		return printJSON(os.Stdout, out)
	}
	for _, t := range out {
		hidden := ""
		if t.Hidden {
			hidden = "  (hidden)"
		}
		fmt.Printf("%-40s %s%s\n", t.ID, t.Name, hidden)
	}
	return nil
}

func trixRefresh(ctx context.Context, home string, _ []string) error {
	c, err := openTrix(ctx, home, true)
	if err != nil {
		return err
	}
	fmt.Printf("%d tricks, built %s\n", len(c.Tricks), c.Built.Local().Format(time.DateTime))
	return nil
}

func trixSet(ctx context.Context, home string, args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: fleet trix set <id> <field> <value>  (fields: %s; an empty value clears)", strings.Join(trix.FieldNames, ", "))
	}
	c, err := openTrix(ctx, home, false)
	if err != nil {
		return err
	}
	if _, ok := c.Find(args[0]); !ok {
		return fmt.Errorf("no trick %q: fleet trix ls lists the ids", args[0])
	}
	if err := trix.Set(home, args[0], args[1], args[2]); err != nil {
		return err
	}
	_, err = openTrix(ctx, home, false) // curated.json is in the fingerprint: this rebuilds
	return err
}

// trixAdd records a trick an agent proved in its own work, so the next
// agent's query finds it.
func trixAdd(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("trix add", flag.ContinueOnError)
	var f trix.Fields
	fs.StringVar(&f.Proven, "proven", "", "where it worked: report, commit or PR (required)")
	fs.StringVar(&f.Problem, "problem", "", "the problem it solves")
	fs.StringVar(&f.When, "when", "", "when it fits")
	fs.StringVar(&f.WhenNot, "when-not", "", "when it does not")
	tags := fs.String("tags", "", "comma-separated tags (default: derived)")
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(words) != 2 {
		return errors.New(`usage: fleet trix add --proven "<where>" [--problem P] [--when W] [--when-not X] [--tags a,b] <name> <how>`)
	}
	f.Name, f.How = words[0], words[1]
	id, err := trix.Add(home, f, *tags)
	if err != nil {
		return err
	}
	if _, err := openTrix(ctx, home, false); err != nil {
		return err
	}
	fmt.Println("added", id)
	return nil
}

// trixPageCmd writes the catalog page, or publishes it as the private
// bag-o-trix artifact through the artifact companion.
func trixPageCmd(ctx context.Context, home string, args []string) error {
	fs := flag.NewFlagSet("trix page", flag.ContinueOnError)
	out := fs.String("o", "", "write the page to this file")
	publish := fs.Bool("publish", false, "publish it as the private "+trixPage+" artifact")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := openTrix(ctx, home, false)
	if err != nil {
		return err
	}
	b, err := trix.HTML(c)
	if err != nil {
		return err
	}
	if !*publish {
		if *out == "" {
			_, err = os.Stdout.Write(b)
			return err
		}
		return os.WriteFile(*out, b, 0o600)
	}
	t, err := companion.Find(pages.Spec)
	if err != nil {
		return fmt.Errorf("find artifact: %w", err)
	}
	dir, err := os.MkdirTemp("", "fleet-trix-")
	if err != nil {
		return fmt.Errorf("make temp dir: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "index.html"), b, 0o600); err != nil {
		return fmt.Errorf("write page: %w", err)
	}
	res, err := t.Run(ctx, companion.Opts{Timeout: 2 * time.Minute}, "publish", trixPage, dir)
	if err != nil {
		return fmt.Errorf("publish %s: %w", trixPage, err)
	}
	fmt.Print(string(res))
	return nil
}
