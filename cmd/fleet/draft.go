package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// Replacing an admiral's pane (reset, handoff, profile swap) kills whatever
// the user had typed but not submitted there (ADR-140), a message the user
// submitted while the restart was held (ADR-178), and the old admiral's
// turn (ADR-231). holdForDraft defers the replacement while the input box
// holds text or the admiral is mid-turn; withUnanswered and bootPrompt hand
// the old session's unanswered messages and last steps to the new admiral;
// restoreDraft saves the text and puts unsent text back in the new
// admiral's box.
var (
	draftWait        = 2 * time.Minute        // how long a restart waits for the user and the old admiral's turn
	draftPoll        = 250 * time.Millisecond // how often it looks; short, so little of a sent message's end is missed
	draftSettle      = 3 * time.Second        // how long an emptied box may take to show the admiral busy, and an ended turn must stay ended
	draftRestoreWait = 30 * time.Second       // how long the new admiral's box may take to show
)

// draft is what a restart must not lose: the user's text in the admiral's
// input box, and the old session's unanswered messages and last steps.
type draft struct {
	Text    string // the last text seen ("" = the box was empty from the start)
	Pending bool   // still in the box at the deadline
	Sent    bool   // submitted to the old admiral during the hold
	Carried bool   // the restarted admiral was given the sent message
	Busy    bool   // the old admiral was still mid-turn when the hold ended
	// Copies are screen copies of the messages submitted during the hold,
	// oldest first; withUnanswered drops those the transcript has in full.
	// Users is how many user messages the transcript held when the hold
	// began (-1 = unknown): only later ones can be a copy's original.
	Copies []screenCopy
	Users  int
	// Unanswered are messages the user had already submitted that the old
	// session never saw, e.g. one queued while the admiral was calling
	// fleet_handoff (ADR-196). Steps are its last messages and tool calls
	// (ADR-231). UnansweredFile holds the carry-over when it is too long
	// for the launch command.
	Unanswered     []string
	Steps          []sessions.Step
	UnansweredFile string
}

// screenCopy is a message read off the admiral's input box as it emptied.
type screenCopy struct {
	Text   string
	Unsure bool // the box emptied while the admiral was working: sent (queued) or cleared
}

// maxUnanswered is how many messages a boot prompt carries, maxSteps how
// many of the old admiral's last steps; maxInline is the most the carry-over
// may add to the launch command, which tmux refuses at about 16 KB.
const (
	maxUnanswered = 5
	maxSteps      = 8
	maxInline     = 2048
)

// transcriptOf is the transcript of session id ("" = not found).
func transcriptOf(f *fleet.Fleet, id string) string {
	if id == "" {
		return ""
	}
	if found := sessions.Lookup(f.Profiles, id, ""); len(found) == 1 {
		return found[0].Path
	}
	return ""
}

// withUnanswered adds to d the user's unseen messages and the last steps of
// admiral session id, without fleet's own wake lines and boot prompts, and
// drops screen copies of sent messages the transcript has in full. Too long
// for the launch command, the carry-over goes to a file the boot prompt names.
func withUnanswered(f *fleet.Fleet, adm, id string, d draft) draft {
	path := transcriptOf(f, id)
	if path == "" {
		return d
	}
	steps := userSteps(path)
	d.Copies = unlogged(steps, d.Users, d.Copies, d.Busy)
	if d.Sent && !slices.ContainsFunc(d.Copies, func(c screenCopy) bool { return c.Text == d.Text }) {
		d.Sent = false // in the transcript, or cleared: not the restart's to pass on
	}
	out := sessions.Unanswered(steps)
	d.Unanswered = out[max(len(out)-maxUnanswered, 0):]
	d.Steps = recentSteps(steps)
	log := logx.For("admiral")
	// Quoting for the shell and tmux turns each ' into up to 17 bytes.
	if m := carryOver(d); len(m)+16*strings.Count(m, "'") > maxInline {
		if file, err := saveDraft(f, adm+"-unanswered-", ".md", m); err != nil {
			log.Warn("save unanswered", "err", err)
			d.Unanswered, d.Steps = nil, nil // never inline past what tmux takes
		} else {
			d.UnansweredFile = file
		}
	}
	log.Info("carry-over to the new admiral", "admiral", adm, "session_id", id, "unanswered", len(d.Unanswered), "steps", len(d.Steps), "unfinished", unfinished(d.Steps), "busy", d.Busy, "file", d.UnansweredFile)
	return d
}

// unlogged is the copies the transcript does not have: a user message after
// the first `users` ones that starts with the copy (whose end may be cut and
// lines rewrapped) is its original, each used once. An unsure copy the
// transcript lacks once the turn ended was cleared, not sent, since a
// queued message is written when its turn starts.
func unlogged(steps []sessions.Step, users int, copies []screenCopy, busy bool) []screenCopy {
	var fresh []string
	for _, s := range steps {
		if s.User != "" {
			fresh = append(fresh, strings.Join(strings.Fields(s.User), " "))
		}
	}
	if users < 0 || users > len(fresh) {
		fresh = nil
	} else {
		fresh = fresh[users:]
	}
	var out []screenCopy
	for _, c := range copies {
		want := strings.Join(strings.Fields(c.Text), " ")
		if i := slices.IndexFunc(fresh, func(m string) bool { return strings.HasPrefix(m, want) }); i >= 0 {
			fresh = slices.Delete(fresh, i, i+1)
			continue
		}
		if c.Unsure && !busy && users >= 0 {
			continue
		}
		out = append(out, c)
	}
	return out
}

// userSteps is the steps of the transcript at path without fleet's own wake
// lines and boot prompts.
func userSteps(path string) []sessions.Step {
	var out []sessions.Step
	for _, s := range sessions.Steps(path) {
		if !strings.HasPrefix(s.User, "[fleet]") && !strings.HasPrefix(s.User, supervisor.BootPrompt) {
			out = append(out, s)
		}
	}
	return out
}

// userCount is how many user messages the transcript at path holds (-1 =
// no transcript).
func userCount(path string) int {
	if path == "" {
		return -1
	}
	n := 0
	for _, s := range userSteps(path) {
		if s.User != "" {
			n++
		}
	}
	return n
}

// saveDraft writes text to a new file under ~/.fleet/drafts named prefix,
// the time and ext, and returns its path.
func saveDraft(f *fleet.Fleet, prefix, ext, text string) (string, error) {
	dir := filepath.Join(f.Home, "drafts")
	path := filepath.Join(dir, prefix+time.Now().Format("20060102-150405")+ext)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return path, fmt.Errorf("create %s: %w", dir, err)
	}
	if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
		return path, fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}

// holdForDraft waits up to draftWait for admiral adm's input box to empty
// and its turn to end, telling the user once. When the box empties it
// decides whether the user sent the text (the admiral turned busy within
// draftSettle) or cleared it; while the admiral works the screen cannot
// tell, and the transcript decides later. Waiting out the turn lets the old
// admiral finish its tool call and take a queued message into its
// transcript, where it is kept in full.
func holdForDraft(f *fleet.Fleet, adm string) draft {
	path := transcriptOf(f, supervisor.CurrentOf(f.Home, f.T, mainTarget(), adm).SessionID)
	var (
		d       = draft{Users: userCount(path)}
		typed   bool      // the box held text on the last look
		working bool      // the admiral was working on that look
		quiet   time.Time // when the box was last seen empty with the turn over
		worked  bool      // the admiral was seen mid-turn
		told    bool
		waiting = turnWaiter(f, adm, path)
	)
	for end := time.Now().Add(draftWait); ; time.Sleep(draftPoll) {
		box, busy := f.AdmiralInput(adm)
		switch {
		case box != "":
			d.Text, d.Sent, typed, quiet, working = box, false, true, time.Time{}, busy
		case typed:
			typed = false
			d.Sent = working || sentToAdmiral(f, adm)
			if d.Sent {
				d.Copies = append(d.Copies, screenCopy{Text: d.Text, Unsure: working})
			}
			worked = worked || d.Sent
		case !waiting():
			if !worked {
				return d
			}
			if quiet.IsZero() {
				quiet = time.Now()
			} else if time.Since(quiet) >= draftSettle {
				return d
			}
		default:
			worked, quiet = true, time.Time{}
		}
		if !told && (typed || worked) {
			told = true
			logx.For("admiral").Info("restart held", "admiral", adm, "typed", typed, "wait", draftWait)
			what := "the admiral to finish its turn"
			if typed {
				what = "your unsubmitted text: press Enter or clear it"
			}
			draftNotice(f, "10000", admiralLabel(adm)+" restart waits for "+what+" (max "+draftWait.String()+"; after that it moves to the new admiral)")
		}
		if !time.Now().Before(end) {
			d.Pending, d.Busy = typed, !typed && waiting()
			return d
		}
	}
}

// turnWaiter reports whether admiral adm is mid-turn: its pane shows it
// working (a dialog waiting on the user is not) and its transcript at path
// does not end in a fleet_wait, which can block for minutes and is safe to
// cut.
func turnWaiter(f *fleet.Fleet, adm, path string) func() bool {
	return func() bool {
		if !f.AdmiralWorking(adm) {
			return false
		}
		if path == "" {
			return true
		}
		steps := sessions.Steps(path)
		n := len(steps)
		return n == 0 || steps[n-1].Done || !strings.HasSuffix(steps[n-1].Tool, "fleet_wait")
	}
}

// sentToAdmiral reports whether admiral adm shows busy within draftSettle:
// Enter starts or queues a turn, clearing the box does not.
func sentToAdmiral(f *fleet.Fleet, adm string) bool {
	for end := time.Now().Add(draftSettle); ; time.Sleep(draftPoll) {
		if f.AdmiralBusy(adm) {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
	}
}

// bootPrompt is a fresh admiral's first prompt, with the carry-over from the
// old session inline or, when too long, the file that holds it.
func bootPrompt(d draft) string {
	if d.UnansweredFile != "" {
		return supervisor.BootPrompt + "\n\n" + fmt.Sprintf("## Last user messages and unfinished steps\n\nThe previous admiral was replaced with %d unanswered user message(s) and %d unfinished step(s). Read %s before anything else and answer those messages first.",
			len(d.Unanswered)+len(d.Copies), unfinished(d.Steps), d.UnansweredFile)
	}
	if m := carryOver(d); m != "" {
		return supervisor.BootPrompt + "\n\n" + m
	}
	return supervisor.BootPrompt
}

// restoreDraft saves the text under ~/.fleet/drafts and, when the user left
// it in the box (pending), types it into the new admiral's input box.
func restoreDraft(f *fleet.Fleet, adm string, d draft) {
	if d.Text == "" {
		if len(d.Unanswered) > 0 || unfinished(d.Steps) > 0 {
			draftNotice(f, "15000", fmt.Sprintf("%d unanswered message(s) and %d unfinished step(s) of the old %s were passed to the new one", len(d.Unanswered), unfinished(d.Steps), admiralLabel(adm)))
		}
		return
	}
	log := logx.For("admiral")
	path, err := saveDraft(f, adm+"-", ".txt", d.Text)
	if err != nil {
		log.Warn("save draft", "err", err)
	}
	restored := d.Pending && f.RestoreAdmiralDraft(adm, d.Text, draftRestoreWait, draftPoll)
	msg := "your text from before the " + admiralLabel(adm) + " restart is saved in " + path
	switch {
	case restored:
		msg = "your unsubmitted text is back in the " + admiralLabel(adm) + "'s input box (copy: " + path + ")"
	case d.Carried:
		msg = "the message you sent as the " + admiralLabel(adm) + " restarted was passed on to be answered (copy: " + path + ")"
	case d.Sent:
		msg = "the message you sent as the " + admiralLabel(adm) + " restarted was not answered; it is saved in " + path
	}
	log.Info("draft kept", "admiral", adm, "path", path, "restored", restored, "sent", d.Sent, "carried", d.Carried)
	draftNotice(f, "15000", msg)
}

// draftNotice shows msg on the status line for ms milliseconds.
func draftNotice(f *fleet.Fleet, ms, msg string) {
	if _, err := f.T.Run("display-message", "-d", ms, "-l", msg); err != nil {
		logx.For("admiral").Warn("draft notice", "err", err)
	}
}
