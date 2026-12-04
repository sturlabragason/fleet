package fleet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/peer"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Fleets talking to each other, the admiral side (DESIGN §6.13, ADR-115):
// the pump that runs the peer store's Sync, and the constant wake line that
// tells the owning admiral remote mail has arrived. No remote byte is ever
// typed into a pane: the line holds local aliases and counts only.

// PeerStore is the part of *peer.Store the admiral side uses; tests fake it.
type PeerStore interface {
	Peers() ([]peer.Peer, error)
	Inbox(o peer.InboxOpts) ([]peer.Message, error)
	Unread() (map[string]int, error)
	Send(ctx context.Context, r peer.SendReq) (peer.SendResult, error)
	Approvals(pendingOnly bool) ([]peer.Approval, error)
	Approve(ctx context.Context, id string) error
	Deny(id string) error
	Sync(ctx context.Context, wait time.Duration) (peer.SyncResult, error)
	ShareBoard(ctx context.Context, snap func() []peer.BoardAgent) (int, error)
	Boards() ([]peer.RemoteBoard, error)
}

// PeerOwner is the admiral a pairing or a message belongs to: "" is main.
func PeerOwner(admiral string) string {
	if admiral == "" {
		return board.Main
	}
	return admiral
}

// PeerLiveOwner is the admiral that reads a pairing's mail now: its owner,
// or main once that admiral is closed (ADR-116 d), as for agents (ADR-64).
func (f *Fleet) PeerLiveOwner(admiral string) string { return f.liveOwner(PeerOwner(admiral)) }

// Pump timing. PumpWait is the relay long-poll; PumpIdle how long the pump
// sleeps when there is nothing to pump (no pairing, offline, or another
// process holds the pump); PumpMaxBackoff caps the wait after errors.
var (
	PumpWait        = 25 * time.Second
	PumpIdle        = 10 * time.Second
	PumpMaxBackoff  = time.Minute
	PeerPollEvery   = 10 * time.Second
	PeerPollTimeout = 10 * time.Second
)

func (f *Fleet) pumpLock() string { return filepath.Join(f.Home, "peer-pump.lock") }

// tryLock takes a non-blocking flock on path; ok false means another
// process (or another open of it in this one) holds it.
func tryLock(path string) (release func(), ok bool) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	lf, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false
	}
	if err := sysx.Flock(lf, sysx.LockEx|sysx.LockNB); err != nil {
		lf.Close()
		return nil, false
	}
	return func() {
		_ = sysx.Flock(lf, sysx.LockUn)
		lf.Close()
	}, true
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// RunPeerPump is the resident overview's pump: it holds peer-pump.lock (so
// one process pumps and the admiral's server stands back) and loops Sync
// with a long-poll, backing off on errors, until ctx ends. With no pairing,
// or while the network is down (ADR-110), it makes no network call.
func (f *Fleet) RunPeerPump(ctx context.Context) {
	if f.Peer() == nil {
		return
	}
	var release func()
	for {
		var ok bool
		if release, ok = tryLock(f.pumpLock()); ok {
			break
		}
		if !sleepCtx(ctx, PumpIdle) {
			return
		}
	}
	defer release()
	log := logx.For("peer")
	log.Info("pump start")
	var back time.Duration
	for ctx.Err() == nil {
		start := time.Now()
		ran, n, err := f.peerSync(ctx, PumpWait)
		pause := time.Duration(0)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			back = min(max(back*2, time.Second), PumpMaxBackoff)
			log.Warn("sync failed", "err", err, "retry_in", back)
			pause = back
		case !ran:
			back = 0
			pause = PumpIdle
		default:
			back = 0
			if n == 0 && time.Since(start) < time.Second {
				pause = time.Second // a relay that answers at once must not spin us
			}
		}
		if pause > 0 && !sleepCtx(ctx, pause) {
			return
		}
	}
}

// PeerPoll is one short pump pass for the admiral's MCP server when no
// overview pumps (the way it drains the spawn queue, ADR-44): at most once
// per PeerPollEvery, and only if it can take peer-pump.lock.
func (f *Fleet) PeerPoll() {
	if f.Peer() == nil {
		return
	}
	f.peerState().mu.Lock()
	if time.Since(f.peerState().at) < PeerPollEvery {
		f.peerState().mu.Unlock()
		return
	}
	f.peerState().at = time.Now()
	f.peerState().mu.Unlock()
	release, ok := tryLock(f.pumpLock())
	if !ok {
		return // the overview pumps
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), PeerPollTimeout)
	defer cancel()
	if _, _, err := f.peerSync(ctx, 0); err != nil {
		logx.For("peer").Warn("poll sync failed", "err", err)
	}
}

// peerSync runs one Sync when there is something to pump and wakes the
// owners of what arrived. ran is false when it made no network call.
func (f *Fleet) peerSync(ctx context.Context, wait time.Duration) (ran bool, received int, err error) {
	if f.Peer() == nil {
		return false, 0, nil
	}
	if off, _ := f.Offline(); off {
		return false, 0, nil
	}
	ps, err := f.Peer().Peers()
	if err != nil {
		return false, 0, err
	}
	live := false
	for _, p := range ps {
		if p.State != peer.StateRevoked {
			live = true
			break
		}
	}
	if !live {
		return false, 0, nil
	}
	if n, err := f.Peer().ShareBoard(ctx, f.boardForPeers); err != nil {
		logx.For("peer").Warn("board not shared", "err", err)
	} else if n > 0 {
		logx.For("peer").Debug("board queued", "peers", n)
	}
	res, err := f.Peer().Sync(ctx, wait)
	if err != nil {
		return true, 0, err
	}
	if len(res.Received) > 0 || res.Sent > 0 || len(res.Paired) > 0 {
		logx.For("peer").Info("sync", "received", len(res.Received), "sent", res.Sent, "paired", len(res.Paired))
	}
	if len(res.Received) > 0 {
		f.WakeRemote(res.Received)
	}
	return true, len(res.Received), nil
}

// boardForPeers is this fleet's board as the peer store may share it
// (ADR-116 d): metadata only; Dir is for the pairing's scope and never sent.
func (f *Fleet) boardForPeers() []peer.BoardAgent {
	var out []peer.BoardAgent
	for _, a := range f.Store.Load().Sorted() {
		goal := a.Goal
		if goal == "" && a.Card != nil {
			goal = a.Card.Goal
		}
		out = append(out, peer.BoardAgent{Name: a.Name, Status: a.Status, Profile: a.Profile, Goal: goal, Dir: a.Dir, Since: a.StatusSince})
	}
	return out
}

// remoteWakePath queues remote-mail wakes for one admiral box, beside the
// report queue but apart from it:
// "unixnano<TAB>alias<TAB>count<TAB>tries[<TAB>closed owner]".
func (f *Fleet) remoteWakePath(box string) string {
	return filepath.Join(f.Home, "mail", box, "remote-wake")
}

type remoteWake struct {
	at           time.Time
	alias        string
	count, tries int
	closed       string // the pairing's owner, closed: main got its wake (ADR-116 d)
}

func (e remoteWake) raw() string {
	r := fmt.Sprintf("%d\t%s\t%d\t%d", e.at.UnixNano(), e.alias, e.count, e.tries)
	if e.closed != "" {
		r += "\t" + e.closed
	}
	return r
}

func parseRemoteWake(b []byte) []remoteWake {
	var out []remoteWake
	for l := range strings.SplitSeq(string(b), "\n") {
		p := strings.Split(l, "\t")
		if len(p) != 4 && len(p) != 5 {
			continue
		}
		ns, e1 := strconv.ParseInt(p[0], 10, 64)
		n, e2 := strconv.Atoi(p[2])
		tr, e3 := strconv.Atoi(p[3])
		if e1 != nil || e2 != nil || e3 != nil || n <= 0 {
			continue
		}
		e := remoteWake{at: time.Unix(0, ns), alias: SafeAlias(p[1]), count: n, tries: tr}
		if len(p) == 5 && p[4] != "" {
			e.closed = SafeAlias(p[4])
		}
		out = append(out, e)
	}
	return out
}

// SafeAlias is a pairing alias as fleet may print it in a pane: letters,
// digits, '.', '_' and '-', at most 24 of them. The alias is a local name,
// but a pane is the one place remote-chosen bytes must never reach.
func SafeAlias(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 24 {
			break
		}
		if r < 128 && (r == '.' || r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "peer"
	}
	return b.String()
}

// WakeRemote queues one wake per owning admiral for mail that just arrived
// and tries to deliver it; mail of a closed admiral's pairing wakes main
// (ADR-116 d). Only aliases, counts and the closed owner's name are kept.
func (f *Fleet) WakeRemote(ms []peer.Message) {
	type key struct{ alias, closed string }
	by := map[string]map[key]int{}
	for _, m := range ms {
		owner := PeerOwner(m.Admiral)
		adm := f.liveOwner(owner)
		k := key{alias: SafeAlias(m.Peer)}
		if adm != owner {
			k.closed = SafeAlias(owner)
		}
		if by[adm] == nil {
			by[adm] = map[key]int{}
		}
		by[adm][k]++
	}
	now := wakeNow()
	for adm, counts := range by {
		box := mail.BoxOf(adm)
		var es []remoteWake
		for k, n := range counts {
			es = append(es, remoteWake{at: now, alias: k.alias, count: n, closed: k.closed})
		}
		if err := f.appendRemoteWake(box, es); err != nil {
			logx.For("peer").Error("remote wake not queued", "box", box, "err", err)
			continue
		}
		f.deliverRemoteWake(box)
	}
}

// RemoteWakeLine is the line typed for queued remote mail. It is constant
// apart from local aliases, counts and closed owners' names, never any
// remote text (ADR-115, ADR-116 d).
func RemoteWakeLine(es []remoteWake) string {
	total := 0
	counts := map[string]int{}
	var aliases, closed []string
	for _, e := range es {
		if e.closed != "" && !slices.Contains(closed, e.closed) {
			closed = append(closed, e.closed)
		}
		if counts[e.alias] == 0 {
			aliases = append(aliases, e.alias)
		}
		counts[e.alias] += e.count
		total += e.count
	}
	sort.Strings(aliases)
	from := aliases[0]
	if len(aliases) > 1 {
		parts := make([]string, len(aliases))
		for i, a := range aliases {
			parts[i] = fmt.Sprintf("%s (%d)", a, counts[a])
		}
		from = strings.Join(parts, ", ")
	}
	line := fmt.Sprintf("[fleet] %d new remote message(s) from %s (untrusted): read with fleet_peer action=inbox", total, from)
	if len(closed) > 0 {
		sort.Strings(closed)
		line += " (owner " + strings.Join(closed, ", ") + " closed)"
	}
	return line
}

// remoteUnread is the admiral's unread remote mail, -1 when unknown.
func (f *Fleet) remoteUnread(box string) int {
	if f.Peer() == nil {
		return -1
	}
	u := f.RemoteUnreadBy()
	if u == nil {
		return -1
	}
	return u[mail.AdmiralOf(box)]
}

// queueLock serialises appends to and takes of one box's remote-wake
// queue across processes (watcher, overview, admiral servers), so an append
// cannot land in a file a take has already read. Held briefly, never while
// taking another lock.
func (f *Fleet) queueLock(box string) func() {
	p := f.remoteWakePath(box) + ".lock"
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	lf, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}
	}
	_ = sysx.Flock(lf, sysx.LockEx) // best effort: a failed lock still queues, only unordered
	return func() { _ = sysx.Flock(lf, sysx.LockUn); lf.Close() }
}

func (f *Fleet) appendRemoteWake(box string, es []remoteWake) error {
	defer f.queueLock(box)()
	fh, err := os.OpenFile(f.remoteWakePath(box), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer fh.Close()
	for _, e := range es {
		if _, err := fh.WriteString(e.raw() + "\n"); err != nil {
			return err
		}
	}
	return nil
}

func (f *Fleet) takeRemoteWake(box string) []remoteWake {
	defer f.queueLock(box)()
	p := f.remoteWakePath(box)
	tmp, err := os.CreateTemp(filepath.Dir(p), "remote-wake.take-*")
	if err != nil {
		return nil
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if os.Rename(p, tmp.Name()) != nil {
		return nil
	}
	b, _ := os.ReadFile(tmp.Name())
	return parseRemoteWake(b)
}

func (f *Fleet) requeueRemoteWake(box string, es []remoteWake, why string) {
	var keep []remoteWake
	for _, e := range es {
		e.tries++
		if e.tries >= WakeMaxTries {
			logx.For("peer").Error("remote wake given up; the mail is in fleet_peer action=inbox and on the board", "box", box, "why", why, "peer", e.alias)
			continue
		}
		keep = append(keep, e)
	}
	if len(keep) == 0 {
		return
	}
	if err := f.appendRemoteWake(box, keep); err != nil {
		logx.For("peer").Error("remote wake lost", "box", box, "err", err)
		return
	}
	logx.For("peer").Warn("remote wake not delivered, queued for a retry", "box", box, "why", why)
}

// settlingRemote holds a wake back like report wakes do (ADR-93): a burst
// of remote mail costs the admiral one turn.
func settlingRemote(es []remoteWake, now time.Time) bool {
	if WakeSettle <= 0 || len(es) == 0 {
		return false
	}
	oldest, newest := es[0].at, es[0].at
	for _, e := range es[1:] {
		if e.at.Before(oldest) {
			oldest = e.at
		}
		if e.at.After(newest) {
			newest = e.at
		}
	}
	return now.Sub(newest) < WakeSettle && now.Sub(oldest) < WakeMaxHold
}

// deliverRemoteWake types the queued remote-mail wake into the admiral
// pane under the same rules and the same lock as report wakes (§6.7): idle,
// empty input box, nobody typing, Enter only on exactly the line. Mail the
// admiral has already read drops the queue.
func (f *Fleet) deliverRemoteWake(box string) {
	if off, _ := f.Offline(); off {
		return
	}
	b, err := os.ReadFile(f.remoteWakePath(box))
	if err != nil {
		return
	}
	es := parseRemoteWake(b)
	if len(es) == 0 || f.remoteUnread(box) == 0 {
		f.takeRemoteWake(box)
		return
	}
	if settlingRemote(es, wakeNow()) {
		return
	}
	if !f.canType(f.boxView(box)) {
		f.stalledWake("remote wake waiting for an idle, empty input box", "box", box)
		return
	}
	release, ok := f.lockWake(box)
	if !ok {
		return
	}
	defer release()
	v := f.boxView(box)
	if !f.canType(v) {
		return
	}
	es = f.takeRemoteWake(box)
	if len(es) == 0 {
		return
	}
	line := RemoteWakeLine(es)
	if f.isACP(box) {
		if _, err := f.acpCall(box, acphost.Request{Op: acphost.OpPrompt, Text: line}); err != nil {
			f.requeueRemoteWake(box, es, "acp prompt failed: "+err.Error())
		}
		return
	}
	if err := f.typeText(v.Pane, line); err != nil {
		f.requeueRemoteWake(box, es, "paste failed: "+err.Error())
		return
	}
	if !f.guardEnter(box, v.Pane, line) {
		f.requeueRemoteWake(box, es, "the input box did not hold exactly the wake line")
	}
}

// deliverRemoteWakes is DeliverWake's pass over every admiral's queue.
func (f *Fleet) deliverRemoteWakes() {
	for _, box := range f.AdmiralBoxes() {
		f.deliverRemoteWake(box)
	}
}

// RemoteUnreadBy is unread remote mail per admiral that reads it now (a
// closed owner's counts go to main); nil when the peer store is not set up
// or unreadable.
func (f *Fleet) RemoteUnreadBy() map[string]int {
	if f.Peer() == nil {
		return nil
	}
	u, err := f.Peer().Unread()
	if err != nil {
		return nil
	}
	out := map[string]int{}
	for a, n := range u {
		out[f.PeerLiveOwner(a)] += n
	}
	return out
}
