package schedule

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// AutostartUnit is the user service that starts fleet at login, or at boot
// with lingering on (ADR-297).
const AutostartUnit = "fleet.service"

// AutostartText is the fleet.service unit: `fleet up --no-attach` once, in a
// login shell (the user's PATH and keys). The tmux server it starts outlives
// the command in the unit's cgroup; systemd can't pick it as a main PID, so
// Restart only retries a failed start, and KillMode=process leaves fleet
// running when the unit is stopped.
func AutostartText(exe, fleetHome string) string {
	env := ""
	if fleetHome != "" {
		env = `Environment="FLEET_HOME=` + unitEsc(fleetHome) + "\"\n"
	}
	return fmt.Sprintf(`# Written by fleet autostart install (ADR-297); fleet autostart rm removes it.
[Unit]
Description=fleet: the admirals and agents, back after a reboot

[Service]
Type=oneshot
RemainAfterExit=yes
%[2]sExecStart=/bin/bash -lc 'exec "$$0" up --no-attach' "%[1]s"
Restart=on-failure
RestartSec=10s
KillMode=process
TimeoutStartSec=2min

[Install]
WantedBy=default.target
`, unitEsc(exe), env)
}

// Lingering reports whether systemd keeps user's manager running without a
// login (loginctl enable-linger). Without it the manager, and every agent
// fleet.service started under it, is stopped when the last session ends.
func Lingering(user string) bool {
	_, err := os.Stat(filepath.Join("/var/lib/systemd/linger", user))
	return err == nil
}

// InstallAutostart writes fleet.service and enables it for the next boot. It
// does not start it: a running fleet is already up.
func InstallAutostart(ctx context.Context, exe, fleetHome string) (string, error) {
	dir := UnitDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("unit dir: %w", err)
	}
	u := filepath.Join(dir, AutostartUnit)
	if err := os.WriteFile(u, []byte(AutostartText(exe, fleetHome)), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", AutostartUnit, err)
	}
	if err := systemctl(ctx, "daemon-reload"); err != nil {
		return "", err
	}
	return u, systemctl(ctx, "enable", AutostartUnit)
}

// UninstallAutostart disables fleet.service and removes it; a unit already
// gone is not an error. The running fleet is left alone.
func UninstallAutostart(ctx context.Context) error {
	u := filepath.Join(UnitDir(), AutostartUnit)
	if _, err := os.Stat(u); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := systemctl(ctx, "disable", AutostartUnit); err != nil {
		return err
	}
	if err := os.Remove(u); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", AutostartUnit, err)
	}
	return systemctl(ctx, "daemon-reload")
}
