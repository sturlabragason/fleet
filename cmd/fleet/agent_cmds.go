package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/tools"
)

func cmdInfo(f *fleet.Fleet, rest []string) error {
	asJSON := len(rest) > 0 && rest[0] == "--json"
	if asJSON {
		rest = rest[1:]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet info [--json] <name>")
	}
	out, err := f.Info(rest[0])
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(os.Stdout, infoFields(out))
	}
	fmt.Println(out)
	return nil
}

// infoKey matches the start of one fleet info field; any other line (the
// queue's indented items) continues the field before it.
var infoKey = regexp.MustCompile(`^[a-z][a-z0-9 _-]*:`)

// infoFields turns fleet info's "key: value" lines into an object, the key
// in snake case ("git ahead of main" -> git_ahead_of_main).
func infoFields(out string) map[string]string {
	m := map[string]string{}
	last := ""
	for line := range strings.SplitSeq(out, "\n") {
		if !infoKey.MatchString(line) {
			if last != "" {
				m[last] += "\n" + line
			}
			continue
		}
		k, v, _ := strings.Cut(line, ":")
		last = strings.ReplaceAll(k, " ", "_")
		m[last] = strings.TrimSpace(v)
	}
	return m
}

func cmdSend(f *fleet.Fleet, rest []string) error {
	flags := map[string]bool{}
	for len(rest) > 0 && slices.Contains([]string{"--force", "--resume", "--now", "--queue"}, rest[0]) {
		flags[rest[0]] = true
		rest = rest[1:]
	}
	force, resume, now, queue := flags["--force"], flags["--resume"], flags["--now"], flags["--queue"]
	if now && len(rest) == 1 && !queue { // flush the held prompts only
		return f.SendNow(rest[0], "")
	}
	if len(rest) < 2 || (now && queue) {
		return fmt.Errorf("%s", sendUsage)
	}
	text := strings.Join(rest[1:], " ")
	if err := f.ClosedError(rest[0], "use fleet send --resume"); err != nil {
		if !resume {
			return err
		}
		_, held, err := f.Resume(rest[0], text)
		if err != nil {
			return err
		}
		if held {
			fmt.Println("resumed " + rest[0] + ": " + fleet.HeldNote(rest[0]))
		}
		return nil
	}
	if r, code := f.SendBlock(rest[0], true); r != "" && !force {
		f.Intervene(rest[0], board.KindSendRefused, code)
		return fmt.Errorf("not sent: %s; fleet send --force types it anyway", r)
	}
	d, err := f.Deliver(rest[0], text, now, queue)
	if err != nil || now {
		return err
	}
	fmt.Println(fleet.DeliveryNote(rest[0], d))
	return nil
}

const sendUsage = `usage: fleet send [--force] [--resume] [--now|--queue] <name> "text"`

func cmdClose(f *fleet.Fleet, rest []string) error {
	squad := false
	if n := len(rest); n > 0 && rest[n-1] == "--squad" {
		squad, rest = true, rest[:n-1]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet close <name> [--squad]")
	}
	if squad {
		bad := 0
		for _, r := range f.SquadCloseAll(rest[0]) {
			if r.OK {
				n := ""
				if r.Note != "" {
					n = ". " + r.Note
				}
				fmt.Println("closed " + r.Agent + n)
				continue
			}
			bad++
			fmt.Fprintln(os.Stderr, r.Agent+": "+r.Note)
		}
		if bad > 0 {
			return fmt.Errorf("%d squad agent(s) not closed", bad)
		}
	} else if note := fleet.SquadNote(rest[0], f.Squad(rest[0])); note != "" {
		fmt.Println(note)
	}
	return f.Close(rest[0])
}

func cmdPark(f *fleet.Fleet, rest []string) error {
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet park <name>")
	}
	if err := f.Park(rest[0], ""); err != nil {
		return err
	}
	fmt.Printf("parked %s · fleet wake %s resumes it\n", rest[0], rest[0])
	return nil
}

func cmdWake(f *fleet.Fleet, rest []string) error {
	force := false
	if n := len(rest); n > 0 && rest[n-1] == "--force" {
		force, rest = true, rest[:n-1]
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: fleet wake <name> [--force]")
	}
	ag, err := f.Wake(rest[0], force)
	if err != nil {
		return err
	}
	if ag.Status == string(status.Queued) {
		fmt.Printf("queued %s again from its goal: it had no session to resume\n", ag.Name)
		return nil
	}
	fmt.Printf("woke %s (%s) session %s in %s pane %s\n", ag.Name, ag.Profile, ag.SessionID, ag.Dir, ag.PaneID)
	return nil
}

func cmdProfiles(f *fleet.Fleet, args []string) error {
	if len(args) > 0 && args[0] == "registry" {
		return cmdProfilesRegistry(f, args[1:])
	}
	for _, n := range tools.Names(f.Profiles) {
		p := f.Profiles[n]
		argv, _ := p.Argv(tools.Vars{Fleet: "fleet", Name: "<name>", ID: "<id>", PeerMCP: "<peer-mcp>", PeerMCPClaude: "<peer-mcp>"}, tools.Launch{})
		fmt.Printf("%-16s %s  (patterns=%s can=%s)\n", n, strings.Join(argv, " "), p.Patterns, strings.Join(p.Caps(), ","))
	}
	fmt.Printf("\nprofiles: built-in + %s + [profile.*] in %s\n", tools.Path(f.Home), prefs.Path())
	return nil
}
