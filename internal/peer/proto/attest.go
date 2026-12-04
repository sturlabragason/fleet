package proto

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// GitHub key attestation (ADR-116 b): a statement that binds a fleet ID to a
// GitHub account, signed with one of that account's SSH keys by
// `ssh-keygen -Y sign -n AttestNamespace`. The receiver rebuilds the
// statement from the fields, so nothing it verifies is parsed from the
// signer's bytes.
const (
	AttestNamespace = "fleet-peer-attest"
	attestHeader    = "fleet-peer-attest-v1"
	MaxAttestSig    = 8 << 10
)

// KindAttest carries a fresh Attest to an existing pairing. v1 fleets drop it
// as an unknown kind, which is harmless.
const KindAttest = "attest"

// Attest is a signed claim "fleet Fleet belongs to GitHub user GitHub".
type Attest struct {
	GitHub string `json:"github"` // lower case
	Fleet  string `json:"fleet"`  // fleet ID
	Issued int64  `json:"issued"` // unix seconds
	Sig    string `json:"sig"`    // armored SSH signature over Statement()
}

// GitHub user names: letters, digits and single inner hyphens, up to 39.
var githubUserRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9]|-[a-z0-9]){0,38}$`)

// ValidGitHubUser checks a lower-cased GitHub user name. The name goes into a
// URL path, so nothing else is allowed through.
func ValidGitHubUser(u string) error {
	if len(u) > 39 || !githubUserRe.MatchString(u) {
		return fmt.Errorf("bad GitHub user %q: letters, digits and single hyphens, up to 39", u)
	}
	return nil
}

// Statement is the exact bytes that are signed.
func (a Attest) Statement() []byte {
	return fmt.Appendf(nil, "%s\nfleet %s\ngithub %s\nissued %d\n", attestHeader, a.Fleet, a.GitHub, a.Issued)
}

// Check validates the shape and that the statement names fleet from and was
// not issued in the future. It does not check the signature.
func (a Attest) Check(from string) error {
	if err := ValidGitHubUser(a.GitHub); err != nil {
		return err
	}
	if _, err := ParseID(a.Fleet); err != nil {
		return err
	}
	if a.Fleet != from {
		return errors.New("attestation names another fleet")
	}
	if a.Issued <= 0 || a.Issued > Now().Add(MaxSkew).Unix() {
		return errors.New("attestation issued-at out of range")
	}
	if a.Sig == "" || len(a.Sig) > MaxAttestSig || !strings.HasPrefix(a.Sig, "-----BEGIN SSH SIGNATURE-----") {
		return errors.New("attestation signature missing or malformed")
	}
	return nil
}
