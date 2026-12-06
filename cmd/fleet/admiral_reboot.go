package main

import (
	"fmt"
	"os"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// rebootLaunch is how fleet up starts admiral adm when its recorded session
// was running under an earlier boot: that session resumed with its profile's
// resume args, as a same-profile restart does (ADR-297, ADR-27). ok is false
// when it starts fresh as before: no such session, a profile that can't
// resume, or prof (an explicit `fleet up --profile`) naming another profile.
func rebootLaunch(f *fleet.Fleet, adm, prof string) (sl supLaunch, old supervisor.Session, ok bool) {
	old, ok = supervisor.LoadOf(f.Home, adm)
	if !ok || !old.FromEarlierBoot() || prof != "" && prof != old.Profile {
		return supLaunch{}, old, false
	}
	// After /clear the tool wrote a new session: resume that one (ADR-101).
	if !f.SyncACPAdmiralSession(adm) {
		if _, _, err := supervisor.FollowOf(f.Home, adm, f.Profiles); err != nil {
			logx.For("admiral").Warn("follow session", "admiral", adm, "err", err)
		}
	}
	if s, ok := supervisor.LoadOf(f.Home, adm); ok && s.SessionID != "" {
		old.SessionID = s.SessionID
	}
	if p, ok := f.Profiles[old.Profile]; !ok || len(p.Resume) == 0 {
		return supLaunch{}, old, false
	}
	sl, err := admiralLaunchOf(f, adm, old.Profile, old.SessionID, "")
	if err != nil {
		logx.For("admiral").Warn("resume after reboot: starting fresh", "admiral", adm, "err", err)
		return supLaunch{}, old, false
	}
	return sl, old, true
}

// settleRebootResume records admiral adm resumed in pane after a reboot. A
// resume that dies within the start window gets a fresh admiral of the same
// profile with a handoff, as a failed restart does.
func settleRebootResume(f *fleet.Fleet, adm, pane string, old supervisor.Session, sl supLaunch) {
	log := logx.For("admiral")
	if !paneDied(f, pane, startWait()) {
		ns := old
		ns.PaneID, ns.Driver = pane, sl.Driver
		if err := supervisor.SaveOf(f.Home, adm, ns); err != nil {
			log.Error("save admiral session", "admiral", adm, "err", err)
		}
		log.Info("admiral resumed after reboot", "admiral", adm, "session_id", old.SessionID, "pane", pane)
		return
	}
	fallback, _ := swapText(f, adm, old, old.Profile, old.Profile, resumeCommand(f.Profiles[old.Profile], f.Exe, old.SessionID), pane)
	if err := restoreAdmiralOf(f, adm, pane, old, old.Profile, false, fallback); err != nil {
		log.Error("admiral fresh start after failed resume", "admiral", adm, "err", err)
		fmt.Fprintf(os.Stderr, "fleet: admiral %s: could not resume %s or start fresh: %v\n", adm, shortID(old.SessionID), err)
		return
	}
	log.Warn("admiral could not resume after reboot; started fresh with a handoff", "admiral", adm, "session_id", old.SessionID)
}
