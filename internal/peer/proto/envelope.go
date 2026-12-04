package proto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Limits shared by the relay and the client (ADR-115).
const (
	Version     = 1
	MaxEnvelope = 64 << 10  // bytes of envelope JSON
	MaxBlob     = 25 << 20  // bytes of one encrypted file
	MaxPerFleet = 200 << 20 // bytes a fleet may hold on the relay
	TTL         = 7 * 24 * time.Hour
	MaxSkew     = 5 * time.Minute // how far in the future a timestamp may be
)

// Envelope kinds.
const (
	KindMessage = "message"
	KindFile    = "file"
	KindStatus  = "status"
	KindPair    = "pair"   // joiner -> inviter, carries Body.Pair
	KindAccept  = "accept" // inviter -> joiner once the user accepted
	KindRevoke  = "revoke" // either side ends the pairing
)

// Now is the clock; tests replace it.
var Now = time.Now

// Header is the signed, cleartext part of an envelope. The relay routes on To
// and checks From; everything else is opaque to it. Field order is the
// canonical order: encoding/json writes struct fields in declaration order.
type Header struct {
	V      int    `json:"v"`
	ID     string `json:"id"`
	From   string `json:"from"`
	To     string `json:"to"`
	Seq    uint64 `json:"seq"`
	TS     int64  `json:"ts"`  // unix seconds
	Exp    int64  `json:"exp"` // unix seconds
	Thread string `json:"thread,omitempty"`
	Kind   string `json:"kind"`
}

// Envelope is what crosses the relay: header, HPKE ciphertext of the JSON
// Body, and an Ed25519 signature over the header and the ciphertext hash.
type Envelope struct {
	Header
	Body string `json:"body"` // base64url(HPKE enc || ciphertext)
	Sig  string `json:"sig"`  // base64url Ed25519 signature
}

// Body is the encrypted content, shaped like an A2A Message's parts.
type Body struct {
	Parts  []Part   `json:"parts,omitempty"`
	Pair   *Pair    `json:"pair,omitempty"`
	Attest *Attest  `json:"attest,omitempty"` // with pair, accept and attest; v1 fleets ignore it
	Rotate *Rotate  `json:"rotate,omitempty"` // KindRotate only (ADR-116 c)
	Board  *Board   `json:"board,omitempty"`  // KindBoard only (ADR-116 d)
	Caps   []string `json:"caps,omitempty"`   // what the sender understands beyond v1; Seal fills it
}

// Part is one A2A-style part: text or a file reference.
type Part struct {
	Text string    `json:"text,omitempty"`
	File *FilePart `json:"file,omitempty"`
}

// FilePart points at an encrypted blob on the relay. Key decrypts it (see
// OpenBlob); SHA256 is of the plaintext, Blob is the relay id (SHA-256 of the
// ciphertext).
type FilePart struct {
	Name   string `json:"name"`
	MIME   string `json:"mime,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Blob   string `json:"blob"`
	Key    string `json:"key"`
}

// Pair is the joiner's half of a pairing (KindPair) or the inviter's
// confirmation (KindAccept).
type Pair struct {
	Box   string   `json:"box"`             // sender's X25519 key
	Label string   `json:"label,omitempty"` // free text, e.g. a GitHub user (unverified in v1)
	Proof string   `json:"proof,omitempty"` // PairProof, joiner only
	Scope []string `json:"scope,omitempty"` // the invite's scope, inviter only
}

// NewID returns a random envelope id (128 bits, hex).
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (h Header) canonical() []byte {
	b, _ := json.Marshal(h)
	return b
}

func (h Header) info() []byte { return append([]byte("fleet-env-v1\n"), h.canonical()...) }

func signedBytes(h Header, body string) []byte {
	sum := sha256.Sum256([]byte(body))
	return append(h.info(), []byte("\n"+hex.EncodeToString(sum[:]))...)
}

func suite() (hpke.KEM, hpke.KDF, hpke.AEAD) {
	return hpke.DHKEM(ecdhX25519), hpke.HKDFSHA256(), hpke.AES256GCM()
}

// Seal encrypts body to the peer (fleet ID to, X25519 key toBox) and signs
// the result with k. It fills V, From, To and, when zero, ID, TS and Exp; the
// caller sets Seq, Kind and Thread.
func Seal(k *Keys, to, toBox string, h Header, body Body) (*Envelope, error) {
	if _, err := ParseID(to); err != nil {
		return nil, err
	}
	pub, err := ParseBox(toBox)
	if err != nil {
		return nil, err
	}
	h.V, h.From, h.To = Version, k.ID(), to
	if h.ID == "" {
		h.ID = NewID()
	}
	if h.TS == 0 {
		h.TS = Now().Unix()
	}
	if h.Exp == 0 {
		h.Exp = h.TS + int64(TTL/time.Second)
	}
	if h.Kind == "" {
		h.Kind = KindMessage
	}
	if body.Caps == nil {
		body.Caps = Caps
	}
	pt, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	_, kdf, aead := suite()
	pk, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		return nil, err
	}
	ct, err := hpke.Seal(pk, kdf, aead, h.info(), pt)
	if err != nil {
		return nil, err
	}
	env := &Envelope{Header: h, Body: b64.EncodeToString(ct)}
	env.Sig = b64.EncodeToString(ed25519.Sign(k.Sign, signedBytes(h, env.Body)))
	if n := env.Size(); n > MaxEnvelope {
		return nil, fmt.Errorf("envelope is %d bytes, over the %d limit: send large content as a file", n, MaxEnvelope)
	}
	return env, nil
}

// Size is the envelope's JSON length.
func (e *Envelope) Size() int {
	b, _ := json.Marshal(e)
	return len(b)
}

// Verify checks the version, the signature against From, and the clock: not
// expired and not from the future. The relay calls this on every envelope;
// Open calls it too.
func (e *Envelope) Verify() error {
	if e.V != Version {
		return fmt.Errorf("envelope version %d, want %d", e.V, Version)
	}
	pub, err := ParseID(e.From)
	if err != nil {
		return err
	}
	if _, err := ParseID(e.To); err != nil {
		return err
	}
	sig, err := b64.DecodeString(e.Sig)
	if err != nil || !ed25519.Verify(pub, signedBytes(e.Header, e.Body), sig) {
		return errors.New("envelope signature does not verify")
	}
	now := Now()
	if e.Exp < now.Unix() {
		return errors.New("envelope expired")
	}
	if e.TS > now.Add(MaxSkew).Unix() || e.Exp-e.TS > int64(TTL/time.Second) {
		return errors.New("envelope timestamps out of range")
	}
	return nil
}

// Open verifies the envelope, checks it is addressed to k and decrypts it.
// The caller must still check that From is a paired peer (or, for KindPair,
// the Pair proof) and run the replay window.
func Open(k *Keys, e *Envelope) (*Body, error) {
	if err := e.Verify(); err != nil {
		return nil, err
	}
	if e.To != k.ID() {
		return nil, errors.New("envelope is not addressed to this fleet")
	}
	ct, err := b64.DecodeString(e.Body)
	if err != nil {
		return nil, fmt.Errorf("envelope body: %w", err)
	}
	_, kdf, aead := suite()
	sk, err := hpke.NewDHKEMPrivateKey(k.Box)
	if err != nil {
		return nil, err
	}
	pt, err := hpke.Open(sk, kdf, aead, e.info(), ct)
	if err != nil {
		return nil, errors.New("envelope does not decrypt")
	}
	var b Body
	if err := json.Unmarshal(pt, &b); err != nil {
		return nil, fmt.Errorf("envelope body: %w", err)
	}
	return &b, nil
}

// SealBlob encrypts a file under a fresh AES-256-GCM key. It returns the
// ciphertext, its relay id (hex SHA-256 of the ciphertext) and the key for
// FilePart.Key.
func SealBlob(plain []byte) (ct []byte, id, key string, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return
	}
	g, err := gcm(raw)
	if err != nil {
		return
	}
	nonce := make([]byte, g.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return
	}
	ct = g.Seal(nonce, nonce, plain, []byte("fleet-blob-v1"))
	if len(ct) > MaxBlob {
		return nil, "", "", fmt.Errorf("file is %d bytes encrypted, over the %d limit", len(ct), MaxBlob)
	}
	return ct, BlobID(ct), b64.EncodeToString(raw), nil
}

// OpenBlob decrypts a blob fetched from the relay, checking its id first.
func OpenBlob(ct []byte, id, key string) ([]byte, error) {
	if BlobID(ct) != id {
		return nil, errors.New("blob does not match its id")
	}
	raw, err := b64.DecodeString(key)
	if err != nil {
		return nil, fmt.Errorf("blob key: %w", err)
	}
	g, err := gcm(raw)
	if err != nil {
		return nil, err
	}
	if len(ct) < g.NonceSize() {
		return nil, errors.New("blob too short")
	}
	pt, err := g.Open(nil, ct[:g.NonceSize()], ct[g.NonceSize():], []byte("fleet-blob-v1"))
	if err != nil {
		return nil, errors.New("blob does not decrypt")
	}
	return pt, nil
}

// BlobID is the relay id of a ciphertext.
func BlobID(ct []byte) string {
	sum := sha256.Sum256(ct)
	return hex.EncodeToString(sum[:])
}

func gcm(key []byte) (cipher.AEAD, error) {
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(c)
}
