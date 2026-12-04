package proto

import (
	"crypto/ed25519"
	"errors"
	"fmt"
)

// Key rotation (ADR-116 c). A fleet that rotates sends each peer a KindRotate
// envelope from its old ID whose body carries a Rotate: the new fleet ID and
// X25519 key, signed by the old key and by the new one. The fleet ID changes
// with the key; the relay sees an ordinary new fleet, registered by a ticket
// the old ID issued.
const (
	KindRotate      = "rotate"
	rotateHeader    = "fleet-peer-rotate-v1"
	CapRotate       = "rotate" // in Body.Caps: this fleet follows a KindRotate
	MaxRotateFuture = MaxSkew
)

// Caps is what this build understands beyond v1, sent in every body so a
// peer can tell before rotating whether this fleet would follow, and before
// sharing its board whether this fleet keeps it.
var Caps = []string{CapRotate, CapBoard}

// Rotate moves a pairing from Old to New.
type Rotate struct {
	Old       string `json:"old"`   // fleet ID being retired
	New       string `json:"new"`   // fleet ID taking over
	Box       string `json:"box"`   // New's X25519 key
	Epoch     uint64 `json:"epoch"` // rotations so far, this one included
	Issued    int64  `json:"issued"`
	RevokeOld bool   `json:"revoke_old,omitempty"` // drop Old now: no grace window
	OldSig    string `json:"old_sig"`
	NewSig    string `json:"new_sig"`
}

// Statement is the exact bytes both keys sign.
func (r Rotate) Statement() []byte {
	rv := 0
	if r.RevokeOld {
		rv = 1
	}
	return fmt.Appendf(nil, "%s\nold %s\nnew %s\nbox %s\nepoch %d\nissued %d\nrevoke-old %d\n",
		rotateHeader, r.Old, r.New, r.Box, r.Epoch, r.Issued, rv)
}

// SignRotate builds the rollover from old to nw, signed by both.
func SignRotate(old, nw *Keys, epoch uint64, revokeOld bool) Rotate {
	r := Rotate{Old: old.ID(), New: nw.ID(), Box: nw.BoxPub(), Epoch: epoch, Issued: Now().Unix(), RevokeOld: revokeOld}
	st := r.Statement()
	r.OldSig = b64.EncodeToString(ed25519.Sign(old.Sign, st))
	r.NewSig = b64.EncodeToString(ed25519.Sign(nw.Sign, st))
	return r
}

// Check verifies that r retires from (the envelope's sender), names a
// different, well-formed new key, was issued within the last TTL and not in
// the future, and carries valid signatures by both the old and the new key.
func (r Rotate) Check(from string) error {
	if r.Old != from {
		return errors.New("rotation names another fleet")
	}
	oldPub, err := ParseID(r.Old)
	if err != nil {
		return err
	}
	newPub, err := ParseID(r.New)
	if err != nil {
		return err
	}
	if r.New == r.Old {
		return errors.New("rotation to the same key")
	}
	if _, err := ParseBox(r.Box); err != nil {
		return err
	}
	if r.Epoch == 0 {
		return errors.New("rotation epoch is zero")
	}
	now := Now()
	if r.Issued > now.Add(MaxRotateFuture).Unix() || r.Issued < now.Add(-TTL).Unix() {
		return errors.New("rotation issued-at out of range")
	}
	st := r.Statement()
	for _, c := range []struct {
		pub ed25519.PublicKey
		sig string
		who string
	}{{oldPub, r.OldSig, "old"}, {newPub, r.NewSig, "new"}} {
		sig, err := b64.DecodeString(c.sig)
		if err != nil || !ed25519.Verify(c.pub, st, sig) {
			return fmt.Errorf("rotation is not signed by the %s key", c.who)
		}
	}
	return nil
}

// Grace is how long a peer keeps accepting mail signed by a retired key, and
// the rotating fleet keeps the retired private keys to open mail sealed to
// them: the relay TTL, so anything in flight at the rotation still lands.
const Grace = TTL
