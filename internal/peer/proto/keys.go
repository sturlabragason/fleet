// Package proto is the wire contract between fleets (ADR-115): per-fleet keys,
// the signed and encrypted envelope, invite tokens, the replay window and the
// relay's request signature. Stdlib crypto only.
package proto

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// b32 is the fleet ID alphabet: lowercase base32, no padding.
var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

var ecdhX25519 = ecdh.X25519()

// b64 encodes keys, signatures and ciphertext on the wire.
var b64 = base64.RawURLEncoding

// Keys is one fleet's identity: an Ed25519 signing key and an X25519 key for
// encryption. The file holds both private keys and must stay 0600.
type Keys struct {
	Sign ed25519.PrivateKey
	Box  *ecdh.PrivateKey
}

type keyFile struct {
	V    int    `json:"v"`
	Sign string `json:"sign"` // Ed25519 seed
	Box  string `json:"box"`  // X25519 private key
}

// Generate makes a new key pair.
func Generate() (*Keys, error) {
	_, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	bk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Keys{Sign: sk, Box: bk}, nil
}

// Load reads a key file written by Save.
func Load(path string) (*Keys, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f keyFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("peer key %s: %w", path, err)
	}
	seed, err := b64.DecodeString(f.Sign)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("peer key %s: bad signing key", path)
	}
	raw, err := b64.DecodeString(f.Box)
	if err != nil {
		return nil, fmt.Errorf("peer key %s: bad box key", path)
	}
	bk, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("peer key %s: %w", path, err)
	}
	return &Keys{Sign: ed25519.NewKeyFromSeed(seed), Box: bk}, nil
}

// Save writes the keys 0600, creating the dir 0700. It refuses to overwrite.
func (k *Keys) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(keyFile{V: 1, Sign: b64.EncodeToString(k.Sign.Seed()), Box: b64.EncodeToString(k.Box.Bytes())})
	// Write a temp file, then link it into place: a concurrent Load never sees
	// a half-written key, and link refuses to replace an existing one.
	f, err := os.CreateTemp(filepath.Dir(path), ".key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

// LoadOrCreate loads the key file, generating and saving it on first use.
func LoadOrCreate(path string) (*Keys, error) {
	k, err := Load(path)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return k, err
	}
	if k, err = Generate(); err != nil {
		return nil, err
	}
	if err := k.Save(path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Load(path)
		}
		return nil, err
	}
	return k, nil
}

// ID is the fleet ID: lowercase base32 of the Ed25519 public key (52 chars).
func (k *Keys) ID() string { return IDOf(k.Sign.Public().(ed25519.PublicKey)) }

// BoxPub is the X25519 public key, wire-encoded.
func (k *Keys) BoxPub() string { return b64.EncodeToString(k.Box.PublicKey().Bytes()) }

// IDOf encodes an Ed25519 public key as a fleet ID.
func IDOf(pub ed25519.PublicKey) string { return strings.ToLower(b32.EncodeToString(pub)) }

// ParseID returns the Ed25519 public key a fleet ID names.
func ParseID(id string) (ed25519.PublicKey, error) {
	raw, err := b32.DecodeString(strings.ToUpper(id))
	if err != nil || len(raw) != ed25519.PublicKeySize || IDOf(raw) != id {
		return nil, fmt.Errorf("not a fleet id: %q", id)
	}
	return ed25519.PublicKey(raw), nil
}

// ParseBox decodes a wire X25519 public key.
func ParseBox(s string) (*ecdh.PublicKey, error) {
	raw, err := b64.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("bad box key: %w", err)
	}
	return ecdh.X25519().NewPublicKey(raw)
}

// Fingerprint is what two people compare out of band: the first 80 bits of
// SHA-256 over the fleet ID and box key, as four groups of four base32 chars.
func Fingerprint(id, box string) string {
	h := sha256.Sum256([]byte("fleet-fp-v1\n" + id + "\n" + box))
	s := strings.ToLower(b32.EncodeToString(h[:10]))
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}
