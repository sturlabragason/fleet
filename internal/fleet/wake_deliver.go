package fleet

import (
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"

	"github.com/sturlabragason/fleet/internal/tmux"
)

// DeliverWake refreshes the badge and types the queued wake into the
// admiral pane if, and only if, the pane is idle, its input box is on
// screen and empty, no key was pressed in the session for Quiet, and no
// other process is typing into it. The queue is dropped only once the
// admiral has read its reports; anything else puts it back, so a wake that
// could not be typed is retried on the next poll (the watcher polls,
// DESIGN §7c) instead of being lost (ADR-51). The resident poll that
// calls it is the watcher's while one is live, the overview's otherwise.
func (f *Fleet) DeliverWake() { f.deliverWake(f.Leaders(), nil) }

// deliverWake is DeliverWake for what Refresh already has: the leaders from
// the board it just wrote and its tmux snapshot (nil: read tmux), so a pass
// neither parses the board again nor asks tmux for each option (ADR-138).
func (f *Fleet) deliverWake(leaders []string, snap *tmux.Snapshot) {
	for _, box := range f.AdmiralBoxes() {
		f.deliverWakeTo(box, snap)
	}
	for _, l := range leaders {
		f.deliverWakeTo(l, snap)
	}
	extWake(f)
}

// DeliverWakeTo delivers one box's queue: the admiral's, or a leader's
// (ADR-53). Everything below is the same for both; only the badge is the
// admiral's alone.
func (f *Fleet) DeliverWakeTo(box string) { f.deliverWakeTo(box, nil) }

func (f *Fleet) deliverWakeTo(box string, snap *tmux.Snapshot) {
	unread := f.unreadFor(box)
	if box == mail.Admiral {
		f.syncBadge(snap)
	}
	if f.externalBox(box) {
		return
	}
	if off, _ := f.Offline(); off {
		// The admiral can't take a turn offline; the queue waits and its
		// tries are not spent (ADR-110).
		return
	}
	f.resubmitTyped(box)
	b, err := os.ReadFile(f.wakePath(box))
	if err != nil {
		return
	}
	es := parseWake(b, unread)
	if len(es) == 0 {
		_ = f.requeueWake(box, f.takeWake(box)) // compacts: entries whose report was read go; it logs a loss itself
		return
	}
	// Already announced: the admiral was told about every queued report and
	// has not read them yet. Leave the queue alone -- no rename, no log --
	// so the next new report coalesces these into its line.
	mark := f.Mail().WakeMark(box)
	if newestID(es) <= mark {
		return
	}
	// Still settling: the watcher's next poll looks again. Admirals only;
	// leaders are agents and keep their own wake policy.
	if f.isAdmiralBox(box) && settling(es, unread, mark, wakeNow()) {
		return
	}
	if !f.canType(f.boxView(box)) {
		f.stalledWake(box, "wake waiting for an idle, empty input box", "queued", len(es))
		return
	}
	release, ok := f.lockWake(box)
	if !ok {
		return // another process is typing into the pane
	}
	defer release()
	// The pane is read again under the lock: whoever held it may have just
	// typed into the box, or taken these very entries.
	v := f.boxView(box)
	if !f.canType(v) {
		return
	}
	es = f.takeWake(box)
	if len(es) == 0 {
		return
	}
	prev, ok, err := f.Mail().ClaimWakeUpTo(box, newestID(es))
	if err != nil {
		_ = f.requeueWake(box, es) // it logs a loss itself
		f.stalledWake(box, "wake not claimed", "err", err, "queued", len(es))
		return
	}
	if !ok {
		_ = f.requeueWake(box, es) // announced between the read above and the claim; it logs a loss itself
		return
	}
	line := wakeLineTo(box, es)
	if f.isAdmiralBox(box) {
		line += f.wakeTip()
	}
	if f.isACP(box) || f.admiralOnACP(box) {
		if _, err := f.acpCall(box, acphost.Request{Op: acphost.OpPrompt, Text: line}); err != nil {
			f.undelivered(box, es, prev, "acp prompt failed: "+err.Error())
			return
		}
		f.writeTries(box, nil)
		return
	}
	f.recordTyped(box, line, prev, es)
	defer os.Remove(f.typedPath(box))
	if err := f.typeText(v.Pane, line); err != nil {
		f.undelivered(box, es, prev, "paste failed: "+err.Error())
		return
	}
	if !f.guardEnter(box, v.Pane, line) {
		f.undelivered(box, es, prev, "the input box did not hold exactly the wake line")
		return
	}
	f.writeTries(box, nil) // delivered: the counters go with the entries
}

// settling reports whether the entries not yet announced (id after mark)
// should wait for more: the newest arrived less than WakeSettle ago and the
// oldest less than WakeMaxHold ago (ADR-93). The times are the reports' own,
// from the mailbox, so every process that delivers wakes agrees on them.
// A question or blocked report among them is never held: someone is waiting
// on the answer.
func settling(es []wakeEntry, unread []mail.Msg, mark string, now time.Time) bool {
	if WakeSettle <= 0 {
		return false
	}
	at := map[string]time.Time{}
	for _, m := range unread {
		at[m.ID] = m.T
	}
	var oldest, newest time.Time
	for _, e := range es {
		t := at[e.id]
		if e.id <= mark || t.IsZero() {
			continue
		}
		if e.state == "question" || e.state == "blocked" {
			return false
		}
		if oldest.IsZero() || t.Before(oldest) {
			oldest = t
		}
		if t.After(newest) {
			newest = t
		}
	}
	return !newest.IsZero() && now.Sub(newest) < WakeSettle && now.Sub(oldest) < WakeMaxHold
}

// canType reports whether the admiral pane may be typed into right now.
func (f *Fleet) canType(v AdmiralView) bool {
	return v.Pane != "" && v.Idle && v.Box && v.Input == "" && f.quietFor(v.Pane)
}

// undelivered puts a wake that was typed but not submitted back on the
// queue and winds the claim back to prev, so the next poll types it again.
// An entry that has had WakeMaxTries goes no further: it stays on the badge
// and in the mailbox, and the give-up is logged as an error. Every case
// here is logged -- a report the admiral never sees is the bug this guards.
func (f *Fleet) undelivered(box string, es []wakeEntry, prev, why string) {
	log := logx.For("mail")
	var keep, gone []wakeEntry
	for _, e := range es {
		e.tries++
		if e.tries >= WakeMaxTries {
			gone = append(gone, e)
			continue
		}
		keep = append(keep, e)
	}
	for _, e := range gone {
		log.Error("wake given up after "+strconv.Itoa(e.tries)+" tries; the report is on the badge and in fleet_reports",
			"why", why, "agent", e.from, "state", e.state, "line", e.line)
	}
	if err := f.requeueWake(box, keep); err != nil {
		return // already logged as an error; the claim stays, nothing to retry
	}
	f.writeTries(box, keep)
	if len(keep) == 0 {
		return // nothing left to announce: the mark stays where it is
	}
	log.Warn("wake not delivered, queued for a retry", "box", box, "why", why, "queued", len(keep))
	if err := f.Mail().UnclaimWakeTo(box, prev); err != nil {
		// The entries are back on the queue but the mark still covers
		// them, so no poll will type them again: the badge is all the
		// admiral has left.
		log.Error("wake claim not wound back; the queued reports will not be typed again",
			"box", box, "err", err, "queued", len(keep))
	}
}

// WakeWarnEvery is how often a wake that cannot be delivered is logged; the
// poll runs every second, so every stall would otherwise flood the log.
var WakeWarnEvery = time.Minute

// stalledWake logs, at most once per WakeWarnEvery per box and process,
// that a queued wake is still sitting there. Per box, so one admiral that
// never goes idle can't hide another's stalled wake from the log.
func (f *Fleet) stalledWake(box, msg string, args ...any) {
	f.wakeMu.Lock()
	defer f.wakeMu.Unlock()
	if time.Since(f.wakeWarn[box]) < WakeWarnEvery {
		return
	}
	if f.wakeWarn == nil {
		f.wakeWarn = map[string]time.Time{}
	}
	f.wakeWarn[box] = time.Now()
	logx.For("mail").Warn(msg, append([]any{"box", box}, args...)...)
}

// guardEnter presses Enter only if the box holds exactly line, and reports
// whether it did. Otherwise it takes back what it typed (the box was seen
// empty just before) and leaves the user's characters: line plus text typed
// after it is deleted and that text typed again; a box ending in line, or
// showing only its start, loses len(line) characters. The report stays on
// the badge and on the queue.
func (f *Fleet) guardEnter(box, pane, line string) bool {
	log := logx.For("mail")
	want := squash(line)
	var raw, got string
	time.Sleep(SubmitPause) // an Enter right after the paste can be dropped
	end := time.Now().Add(GuardWait)
	for {
		v := f.boxView(box)
		raw = v.Input
		got = squash(raw)
		if v.Pane == pane && v.Box && got == want {
			if !f.submitWake(box, pane, want) {
				// The line is in the box: take it back, or the box never
				// reads empty again and every retry waits on it.
				f.takeBack(box, pane, len([]rune(line)), "", line)
				log.Warn("wake not submitted: Enter did not take; line removed", "box", box)
				return false
			}
			log.Info("woke inbox owner", "box", box, "line", line)
			return true
		}
		if time.Now().After(end) || !strings.HasPrefix(want, got) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	n := len([]rune(line))
	how := "left as is"
	switch {
	case strings.HasPrefix(got, want):
		tail := after(raw, want)
		f.takeBack(box, pane, n+len([]rune(tail)), "", raw)
		if err := f.pressKeys(pane, "-l", "--", tail); err != nil {
			log.Warn("wake: could not retype user text", "box", box, "err", err)
		}
		how = "removed, user text after it kept"
	case strings.HasSuffix(got, want):
		f.takeBack(box, pane, n, strings.TrimSuffix(got, want), line) // the user's text before the line stays
		how = "removed"
	case got != "" && strings.HasPrefix(want, got):
		f.takeBack(box, pane, n, "", line)
		how = "removed"
	}
	log.Warn("wake not submitted: input box did not hold exactly the wake line", "box", box, "wake", how)
	return false
}

// after returns what follows the characters of want (whitespace ignored)
// at the start of raw.
func after(raw, want string) string {
	w := []rune(want)
	i := 0
	for j, r := range raw {
		if i == len(w) {
			return raw[j:]
		}
		if unicode.IsSpace(r) {
			continue
		}
		i++
	}
	return ""
}

// squash drops all whitespace, so a line the input box wraps still matches.
func squash(s string) string {
	return strings.Join(strings.Fields(s), "")
}
