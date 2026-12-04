// Package peer is the local side of fleet-to-fleet messaging (ADR-115): the
// store under ~/.fleet/peer, pairing, the pump that talks to the relay, the
// outbound gate (secret scan, scope, approvals) and staging of received files.
// The wire contract is in internal/peer/proto.
//
// This file holds the types the admiral (internal/mcp, internal/ui,
// internal/fleet) and the CLI build on.
package peer

import (
	"time"
)

// Pairing states.
const (
	StateInvited = "invited" // inviter: token issued, nobody joined yet
	StatePending = "pending" // inviter: a join arrived, waiting for `fleet peer accept`; joiner: waiting for the accept
	StateActive  = "active"
	StateRevoked = "revoked"
)

// Peer is one pairing, from peers.json.
type Peer struct {
	Alias       string    `json:"alias"`
	ID          string    `json:"id"`  // fleet ID (proto.Keys.ID)
	Box         string    `json:"box"` // X25519 key
	Relay       string    `json:"relay"`
	Label       string    `json:"label,omitempty"` // e.g. GitHub user; unverified in v1
	Fingerprint string    `json:"fingerprint"`
	Scope       []string  `json:"scope,omitempty"` // local, outbound only: dirs or repo names files may come from; "*" = any; empty = text only
	Admiral     string    `json:"admiral"`         // owning admiral, default "main"
	State       string    `json:"state"`
	Created     time.Time `json:"created"`
	LastSeen    time.Time `json:"last_seen,omitzero"`
	GitHub      *GitHubID `json:"github,omitempty"`  // the peer's GitHub attestation, if it sent one (ADR-116)
	Retired     []Retired `json:"retired,omitempty"` // the peer's earlier fleet IDs, still accepted for mail until their grace ends (ADR-116 c)
	Share       *Share    `json:"share,omitempty"`   // this fleet shows the peer its board (ADR-116 d); nil = not shared
}

// Share is the user's opt-in to send a peer this fleet's board.
type Share struct {
	Goals bool      `json:"goals,omitempty"` // include goal one-liners (free text)
	Since time.Time `json:"since"`
}

// Retired is a fleet ID a peer rotated away from. Mail signed by it is
// accepted until Until (the rotation itself with --revoke-old), and only if
// dated no later than the rotation.
type Retired struct {
	ID     string    `json:"id"`
	Until  time.Time `json:"until"`
	Before time.Time `json:"before"` // the rotation's issued-at
	Grace  time.Time `json:"grace"`  // end of the full window: a conflicting rollover from ID is caught until then
}

// GitHub attestation states.
const (
	GitHubVerified   = "verified"   // the signature checks against a key on github.com/<user>.keys
	GitHubUnverified = "unverified" // received, not checked yet or GitHub was unreachable
	GitHubFailed     = "failed"     // checked and wrong: shown, never trusted
	GitHubStale      = "stale"      // the peer rotated its key; the statement names the old fleet ID
)

// GitHubID is what a pairing knows about the peer's GitHub account.
type GitHubID struct {
	User    string    `json:"user"`
	Issued  time.Time `json:"issued"`
	Status  string    `json:"status"`
	Checked time.Time `json:"checked,omitzero"`
	Reason  string    `json:"reason,omitempty"`
}

// Identity is how the peer is shown: "github:<user> ✓ verified" only after a
// check passed; anything else says it is not verified.
func (p Peer) Identity() string {
	if g := p.GitHub; g != nil {
		switch g.Status {
		case GitHubVerified:
			return "github:" + g.User + " ✓ verified"
		case GitHubFailed:
			return "github:" + g.User + " ✗ failed (" + g.Reason + ")"
		case GitHubStale:
			return "github:" + g.User + " (stale: key rotated)"
		}
		return "github:" + g.User + " (unverified)"
	}
	if p.Label != "" {
		return p.Label + " (unverified)"
	}
	return "(no label)"
}

// StagedFile is a received file, written under staging/<alias>/<msg id>/.
type StagedFile struct {
	Name   string `json:"name"` // sanitised
	Path   string `json:"path"` // absolute, 0600, never executable
	MIME   string `json:"mime,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Message is one received envelope after it was opened, from inbox.jsonl.
// Every Message is untrusted remote content.
type Message struct {
	ID       string       `json:"id"`
	Peer     string       `json:"peer"` // alias
	PeerID   string       `json:"peer_id"`
	Admiral  string       `json:"admiral"`
	Thread   string       `json:"thread,omitempty"`
	Kind     string       `json:"kind"`
	Received time.Time    `json:"received"`
	Text     string       `json:"text,omitempty"`
	Files    []StagedFile `json:"files,omitempty"`
	Read     bool         `json:"read"`
}

// InboxOpts filters Inbox.
type InboxOpts struct {
	Admiral  string   // "" = every admiral
	Admirals []string // or any of these (main reading a closed admiral's pairings, ADR-116 d)
	Peer     string   // alias, "" = all
	Unread   bool     // only unread
	MarkRead bool     // mark what is returned as read
	Limit    int      // newest N, 0 = all
}

// SendReq is an outbound message. Files are local paths.
type SendReq struct {
	To     string // alias
	Text   string
	Files  []string
	Thread string
	Kind   string // proto.KindMessage (default) or proto.KindStatus
	From   string // the admiral sending it, for the audit log
}

// SendResult says what happened to a SendReq: text-only mail is queued at
// once; mail with files waits for `fleet peer approve <Approval>`.
type SendResult struct {
	ID       string `json:"id"`
	Queued   bool   `json:"queued"`
	Approval string `json:"approval,omitempty"`
}

// Approval is an outbound send waiting for the user, from approvals.json.
type Approval struct {
	ID      string    `json:"id"`
	Peer    string    `json:"peer"`
	From    string    `json:"from"` // admiral
	Text    string    `json:"text,omitempty"`
	Files   []string  `json:"files,omitempty"`
	Thread  string    `json:"thread,omitempty"`
	Preview string    `json:"preview"` // what the user sees before saying yes
	Created time.Time `json:"created"`
	State   string    `json:"state"` // pending, approved, denied
}

// SyncResult is one pump pass.
type SyncResult struct {
	Received []Message `json:"received"` // new mail delivered to the inbox
	Sent     int       `json:"sent"`
	Paired   []string  `json:"paired,omitempty"` // aliases whose pairing changed state
}

// Store is ~/.fleet/peer. Its methods are in store.go, pair.go, send.go,
// sync.go and inbox.go; HumanGate is in gate.go.
type Store struct {
	Dir string
}
