package peer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// MaxFiles caps the files in one send.
const MaxFiles = 16

// maxPlain is the largest file that still fits a blob after sealing.
const maxPlain = proto.MaxBlob - 64

// Approval states.
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalDenied   = "denied"
)

// Send runs the outbound gate (secret scan, scope) and queues or parks the
// mail. Text only is sealed and queued at once; with files it is parked as an Approval for `fleet peer approve`.
func (s *Store) Send(ctx context.Context, r SendReq) (SendResult, error) {
	kind := r.Kind
	if kind == "" {
		kind = proto.KindMessage
	}
	if kind != proto.KindMessage && kind != proto.KindStatus {
		return SendResult{}, fmt.Errorf("can't send kind %q", kind)
	}
	if strings.TrimSpace(r.Text) == "" && len(r.Files) == 0 {
		return SendResult{}, errors.New("nothing to send")
	}
	if why := ScanSecrets([]byte(r.Text)); why != "" {
		s.audit(auditRec{Direction: "out", Peer: r.To, Kind: kind, Decision: "refused", Reason: "text " + why})
		return SendResult{}, fmt.Errorf("refused: the text %s; remove it and send again", why)
	}
	peers, err := s.Peers()
	if err != nil {
		return SendResult{}, err
	}
	var p *Peer
	for i := range peers {
		if peers[i].Alias == r.To {
			p = &peers[i]
		}
	}
	if p == nil {
		return SendResult{}, fmt.Errorf("no peer %q", r.To)
	}
	if p.State != StateActive {
		return SendResult{}, fmt.Errorf("peer %q is %s, not active", r.To, p.State)
	}
	if len(r.Files) == 0 {
		return s.sendText(r, kind)
	}
	if len(r.Files) > MaxFiles {
		return SendResult{}, fmt.Errorf("at most %d files per send", MaxFiles)
	}
	var hashes []fileHash
	var pv strings.Builder
	fmt.Fprintf(&pv, "to %s (%s, fingerprint %s)\n", p.Alias, labelOr(p), p.Fingerprint)
	if r.Text != "" {
		fmt.Fprintf(&pv, "text: %s\n", head(r.Text, 400))
	}
	for _, f := range r.Files {
		h, data, err := checkFile(ctx, f, p.Scope)
		if err != nil {
			s.audit(auditRec{Direction: "out", Peer: p.Alias, PeerID: p.ID, Kind: proto.KindFile, Decision: "refused", Reason: err.Error()})
			return SendResult{}, err
		}
		hashes = append(hashes, h)
		fmt.Fprintf(&pv, "file: %s  %d bytes  sha256 %s\n", h.Path, h.Size, h.SHA256)
		if t := textHead(data, 8); t != "" {
			pv.WriteString(t + "\n")
		}
	}
	if len(hashes) > 0 {
		kind = proto.KindFile
	}
	a := approval{
		Approval: Approval{ID: randHex(8), Peer: p.Alias, From: r.From, Text: r.Text, Thread: r.Thread,
			Preview: pv.String(), Created: time.Now().UTC(), State: ApprovalPending},
		EnvID: proto.NewID(), Kind: kind, Hashes: hashes,
	}
	for _, h := range hashes {
		a.Files = append(a.Files, h.Path)
	}
	if err := s.update(func(t *tx) error {
		for idTaken(t, a.ID) {
			a.ID = randHex(8)
		}
		t.approvals = append(t.approvals, a)
		t.mark(fileApprovals)
		return nil
	}); err != nil {
		return SendResult{}, err
	}
	s.audit(auditRec{Direction: "out", Peer: p.Alias, PeerID: p.ID, Env: a.EnvID, Kind: kind, Sizes: sizes(hashes), SHA256: shas(hashes), Decision: "parked", Reason: "approval " + a.ID})
	return SendResult{ID: a.EnvID, Approval: a.ID}, nil
}

func labelOr(p *Peer) string {
	if p.Label != "" {
		return "label " + p.Label + ", unverified"
	}
	return "no label"
}

func (s *Store) sendText(r SendReq, kind string) (SendResult, error) {
	k, err := s.Keys()
	if err != nil {
		return SendResult{}, err
	}
	var env *proto.Envelope
	var p Peer
	err = s.update(func(t *tx) error {
		pp := t.peerByAlias(r.To)
		if pp == nil || pp.State != StateActive {
			return fmt.Errorf("peer %q is not active", r.To)
		}
		p = *pp
		env, err = s.queue(t, k, pp, proto.Header{Kind: kind, Thread: r.Thread}, proto.Body{Parts: []proto.Part{{Text: r.Text}}}, nil)
		return err
	})
	if err != nil {
		return SendResult{}, err
	}
	s.audit(auditRec{Direction: "out", Peer: p.Alias, PeerID: p.ID, Env: env.ID, Kind: kind, Sizes: []int64{int64(len(r.Text))}, Decision: "queued", Reason: "from " + r.From})
	return SendResult{ID: env.ID, Queued: true}, nil
}

// checkFile resolves a path and runs every file check: regular file, size,
// credential names, scope, secret scan. It returns the hash and contents.
func checkFile(ctx context.Context, path string, scope []string) (fileHash, []byte, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fileHash{}, nil, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return fileHash{}, nil, fmt.Errorf("refused: %s: %w", path, err)
	}
	if secretName(abs) || secretName(resolved) {
		return fileHash{}, nil, fmt.Errorf("refused: %s is a credentials file", path)
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		return fileHash{}, nil, fmt.Errorf("refused: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return fileHash{}, nil, fmt.Errorf("refused: %s is not a regular file", path)
	}
	if fi.Size() > maxPlain {
		return fileHash{}, nil, fmt.Errorf("refused: %s is %d bytes, over the %d limit", path, fi.Size(), maxPlain)
	}
	if len(scope) == 0 {
		return fileHash{}, nil, fmt.Errorf("refused: this peer's scope allows no files (pair with --scope to allow some)")
	}
	if !inScope(ctx, resolved, scope) {
		return fileHash{}, nil, fmt.Errorf("refused: %s is outside this peer's scope (%s)", resolved, strings.Join(scope, ", "))
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return fileHash{}, nil, fmt.Errorf("refused: %w", err)
	}
	if int64(len(data)) > maxPlain {
		return fileHash{}, nil, fmt.Errorf("refused: %s grew past the limit", path)
	}
	if why := ScanSecrets(data); why != "" {
		return fileHash{}, nil, fmt.Errorf("refused: %s %s", path, why)
	}
	sum := sha256.Sum256(data)
	return fileHash{Path: resolved, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}, data, nil
}

func sizes(hs []fileHash) []int64 {
	var out []int64
	for _, h := range hs {
		out = append(out, h.Size)
	}
	return out
}

func shas(hs []fileHash) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.SHA256)
	}
	return out
}

// Approvals lists outbound sends; pendingOnly drops decided ones.
func (s *Store) Approvals(pendingOnly bool) ([]Approval, error) {
	var as []approval
	if err := readJSON(s.path(fileApprovals), &as); err != nil {
		return nil, err
	}
	var out []Approval
	for _, a := range as {
		if !pendingOnly || a.State == ApprovalPending {
			out = append(out, a.Approval)
		}
	}
	return out, nil
}

// Approve releases a pending send. Callers must have checked HumanGate. Each
// file is checked again and must still match the hash the preview showed.
func (s *Store) Approve(ctx context.Context, id string) error {
	k, err := s.Keys()
	if err != nil {
		return err
	}
	var rec auditRec
	err = s.update(func(t *tx) error {
		a := findApproval(t, id)
		if a == nil {
			return fmt.Errorf("no pending approval %q", id)
		}
		p := t.peerByAlias(a.Peer)
		if p == nil || p.State != StateActive {
			return fmt.Errorf("peer %q is no longer active", a.Peer)
		}
		if why := ScanSecrets([]byte(a.Text)); why != "" {
			return fmt.Errorf("refused: the text %s", why)
		}
		body := proto.Body{}
		if a.Text != "" {
			body.Parts = append(body.Parts, proto.Part{Text: a.Text})
		}
		var blobs []sealedBlob
		for _, h := range a.Hashes {
			now, data, err := checkFile(ctx, h.Path, p.Scope)
			if err != nil {
				return err
			}
			if now.SHA256 != h.SHA256 || now.Size != h.Size {
				return fmt.Errorf("refused: %s changed since the preview; deny this and send again", h.Path)
			}
			ct, bid, key, err := proto.SealBlob(data)
			if err != nil {
				return err
			}
			blobs = append(blobs, sealedBlob{ID: bid, CT: ct})
			body.Parts = append(body.Parts, proto.Part{File: &proto.FilePart{
				Name: filepath.Base(h.Path), MIME: sniff(data), Size: h.Size, SHA256: h.SHA256, Blob: bid, Key: key}})
		}
		if _, err := s.queue(t, k, p, proto.Header{ID: a.EnvID, Kind: a.Kind, Thread: a.Thread}, body, blobs); err != nil {
			return err
		}
		a.State = ApprovalApproved
		t.mark(fileApprovals)
		rec = auditRec{Direction: "out", Peer: p.Alias, PeerID: p.ID, Env: a.EnvID, Kind: a.Kind, Sizes: sizes(a.Hashes), SHA256: shas(a.Hashes), Decision: "approved", Reason: "approval " + a.ID}
		return nil
	})
	if err != nil {
		return err
	}
	s.audit(rec)
	return nil
}

// Deny drops a pending send.
func (s *Store) Deny(id string) error {
	var rec auditRec
	err := s.update(func(t *tx) error {
		a := findApproval(t, id)
		if a == nil {
			return fmt.Errorf("no pending approval %q", id)
		}
		a.State = ApprovalDenied
		t.mark(fileApprovals)
		rec = auditRec{Direction: "out", Peer: a.Peer, Env: a.EnvID, Kind: a.Kind, Sizes: sizes(a.Hashes), SHA256: shas(a.Hashes), Decision: "denied", Reason: "approval " + a.ID}
		return nil
	})
	if err == nil {
		s.audit(rec)
	}
	return err
}

func idTaken(t *tx, id string) bool {
	for i := range t.approvals {
		if t.approvals[i].ID == id {
			return true
		}
	}
	return false
}

// findApproval returns the pending approval with exactly this id; ids are
// unique (Send rerolls a collision), so there is never a second match.
func findApproval(t *tx, id string) *approval {
	for i := range t.approvals {
		if t.approvals[i].ID == id && t.approvals[i].State == ApprovalPending {
			return &t.approvals[i]
		}
	}
	return nil
}
