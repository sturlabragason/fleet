package proto

import (
	"errors"
	"fmt"
	"time"
)

// SeqWindow is how far behind the highest seq seen an envelope may arrive
// (the relay may redeliver or reorder after a retry).
const SeqWindow = 1024

// Replay is one peer's receive window, kept in the local store. Seen holds
// envelope ids for a full TTL after their timestamp, whatever expiry the
// sender chose, so an id can never be reused while Verify would accept it.
type Replay struct {
	MaxSeq uint64           `json:"max_seq"`
	Seen   map[string]int64 `json:"seen,omitempty"` // id -> TS+TTL
}

// Check reports whether e may be accepted, without recording it.
func (r *Replay) Check(e *Envelope) error {
	if _, ok := r.Seen[e.ID]; ok {
		return fmt.Errorf("envelope %s already received", e.ID)
	}
	if e.Exp < Now().Unix() {
		return errors.New("envelope expired")
	}
	if r.MaxSeq > SeqWindow && e.Seq < r.MaxSeq-SeqWindow {
		return fmt.Errorf("envelope seq %d is too old (latest %d)", e.Seq, r.MaxSeq)
	}
	return nil
}

// Accept checks e and records it.
func (r *Replay) Accept(e *Envelope) error {
	if err := r.Check(e); err != nil {
		return err
	}
	if r.Seen == nil {
		r.Seen = map[string]int64{}
	}
	r.Seen[e.ID] = e.TS + int64(TTL/time.Second)
	if e.Seq > r.MaxSeq {
		r.MaxSeq = e.Seq
	}
	r.Prune()
	return nil
}

// Prune drops ids past their expiry.
func (r *Replay) Prune() {
	now := Now().Unix()
	for id, exp := range r.Seen {
		if exp < now {
			delete(r.Seen, id)
		}
	}
}
