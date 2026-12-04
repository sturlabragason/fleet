package peer

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/peer/proto"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// Files under Store.Dir.
const (
	fileKey       = "key"
	fileKeyNew    = "key.new" // a rotation's new key until it is committed
	fileRotLock   = "rotate.lock"
	fileConfig    = "config.json"
	filePeers     = "peers.json"
	fileState     = "state.json"
	fileInvites   = "invites.json"
	fileApprovals = "approvals.json"
	fileInbox     = "inbox.jsonl"
	fileUnread    = "unread.json"
	fileAttest    = "attest.json"
	fileAudit     = "audit.jsonl"
	fileBoards    = "boards.json"
	fileLock      = "lock"
	filePumpLock  = "pump.lock"
	dirOutbox     = "outbox"
	dirStaging    = "staging"
)

// Config is config.json.
type Config struct {
	Relay    string       `json:"relay,omitempty"`    // default relay, remembered from the first invite or join
	Epoch    uint64       `json:"epoch,omitempty"`    // key rotations so far (ADR-116 c)
	Rotating string       `json:"rotating,omitempty"` // fleet ID in key.new once its rotation is queued
	Retired  []retiredKey `json:"retired,omitempty"`  // this fleet's old keys, kept for the grace window
}

// retiredKey is one of this fleet's old key files, key.old-<epoch> (0600).
type retiredKey struct {
	File  string `json:"file"`
	ID    string `json:"id"`
	Until int64  `json:"until"` // unix; polled and used to open mail until then
}

// peerState is the per-peer protocol state, kept out of peers.json.
type peerState struct {
	SendSeq uint64        `json:"send_seq"`
	Inviter bool          `json:"inviter,omitempty"` // this side issued the invite`
	Replay  proto.Replay  `json:"replay"`
	Attest  *proto.Attest `json:"attest,omitempty"` // the peer's latest GitHub attestation
	Caps    []string      `json:"caps,omitempty"`   // what the peer said it understands (ADR-116 c)
	Epoch   uint64        `json:"epoch,omitempty"`  // the peer's last rotation epoch
	// The board last sent to the peer (ADR-116 d): its hash and when.
	BoardHash string `json:"board_hash,omitempty"`
	BoardAt   int64  `json:"board_at,omitempty"`
}

// invite is one live invite from invites.json. Secret never leaves this file
// except in the printed token.
type invite struct {
	Secret  string   `json:"secret"`
	Exp     int64    `json:"exp"`
	Relay   string   `json:"relay"`
	Scope   []string `json:"scope,omitempty"`
	Admiral string   `json:"admiral"`
	Label   string   `json:"label,omitempty"`
	Created int64    `json:"created"`
}

// approval is one approvals.json entry: the public Approval plus what
// Approve needs to re-check and seal.
type approval struct {
	Approval
	EnvID  string     `json:"env_id"`
	Kind   string     `json:"kind"`
	Hashes []fileHash `json:"hashes"`
}

type fileHash struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Open returns the store under the fleet home (logx.Home()), creating the
// directory 0700.
func Open(home string) (*Store, error) {
	dir := filepath.Join(home, "peer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{Dir: dir}, nil
}

func (s *Store) path(name string) string { return filepath.Join(s.Dir, name) }

// Keys loads this fleet's keys, creating them on first use.
// A rotation interrupted after it was queued is finished first.
func (s *Store) Keys() (*proto.Keys, error) {
	if err := s.finishRotate(); err != nil {
		return nil, err
	}
	return proto.LoadOrCreate(s.path(fileKey))
}

// Self returns this fleet's ID and fingerprint.
func (s *Store) Self() (id, fingerprint string, err error) {
	k, err := s.Keys()
	if err != nil {
		return "", "", err
	}
	return k.ID(), proto.Fingerprint(k.ID(), k.BoxPub()), nil
}

// Config reads config.json.
func (s *Store) Config() (Config, error) {
	var c Config
	err := readJSON(s.path(fileConfig), &c)
	return c, err
}

// Peers lists pairings.
func (s *Store) Peers() ([]Peer, error) {
	var ps []Peer
	err := readJSON(s.path(filePeers), &ps)
	return ps, err
}

// readJSON fills v from path; a missing file leaves v alone. A file that does
// not parse is an error: callers fail closed rather than starting empty.
func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s does not parse (%w): fix or move it aside; until then fleet peer refuses to run", path, err)
	}
	return nil
}

// writeAtomic writes data 0600 via a temp file, fsync and rename.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(b, '\n'))
}

// appendLine appends one JSON line 0600 and fsyncs it.
func appendLine(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|oNoFollow, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// flock takes an exclusive lock on name; nonblock returns ok=false when it is
// held elsewhere.
func (s *Store) flock(name string, nonblock bool) (unlock func(), ok bool, err error) {
	lf, err := os.OpenFile(s.path(name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	how := sysx.LockEx
	if nonblock {
		how |= sysx.LockNB
	}
	if err := sysx.Flock(lf, how); err != nil {
		lf.Close()
		if nonblock && wouldBlock(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() {
		_ = sysx.Flock(lf, sysx.LockUn)
		lf.Close()
	}, true, nil
}

// tx is the loaded mutable state; update saves what changed.
type tx struct {
	s         *Store
	cfg       Config
	peers     []Peer
	state     map[string]*peerState // by fleet ID
	invites   []invite
	approvals []approval
	dirty     map[string]bool
}

func (t *tx) mark(file string) { t.dirty[file] = true }

func (t *tx) peerByAlias(alias string) *Peer {
	for i := range t.peers {
		if t.peers[i].Alias == alias {
			return &t.peers[i]
		}
	}
	return nil
}

func (t *tx) peerByID(id string) *Peer {
	for i := range t.peers {
		if t.peers[i].ID == id {
			return &t.peers[i]
		}
	}
	return nil
}

func (t *tx) st(id string) *peerState {
	ps := t.state[id]
	if ps == nil {
		ps = &peerState{}
		t.state[id] = ps
	}
	t.mark(fileState)
	return ps
}

// update runs fn under the store lock with every state file loaded, then
// writes back the ones fn changed. An unreadable file aborts before fn.
func (s *Store) update(fn func(*tx) error) error {
	unlock, _, err := s.flock(fileLock, false)
	if err != nil {
		return err
	}
	defer unlock()
	t := &tx{s: s, state: map[string]*peerState{}, dirty: map[string]bool{}}
	for _, l := range []struct {
		f string
		v any
	}{{fileConfig, &t.cfg}, {filePeers, &t.peers}, {fileState, &t.state}, {fileInvites, &t.invites}, {fileApprovals, &t.approvals}} {
		if err := readJSON(s.path(l.f), l.v); err != nil {
			return err
		}
	}
	if t.state == nil {
		t.state = map[string]*peerState{}
	}
	if err := fn(t); err != nil {
		return err // nothing half-done is saved
	}
	for _, w := range []struct {
		f string
		v any
	}{{fileConfig, t.cfg}, {filePeers, t.peers}, {fileState, t.state}, {fileInvites, t.invites}, {fileApprovals, t.approvals}} {
		if t.dirty[w.f] {
			if err := writeJSON(s.path(w.f), w.v); err != nil {
				return err
			}
		}
	}
	return nil
}

// auditRec is one audit.jsonl line.
type auditRec struct {
	Time      time.Time `json:"time"`
	Direction string    `json:"dir"` // in, out, local
	Peer      string    `json:"peer,omitempty"`
	PeerID    string    `json:"peer_id,omitempty"`
	Env       string    `json:"env,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Sizes     []int64   `json:"sizes,omitempty"`
	SHA256    []string  `json:"sha256,omitempty"`
	Decision  string    `json:"decision"`
	Reason    string    `json:"reason,omitempty"`
}

func (s *Store) audit(r auditRec) {
	r.Time = time.Now().UTC()
	_ = appendLine(s.path(fileAudit), r)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
