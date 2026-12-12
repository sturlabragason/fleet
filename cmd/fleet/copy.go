package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/deliver"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// Registered here, not in fleetCmds' literal, to keep that table's alignment.
func init() { fleetCmds["copy"] = cmdCopy }

const copyUsage = "usage: fleet copy [NAME] [--pane %N] [--print]"

// cmdCopy is `fleet copy` and Alt-y (ADR-329): the newest command agent or
// admiral NAME handed the user goes on the clipboard in one go. With no
// NAME it is the one in the pane --pane names (Alt-y passes the focused
// pane), else $TMUX_PANE. --pane reports in a tmux message, since a key
// binding has no terminal; --print only prints the command.
func cmdCopy(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("copy", flag.ContinueOnError)
	pane := fs.String("pane", "", "pane whose agent or admiral to read (Alt-y)")
	printOnly := fs.Bool("print", false, "print the command, do not copy it")
	if err := fs.Parse(reorderFlags(args)); err != nil || fs.NArg() > 1 {
		return errors.New(copyUsage)
	}
	cmd, name, err := copyLast(f, fs.Arg(0), cmp.Or(*pane, os.Getenv("TMUX_PANE")), *printOnly)
	switch quiet := *pane == "" || *printOnly; {
	case quiet && err != nil:
		return err
	case quiet:
		fmt.Println(cmd)
	case err != nil:
		display(f, "fleet copy: "+err.Error())
		return err
	default:
		display(f, "copied "+name+"'s command: "+firstLine(cmd, 60))
	}
	return nil
}

// copyLast finds the command of name, or of the agent or admiral in pane
// when name is empty, and copies it unless printOnly.
func copyLast(f *fleet.Fleet, name, pane string, printOnly bool) (cmd, who string, err error) {
	if name == "" {
		if name, err = paneOwner(f, pane); err != nil {
			return "", "", err
		}
	}
	if cmd, err = f.LastCommand(name); err != nil || printOnly {
		return cmd, name, err
	}
	e := deliverEnv()
	e.Who = name
	_, _, err = deliver.Deliver(e, deliver.Request{Src: "-", Stdin: strings.NewReader(cmd), Copy: true, As: "md", Title: "command from " + name})
	return cmd, name, err
}

// paneOwner is the agent or admiral running in tmux pane id.
func paneOwner(f *fleet.Fleet, id string) (string, error) {
	if id == "" {
		return "", errors.New("name an agent or admiral, or run it in a fleet pane")
	}
	ps, err := f.T.ListPanes("")
	if err != nil {
		return "", fmt.Errorf("list panes: %w", err)
	}
	for _, p := range ps {
		switch {
		case p.ID != id:
		case p.Agent != "":
			return p.Agent, nil
		case p.Role == "sup":
			return cmp.Or(p.Admiral, supervisor.Main), nil
		default:
			return "", fmt.Errorf("pane %s runs no agent or admiral", id)
		}
	}
	return "", fmt.Errorf("no pane %s", id)
}

// firstLine is s's first line, cut to n runes, with … when anything was cut.
func firstLine(s string, n int) string {
	l, rest, more := strings.Cut(s, "\n")
	if r := []rune(l); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	if more && rest != "" {
		return l + " …"
	}
	return l
}
