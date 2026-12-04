package peer

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// at moves the protocol clock d ahead of the real one for the rest of t.
func at(t *testing.T, d time.Duration) {
	t.Helper()
	prev := proto.Now
	proto.Now = func() time.Time { return time.Now().Add(d) }
	t.Cleanup(func() { proto.Now = prev })
}

// oldMail is mail signed and sealed with a's pre-rotation key, dated ts,
// put straight into b's relay queue.
func oldMail(t *testing.T, r *fakeRelay, oldA *proto.Keys, b Peer, seq uint64, ts int64, text string) {
	t.Helper()
	env := must(proto.Seal(oldA, b.ID, b.Box, proto.Header{Seq: seq, TS: ts, Exp: ts + int64(proto.TTL/time.Second)}, proto.Body{Parts: []proto.Part{{Text: text}}}))
	r.inject(b.ID, *env)
}

func texts(ms []Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Text)
	}
	return out
}

func TestRotateMovesPairingAndKeepsMailFlowing(t *testing.T) {
	prev := rotateGrace
	rotateGrace = 3 * time.Hour
	t.Cleanup(func() { rotateGrace = prev })
	a, b, r := pairUp(t, nil, nil, "")
	oldA := keys(t, a)
	must0(t, b.update(func(tx *tx) error { // pretend a's GitHub attestation was verified
		tx.peerByAlias("alice").GitHub = &GitHubID{User: "alice", Status: GitHubVerified}
		tx.mark(filePeers)
		return nil
	}))
	must(b.Send(t.Context(), SendReq{To: "alice", Text: "in flight to the old key"}))
	sync1(t, b)

	res := must(a.Rotate(ctx, RotateOpts{}))
	if res.OldID != oldA.ID() || res.ID == oldA.ID() || keys(t, a).ID() != res.ID || !slices.Equal(res.Told, []string{"bob"}) {
		t.Fatalf("rotate result %+v", res)
	}
	if _, err := os.Stat(a.path(fileKeyNew)); !os.IsNotExist(err) {
		t.Fatal("key.new left behind")
	}
	if fi := must(os.Stat(a.path("key.old-1"))); fi.Mode().Perm() != 0o600 {
		t.Fatalf("old key file mode %v", fi.Mode())
	}
	if got := texts(sync1(t, a).Received); !slices.Equal(got, []string{"in flight to the old key"}) {
		t.Fatalf("a after rotating got %v", got)
	}
	sync1(t, b)
	al := peerNamed(t, b, "alice")
	if al.ID != res.ID || al.Fingerprint != res.Fingerprint || len(al.Retired) != 1 || al.Retired[0].ID != oldA.ID() {
		t.Fatalf("b's pairing after rotate: %+v", al)
	}
	if al.GitHub.Status != GitHubStale || !strings.Contains(al.Identity(), "stale") {
		t.Fatalf("attestation not marked stale: %+v", al.GitHub)
	}

	must(b.Send(t.Context(), SendReq{To: "alice", Text: "to the new key"}))
	sync1(t, b)
	if got := texts(sync1(t, a).Received); !slices.Equal(got, []string{"to the new key"}) {
		t.Fatalf("a got %v", got)
	}
	must(a.Send(t.Context(), SendReq{To: "bob", Text: "from the new key"}))
	sync1(t, a)
	if got := texts(sync1(t, b).Received); !slices.Equal(got, []string{"from the new key"}) {
		t.Fatalf("b got %v", got)
	}

	// Inside the grace window b still takes mail signed by the old key, if
	// it is dated no later than the rotation.
	bob := peerNamed(t, a, "bob")
	rotAt := al.Retired[0].Before.Unix()
	oldMail(t, r, oldA, bob, 900, rotAt, "old key, before rotation")
	oldMail(t, r, oldA, bob, 901, rotAt+3600, "old key, dated after rotation")
	if got := texts(sync1(t, b).Received); !slices.Equal(got, []string{"old key, before rotation"}) {
		t.Fatalf("b in grace got %v", got)
	}

	// After the grace window the old key is refused, and a deletes it.
	at(t, 4*time.Hour)
	oldMail(t, r, oldA, bob, 902, rotAt, "old key, after grace")
	if got := sync1(t, b).Received; len(got) != 0 {
		t.Fatalf("expired old key accepted: %v", texts(got))
	}
	sync1(t, a)
	if _, err := os.Stat(a.path("key.old-1")); !os.IsNotExist(err) {
		t.Fatal("old key file kept past its grace window")
	}
	if c := must(a.Config()); len(c.Retired) != 0 {
		t.Fatalf("retired keys %+v", c.Retired)
	}
}

// rotateEnv seals a rollover from `from` to b and puts it in b's queue.
func rotateEnv(t *testing.T, r *fakeRelay, from *proto.Keys, b Peer, seq uint64, rot proto.Rotate) {
	t.Helper()
	env := must(proto.Seal(from, b.ID, b.Box, proto.Header{Kind: proto.KindRotate, Seq: seq}, proto.Body{Rotate: &rot}))
	r.inject(b.ID, *env)
}

func TestRotateRefusesForgedAndReplayed(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	oldA := keys(t, a)
	bob := peerNamed(t, a, "bob")
	other := must(proto.Generate())
	nk := must(proto.Generate())
	resign := func(rot proto.Rotate, k *proto.Keys) string {
		return base64.RawURLEncoding.EncodeToString(ed25519.Sign(k.Sign, rot.Statement()))
	}
	onlyOld := proto.SignRotate(oldA, nk, 1, false)
	onlyOld.NewSig = resign(onlyOld, other)
	onlyNew := proto.SignRotate(oldA, nk, 1, false)
	onlyNew.OldSig = resign(onlyNew, other)
	neither := proto.SignRotate(other, nk, 1, false)
	tampered := proto.SignRotate(oldA, nk, 1, false)
	tampered.Box = other.BoxPub()
	rotateEnv(t, r, oldA, bob, 100, onlyOld)
	rotateEnv(t, r, oldA, bob, 101, onlyNew)
	rotateEnv(t, r, oldA, bob, 102, neither)
	rotateEnv(t, r, oldA, bob, 103, tampered)
	rotateEnv(t, r, other, bob, 104, proto.SignRotate(other, nk, 1, false)) // a stranger
	rotateEnv(t, r, oldA, bob, 105, proto.SignRotate(oldA, nk, maxEpochStep+1, false))
	sync1(t, b)
	if al := peerNamed(t, b, "alice"); al.ID != oldA.ID() || len(al.Retired) != 0 {
		t.Fatalf("forged rollover moved the pairing: %+v", al)
	}

	// A real rotation, captured on the relay so it can be replayed.
	res := must(a.Rotate(ctx, RotateOpts{}))
	sync1(t, a)
	r.mu.Lock()
	captured := slices.Clone(r.envs[bob.ID])
	r.mu.Unlock()
	sync1(t, b)
	if al := peerNamed(t, b, "alice"); al.ID != res.ID {
		t.Fatalf("real rollover not taken: %+v", al)
	}
	for _, e := range captured {
		r.inject(bob.ID, e)
	}
	// A second rollover from the new key that reuses epoch 1.
	rotateEnv(t, r, keys(t, a), bob, 201, proto.SignRotate(keys(t, a), nk, 1, false))
	sync1(t, b)
	if al := peerNamed(t, b, "alice"); al.ID != res.ID || len(al.Retired) != 1 || al.State != StateActive {
		t.Fatalf("replayed rollover changed the pairing: %+v", al)
	}
	if rc := must(os.ReadFile(b.path(fileAudit))); strings.Count(string(rc), `"decision":"rotate"`) != 1 {
		t.Fatalf("want exactly one accepted rotation in b's audit log:\n%s", rc)
	}
	// A second rotation, then the first rollover redelivered: not a conflict.
	res2 := must(a.Rotate(ctx, RotateOpts{}))
	sync1(t, a)
	sync1(t, b)
	for _, e := range captured {
		r.inject(bob.ID, e)
	}
	sync1(t, b)
	if al := peerNamed(t, b, "alice"); al.ID != res2.ID || al.State != StateActive || len(al.Retired) != 2 {
		t.Fatalf("redelivered first rollover: %+v", al)
	}
	// Someone else holding the old key sends their own rollover: two
	// parties have the old key, so the pairing is revoked, not moved.
	rotateEnv(t, r, oldA, bob, 200, proto.SignRotate(oldA, nk, 2, false))
	sync1(t, b)
	if al := peerNamed(t, b, "alice"); al.ID != res2.ID || al.State != StateRevoked {
		t.Fatalf("conflicting rollover: %+v", al)
	}
	// A retired key cannot pair again.
	if err := b.update(func(tx *tx) error { return checkNew(tx, "x", oldA.ID()) }); err == nil || !strings.Contains(err.Error(), "rotated away") {
		t.Fatalf("pairing with a retired key: %v", err)
	}
}

func TestRotateRefusesV1PeersUnlessForced(t *testing.T) {
	a, b, _ := pairUp(t, nil, nil, "")
	bID := peerNamed(t, a, "bob").ID
	must0(t, a.update(func(tx *tx) error { // bob never said it understands rotate
		tx.st(bID).Caps = nil
		return nil
	}))
	if _, err := a.Rotate(ctx, RotateOpts{}); err == nil || !strings.Contains(err.Error(), "bob") {
		t.Fatalf("rotation with a v1 peer: %v", err)
	}
	if _, err := os.Stat(a.path(fileKeyNew)); !os.IsNotExist(err) {
		t.Fatal("refused rotation left key.new")
	}
	old := keys(t, a).ID()
	res := must(a.Rotate(ctx, RotateOpts{Force: true}))
	if !slices.Equal(res.Dropped, []string{"bob"}) || len(res.Told) != 0 || keys(t, a).ID() == old {
		t.Fatalf("forced rotate %+v", res)
	}
	if p := peerNamed(t, a, "bob"); p.State != StateRevoked {
		t.Fatalf("v1 peer state %s", p.State)
	}
	sync1(t, a)
	sync1(t, b)
	if p := peerNamed(t, b, "alice"); p.State != StateRevoked {
		t.Fatalf("v1 peer not told: %s", p.State)
	}
}

func TestRotateRevokeOld(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	oldA := keys(t, a)
	bob := peerNamed(t, a, "bob")
	must(a.Rotate(ctx, RotateOpts{RevokeOld: true}))
	sync1(t, a)
	sync1(t, b)
	al := peerNamed(t, b, "alice")
	if al.ID == oldA.ID() || len(al.Retired) != 1 || al.Retired[0].Until.After(al.Retired[0].Before) {
		t.Fatalf("pairing after revoke-old: %+v", al)
	}
	oldMail(t, r, oldA, bob, 500, proto.Now().Unix()-60, "old key after revoke")
	if got := sync1(t, b).Received; len(got) != 0 {
		t.Fatalf("revoked old key accepted: %v", texts(got))
	}
	at(t, 2*time.Second)
	sync1(t, a)
	if _, err := os.Stat(a.path("key.old-1")); !os.IsNotExist(err) {
		t.Fatal("revoked old key kept on disk")
	}
}

func TestRotateCrashRecovery(t *testing.T) {
	s := newStore(t)
	cur := keys(t, s)
	nk := must(proto.Generate())
	// key.new without a queued rotation is thrown away.
	must0(t, nk.Save(s.path(fileKeyNew)))
	if keys(t, s).ID() != cur.ID() {
		t.Fatal("uncommitted key.new was adopted")
	}
	if _, err := os.Stat(s.path(fileKeyNew)); !os.IsNotExist(err) {
		t.Fatal("uncommitted key.new kept")
	}
	// key.new named by config.json is the committed key.
	must0(t, nk.Save(s.path(fileKeyNew)))
	must0(t, s.update(func(tx *tx) error { tx.cfg.Rotating = nk.ID(); tx.mark(fileConfig); return nil }))
	if keys(t, s).ID() != nk.ID() {
		t.Fatal("committed key.new not adopted")
	}
}

func must0(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
