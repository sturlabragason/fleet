package peer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// MaxStaged caps the bytes one received message may stage.
const MaxStaged = 100 << 20

// Per-peer receive limits (vars so tests can lower them). Mail over one is
// dropped, audited and acked.
var (
	maxStagedPerPeer int64 = 1 << 30 // bytes staged for one peer, all messages
	maxInboxPerPeer        = 10000   // messages from one peer in the inbox
)

// envIDRe is the shape of proto.NewID; blobIDRe of a relay blob id.
var (
	envIDRe  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	blobIDRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func sniff(b []byte) string { return http.DetectContentType(b) }

// Sync runs one pump pass: send the outbox, long-poll the relay up to wait,
// open, stage and file what arrived, ack it. When another pump (the
// overview, an admiral's MCP server, `fleet peer sync`) is mid-pass it
// returns an empty result at once: that pump delivers.
func (s *Store) Sync(ctx context.Context, wait time.Duration) (SyncResult, error) {
	var res SyncResult
	unlock, ok, err := s.flock(filePumpLock, true)
	if err != nil || !ok {
		return res, err
	}
	defer unlock()
	if _, err := s.Peers(); err != nil {
		return res, err
	}
	ring, err := s.keyring()
	if err != nil {
		return res, err
	}
	sent, ferr := s.flush(ctx, ring)
	res.Sent = sent
	relays, err := s.relays()
	if err != nil {
		return res, err
	}
	type polled struct {
		relay string
		k     *proto.Keys
		envs  []proto.Envelope
		err   error
	}
	// Poll as this fleet and, inside their grace window, as its retired keys:
	// mail sealed to an old key still opens.
	var out []polled
	for _, r := range relays {
		out = append(out, polled{relay: r, k: ring.cur})
		for i, k := range ring.old {
			if ring.live[i] {
				out = append(out, polled{relay: r, k: k})
			}
		}
	}
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() {
			out[i].envs, out[i].err = newRelay(out[i].relay, out[i].k).poll(ctx, wait)
		})
	}
	wg.Wait()
	errs := []string{}
	if ferr != nil {
		errs = append(errs, ferr.Error())
	}
	for _, p := range out {
		if p.err != nil {
			errs = append(errs, p.err.Error())
			continue
		}
		rc := newRelay(p.relay, p.k)
		var ack []string
		for i := range p.envs {
			r := s.receive(ctx, p.k, rc, &p.envs[i])
			if r.msg != nil {
				res.Received = append(res.Received, *r.msg)
			}
			if r.paired != "" {
				res.Paired = append(res.Paired, r.paired)
			}
			if r.ack {
				ack = append(ack, p.envs[i].ID)
			}
		}
		if len(ack) > 0 {
			if err := rc.postJSON(ctx, proto.PathAck, proto.AckReq{IDs: ack}); err != nil {
				errs = append(errs, err.Error())
			}
		}
	}
	s.verifyDue(ctx)
	// A pairing step queues a reply (accept, revoke); send it now.
	if len(res.Paired) > 0 {
		if n, err := s.flush(ctx, ring); err == nil {
			res.Sent += n
		}
	}
	s.pruneRetired()
	if len(errs) > 0 {
		return res, errors.New(strings.Join(errs, "; "))
	}
	return res, nil
}

// relays is the configured relay plus every non-revoked peer's, deduped.
func (s *Store) relays() ([]string, error) {
	c, err := s.Config()
	if err != nil {
		return nil, err
	}
	ps, err := s.Peers()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	add := func(r string) {
		r = strings.TrimRight(r, "/")
		if r != "" && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	add(c.Relay)
	for _, p := range ps {
		if p.State != StateRevoked {
			add(p.Relay)
		}
	}
	sort.Strings(out)
	return out, nil
}

type recvResult struct {
	msg    *Message
	paired string
	ack    bool
}

// receive handles one polled envelope. Anything that can never be accepted
// is dropped, audited and acked; a transient failure (a blob fetch) is left
// on the relay for the next pass.
func (s *Store) receive(ctx context.Context, k *proto.Keys, rc *relayClient, env *proto.Envelope) recvResult {
	rec := &auditRec{Direction: "in", PeerID: env.From, Env: env.ID, Kind: env.Kind, Sizes: []int64{int64(env.Size())}}
	drop := func(why string) recvResult {
		rec.Decision, rec.Reason = "dropped", why
		s.audit(*rec)
		logx.For("peer").Warn("dropped remote envelope", "env", env.ID, "from", env.From, "reason", why)
		return recvResult{ack: true}
	}
	if !envIDRe.MatchString(env.ID) {
		return drop("malformed envelope id") // it names a staging dir
	}
	body, err := proto.Open(k, env)
	if err != nil {
		return drop(err.Error())
	}
	switch env.Kind {
	case proto.KindPair:
		return s.recvPair(env, body, *rec, drop)
	case proto.KindAccept, proto.KindRevoke, proto.KindAttest, proto.KindRotate:
		return s.recvControl(env, body, *rec, drop)
	case proto.KindBoard:
		return s.recvBoard(env, body, *rec, drop)
	case proto.KindMessage, proto.KindStatus, proto.KindFile:
		return s.recvMessage(ctx, rc, env, body, rec, drop)
	default:
		return drop("unknown kind " + env.Kind)
	}
}

// recvMessage files a message, status or file envelope in the inbox,
// staging its files first. rec gains the staged files' sizes and hashes,
// so a later drop audits them too.
func (s *Store) recvMessage(ctx context.Context, rc *relayClient, env *proto.Envelope, body *proto.Body, rec *auditRec, drop func(string) recvResult) recvResult {
	if body.Pair != nil {
		return drop("pairing data in a message")
	}
	// Cheap checks before fetching blobs; repeated under the lock in fileMessage.
	p, err := s.knownActive(env)
	if err != nil {
		return drop(err.Error())
	}
	text, files, total, why := msgParts(body)
	if why != "" {
		return drop(why)
	}
	if why, err := s.overLimit(p, env.ID, total); err != nil {
		logx.For("peer").Error("could not check the inbox; will retry", "env", env.ID, "err", err)
		return recvResult{}
	} else if why != "" {
		return drop(why)
	}
	var tmp string
	var staged []StagedFile
	if len(files) > 0 {
		tmp, staged, err = s.stage(ctx, rc, p.Alias, env.ID, files)
		if err != nil {
			if tmp != "" {
				os.RemoveAll(tmp)
			}
			if _, ok := errors.AsType[transientErr](err); ok {
				logx.For("peer").Warn("blob fetch failed; will retry", "env", env.ID, "err", err)
				return recvResult{}
			}
			return drop(err.Error())
		}
		for _, f := range staged {
			rec.Sizes = append(rec.Sizes, f.Size)
			rec.SHA256 = append(rec.SHA256, f.SHA256)
		}
	}
	msg, why, final, err := s.fileMessage(env, body, strings.Join(text, "\n\n"), tmp, staged)
	if err != nil && msg != nil {
		// The inbox line is on disk, so the message is delivered and its
		// files stay; a redelivery is dropped by the inbox id check.
		logx.For("peer").Error("filed remote message but could not save peer state", "env", env.ID, "err", err)
	} else if err != nil {
		if tmp != "" {
			os.RemoveAll(tmp)
		}
		if final != "" {
			os.RemoveAll(final)
		}
		logx.For("peer").Error("could not file remote message; will retry", "env", env.ID, "err", err)
		return recvResult{}
	}
	if msg == nil {
		if tmp != "" {
			os.RemoveAll(tmp)
		}
		return drop(why)
	}
	rec.Peer, rec.Decision = msg.Peer, "delivered"
	s.audit(*rec)
	return recvResult{msg: msg, ack: true}
}

// msgParts collects a message body's text and file parts; why is non-empty
// when a part or the total is malformed or over a limit.
func msgParts(body *proto.Body) (text []string, files []*proto.FilePart, total int64, why string) {
	for _, part := range body.Parts {
		if part.Text != "" {
			text = append(text, part.Text)
		}
		if part.File != nil {
			files = append(files, part.File)
			if !blobIDRe.MatchString(part.File.Blob) {
				return nil, nil, 0, "malformed blob id"
			}
			if part.File.Size < 0 || part.File.Size > maxPlain {
				return nil, nil, 0, "file part size out of range"
			}
			total += part.File.Size
		}
	}
	if len(files) > MaxFiles {
		return nil, nil, 0, fmt.Sprintf("%d files, over the %d limit", len(files), MaxFiles)
	}
	if total > MaxStaged {
		return nil, nil, 0, fmt.Sprintf("%d bytes of files, over the %d limit", total, MaxStaged)
	}
	return text, files, total, ""
}

// fileMessage, under the store lock, rechecks the sender, the inbox and
// replay, moves the staged files from tmp to their final dir and appends
// the inbox line. msg is nil with why set when the envelope is dropped;
// final is the files' dir once the rename was tried.
func (s *Store) fileMessage(env *proto.Envelope, body *proto.Body, text, tmp string, staged []StagedFile) (msg *Message, why, final string, err error) {
	err = s.update(func(t *tx) error {
		pp := t.peerFrom(env)
		if pp == nil || pp.State != StateActive {
			why = "sender is not an active peer"
			return nil
		}
		has, n, err := s.inboxHas(pp.ID, env.ID)
		if err != nil {
			return err
		}
		if has {
			why = "envelope id already delivered"
			return nil
		}
		if n >= maxInboxPerPeer {
			why = fmt.Sprintf("inbox holds %d messages from this peer, the limit", n)
			return nil
		}
		st := t.st(pp.ID)
		if err := st.Replay.Accept(env); err != nil {
			why = err.Error()
			return nil //nolint:nilerr // a replayed envelope is dropped; why records it
		}
		noteCaps(st, body)
		pp.LastSeen = time.Now().UTC()
		t.mark(filePeers)
		m := Message{ID: env.ID, Peer: pp.Alias, PeerID: pp.ID, Admiral: pp.Admiral, Thread: env.Thread, Kind: env.Kind,
			Received: time.Now().UTC(), Text: text}
		if tmp != "" {
			final = filepath.Join(filepath.Dir(tmp), env.ID)
			if fi, err := os.Lstat(final); err == nil && fi.IsDir() {
				// No inbox record has this id (checked above): a pass that
				// crashed between the rename and the inbox append left it.
				os.RemoveAll(final)
			}
			if err := os.Rename(tmp, final); err != nil {
				return err
			}
			for _, f := range staged {
				f.Path = filepath.Join(final, f.Name)
				m.Files = append(m.Files, f)
			}
		}
		if err := s.appendInbox(m); err != nil {
			return err
		}
		msg = &m
		return nil
	})
	return msg, why, final, err
}

// knownActive returns the sender if it is an active peer and env passes the
// replay window (without recording it).
func (s *Store) knownActive(env *proto.Envelope) (*Peer, error) {
	ps, err := s.Peers()
	if err != nil {
		return nil, err
	}
	var st map[string]*peerState
	if err := readJSON(s.path(fileState), &st); err != nil {
		return nil, err
	}
	for i := range ps {
		if !fromPeer(&ps[i], env) {
			continue
		}
		if ps[i].State != StateActive {
			return nil, fmt.Errorf("sender %s is %s", ps[i].Alias, ps[i].State)
		}
		if x := st[ps[i].ID]; x != nil {
			if err := x.Replay.Check(env); err != nil {
				return nil, err
			}
		}
		return &ps[i], nil
	}
	return nil, errors.New("sender is not a paired fleet")
}

type transientErr struct{ error }

func (e transientErr) Unwrap() error { return e.error }

// stage fetches, decrypts and checks each blob and writes it into a fresh
// temp dir under staging/<alias>/. Files are 0600, never executable, and
// created with O_EXCL|O_NOFOLLOW.
func (s *Store) stage(ctx context.Context, rc *relayClient, alias, envID string, files []*proto.FilePart) (string, []StagedFile, error) {
	if err := ValidAlias(alias); err != nil {
		return "", nil, err
	}
	root := s.path(dirStaging)
	for _, d := range []string{root, filepath.Join(root, alias)} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", nil, err
		}
		if fi, err := os.Lstat(d); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return "", nil, transientErr{fmt.Errorf("staging dir %s is not a plain directory", d)}
		}
	}
	tmp, err := os.MkdirTemp(filepath.Join(root, alias), ".tmp-"+envID+"-")
	if err != nil {
		return "", nil, transientErr{err}
	}
	used := map[string]bool{}
	var out []StagedFile
	for _, fp := range files {
		ct, err := rc.getBlob(ctx, fp.Blob)
		if err != nil {
			if permanent(err) {
				return tmp, nil, err
			}
			return tmp, nil, transientErr{err}
		}
		pt, err := proto.OpenBlob(ct, fp.Blob, fp.Key)
		if err != nil {
			return tmp, nil, err
		}
		sum := sha256.Sum256(pt)
		if hex.EncodeToString(sum[:]) != fp.SHA256 || int64(len(pt)) != fp.Size {
			return tmp, nil, fmt.Errorf("file %q does not match its size or sha256", fp.Name)
		}
		name := uniqueName(SanitizeName(fp.Name), used)
		f, err := os.OpenFile(filepath.Join(tmp, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL|oNoFollow, 0o600)
		if err != nil {
			return tmp, nil, transientErr{err}
		}
		_, werr := f.Write(pt)
		if serr := f.Sync(); werr == nil {
			werr = serr
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return tmp, nil, transientErr{werr}
		}
		out = append(out, StagedFile{Name: name, MIME: sniff(pt), Size: int64(len(pt)), SHA256: fp.SHA256})
	}
	return tmp, out, nil
}

// SanitizeName turns a remote file name into a safe local basename: no
// directories, no leading dots, no control or path characters, at most 100
// bytes.
func SanitizeName(n string) string {
	n = strings.ReplaceAll(n, "\\", "/")
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:]
	}
	n = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || r == '/' || r == 0 || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, n)
	n = strings.TrimLeft(strings.TrimSpace(n), ".")
	for len(n) > 100 {
		_, sz := utf8.DecodeLastRuneInString(n)
		n = n[:len(n)-sz]
	}
	if n == "" {
		n = "file"
	}
	return n
}

func uniqueName(n string, used map[string]bool) string {
	if !used[n] {
		used[n] = true
		return n
	}
	ext := filepath.Ext(n)
	base := strings.TrimSuffix(n, ext)
	for i := 2; ; i++ {
		c := fmt.Sprintf("%s-%d%s", base, i, ext)
		if !used[c] {
			used[c] = true
			return c
		}
	}
}

// recvPair accepts a join from an unknown fleet that proves it holds a live
// invite's secret. The invite is consumed and the peer waits for accept.
func (s *Store) recvPair(env *proto.Envelope, body *proto.Body, rec auditRec, drop func(string) recvResult) recvResult {
	pr := body.Pair
	if pr == nil || pr.Proof == "" {
		return drop("pairing envelope without a proof")
	}
	if _, err := proto.ParseBox(pr.Box); err != nil {
		return drop("pairing envelope with a bad key")
	}
	var alias, why string
	err := s.update(func(t *tx) error {
		if p := t.peerByID(env.From); p != nil {
			why = "already paired as " + p.Alias
			return nil
		}
		if p := t.retiredOf(env.From); p != nil {
			why = "a key pairing " + p.Alias + " rotated away from"
			return nil
		}
		now := proto.Now().Unix()
		idx := -1
		for i, inv := range t.invites {
			if inv.Exp >= now && proto.CheckPairProof(inv.Secret, env.From, pr.Box, pr.Proof) {
				idx = i
				break
			}
		}
		if idx < 0 {
			why = "no live invite matches the pairing proof"
			return nil
		}
		inv := t.invites[idx]
		st := t.st(env.From)
		if err := st.Replay.Accept(env); err != nil {
			why = err.Error()
			return nil //nolint:nilerr // a replayed envelope is dropped; why records it
		}
		st.Inviter = true
		noteCaps(st, body)
		t.invites = append(t.invites[:idx], t.invites[idx+1:]...)
		t.mark(fileInvites)
		alias = freeAlias(t, pr.Label, env.From)
		t.peers = append(t.peers, Peer{Alias: alias, ID: env.From, Box: pr.Box, Relay: inv.Relay, Label: oneLine(pr.Label, 64),
			Fingerprint: proto.Fingerprint(env.From, pr.Box), Scope: inv.Scope, Admiral: inv.Admiral,
			State: StatePending, Created: time.Now().UTC(), LastSeen: time.Now().UTC()})
		t.mark(filePeers)
		takeAttest(t, &t.peers[len(t.peers)-1], body.Attest)
		return nil
	})
	if err != nil {
		logx.For("peer").Error("could not store pairing; will retry", "env", env.ID, "err", err)
		return recvResult{}
	}
	if alias == "" {
		return drop(why)
	}
	rec.Peer, rec.Decision = alias, "pair pending"
	s.audit(rec)
	return recvResult{paired: alias, ack: true}
}

// recvControl handles accept (joiner side), attest and revoke from a known
// peer.
func (s *Store) recvControl(env *proto.Envelope, body *proto.Body, rec auditRec, drop func(string) recvResult) recvResult {
	var alias, why string
	err := s.update(func(t *tx) error {
		p := t.peerByID(env.From)
		if p == nil {
			why = "sender is not a paired fleet"
			if env.Kind == proto.KindRotate {
				if a := conflictingRotate(s, t, env, body.Rotate); a != "" {
					why = "conflicting key rotation from a retired key: pairing " + a + " revoked, pair again"
				}
			}
			return nil
		}
		st := t.st(p.ID)
		switch env.Kind {
		case proto.KindAccept:
			if p.State != StatePending || st.Inviter {
				why = "accept for a pairing that is " + p.State
				return nil
			}
			if body.Pair == nil || body.Pair.Box != p.Box {
				why = "accept does not carry the invite's key"
				return nil
			}
			if err := st.Replay.Accept(env); err != nil {
				why = err.Error()
				return nil //nolint:nilerr // a replayed envelope is dropped; why records it
			}
			p.State = StateActive
			takeAttest(t, p, body.Attest)
		case proto.KindAttest:
			if p.State == StateRevoked || body.Attest == nil {
				why = "attestation from a revoked peer, or empty"
				return nil
			}
			if err := st.Replay.Accept(env); err != nil {
				why = err.Error()
				return nil //nolint:nilerr // a replayed envelope is dropped; why records it
			}
			takeAttest(t, p, body.Attest)
		case proto.KindRevoke:
			if p.State == StateRevoked {
				why = "already revoked"
				return nil
			}
			if err := st.Replay.Accept(env); err != nil {
				why = err.Error()
				return nil //nolint:nilerr // a replayed envelope is dropped; why records it
			}
			p.State = StateRevoked
			dropOutbox(s, p.ID)
		case proto.KindRotate:
			if why = takeRotate(t, p, env, body.Rotate); why != "" {
				return nil
			}
			rec.Reason = "new id " + p.ID + " fingerprint " + p.Fingerprint
		}
		noteCaps(t.st(p.ID), body)
		p.LastSeen = time.Now().UTC()
		t.mark(filePeers)
		alias = p.Alias
		return nil
	})
	if err != nil {
		logx.For("peer").Error("could not store pairing change; will retry", "env", env.ID, "err", err)
		return recvResult{}
	}
	if alias == "" {
		return drop(why)
	}
	rec.Peer, rec.Decision = alias, env.Kind
	s.audit(rec)
	return recvResult{paired: alias, ack: true}
}

// freeAlias derives an unused alias from a remote label, else a short id.
func freeAlias(t *tx, label, id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(label) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.' || r == '@':
			b.WriteRune('-')
		}
	}
	base := strings.Trim(b.String(), "-_")
	if len(base) > 24 {
		base = base[:24]
	}
	if base == "" || ValidAlias(base) != nil {
		base = "peer-" + id[:6]
	}
	a := base
	for i := 2; t.peerByAlias(a) != nil; i++ {
		a = fmt.Sprintf("%s-%d", base, i)
	}
	return a
}

func oneLine(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > n {
		s = s[:n]
	}
	return strings.TrimSpace(s)
}

// overLimit says why a message from p must be dropped before anything is
// fetched: its id was delivered before (a peer reusing an id must not
// replace staged files), the peer's inbox is full, or its staged files
// would pass the per-peer quota. Repeated under the lock for the first two.
func (s *Store) overLimit(p *Peer, envID string, total int64) (string, error) {
	has, n, err := s.inboxHas(p.ID, envID)
	if err != nil {
		return "", err
	}
	if has {
		return "envelope id already delivered", nil
	}
	if n >= maxInboxPerPeer {
		return fmt.Sprintf("inbox holds %d messages from this peer, the limit", n), nil
	}
	if total == 0 {
		return "", nil
	}
	used, err := dirSize(filepath.Join(s.path(dirStaging), p.Alias))
	if err != nil {
		return "", err
	}
	if used+total > maxStagedPerPeer {
		return fmt.Sprintf("staging for this peer would reach %d bytes, over the %d quota", used+total, maxStagedPerPeer), nil
	}
	return "", nil
}

// dirSize sums the regular files under dir; a missing dir is empty.
func dirSize(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() {
			fi, err := d.Info()
			if err != nil {
				return err
			}
			n += fi.Size()
		}
		return nil
	})
	return n, err
}
