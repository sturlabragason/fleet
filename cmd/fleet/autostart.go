package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/schedule"
	"github.com/sturlabragason/fleet/internal/selfexe"
)

const autostartUsage = "usage: fleet autostart [install | rm]"

// cmdAutostart shows, installs or removes the opt-in systemd user unit that
// starts fleet after a reboot (ADR-297). fleet never installs it by itself.
func cmdAutostart(_ *fleet.Fleet, args []string) error {
	ctx := context.Background()
	exe, err := selfexe.Path()
	if err != nil {
		return fmt.Errorf("find the fleet binary: %w", err)
	}
	switch {
	case len(args) == 0:
		fmt.Print(schedule.AutostartText(exe, os.Getenv("FLEET_HOME")))
		fmt.Println("\n# fleet autostart install writes this as ~/.config/systemd/user/" + schedule.AutostartUnit + " and enables it.")
		return nil
	case len(args) == 1 && args[0] == "install":
		// Without lingering, the end of the last login stops the user
		// manager and every agent the unit started under it.
		if u, err := user.Current(); err != nil || !schedule.Lingering(u.Username) {
			return errors.New("fleet autostart needs lingering, or logging out would stop every agent it started: run loginctl enable-linger, then fleet autostart install")
		}
		u, err := schedule.InstallAutostart(ctx, exe, os.Getenv("FLEET_HOME"))
		if err != nil {
			return err
		}
		fmt.Printf("wrote and enabled %s: fleet starts at the next boot.\nUndo: fleet autostart rm\n", u)
		return nil
	case len(args) == 1 && args[0] == "rm":
		if err := schedule.UninstallAutostart(ctx); err != nil {
			return err
		}
		fmt.Println("removed " + schedule.AutostartUnit + "; the running fleet is left as it is")
		return nil
	}
	return errors.New(autostartUsage)
}
