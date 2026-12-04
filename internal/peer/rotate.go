package peer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// Key rotation (ADR-116 c). The fleet ID is the Ed25519 public key, so it
// changes with the key. The new ID registers on each relay with a ticket the
// old ID issues (the v1 relay protocol, unchanged); each peer gets a
// KindRotate from the old ID, signed by both keys, and moves the pairing.
// Both sides keep the old key working for the grace window.

// rotateGrace is how long the old key stays accepted; a var so tests can
// shorten it.
var rotateGrace = proto.Grace

// maxEpochStep caps how far one rollover may move a peer's epoch, so a
// rollover cannot pin it at the top and block every later one.
const maxEpochStep = 1 << 20

// RotateOpts are the choices for Rotate.
type RotateOpts struct {
	Force     bool // revoke pairings with fleets that cannot follow a rotation, instead of refusing
	RevokeOld bool // compromise: peers drop the old key at once, no grace window
}

// RotateResult says what a rotation did.
type RotateResult struct {
	OldID       string   `json:"old_id"`
	ID          string   `json:"id"`
	Fingerprint string   `json:"fingerprint"`
	Told        []string `json:"told,omitempty"`     // aliases sent the rollover
	Dropped     []string `json:"dropped,omitempty"`  // v1 pairings revoked (--force); pair again
	Invites     int      `json:"invites,omitempty"`  // open invites dropped (they name the old key)
	Attested    string   `json:"attested,omitempty"` // GitHub user whose attestation now names the old ID
}

// Rotate makes a new key pair and moves every live pairing to it. It needs
// the relays: the new fleet ID is registered before anything changes on
// disk, so a failure leaves the old key in place.
func (s *Store) Rotate(ctx context.Context, o RotateOpts) (*RotateResult, error) {
	unlockR, _, err := s.flock(fileRotLock, false)
	if err != nil {
		return nil, err
	}
	defer unlockR()
	unlockP, _, err := s.flock(filePumpLock, false)
	if err != nil {
		return nil, err
	}
	defer unlockP()
	if err := s.finishRotateLocked(); err != nil {
		return nil, err
	}
	old, relays, err := s.rotatePlan(o)
	if err != nil {
		return nil, err
	}
	nk, err := proto.Generate()
	if err != nil {
		return nil, err
	}
	for r := range relays {
		if err := registerNew(ctx, r, old, nk); err != nil {
			return nil, fmt.Errorf("register the new key on %s: %w", r, err)
		}
	}
	os.Remove(s.path(fileKeyNew))
	if err := nk.Save(s.path(fileKeyNew)); err != nil {
		return nil, err
	}
	res := &RotateResult{OldID: old.ID(), ID: nk.ID(), Fingerprint: proto.Fingerprint(nk.ID(), nk.BoxPub())}
	err = s.update(func(t *tx) error { return s.rotateTx(t, old, nk, relays, o, res) })
	if err != nil {
		if cerr := s.finishRotateLocked(); cerr != nil {
			logx.For("peer").Error("could not clean up a failed rotation", "err", cerr)
		}
		return nil, err
	}
	if err := s.finishRotateLocked(); err != nil {
		return nil, err
	}
	s.rotateAudit(old, nk, o, res)
	return res, nil
}

// rotatePlan loads the current key and the relays of every live pairing,
// refusing while a rotation is in flight, a pairing is pending, or (without
// o.Force) an active peer cannot follow a rotation.
func (s *Store) rotatePlan(o RotateOpts) (*proto.Keys, map[string]bool, error) {
	old, err := proto.LoadOrCreate(s.path(fileKey))
	if err != nil {
		return nil, nil, err
	}
	if s.outboxHasKind(proto.KindRotate) {
		return nil, nil, errors.New("the last rotation has not reached every peer yet: run fleet peer sync first")
	}
	cfg, err := s.Config()
	if err != nil {
		return nil, nil, err
	}
	ps, err := s.Peers()
	if err != nil {
		return nil, nil, err
	}
	var st map[string]*peerState
	if err := readJSON(s.path(fileState), &st); err != nil {
		return nil, nil, err
	}
	var v1 []string
	relays := map[string]bool{}
	if cfg.Relay != "" {
		relays[strings.TrimRight(cfg.Relay, "/")] = true
	}
	for _, p := range ps {
		switch p.State {
		case StatePending:
			return nil, nil, fmt.Errorf("pairing %q is still pending: accept or revoke it before rotating", p.Alias)
		case StateActive:
			relays[strings.TrimRight(p.Relay, "/")] = true
			if !canRotate(st[p.ID]) {
				v1 = append(v1, p.Alias)
			}
		}
	}
	if len(v1) > 0 && !o.Force {
		return nil, nil, fmt.Errorf("%s cannot follow a key rotation (an older fleet, or no mail from it since it upgraded): ask them to upgrade and send you something, or rotate with --force to revoke those pairings and pair again", strings.Join(v1, ", "))
	}
	return old, relays, nil
}

// rotateTx, inside the store update, keeps the old key under a numbered
// file, tells every peer that can follow, revokes the rest, drops open
// invites and records the rotation in the config.
func (s *Store) rotateTx(t *tx, old, nk *proto.Keys, relays map[string]bool, o RotateOpts, res *RotateResult) error {
	epoch := t.cfg.Epoch + 1
	rot := proto.SignRotate(old, nk, epoch, o.RevokeOld)
	file := fmt.Sprintf("key.old-%d", epoch)
	os.Remove(s.path(file))
	if err := old.Save(s.path(file)); err != nil {
		return err
	}
	for i := range t.peers {
		p := &t.peers[i]
		if p.State != StateActive {
			continue
		}
		if !relays[strings.TrimRight(p.Relay, "/")] {
			return errors.New("pairings changed during the rotation: run it again")
		}
		if canRotate(t.state[p.ID]) {
			if _, err := s.queue(t, old, p, proto.Header{Kind: proto.KindRotate}, proto.Body{Rotate: &rot}, nil); err != nil {
				return err
			}
			res.Told = append(res.Told, p.Alias)
			continue
		}
		p.State = StateRevoked
		t.mark(filePeers)
		dropOutbox(s, p.ID)
		if _, err := s.queue(t, old, p, proto.Header{Kind: proto.KindRevoke}, proto.Body{}, nil); err != nil {
			return err
		}
		res.Dropped = append(res.Dropped, p.Alias)
	}
	if res.Invites = len(t.invites); res.Invites > 0 {
		t.invites = nil
		t.mark(fileInvites)
	}
	until := rot.Issued + int64(rotateGrace/time.Second)
	if o.RevokeOld {
		until = rot.Issued
	}
	t.cfg.Retired = append(t.cfg.Retired, retiredKey{File: file, ID: old.ID(), Until: until})
	t.cfg.Epoch, t.cfg.Rotating = epoch, nk.ID()
	t.mark(fileConfig)
	return nil
}

// rotateAudit notes a GitHub attestation that still names the old ID and
// audits the rotation and every pairing it revoked.
func (s *Store) rotateAudit(old, nk *proto.Keys, o RotateOpts, res *RotateResult) {
	var a *proto.Attest
	if readJSON(s.path(fileAttest), &a) == nil && a != nil && a.Fleet == old.ID() {
		res.Attested = a.GitHub
	}
	reason := "new id " + nk.ID()
	if o.RevokeOld {
		reason += ", old key revoked"
	}
	s.audit(auditRec{Direction: "local", PeerID: old.ID(), Kind: proto.KindRotate, Decision: "rotated", Reason: reason})
	for _, a := range res.Dropped {
		s.audit(auditRec{Direction: "local", Peer: a, Kind: proto.KindRevoke, Decision: "revoked", Reason: "cannot follow a key rotation"})
	}
}

func canRotate(st *peerState) bool { return st != nil && slices.Contains(st.Caps, proto.CapRotate) }

// registerNew registers nk on the relay with a one-time ticket that old (a
// registered fleet) leaves there: the v1 invite and register calls.
func registerNew(ctx context.Context, relay string, old, nk *proto.Keys) error {
	ticket := proto.RelayTicket(randHex(16))
	exp := proto.Now().Add(10 * time.Minute).Unix()
	if err := newRelay(relay, old).postJSON(ctx, proto.PathInvite, proto.InviteReq{TicketHash: proto.TicketHash(ticket), Exp: exp, Rotate: true}); err != nil {
		return err
	}
	return newRelay(relay, nk).postJSON(ctx, proto.PathRegister, proto.RegisterReq{Ticket: ticket})
}

// finishRotate completes or undoes a rotation a crash interrupted, unless a
// rotation is running right now.
func (s *Store) finishRotate() error {
	if _, err := os.Lstat(s.path(fileKeyNew)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	unlock, ok, err := s.flock(fileRotLock, true)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	return s.finishRotateLocked()
}

// finishRotateLocked, under the rotate lock: key.new whose rotation was
// queued (config.json names it) replaces key; one that was not is removed,
// with any rollover it left in the outbox and old key files nobody lists.
func (s *Store) finishRotateLocked() error {
	nk, err := proto.Load(s.path(fileKeyNew))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cfg, err := s.Config()
	if err != nil {
		return err
	}
	if cfg.Rotating == nk.ID() {
		// Rotating stays set; it only ever names a key.new.
		return os.Rename(s.path(fileKeyNew), s.path(fileKey))
	}
	names, _ := s.outItems()
	for _, n := range names {
		if it, err := readItem(n); err == nil && it.Env.Kind == proto.KindRotate {
			s.removeItem(n, it)
		}
	}
	keep := map[string]bool{}
	for _, r := range cfg.Retired {
		keep[r.File] = true
	}
	olds, _ := filepath.Glob(s.path("key.old-*"))
	for _, f := range olds {
		if !keep[filepath.Base(f)] {
			os.Remove(f)
		}
	}
	return os.Remove(s.path(fileKeyNew))
}

func (s *Store) outboxHasKind(kind string) bool {
	names, _ := s.outItems()
	for _, n := range names {
		if it, err := readItem(n); err == nil && it.Env.Kind == kind {
			return true
		}
	}
	return false
}

// keyring is this fleet's current key plus the retired ones still held.
type keyring struct {
	cur  *proto.Keys
	old  []*proto.Keys
	live []bool // old[i] is inside its grace window: poll for it
}

func (s *Store) keyring() (*keyring, error) {
	cur, err := s.Keys()
	if err != nil {
		return nil, err
	}
	cfg, err := s.Config()
	if err != nil {
		return nil, err
	}
	r := &keyring{cur: cur}
	now := proto.Now().Unix()
	for _, rk := range cfg.Retired {
		k, err := proto.Load(s.path(rk.File))
		if err != nil || k.ID() != rk.ID {
			logx.For("peer").Warn("retired key unreadable", "file", rk.File, "err", err)
			continue
		}
		r.old = append(r.old, k)
		r.live = append(r.live, now <= rk.Until)
	}
	return r, nil
}

// signer is the held key for fleet ID id, or nil.
func (r *keyring) signer(id string) *proto.Keys {
	if r.cur.ID() == id {
		return r.cur
	}
	for _, k := range r.old {
		if k.ID() == id {
			return k
		}
	}
	return nil
}

// pruneRetired deletes retired keys past their grace window once nothing in
// the outbox still needs them to reach the relay.
func (s *Store) pruneRetired() {
	cfg, err := s.Config()
	if err != nil || len(cfg.Retired) == 0 {
		return
	}
	now := proto.Now().Unix()
	needed := map[string]bool{}
	names, _ := s.outItems()
	for _, n := range names {
		if it, err := readItem(n); err == nil && it.Env.Exp >= now {
			needed[it.Env.From] = true
		}
	}
	var gone []retiredKey
	err = s.update(func(t *tx) error {
		keep := t.cfg.Retired[:0]
		for _, rk := range t.cfg.Retired {
			if rk.Until < now && !needed[rk.ID] {
				gone = append(gone, rk)
				continue
			}
			keep = append(keep, rk)
		}
		if len(gone) > 0 {
			t.cfg.Retired = keep
			t.mark(fileConfig)
		}
		return nil
	})
	if err != nil {
		logx.For("peer").Error("could not prune retired keys", "err", err)
		return
	}
	for _, rk := range gone {
		os.Remove(s.path(rk.File))
		s.audit(auditRec{Direction: "local", PeerID: rk.ID, Kind: proto.KindRotate, Decision: "old key deleted"})
	}
}

// fromPeer reports whether env comes from p: its current ID, or a retired
// one inside its grace window on mail dated no later than the rotation.
func fromPeer(p *Peer, env *proto.Envelope) bool {
	if p.ID == env.From {
		return true
	}
	now := proto.Now()
	for _, r := range p.Retired {
		if r.ID == env.From && now.Before(r.Until) && env.TS <= r.Before.Add(proto.MaxSkew).Unix() {
			return true
		}
	}
	return false
}

// retiredOf returns the pairing that retired fleet ID id inside the last
// grace window, revoked early or not.
func (t *tx) retiredOf(id string) *Peer {
	now := proto.Now()
	for i := range t.peers {
		for _, x := range t.peers[i].Retired {
			if x.ID == id && now.Before(x.Grace) {
				return &t.peers[i]
			}
		}
	}
	return nil
}

// conflictingRotate handles a validly signed rollover from a key the
// pairing already rotated away from that names another new key: two
// parties hold the old key. The pairing is revoked; it must be made again.
// It returns the alias revoked, or "".
func conflictingRotate(s *Store, t *tx, env *proto.Envelope, r *proto.Rotate) string {
	p := t.retiredOf(env.From)
	if p == nil || r == nil || r.Check(env.From) != nil || p.State == StateRevoked {
		return ""
	}
	// A redelivered rollover this pairing already followed is not a conflict.
	if r.New == p.ID || slices.ContainsFunc(p.Retired, func(x Retired) bool { return x.ID == r.New }) {
		return ""
	}
	if st := t.state[p.ID]; st != nil && st.Replay.Check(env) != nil {
		return ""
	}
	p.State = StateRevoked
	t.mark(filePeers)
	dropOutbox(s, p.ID)
	logx.For("peer").Error("conflicting key rotation: pairing revoked, pair again after checking fingerprints", "peer", p.Alias, "old", env.From, "took", p.ID, "other", r.New)
	return p.Alias
}

func (t *tx) peerFrom(env *proto.Envelope) *Peer {
	for i := range t.peers {
		if fromPeer(&t.peers[i], env) {
			return &t.peers[i]
		}
	}
	return nil
}

func noteCaps(st *peerState, b *proto.Body) {
	if len(b.Caps) > 0 && len(b.Caps) <= 16 {
		st.Caps = nil
		for _, c := range b.Caps {
			if len(c) <= 32 {
				st.Caps = append(st.Caps, c)
			}
		}
	}
}

// takeRotate moves p to the keys in r, under the store lock. It returns why
// it refused, or "".
func takeRotate(t *tx, p *Peer, env *proto.Envelope, r *proto.Rotate) string {
	if p.State != StateActive || r == nil {
		return "rotation for a pairing that is " + p.State + ", or empty"
	}
	if err := r.Check(env.From); err != nil {
		return err.Error()
	}
	st := t.st(p.ID)
	if r.Epoch <= st.Epoch || r.Epoch > st.Epoch+maxEpochStep {
		return fmt.Sprintf("rotation epoch %d is not in (%d, %d]", r.Epoch, st.Epoch, st.Epoch+maxEpochStep)
	}
	for i := range t.peers {
		q := &t.peers[i]
		if q.ID == r.New || slices.ContainsFunc(q.Retired, func(x Retired) bool { return x.ID == r.New }) {
			return "the new key already belongs to pairing " + q.Alias
		}
	}
	if err := st.Replay.Accept(env); err != nil {
		return err.Error()
	}
	st.Epoch = r.Epoch
	delete(t.state, p.ID)
	t.state[r.New] = st
	issued := time.Unix(r.Issued, 0).UTC()
	now := proto.Now()
	// Retired IDs stay listed (with Until at the rotation when revoked) until
	// their window ends, so a conflicting rollover from one is noticed.
	live := p.Retired[:0]
	for _, x := range p.Retired {
		if now.Before(x.Grace) {
			if r.RevokeOld && x.Until.After(issued) {
				x.Until = issued
			}
			live = append(live, x)
		}
	}
	until := issued.Add(rotateGrace)
	if r.RevokeOld {
		until = issued
	}
	p.Retired = append(live, Retired{ID: p.ID, Until: until, Before: issued, Grace: issued.Add(rotateGrace)})
	p.ID, p.Box, p.Fingerprint = r.New, r.Box, proto.Fingerprint(r.New, r.Box)
	if p.GitHub != nil {
		p.GitHub.Status, p.GitHub.Reason = GitHubStale, "key rotated"
		st.Attest = nil
	}
	return ""
}
