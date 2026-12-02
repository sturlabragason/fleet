package fleet

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"

	"github.com/sturlabragason/fleet/internal/tmux"
)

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
	switch n {
	case 0:
		return ""
	case 1:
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

// setOptIn sets a global tmux option, or unsets it for "", and reports a
// change. It compares against snap's value when it carries the option, so
// only a change runs tmux.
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
