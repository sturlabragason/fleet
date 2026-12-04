package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/deliver"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/recall"
)

// fleet deliver (docs/design/threads-peer-deliver.md "Deliver"): one command any agent in any
// session runs to put a result on the clipboard or open it, with a record.

const deliverUsageLines = `  fleet deliver [--copy|--open] [--as teams|outlook|html|plain|md] [--title T] [--quiet] <file|URL|->
                                            hand a result to the user: text (.md, .txt, stdin) is copied,
                                            markdown as rich text for Teams/Outlook; anything else is opened
                                            (a local .html from ~/Downloads, where a sandboxed browser reads)
  fleet deliver --last [N] | --ls [-n N]    redo the last (or Nth-last) delivery; list recent deliveries
`

const deliverHelp = "usage: fleet deliver [--copy|--open] [--as teams|outlook|html|plain|md] [--title T] [--quiet] <file|URL|->\n" +
	"       fleet deliver --last [N]\n       fleet deliver --ls [-n N]"

func cmdDeliver(args []string) error {
	e := deliverEnv()
	if len(args) > 0 {
		switch strings.TrimLeft(args[0], "-") {
		case "last":
			n := 1
			if len(args) > 2 {
				return errors.New(deliverHelp)
			}
			if len(args) == 2 {
				var err error
				if n, err = strconv.Atoi(args[1]); err != nil || n < 1 {
					return fmt.Errorf("--last takes a number from 1 (the newest): %q", args[1])
				}
			}
			_, line, err := deliver.Redo(e, n)
			if err != nil {
				return err
			}
			fmt.Fprintln(cliStdout, line)
			return nil
		case "ls":
			fs := flag.NewFlagSet("deliver --ls", flag.ContinueOnError)
			n := fs.Int("n", 10, "how many")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			return deliverList(e.Home, *n)
		case "help", "h":
			fmt.Fprint(cliStdout, deliverUsageLines)
			return nil
		}
	}
	fs := flag.NewFlagSet("deliver", flag.ContinueOnError)
	cp := fs.Bool("copy", false, "put the text on the clipboard")
	op := fs.Bool("open", false, "open the file or URL")
	as := fs.String("as", "", "teams, outlook, html, plain or md")
	title := fs.String("title", "", "name to show and log")
	quiet := fs.Bool("quiet", false, "print nothing on success")
	// Flags may come after the file too.
	var pos []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		if rest = fs.Args()[1:]; len(rest) == 0 {
			break
		}
	}
	if len(pos) != 1 {
		return errors.New(deliverHelp)
	}
	_, line, err := deliver.Deliver(e, deliver.Request{Src: pos[0], Stdin: cliStdin, Copy: *cp, Open: *op, As: *as, Title: *title})
	if err != nil {
		return err
	}
	if !*quiet {
		fmt.Fprintln(cliStdout, line)
	}
	return nil
}

// deliverEnv reads [ext.deliver] (html_dir, copy_as) and picks the real
// clipboard and opener; FLEET_DELIVER_CLIP and FLEET_DELIVER_OPEN replace
// them (tests, or a user's own tool), called as <cmd> <mime> and <cmd> <target>.
func deliverEnv() deliver.Env {
	p, _ := prefs.Load()
	x := p.Ext("deliver")
	dir := x.Value("html_dir")
	if dir == "" {
		h, _ := os.UserHomeDir()
		dir = filepath.Join(h, "Downloads")
	}
	as, err := deliver.ParseFormat(x.Values["copy_as"])
	if err != nil {
		as = deliver.Teams
	}
	who := os.Getenv("FLEET_AGENT")
	if who == "" {
		wd, _ := os.Getwd()
		who = filepath.Base(wd)
	}
	return deliver.Env{Home: logx.Home(), HTMLDir: dir, CopyAs: as, Who: who, Copy: deliverCopy, Open: deliverOpen}
}

// clipArgv is the clipboard command for mime, picked the way tmux's copy
// pipe picks it (copyCommand, ADR-28). wl-copy and xclip offer one type per
// call, so a rich copy offers text/html only (docs/design/threads-peer-deliver.md "Deliver").
func clipArgv(mime string) ([]string, error) {
	if c := os.Getenv("FLEET_DELIVER_CLIP"); c != "" {
		return []string{c, mime}, nil
	}
	rich := mime == "text/html"
	switch c := copyCommand(os.Getenv, exec.LookPath, runtime.GOOS); {
	case c == "":
		return nil, errors.New("no clipboard tool found: install wl-clipboard (Wayland) or xclip (X11)")
	case c == "wl-copy" && rich:
		return []string{"wl-copy", "--type", mime}, nil
	case strings.HasPrefix(c, "xclip") && rich:
		return []string{"xclip", "-selection", "clipboard", "-t", mime, "-in"}, nil
	case rich:
		return nil, deliver.ErrNoRich
	default:
		return strings.Fields(c), nil
	}
}

// deliverCopy runs the clipboard tool with argv, never a shell. wl-copy
// forks a server that keeps the selection, so stdout is not captured: a
// pipe it inherited would hold Run open until the next copy.
func deliverCopy(data []byte, mime string) error {
	argv, err := clipArgv(mime)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stderr = bytes.NewReader(data), os.Stderr
	if err := cmd.Run(); err != nil {
		if argv[0] == "wl-copy" && isGNOME(os.Getenv("XDG_CURRENT_DESKTOP")) {
			// Mutter has no data-control protocol: wl-copy waits for a focus it
			// may never get. xclip through Xwayland needs none (ADR-28).
			return fmt.Errorf("wl-copy: %w (on GNOME it needs window focus; install xclip, which fleet then uses)", err)
		}
		return fmt.Errorf("%s: %w", filepath.Base(argv[0]), err)
	}
	return nil
}

// deliverOpen runs xdg-open (open on macOS) with the target as one argv
// entry. A non-zero exit is an error. An opener still running after 10 s is
// taken to have started the viewer in the foreground and is left to it.
func deliverOpen(target string) error {
	bin := os.Getenv("FLEET_DELIVER_OPEN")
	if bin == "" {
		bin = "xdg-open"
		if runtime.GOOS == "darwin" {
			bin = "open"
		}
	}
	cmd := exec.Command(bin, target) //nolint:noctx // the viewer may outlive this command on purpose
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(bin), err)
		}
		return nil
	case <-time.After(10 * time.Second):
		return nil
	}
}

// deliverList is fleet deliver --ls: newest first, numbered for --last.
func deliverList(home string, n int) error {
	rs, err := deliver.List(home)
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		fmt.Fprintln(cliStdout, "no deliveries yet")
		return nil
	}
	for i := 1; i <= len(rs) && i <= n; i++ {
		r := rs[len(rs)-i]
		fmt.Fprintf(cliStdout, "%3d  %s  %-14s %-10s %-8s %s\n", i, r.T.Local().Format("2006-01-02 15:04"), clipName(r.Who, 14), r.Action, r.As, r.Src)
	}
	return nil
}

func clipName(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// deliverDay is fleet day's "## Delivered": what was handed over since the
// digest's start, newest first, at most 10, each with its --last number.
func deliverDay(_ context.Context, o recall.DayOpts) string {
	rs, err := deliver.List(o.Home)
	if err != nil || len(rs) == 0 {
		return ""
	}
	var b strings.Builder
	shown := 0
	for i := 1; i <= len(rs) && shown < 10; i++ {
		r := rs[len(rs)-i]
		if r.T.Before(o.Since) || (!o.Now.IsZero() && r.T.After(o.Now)) {
			continue
		}
		if shown == 0 {
			b.WriteString("## Delivered\n")
		}
		how := r.Action
		if r.As != "" {
			how += " as " + r.As
		}
		fmt.Fprintf(&b, "- %s %s: %s, %s · fleet deliver --last %d\n", r.T.Local().Format("01-02 15:04"), r.Who, r.Name, how, i)
		shown++
	}
	return b.String()
}

func init() {
	register(extension{
		Name:     "deliver",
		Commands: map[string]func([]string) error{"deliver": cmdDeliver},
		Usage: func(u string) string {
			return insertBefore(u, "  fleet day [--since", deliverUsageLines)
		},
	})
	recall.Register(recall.Extension{Name: "deliver", Day: deliverDay})
}
