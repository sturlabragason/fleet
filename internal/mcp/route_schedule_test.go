package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/routes"
)

// fakeSystemd puts systemctl and systemd-analyze on PATH and the user unit
// dir in a temp dir. The calendar fires tomorrow at noon, or at 23:00 (quiet
// hours) for a spec with "23:00". It returns the unit dir and systemctl's log.
func fakeSystemd(t *testing.T) (units, ctlLog string) {
	t.Helper()
	bin, cfg := t.TempDir(), t.TempDir()
	ctlLog = filepath.Join(bin, "systemctl.log")
	at := func(h int) string {
		d := time.Now().AddDate(0, 0, 1)
		return time.Date(d.Year(), d.Month(), d.Day(), h, 0, 0, 0, time.Local).UTC().Format("Mon 2006-01-02 15:04:05 UTC")
	}
	scripts := map[string]string{
		"systemctl": "#!/bin/sh\necho \"$*\" >> " + ctlLog + "\n",
		"systemd-analyze": fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *23:00*) echo \"Next elapse: %s\";; *) echo \"Next elapse: %s\";; esac\n",
			at(23), at(12)),
	}
	for n, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", cfg)
	return filepath.Join(cfg, "systemd", "user"), ctlLog
}

// fleet_route set takes a schedule and writes its timer, as fleet schedule
// add does; "" clears it and removes the timer; rm of a scheduled route
// removes its timer too (ADR-211).
func TestRouteSetSchedule(t *testing.T) {
	f, s := spawnHome(t, "")
	units, ctlLog := fakeSystemd(t)
	timer := filepath.Join(units, "fleet-sched-dream.timer")
	set := func(fields map[string]any) (string, bool) {
		return callText(t, s, "fleet_route", map[string]any{"action": "set", "name": "dream", "fields": fields})
	}

	msg, isErr := set(map[string]any{"dir": f.Home, "schedule": "Mon 08:00"})
	if isErr || !strings.Contains(msg, "schedule (none) → Mon 08:00; next run ") || !strings.Contains(msg, "(timer fleet-sched-dream.timer)") {
		t.Fatalf("add: %q", msg)
	}
	if b, err := os.ReadFile(timer); err != nil || !strings.Contains(string(b), "OnCalendar=Mon 08:00\n") {
		t.Fatalf("timer after add: %q %v", b, err)
	}
	if r, _ := routes.Get(f.Home, "dream"); r.Schedule != "Mon 08:00" || r.Dir != f.Home {
		t.Fatalf("route after add: %+v", r)
	}

	if msg, isErr := set(map[string]any{"schedule": "Fri 09:00"}); isErr || !strings.Contains(msg, "schedule Mon 08:00 → Fri 09:00") {
		t.Fatalf("change: %q", msg)
	}
	if b, _ := os.ReadFile(timer); !strings.Contains(string(b), "OnCalendar=Fri 09:00\n") {
		t.Fatalf("timer after change:\n%s", b)
	}

	if msg, isErr := set(map[string]any{"effort": "light", "schedule": "Sun 23:00"}); !isErr || !strings.Contains(msg, "quiet hours") {
		t.Fatalf("quiet-hours calendar accepted: %q", msg)
	}
	if r, _ := routes.Get(f.Home, "dream"); r.Effort != "" || r.Schedule != "Fri 09:00" {
		t.Fatalf("refused set saved something: %+v", r)
	}
	if msg, isErr := set(map[string]any{"schedule": []any{"Mon 08:00"}}); !isErr {
		t.Fatalf("list schedule accepted: %q", msg)
	}

	if msg, isErr := set(map[string]any{"schedule": ""}); isErr || !strings.Contains(msg, "timer fleet-sched-dream.timer removed") {
		t.Fatalf("clear: %q", msg)
	}
	if _, err := os.Stat(timer); !os.IsNotExist(err) {
		t.Fatalf("timer still there after clear: %v", err)
	}
	if r, _ := routes.Get(f.Home, "dream"); r.Schedule != "" {
		t.Fatalf("schedule after clear: %q", r.Schedule)
	}

	if _, isErr := set(map[string]any{"schedule": "Mon 08:00"}); isErr {
		t.Fatal("re-add failed")
	}
	if msg, isErr := callText(t, s, "fleet_route", map[string]any{"action": "rm", "name": "dream"}); isErr || msg != "removed route dream" {
		t.Fatalf("rm: %q", msg)
	}
	if _, err := os.Stat(timer); !os.IsNotExist(err) {
		t.Fatalf("timer still there after rm: %v", err)
	}
	log, _ := os.ReadFile(ctlLog)
	for _, want := range []string{"--user enable fleet-sched-dream.timer", "--user restart fleet-sched-dream.timer", "--user disable --now fleet-sched-dream.timer"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("systemctl never ran %q:\n%s", want, log)
		}
	}
}
