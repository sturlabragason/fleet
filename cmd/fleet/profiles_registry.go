package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"

	"github.com/sturlabragason/fleet/internal/acpreg"
	"github.com/sturlabragason/fleet/internal/conf"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/tools"
)

// cmdProfilesRegistry lists the ACP registry's agents, or with add writes
// one as a tools.toml profile (ADR-255).
func cmdProfilesRegistry(f *fleet.Fleet, args []string) error {
	url := acpreg.URL
	if u := os.Getenv("FLEET_ACP_REGISTRY"); u != "" {
		url = u
	}
	look := func(c string) bool { _, err := exec.LookPath(c); return err == nil }
	reg := registryCmd{home: f.Home, profiles: f.Profiles, platform: acpreg.Platform(runtime.GOOS, runtime.GOARCH), look: look}
	r, err := acpreg.Fetch(context.Background(), url)
	if err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "add" {
		return reg.add(os.Stdout, r, args[1:])
	}
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return errors.New("usage: fleet profiles registry [--json] | add [--as NAME] <id>")
	}
	return reg.list(os.Stdout, r, asJSON)
}

// profileName is a section name conf reads back as written.
var profileName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type registryCmd struct {
	home     string
	profiles map[string]tools.Profile
	platform string
	look     func(string) bool
}

type registryRow struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Via         string `json:"via,omitempty"`     // npx, uvx or binary; "" = nothing for this platform
	Command     string `json:"command,omitempty"` // what must be on PATH
	Found       bool   `json:"found"`
}

func (c registryCmd) list(w io.Writer, r *acpreg.Registry, asJSON bool) error {
	rows := make([]registryRow, 0, len(r.Agents))
	for i := range r.Agents {
		a := &r.Agents[i]
		row := registryRow{ID: a.ID, Name: a.Name, Version: a.Version, Description: a.Description}
		if l, ok := a.Launch(c.platform); ok {
			row.Via, row.Command, row.Found = l.Via, l.Command, c.look(l.Command)
		}
		rows = append(rows, row)
	}
	if asJSON {
		return printJSON(w, rows)
	}
	for _, row := range rows {
		state := "not for " + c.platform
		switch {
		case row.Found:
			state = row.Via + ", " + row.Command + " found"
		case row.Via != "":
			state = row.Via + ", needs " + row.Command
		}
		fmt.Fprintf(w, "%-18s %-24s %s\n", row.ID, row.Name+" "+row.Version, state)
	}
	fmt.Fprintln(w, "\nadd one: fleet profiles registry add <id>")
	return nil
}

func (c registryCmd) add(w io.Writer, r *acpreg.Registry, args []string) error {
	fs := flag.NewFlagSet("profiles registry add", flag.ContinueOnError)
	as := fs.String("as", "", "profile name (default: the id without -acp)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: fleet profiles registry add [--as NAME] <id>")
	}
	id := fs.Arg(0)
	a := r.Find(id)
	if a == nil {
		return fmt.Errorf("no agent %q in the ACP registry (fleet profiles registry lists them)", id)
	}
	l, ok := a.Launch(c.platform)
	if !ok {
		return fmt.Errorf("%s has no build for %s in the ACP registry", id, c.platform)
	}
	name := *as
	if name == "" {
		name = strings.TrimSuffix(id, "-acp")
		if _, taken := c.profiles[name]; taken {
			name = id
		}
	}
	if !profileName.MatchString(name) {
		return fmt.Errorf("profile name %q: use letters, digits, - and _ (--as)", name)
	}
	if _, taken := c.profiles[name]; taken {
		return fmt.Errorf("profile %s exists; pick another name with --as", name)
	}
	path := tools.Path(c.home)
	if _, err := tools.Load(c.home); err != nil {
		return fmt.Errorf("fix it before adding a profile: %w", err)
	}
	block := a.Profile(name, l)
	doc, err := conf.Parse(block)
	if err != nil {
		return fmt.Errorf("%s: the registry entry gives no usable profile: %w", id, err)
	}
	if conf.Str(doc[name], "command") == "" {
		return fmt.Errorf("%s: the registry entry gives no command", id)
	}
	if err := appendFile(path, "\n"+block); err != nil {
		return err
	}
	fmt.Fprintf(w, "added [%s] to %s (%s %s via %s)\n", name, path, a.Name, a.Version, l.Via)
	if !c.look(l.Command) {
		fmt.Fprintf(w, "%s is not on PATH: %s; fleet never installs it\n", l.Command, l.Install)
	}
	fmt.Fprintf(w, "spawn one: fleet spawn <name> %s <dir>\n", name)
	return nil
}

func appendFile(path, s string) error {
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := fh.WriteString(s); err != nil {
		_ = fh.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := fh.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}
