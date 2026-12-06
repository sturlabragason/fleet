package fleet

import (
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"
)

// lostOnReboot reports whether a paneless agent ended with the machine: its
// pane was last seen alive under another boot (ADR-297). An agent already
// gone before the reboot stays gone; one never stamped (an older fleet, or
// a system without a boot id) is gone as before.
func lostOnReboot(a *board.Agent, boot string) bool {
	return boot != "" && a.Boot != "" && a.Boot != boot && a.Status != string(status.Gone)
}

// tellLost tells each owner, once, which of its agents the reboot took and
// how to resume them (ADR-297). The user's interactive agents are named
// apart: they are the user's to resume.
func (f *Fleet) tellLost(as []*board.Agent) {
	by := map[string][]string{}
	var boxes []string
	for _, a := range as {
		box := mail.BoxOf(f.liveOwner(a.Owner()))
		if _, ok := by[box]; !ok {
			boxes = append(boxes, box)
		}
		n := a.Name
		if a.Interactive {
			n += " (interactive)"
		}
		by[box] = append(by[box], n)
	}
	for _, box := range boxes {
		ns := by[box]
		f.tellAdmiralBox(box, fmt.Sprintf("the machine restarted; %d agent(s) lost their process: %s. "+
			"fleet_park action=wake name=<agent> (fleet wake <agent>) resumes each on its session with its card, team and owner; "+
			"ask the user before waking an interactive one.", len(ns), strings.Join(ns, ", ")))
	}
}
