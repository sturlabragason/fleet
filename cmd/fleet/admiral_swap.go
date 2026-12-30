package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/proc"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tools"
)

// bootPasteTimeout overrides how long a swap waits before pasting the boot
// prompt into a profile without prompt_args; 0 = the profile's ready_timeout.
var bootPasteTimeout time.Duration

// handoffCap is supervisor's handoff cap: the swap handoff stays inside it.
var handoffCap = supervisor.HandoffCap

// swapTailLines is how much of the outgoing admiral's pane a swap keeps.
const swapTailLines = 40

// runSwap swaps and reports the result on stdout and the status line.
func runSwap(f *fleet.Fleet, name string) error { return runSwapOf(f, supervisor.Main, name) }

func runSwapOf(f *fleet.Fleet, adm, name string) error {
	if err := refuseExternal(f, adm, "swap the profile of"); err != nil {
		return err
	}
	if _, ok := f.Profiles[name]; !ok {
		oldName := runningAdmiralOf(f, adm, supervisor.CurrentOf(f.Home, f.T, mainTarget(), adm))
		err := fmt.Errorf("no profile %q; kept %s", name, oldName)
		f.T.Run("display-message", "-d", "8000", "-l", err.Error())
		return err
	}
	if pane, err := supervisor.FindPaneOf(f.T, mainTarget(), adm); err == nil && inPane(f, pane) {
		args := []string{"admiral", "profile"}
		if adm != supervisor.Main {
			args = append(args, "--name", adm)
		}
		args = append(args, name)
		return detachAdmiralCmd(f, args...)
	}
	msg, err := swapAdmiralOf(f, adm, name)
	if err != nil {
		f.T.Run("display-message", "-d", "8000", "-l", err.Error())
		return err
	}
	display(f, msg)
	fmt.Println(msg)
	return nil
}

// inPane reports whether this process is running inside pane on f.T's tmux
// server, by $TMUX_PANE or by process ancestry under #{pane_pid}. Respawning
// our own pane with respawn-pane -k would kill this process before it writes
// session.json, profile choice, and @fleet_admiral_profile.
func inPane(f *fleet.Fleet, pane string) bool {
	if pane == "" {
		return false
	}
	if os.Getenv("TMUX_PANE") == pane {
		if sock, _, _ := strings.Cut(os.Getenv("TMUX"), ","); sock != "" && sock == f.T.SocketPath() {
			return true
		}
	}
	out, err := f.T.Run("display-message", "-p", "-t", pane, "#{pane_pid}")
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	return err == nil && proc.DescendantOf(os.Getpid(), pid)
}

// detachAdmiralCmd runs a fleet subcommand outside the admiral pane via tmux
// run-shell -b, unsetting TMUX_PANE and preserving fleet env so respawning
// the pane cannot kill the command mid-flight.
func detachAdmiralCmd(f *fleet.Fleet, args ...string) error {
	parts := []string{"env", "-u", "TMUX_PANE"}
	if f.Home != "" {
		parts = append(parts, "FLEET_HOME="+tools.Quote(f.Home))
	}
	if f.T != nil && f.T.Socket != "" {
		parts = append(parts, "FLEET_SOCKET="+tools.Quote(f.T.Socket))
	}
	for _, k := range []string{"FLEET_CONFIG", "FLEET_ADMIRAL_START_WAIT", "FLEET_ADMIRAL_DIR", "FLEET_SUPERVISOR_DIR"} {
		if v := os.Getenv(k); v != "" {
			parts = append(parts, k+"="+tools.Quote(v))
		}
	}
	parts = append(parts, tools.Quote(f.Exe))
	for _, a := range args {
		parts = append(parts, tools.Quote(a))
	}
	_, err := f.T.Run("run-shell", "-b", tools.Silent(strings.Join(parts, " ")))
	return err
}

// swapAdmiralOf moves admiral adm to profile name (DESIGN §6.10): a resume
// restart for the same profile, else a handoff and a fresh session. If the
// new admiral dies within the start wait, the old one is restored and
// session.json and the last choice stay as they were.
func swapAdmiralOf(f *fleet.Fleet, adm, name string) (string, error) {
	log := logx.For("admiral")
	d := holdForDraft(f, adm)
	defer func() { restoreDraft(f, adm, d) }()
	unlock, err := supervisor.LockOf(f.Home, adm)
	if err != nil {
		return "", err
	}
	defer unlock()
	pane, err := supervisor.FindPaneOf(f.T, mainTarget(), adm)
	if err != nil {
		return "", err
	}
	// After /clear the tool writes a new session: resume that one (ADR-101).
	// An ACP admiral's host transcript names it instead (ADR-227).
	if !f.SyncACPAdmiralSession(adm) {
		f.FollowAdmiralSession(adm)
	}
	old := supervisor.CurrentOf(f.Home, f.T, mainTarget(), adm)
	oldName := runningAdmiralOf(f, adm, old)
	np, ok := f.Profiles[name]
	if !ok {
		return "", fmt.Errorf("no profile %q; kept %s", name, oldName)
	}
	if name == oldName && len(np.Resume) > 0 && old.SessionID != "" {
		sl, err := admiralLaunchOf(f, adm, name, old.SessionID, "")
		if err != nil {
			return "", err
		}
		// Written only if the resume fails and a fresh admiral takes over.
		fallback, _ := swapText(f, adm, old, oldName, name, resumeCommand(np, f.Exe, old.SessionID), pane)
		if err := startAdmiralOf(f, adm, pane, sl, old, oldName, false, fallback); err != nil {
			return "", err
		}
		ns := old
		ns.PaneID, ns.Profile, ns.Driver = pane, name, sl.Driver
		if ns.Generation == 0 {
			ns.Generation = 1
		}
		if ns.Started.IsZero() {
			ns.Started = time.Now()
		}
		if err := supervisor.SaveOf(f.Home, adm, ns); err != nil {
			return "", err
		}
		saveChoiceOf(f, adm, name)
		if m := resumeNote(withUnanswered(f, adm, old.SessionID, d)); m != "" {
			pasteBoot(f, pane, supLaunch{Profile: name, Paste: m})
			d.Carried = d.Sent
		}
		log.Info("restart", "profile", name, "session_id", old.SessionID, "pane", pane)
		return fmt.Sprintf("admiral restarted on %s (resumed %s)", name, shortID(old.SessionID)), nil
	}
	text, kept := swapText(f, adm, old, oldName, name, resumeCommand(f.Profiles[oldName], f.Exe, old.SessionID), pane)
	if err := supervisor.WriteHandoffOf(f.Home, adm, text); err != nil {
		return "", err
	}
	d = withUnanswered(f, adm, old.SessionID, d)
	saveLastWords(f, adm, old.SessionID, d)
	sl, err := admiralLaunchOf(f, adm, name, "", bootPrompt(d))
	if err != nil {
		return "", err
	}
	if err := startAdmiralOf(f, adm, pane, sl, old, oldName, true, ""); err != nil {
		return "", err
	}
	gen := max(old.Generation+1, 2)
	ns := supervisor.Session{SessionID: sl.ID, Profile: name, PaneID: pane, Started: time.Now(), Dir: sl.Dir, Generation: gen, Previous: old.SessionID, Driver: sl.Driver}
	if err := supervisor.SaveOf(f.Home, adm, ns); err != nil {
		return "", err
	}
	saveChoiceOf(f, adm, name)
	pasteBoot(f, pane, sl)
	d.Carried = d.Sent
	log.Info("swap", "from", oldName, "to", name, "generation", gen, "session_id", sl.ID, "previous", old.SessionID, "kept_handoff", kept)
	return fmt.Sprintf("%s → %s · gen %d (handoff written)", admiralLabel(adm), name, gen), nil
}

// swapPrefix starts every automatic swap handoff.
const swapPrefix = "Admiral profile swap at"

// keptHandoffOf returns the handoff the old admiral adm wrote during its run, if
// any. An automatic swap handoff (a failed earlier swap) is not kept: the pane
// tail is fresher.
func keptHandoffOf(f *fleet.Fleet, adm string, old supervisor.Session) string {
	h, at, ok := supervisor.ReadHandoffOf(f.Home, adm)
	if !ok || old.Started.IsZero() || at.Before(old.Started) || strings.HasPrefix(h, swapPrefix) {
		return ""
	}
	return h
}

// swapText is the handoff for a swap away from old: the one the old admiral
// wrote (kept), else the budgeted handoff from its transcript (ADR-256), else
// the tail of its pane.
func swapText(f *fleet.Fleet, adm string, old supervisor.Session, from, to, resume, pane string) (text string, kept bool) {
	now := time.Now()
	if h := keptHandoffOf(f, adm, old); h != "" {
		return swapHandoff(from, to, old.SessionID, resume, h, "", now), true
	}
	if h := transcriptHandoff(f, old.SessionID, swapHead(from, to, old.SessionID, resume, now)); h != "" {
		return h, false
	}
	return swapHandoff(from, to, old.SessionID, resume, "", capturedTail(f, pane), now), false
}

// capturedTail is the last swapTailLines lines of the admiral pane.
func capturedTail(f *fleet.Fleet, pane string) string {
	out, _ := f.T.Capture(pane, swapTailLines)
	return paneTail(out, swapTailLines)
}

// startAdmiralOf respawns admiral adm's pane with sl and waits out the start
// window. If the new admiral dies, the old one is restored (restoreAdmiralOf)
// and an error returned. resumeOK says a resume of the old session may be
// tried; it is false when sl itself was that resume. fallback, if set, is
// written as the handoff before a fresh old-profile admiral starts.
func startAdmiralOf(f *fleet.Fleet, adm, pane string, sl supLaunch, old supervisor.Session, oldName string, resumeOK bool, fallback string) error {
	if err := respawnAdmiral(f, adm, pane, sl); err != nil {
		return err
	}
	setAdmiralPaneOptsOf(f, adm, pane, sl.Profile)
	display(f, "admiral → "+sl.Profile+": starting…")
	if !paneDied(f, pane, startWait()) {
		return nil
	}
	err := fmt.Errorf("admiral profile %s failed to start; kept %s", sl.Profile, oldName)
	if !resumeOK {
		err = fmt.Errorf("admiral %s could not resume %s; started a fresh %s admiral", sl.Profile, shortID(old.SessionID), oldName)
	}
	logx.For("admiral").Error("start failed; restoring", "profile", sl.Profile, "old", oldName, "old_session", old.SessionID)
	if rerr := restoreAdmiralOf(f, adm, pane, old, oldName, resumeOK, fallback); rerr != nil {
		logx.For("admiral").Error("restore failed", "err", rerr)
		return fmt.Errorf("%w (restore failed: %w)", err, rerr)
	}
	return err
}

// restoreAdmiralOf brings back the old admiral: first a resume of its session
// when allowed and the profile can, and if that dies too (or was not
// possible) a fresh old-profile admiral with the boot prompt, saved in
// session.json as a new generation. The persisted choice is left alone.
func restoreAdmiralOf(f *fleet.Fleet, adm, pane string, old supervisor.Session, oldName string, resumeOK bool, fallback string) error {
	log := logx.For("admiral")
	p, ok := f.Profiles[oldName]
	if !ok {
		return fmt.Errorf("no profile %q", oldName)
	}
	if resumeOK && len(p.Resume) > 0 && old.SessionID != "" {
		sl, err := admiralLaunchOf(f, adm, oldName, old.SessionID, "")
		if err != nil {
			return err
		}
		if err := respawnAdmiral(f, adm, pane, sl); err != nil {
			return err
		}
		setAdmiralPaneOptsOf(f, adm, pane, oldName)
		if !paneDied(f, pane, startWait()) {
			if old.Driver != sl.Driver {
				ns := old
				ns.Driver = sl.Driver
				return supervisor.SaveOf(f.Home, adm, ns)
			}
			return nil
		}
		log.Error("resume restore died; starting fresh", "profile", oldName, "session_id", old.SessionID)
	}
	if fallback != "" {
		if err := supervisor.WriteHandoffOf(f.Home, adm, fallback); err != nil {
			log.Warn("write fallback handoff", "err", err)
		}
	}
	sl, err := admiralLaunchOf(f, adm, oldName, "", supervisor.BootPrompt)
	if err != nil {
		return err
	}
	if err := respawnAdmiral(f, adm, pane, sl); err != nil {
		return err
	}
	setAdmiralPaneOptsOf(f, adm, pane, oldName)
	gen := max(old.Generation+1, 2)
	ns := supervisor.Session{SessionID: sl.ID, Profile: oldName, PaneID: pane, Started: time.Now(), Dir: sl.Dir, Generation: gen, Previous: old.SessionID, Driver: sl.Driver}
	if err := supervisor.SaveOf(f.Home, adm, ns); err != nil {
		return err
	}
	pasteBoot(f, pane, sl)
	if paneDied(f, pane, startWait()) {
		return fmt.Errorf("fresh %s admiral died too", oldName)
	}
	log.Info("restored fresh", "profile", oldName, "session_id", sl.ID, "generation", gen)
	return nil
}

// respawnAdmiral replaces the admiral pane's process with sl. An admiral
// host from an ACP start is stopped first, as for an agent, so it closes its
// session and frees the socket the new host needs (ADR-227).
func respawnAdmiral(f *fleet.Fleet, adm, pane string, sl supLaunch) error {
	f.StopAdmiralHost(adm)
	a := []string{"respawn-pane", "-k", "-c", sl.Dir}
	for _, e := range sl.Env {
		a = append(a, "-e", e)
	}
	_, err := f.T.Run(append(a, "-t", pane, sl.Cmd)...)
	return err
}

// setAdmiralPaneOptsOf tags the admiral pane and clears the old context
// meter. It also tags a non-main admiral's pane (@fleet_admiral)
// and sets the name and colour its border shows once there are several.
func setAdmiralPaneOptsOf(f *fleet.Fleet, adm, pane, prof string) {
	f.T.SetPaneOption(pane, "@role", "sup")
	if adm != supervisor.Main {
		f.T.SetPaneOption(pane, "@fleet_admiral", adm)
	}
	f.T.SetPaneOption(pane, "@fleet_admiral_name", adm)
	f.T.SetPaneOption(pane, "@fleet_admiral_color", theme.AdmiralColor(supervisor.Slot(f.Home, adm)))
	f.T.SetPaneOption(pane, "remain-on-exit", "on")
	if prof != "" {
		f.T.SetPaneOption(pane, "@fleet_admiral_profile", prof)
	}
	for _, o := range []string{"@fleet_ctx", "@fleet_ctx_color", "@fleet_exit_told"} {
		f.T.UnsetPaneOption(pane, o)
	}
}

// pasteBoot pastes the boot prompt when the profile could not take it in argv.
func pasteBoot(f *fleet.Fleet, pane string, sl supLaunch) {
	if sl.Paste == "" {
		return
	}
	p := f.Profiles[sl.Profile]
	wait := bootPasteTimeout
	if wait == 0 {
		wait = f.Prefs.For(sl.Profile).ReadyTimeout
	}
	f.PastePrompt(pane, p, sl.Paste, wait)
}

// startWait is how long a new admiral must stay alive: 5 s, or
// FLEET_ADMIRAL_START_WAIT (a Go duration such as "300ms").
func startWait() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("FLEET_ADMIRAL_START_WAIT")); err == nil && d >= 0 {
		return d
	}
	return 5 * time.Second
}

// paneDied polls #{pane_dead} until wait has passed.
func paneDied(f *fleet.Fleet, pane string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		out, err := f.T.Run("display-message", "-p", "-t", pane, "#{pane_dead}")
		if err != nil || out == "1" {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// paneTail is the last n lines of a capture, trailing blank lines dropped.
func paneTail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// resumeCommand is the shell command that reopens session id under p
// ("" when p can't resume or there is no id).
func resumeCommand(p tools.Profile, exe, id string) string {
	if len(p.Resume) == 0 || id == "" {
		return ""
	}
	argv, _ := p.Argv(tools.Vars{Fleet: exe, Name: "admiral", ID: id}, tools.Launch{Resume: true})
	var parts []string
	keys := make([]string, 0, len(p.Env))
	for k := range p.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts = append(parts, k+"="+tools.Quote(p.Env[k]))
	}
	for _, a := range argv {
		parts = append(parts, tools.Quote(a))
	}
	return strings.Join(parts, " ")
}

// swapHandoff is the automatic handoff for a profile swap: a header line,
// then the handoff the old admiral wrote (kept) or the tail of its pane,
// cut so the whole stays inside the handoff cap.
func swapHandoff(from, to, prevID, resume, kept, tail string, now time.Time) string {
	head := swapHead(from, to, prevID, resume, now)
	body, fromTail := kept, false
	if body == "" && tail != "" {
		body, fromTail = "Last lines of the previous admiral's pane:\n"+tail, true
	}
	if body == "" {
		return head
	}
	limit := max(handoffCap()-len(head)-3, 0) // "\n\n" and WriteHandoff's final "\n"
	if len(body) > limit {
		if fromTail {
			i := len(body) - limit
			for i < len(body) && !utf8.RuneStart(body[i]) {
				i++
			}
			body = body[i:]
		} else {
			i := limit
			for i > 0 && !utf8.RuneStart(body[i]) {
				i--
			}
			body = body[:i]
		}
	}
	return head + "\n\n" + body
}

// swapHead is the first line of every automatic swap handoff.
func swapHead(from, to, prevID, resume string, now time.Time) string {
	if prevID == "" {
		prevID = "unknown"
	}
	if resume == "" {
		resume = "n/a"
	}
	return fmt.Sprintf(swapPrefix+" %s: %s → %s. Previous session: %s (resume: %s).",
		now.Format("2006-01-02 15:04"), from, to, prevID, resume)
}

func shortID(id string) string {
	if len(id) > 7 {
		return id[:7]
	}
	if id == "" {
		return "?"
	}
	return id
}

// upSwap: `fleet up --admiral-profile NAME` while fleet runs under another
// profile swaps the admiral before attaching. Same profile: just remember it.
func upSwap(f *fleet.Fleet, name string) {
	if runningAdmiral(f, supervisor.Current(f.Home, f.T, mainTarget())) == name {
		saveChoice(f, name)
		return
	}
	if err := runSwap(f, name); err != nil {
		fmt.Fprintln(os.Stderr, "fleet:", err)
	}
}
