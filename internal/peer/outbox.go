package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// outItem is one outbox/<n>.json: a sealed envelope waiting to be posted
// after its blobs (outbox/<blob id>.blob) are uploaded.
type outItem struct {
	Relay string          `json:"relay"`
	Peer  string          `json:"peer"` // fleet ID
	Env   *proto.Envelope `json:"env"`
	Blobs []string        `json:"blobs,omitempty"`
}

type sealedBlob struct {
	ID string
	CT []byte
}

func (s *Store) outDir() (string, error) {
	d := s.path(dirOutbox)
	return d, os.MkdirAll(d, 0o700)
}

// queue seals body to p with the next send seq and writes it to the outbox.
// It runs inside update.
func (s *Store) queue(t *tx, k *proto.Keys, p *Peer, h proto.Header, body proto.Body, blobs []sealedBlob) (*proto.Envelope, error) {
	st := t.st(p.ID)
	h.Seq = st.SendSeq + 1
	env, err := proto.Seal(k, p.ID, p.Box, h, body)
	if err != nil {
		return nil, err
	}
	dir, err := s.outDir()
	if err != nil {
		return nil, err
	}
	// Save the seq before the envelope exists on disk: a crash then leaves a
	// gap, never a reused seq the peer would drop as a replay.
	st.SendSeq = h.Seq
	t.mark(fileState)
	if err := writeJSON(s.path(fileState), t.state); err != nil {
		return nil, err
	}
	it := outItem{Relay: p.Relay, Peer: p.ID, Env: env}
	for _, b := range blobs {
		if err := writeAtomic(filepath.Join(dir, b.ID+".blob"), b.CT); err != nil {
			return nil, err
		}
		it.Blobs = append(it.Blobs, b.ID)
	}
	data, _ := json.Marshal(it)
	// Names sort in send order: seq is per peer, the time prefix orders peers.
	name := fmt.Sprintf("%020d-%s.json", proto.Now().UnixNano(), env.ID)
	if err := writeAtomic(filepath.Join(dir, name), data); err != nil {
		return nil, err
	}
	return env, nil
}

func (s *Store) outItems() ([]string, error) {
	dir, err := s.outDir()
	if err != nil {
		return nil, err
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(names)
	return names, err
}

func readItem(path string) (*outItem, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var it outItem
	if err := json.Unmarshal(b, &it); err != nil || it.Env == nil {
		return nil, fmt.Errorf("outbox item %s is broken", filepath.Base(path))
	}
	return &it, nil
}

func (s *Store) removeItem(path string, it *outItem) {
	for _, b := range it.Blobs {
		os.Remove(filepath.Join(filepath.Dir(path), b+".blob"))
	}
	os.Remove(path)
}

// dropOutbox removes everything still queued for a peer (on revoke).
func dropOutbox(s *Store, peerID string) {
	names, _ := s.outItems()
	for _, n := range names {
		if it, err := readItem(n); err == nil && it.Peer == peerID {
			s.removeItem(n, it)
		}
	}
}

// flush posts the outbox in order. A transient failure stops that relay's
// queue (keeping the order); a permanent one drops the item and audits it.
func (s *Store) flush(ctx context.Context, ring *keyring) (int, error) {
	names, err := s.outItems()
	if err != nil {
		return 0, err
	}
	sent := 0
	stuck := map[string]error{}
	for _, n := range names {
		it, err := readItem(n)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			s.audit(auditRec{Direction: "out", Decision: "dropped", Reason: err.Error()})
			os.Remove(n)
			continue
		}
		if stuck[it.Relay] != nil {
			continue
		}
		k := ring.signer(it.Env.From)
		if k == nil {
			s.audit(auditRec{Direction: "out", PeerID: it.Peer, Env: it.Env.ID, Kind: it.Env.Kind, Decision: "dropped", Reason: "signed by a key this fleet no longer holds"})
			s.removeItem(n, it)
			continue
		}
		rc := newRelay(it.Relay, k)
		err = s.post(ctx, rc, n, it)
		if err == nil {
			sent++
			s.audit(auditRec{Direction: "out", PeerID: it.Peer, Env: it.Env.ID, Kind: it.Env.Kind, Sizes: []int64{int64(it.Env.Size())}, Decision: "sent"})
			s.removeItem(n, it)
			continue
		}
		if permanent(err) {
			s.audit(auditRec{Direction: "out", PeerID: it.Peer, Env: it.Env.ID, Kind: it.Env.Kind, Decision: "dropped", Reason: err.Error()})
			s.removeItem(n, it)
			continue
		}
		stuck[it.Relay] = err
	}
	var errs []string
	for r, e := range stuck {
		errs = append(errs, r+": "+e.Error())
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return sent, errors.New("outbox: " + strings.Join(errs, "; "))
	}
	return sent, nil
}

func (s *Store) post(ctx context.Context, rc *relayClient, path string, it *outItem) error {
	for _, b := range it.Blobs {
		ct, err := os.ReadFile(filepath.Join(filepath.Dir(path), b+".blob"))
		if err != nil {
			return &relayError{Status: 400, Msg: "blob missing from outbox: " + err.Error()}
		}
		if err := rc.putBlob(ctx, b, ct); err != nil {
			return err
		}
	}
	return rc.postJSON(ctx, proto.PathEnv, it.Env)
}
