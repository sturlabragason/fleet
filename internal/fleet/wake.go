package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/sysx"

	"github.com/sturlabragason/fleet/internal/tmux"
)

// Report wakes (DESIGN §6.7, ADR-36). A report is always on disk and on the
// status-line badge; typing a line into the admiral pane is only a wake-up
// and happens only when fleet can see the input box and it is empty. Enter
// is pressed only when the box then holds exactly the wake line.

// AdmiralView is what fleet reads from the admiral pane before typing.
type AdmiralView struct {
	Pane    string
	Idle    bool
	Working bool   // detected mid-turn; false when idle or unknown, e.g. a dialog
	Box     bool   // the input box was found on screen
	Input   string // text in the input box ("" = empty)
}

// Quiet is how long after the user's last key press in the fleet session
// a wake may be typed.
var Quiet = 3 * time.Second

// GuardWait is how long the Enter guard waits for the pasted line to show.
var GuardWait = 1500 * time.Millisecond

// WakeSettle is how long a new wake waits for the next report before it is
// typed: reports that land in the same couple of seconds (a squad finishing
// together) wake the admiral once, in one line (ADR-93). It is short so a
// report reaches an idle admiral within seconds (ADR-93 amendment,
// 2026-11-29). 0 types at once.
var WakeSettle = wakeSettleDefault

// WakeMaxHold caps the wait, counted from the oldest report not yet
// announced, so a steady trickle of reports can't hold a wake back.
var WakeMaxHold = wakeMaxHoldDefault

const (
	wakeSettleDefault  = 2 * time.Second
	wakeMaxHoldDefault = 5 * time.Second
)

// wakeNow is the clock the settle window reads; tests move it.
var wakeNow = time.Now

// BadgeOption is the tmux user option the status line shows (`fleet up`).
const BadgeOption = "@fleet_reports"

// wakeBox is the same for any inbox that has a pane behind it: the admiral,
// or a leader whose squad member reported (ADR-53). One queue, one try
// counter and one lock per box, all under mail/<box>/.
func (f *Fleet) wakeBox(box, id, from, state, line string) {
	if f.externalBox(box) {
		return
	}
	p := f.wakePath(box)
	if err := appendLine(p, wakeEntry{id: id, from: from, state: state, line: line}.raw()); err != nil {
		logx.For("mail").Error("wake not queued", "box", box, "err", err)
	}
	f.DeliverWakeTo(box)
}

// externalBox reports whether box is the mailbox of an external admiral
// (ADR-159): it has no pane to type a wake into, so its reports wait for
// fleet_reports or fleet_wait.
func (f *Fleet) externalBox(box string) bool {
	return box != mail.Admiral && mail.IsAdmiralBox(box) && supervisor.IsExternal(f.Home, mail.AdmiralOf(box))
}

func (f *Fleet) wakePath(box string) string {
	return filepath.Join(f.Home, "mail", box, "wake-pending")
}

// wakeEntry is one queued report: its mail id, who sent it, the state, how
// many times fleet has typed it without it being submitted, and the line.
type wakeEntry struct {
	id, from, state, line string
	tries                 int
}

// raw is the queue line: id, from, state, line, tab-separated. The try
// count is deliberately not in it: a fleet binary from before ADR-51 reads
// the fourth field as the whole line, and during a rollout both builds read
// this file, so an extra field would be typed into the admiral pane.
func (e wakeEntry) raw() string {
	clean := func(s string) string { return strings.NewReplacer("\t", " ", "\n", " ").Replace(s) }
	return strings.Join([]string{clean(e.id), clean(e.from), clean(e.state), clean(e.line)}, "\t")
}

// parseWake reads the queue, keeping entries whose report is still unread.
// Lines in the pre-ADR-36 format (one bare line) are dropped.
func parseWake(b []byte, unread []mail.Msg) []wakeEntry {
	ids := map[string]bool{}
	for _, m := range unread {
		ids[m.ID] = true
	}
	var out []wakeEntry
	for l := range strings.SplitSeq(string(b), "\n") {
		p := strings.SplitN(l, "\t", 4)
		if len(p) < 4 || !ids[p[0]] {
			continue
		}
		out = append(out, wakeEntry{id: p[0], from: p[1], state: p[2], line: p[3]})
	}
	return out
}

// triesPath holds how often each queued report has been typed without being
// submitted. It is a file of its own so the queue keeps the format every
// build understands; a missing or unreadable counter only costs a retry.
func (f *Fleet) triesPath(box string) string { return f.wakePath(box) + "-tries" }

func (f *Fleet) readTries(box string) map[string]int {
	out := map[string]int{}
	b, err := os.ReadFile(f.triesPath(box))
	if err != nil {
		return out
	}
	for l := range strings.SplitSeq(string(b), "\n") {
		p := strings.SplitN(l, "\t", 2)
		if len(p) != 2 {
			continue
		}
		if n, err := strconv.Atoi(p[1]); err == nil {
			out[p[0]] = n
		}
	}
	return out
}

// writeTries replaces the counter file with the counts for es, forgetting
// ids that have left the queue. It runs under lockWake.
func (f *Fleet) writeTries(box string, es []wakeEntry) {
	var sb strings.Builder
	for _, e := range es {
		if e.tries > 0 {
			fmt.Fprintf(&sb, "%s\t%d\n", e.id, e.tries)
		}
	}
	if sb.Len() == 0 {
		os.Remove(f.triesPath(box))
		return
	}
	err := os.MkdirAll(filepath.Dir(f.triesPath(box)), 0o755)
	if err == nil {
		err = os.WriteFile(f.triesPath(box), []byte(sb.String()), 0o644)
	}
	if err != nil {
		logx.For("mail").Warn("wake try counter not written", "box", box, "err", err)
	}
}

// newestID is the highest message id in a batch: what the nudge mark moves
// to once the batch has been announced.
func newestID(es []wakeEntry) string {
	id := ""
	for _, e := range es {
		if e.id > id {
			id = e.id
		}
	}
	return id
}

// takeWake moves the queue aside under a name of its own (so a report
// appended meanwhile starts a new queue, never lost) and returns its
// still-unread entries, judged after the move so a report written just
// before it counts.
func (f *Fleet) takeWake(box string) []wakeEntry {
	p := f.wakePath(box)
	tmp, err := os.CreateTemp(filepath.Dir(p), "wake-pending.take-*")
	if err != nil {
		return nil
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if os.Rename(p, tmp.Name()) != nil {
		return nil // another process took it
	}
	b, _ := os.ReadFile(tmp.Name())
	es := parseWake(b, f.Mail().Peek(box))
	tries := f.readTries(box)
	for i := range es {
		es[i].tries = tries[es[i].id]
	}
	return es
}

// requeueWake puts entries back at the end of the queue. A failure here is
// the one way a report can be lost, so it is logged as an error.
func (f *Fleet) requeueWake(box string, es []wakeEntry) error {
	if len(es) == 0 {
		return nil
	}
	raws := make([]string, len(es))
	for i, e := range es {
		raws[i] = e.raw()
	}
	err := appendLine(f.wakePath(box), strings.Join(raws, "\n"))
	if err != nil {
		logx.For("mail").Error("wake lost: could not put it back on the queue",
			"box", box, "err", err, "queued", len(es), "line", wakeLineTo(box, es))
	}
	return err
}

// appendLine appends line and a newline to the file at p, creating both
// the file and its directory.
func appendLine(p, line string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("append %s: %w", p, err)
	}
	fh, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("append %s: %w", p, err)
	}
	_, err = fh.WriteString(line + "\n")
	if cerr := fh.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("append %s: %w", p, err)
	}
	return nil
}

// lockWake takes the cross-process claim on typing into the admiral pane.
// The queue file keeps two processes from typing the same report, but not
// from typing two different ones into the same box at the same time: the
// reporting agent's own process and the watcher poll a second apart. false
// means somebody else holds it and this process types nothing.
func (f *Fleet) lockWake(box string) (release func(), ok bool) {
	p := f.wakePath(box) + ".lock"
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		logx.For("mail").Warn("wake lock dir", "box", box, "err", err)
		return func() {}, false
	}
	lf, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}, false
	}
	if err := sysx.Flock(lf, sysx.LockEx|sysx.LockNB); err != nil {
		lf.Close()
		return func() {}, false
	}
	return func() {
		sysx.Unlock(lf)
		lf.Close()
	}, true
}

// wakeLineTo is the one line typed for a batch of queued reports in box: the
// report line itself for one, else "[fleet] N new reports: a (done), b
// (blocked)…". A leader reads its squad's
// reports with fleet_squad_reports, not fleet_reports (ADR-53).
func wakeLineTo(box string, es []wakeEntry) string {
	if len(es) == 1 {
		return es[0].line
	}
	var names []string
	seen := map[string]int{}
	for _, e := range es {
		n := e.from + " (" + e.state + ")"
		if i, ok := seen[e.from]; ok {
			names[i] = n
			continue
		}
		seen[e.from] = len(names)
		names = append(names, n)
	}
	if mail.IsAdmiralBox(box) {
		for _, e := range es {
			if !mail.ValidState(e.state) { // mail, not a report: both tools
				return fmt.Sprintf("[fleet] %d new items: %s. Read them with fleet_reports and fleet_inbox.", len(es), strings.Join(names, ", "))
			}
		}
	}
	return fmt.Sprintf("[fleet] %d new reports: %s. Full text: call %s.", len(es), strings.Join(names, ", "), reportsTool(box))
}

// WakeMaxTries is how often fleet types a wake line that is never
// submitted before it gives up on typing it and leaves the badge to carry
// the report. A box fleet cannot read back would otherwise be typed into
// on every poll for as long as the report stays unread.
const WakeMaxTries = 3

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

func (f *Fleet) typeText(pane, text string) error {
	if f.TypeText != nil {
		return f.TypeText(pane, text)
	}
	return f.T.Paste(pane, text, false)
}

func (f *Fleet) pressKeys(pane string, keys ...string) error {
	if f.PressKeys != nil {
		return f.PressKeys(pane, keys...)
	}
	return f.T.SendKeys(pane, keys...)
}

// quiet reports whether no client of the fleet session pressed a key
// within Quiet (tmux client_activity, whole seconds).
func (f *Fleet) quiet() bool { return f.quietFor("") }

// quietFor is quiet for the clients whose current pane is pane ("" = every
// client): a wake is pasted into one pane, so keys the user is typing into
// an agent's pane can't collide with it and don't hold it back.
func (f *Fleet) quietFor(pane string) bool {
	out, err := f.T.Run("list-clients", "-F", "#{client_activity} #{pane_id}")
	if err != nil {
		return true // no server or no client: nobody is typing
	}
	return quietIn(out, pane, time.Now())
}

// quietIn reads list-clients lines of "<activity> <pane id>".
func quietIn(out, pane string, now time.Time) bool {
	for l := range strings.Lines(out) {
		act, at, _ := strings.Cut(strings.TrimSpace(l), " ")
		if pane != "" && at != pane {
			continue
		}
		if s, err := strconv.ParseInt(act, 10, 64); err == nil && now.Sub(time.Unix(s, 0)) < Quiet {
			return false
		}
	}
	return true
}

// Badge is the status-line text for the admiral's unread reports, "" for none.
func Badge(ms []mail.Msg) string {
	var names []string
	seen := map[string]bool{}
	n := 0
	for _, m := range ms {
		if m.Kind != "report" {
			continue
		}
		n++
		if !seen[m.From] {
			seen[m.From] = true
			names = append(names, m.From)
		}
	}
	switch {
	case n == 0:
		return ""
	case n == 1:
		return "1 report: " + names[0]
	}
	list := strings.Join(names, ", ")
	if r := []rune(list); len(r) > 32 {
		list = string(r[:31]) + "…"
	}
	return fmt.Sprintf("%d reports: %s", n, list)
}

// syncBadge sets the tmux badge option to the admiral's unread reports,
// and starts the usage ledger's pass (same single writer, ADR-97). snap, when
// not nil, is this pass's tmux snapshot: the current values are read from it.
func (f *Fleet) syncBadge(snap *tmux.Snapshot) {
	f.syncUsage(time.Now())
	var all []mail.Msg
	for _, box := range f.AdmiralBoxes() {
		all = append(all, f.Mail().Peek(box)...)
	}
	changed := f.setOptIn(snap, BadgeOption, Badge(all))
	multi := ""
	if len(f.AdmiralNames()) > 1 {
		multi = "1"
	}
	f.syncAdmiralPanes(snap)
	changed = f.syncTip(snap, time.Now()) || changed
	if f.setOptIn(snap, BadgeByOption, f.BadgeBy()) || f.setOptIn(snap, MultiOption, multi) || changed {
		f.T.Run("refresh-client", "-S")
	}
}

// setOpt sets a global tmux option, or unsets it for "", and reports a change.
func (f *Fleet) setOpt(name, want string) bool { return f.setOptIn(nil, name, want) }

// setOptIn is setOpt comparing against snap's value when it carries the
// option, so only a change runs tmux.
func (f *Fleet) setOptIn(snap *tmux.Snapshot, name, want string) bool {
	have, ok := snap.Global(name)
	if !ok {
		have, _ = f.T.Run("show-options", "-gqv", name)
	}
	if strings.TrimSpace(have) == strings.TrimSpace(want) {
		return false
	}
	if want == "" {
		f.T.Run("set-option", "-gu", name)
	} else {
		f.T.Run("set-option", "-g", name, want)
	}
	return true
}

// supPane finds the @role=sup pane in fleet:main and reads it with the
// admiral profile's status patterns (default copilot).
func (f *Fleet) supPane() AdmiralView { return f.admiralView(board.Main) }

// boxView is the pane fleet may type a wake into for an inbox: the admiral
// pane for the admiral, the agent's own pane for a leader (ADR-53). A
// leader is read with its own profile's status patterns, so an agent that
// is busy or sitting on a prompt is never typed into.
func (f *Fleet) boxView(box string) AdmiralView {
	if mail.IsAdmiralBox(box) {
		return f.admiralView(mail.AdmiralOf(box))
	}
	a, ok := f.Store.Load().Agents[box]
	if !ok || !a.Leader {
		return AdmiralView{}
	}
	pane := f.paneOf(box)
	if pane == "" {
		return AdmiralView{}
	}
	if a.ACP() {
		// No input box to read: the host takes whole prompts (ADR-74).
		return AdmiralView{Pane: pane, Idle: a.Status == string(status.Idle), Box: true}
	}
	text, err := f.T.Capture(pane, 0)
	if err != nil {
		return AdmiralView{Pane: pane}
	}
	ps := f.setOf(box)
	st, ok := ps.Detect(text)
	in, hasBox := ps.InputBox(text)
	return AdmiralView{Pane: pane, Idle: ok && st == status.Idle, Box: hasBox, Input: in}
}

// typedPath holds the wake line while fleet types it, so a line left in the
// box by a process that died before its Enter is known as fleet's own.
// Line 1 is the typed line, line 2 the claim it replaced, then the queue
// entries it took: what undelivered needs to put them back.
func (f *Fleet) typedPath(box string) string { return f.wakePath(box) + "-typed" }

func (f *Fleet) recordTyped(box, line, prev string, es []wakeEntry) {
	var sb strings.Builder
	sb.WriteString(strings.ReplaceAll(line, "\n", " ") + "\n" + prev + "\n")
	for _, e := range es {
		sb.WriteString(e.raw() + "\n")
	}
	if err := os.WriteFile(f.typedPath(box), []byte(sb.String()), 0o644); err != nil {
		logx.For("mail").Warn("typed wake not recorded", "box", box, "err", err)
	}
}

// resubmitTyped submits a wake fleet typed and never saw submitted: the box
// holds exactly that line, so it would never read empty again and every
// later wake would wait on it. Anything else in the box is the user's and
// is left alone; the record is dropped once the box no longer shows it.
func (f *Fleet) resubmitTyped(box string) {
	b, err := os.ReadFile(f.typedPath(box))
	if err != nil {
		return
	}
	release, ok := f.lockWake(box)
	if !ok {
		return // a delivery is typing right now; its record is live
	}
	defer release()
	v := f.boxView(box)
	if v.Pane == "" || !v.Idle || !v.Box || !f.quietFor(v.Pane) {
		return // look again on the next poll
	}
	defer os.Remove(f.typedPath(box))
	p := strings.SplitN(string(b), "\n", 3)
	if len(p) < 3 {
		return
	}
	line, prev := p[0], p[1]
	got, want := squash(v.Input), squash(line)
	if got == "" || !strings.HasPrefix(want, got) {
		return // not fleet's line: the user's, or already gone
	}
	log := logx.For("mail")
	if got == want && f.submitWake(box, v.Pane, want) {
		log.Warn("wake left in the input box was submitted", "box", box, "line", line)
		return
	}
	// Enter would not take, or only the start of the line is left (the
	// process died while taking it back): remove it and requeue the reports.
	f.takeBack(box, v.Pane, len([]rune(line)), "", line)
	es := parseWake([]byte(p[2]), f.Mail().Peek(box))
	tries := f.readTries(box)
	for i := range es {
		es[i].tries = tries[es[i].id]
	}
	f.undelivered(box, es, prev, "a wake left in the input box would not submit; removed")
}

// submitWake presses Enter and checks the box let go of the line, pressing
// it once more if not: copilot can drop an Enter that comes right after a
// paste (fleet.Send does the same). want is the squashed line.
func (f *Fleet) submitWake(box, pane, want string) bool {
	for range 2 {
		if f.pressKeys(pane, "Enter") != nil {
			return false
		}
		end := time.Now().Add(GuardWait)
		for {
			// Only a box seen without the line counts: a failed capture
			// or a redraw with no box must not pass for a submit.
			if v := f.boxView(box); v.Pane == pane && v.Box && squash(v.Input) != want {
				return true
			}
			if time.Now().After(end) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return false
}
