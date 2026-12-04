package proto

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// InvitePrefix starts every invite token.
const InvitePrefix = "fleet-invite1:"

// InviteTTL is how long an invite token is good for.
const InviteTTL = 24 * time.Hour

// Invite is what `fleet peer invite` prints and the other person passes to
// `fleet peer join`. It is sent out of band (Signal, in person). Secret is
// never sent to the relay; the relay sees only RelayTicket's hash and then
// the ticket itself.
type Invite struct {
	Relay  string   `json:"relay"`
	ID     string   `json:"id"`
	Box    string   `json:"box"`
	Secret string   `json:"secret"` // 128 bits, base64url
	Exp    int64    `json:"exp"`
	Scope  []string `json:"scope,omitempty"`
	Label  string   `json:"label,omitempty"`
}

// NewInvite makes an invite from k for the relay at relayURL.
func NewInvite(k *Keys, relayURL string, scope []string, label string) (*Invite, error) {
	sec := make([]byte, 16)
	if _, err := rand.Read(sec); err != nil {
		return nil, err
	}
	return &Invite{
		Relay: strings.TrimRight(relayURL, "/"), ID: k.ID(), Box: k.BoxPub(),
		Secret: b64.EncodeToString(sec), Exp: Now().Add(InviteTTL).Unix(),
		Scope: scope, Label: label,
	}, nil
}

// Encode returns the token string.
func (i *Invite) Encode() string {
	b, _ := json.Marshal(i)
	return InvitePrefix + b64.EncodeToString(b)
}

// ParseInvite decodes and checks a token: well-formed keys, a relay URL and
// not expired.
func ParseInvite(tok string) (*Invite, error) {
	tok = strings.TrimSpace(tok)
	if !strings.HasPrefix(tok, InvitePrefix) {
		return nil, errors.New("not a fleet invite token")
	}
	raw, err := b64.DecodeString(strings.TrimPrefix(tok, InvitePrefix))
	if err != nil {
		return nil, fmt.Errorf("invite token: %w", err)
	}
	var i Invite
	if err := json.Unmarshal(raw, &i); err != nil {
		return nil, fmt.Errorf("invite token: %w", err)
	}
	if _, err := ParseID(i.ID); err != nil {
		return nil, err
	}
	if _, err := ParseBox(i.Box); err != nil {
		return nil, err
	}
	if s, err := b64.DecodeString(i.Secret); err != nil || len(s) != 16 {
		return nil, errors.New("invite token: bad secret")
	}
	if !strings.HasPrefix(i.Relay, "https://") && !strings.HasPrefix(i.Relay, "http://") {
		return nil, errors.New("invite token: bad relay URL")
	}
	if i.Exp < Now().Unix() {
		return nil, errors.New("invite token expired: ask for a new one")
	}
	return &i, nil
}

func derive(secret, label string) []byte {
	raw, _ := b64.DecodeString(secret)
	k, _ := hkdf.Key(sha256.New, raw, nil, "fleet-invite-v1 "+label, 32)
	return k
}

// RelayTicket is what the joiner shows the relay to register its fleet ID.
func RelayTicket(secret string) string { return hex.EncodeToString(derive(secret, "relay")) }

// TicketHash is what the inviter leaves with the relay.
func TicketHash(ticket string) string {
	s := sha256.Sum256([]byte(ticket))
	return hex.EncodeToString(s[:])
}

// PairProof proves the joiner holds the invite secret, bound to its own keys.
func PairProof(secret, joinerID, joinerBox string) string {
	m := hmac.New(sha256.New, derive(secret, "pair"))
	m.Write([]byte(joinerID + "\n" + joinerBox))
	return b64.EncodeToString(m.Sum(nil))
}

// CheckPairProof compares in constant time.
func CheckPairProof(secret, joinerID, joinerBox, proof string) bool {
	return hmac.Equal([]byte(PairProof(secret, joinerID, joinerBox)), []byte(proof))
}
