package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/sysx"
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
