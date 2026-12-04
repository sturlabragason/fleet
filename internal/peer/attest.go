package peer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// GitHub key attestation (DESIGN §6.13, ADR-116 b). fleet shells out to
// ssh-keygen for SSH signatures rather than pull in x/crypto.

// Test hook: where <user>.keys is fetched from.
var (
	GitHubBase   = "https://github.com"
	githubClient = &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirect refused")
		},
	}
)

const (
	maxKeysBody = 64 << 10
	maxKeys     = 100
	// signerID is the only principal in the allowed_signers file fleet
	// writes, so no remote string ever reaches ssh-keygen's arguments.
	signerID = "fleet-attest"
	// recheckAfter is how long Sync waits before it retries an attestation
	// it could not check (GitHub unreachable).
	recheckAfter = time.Hour
)

// keyLineRe is one public key from <user>.keys: type and base64, nothing
// else (no allowed_signers options can sneak in).
var keyLineRe = regexp.MustCompile(`^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com) [A-Za-z0-9+/]+={0,2}$`)

// Attestation returns this fleet's attestation, or nil when there is none or
// it names another fleet ID (the key was replaced).
func (s *Store) Attestation() (*proto.Attest, error) {
	var a *proto.Attest
	if err := readJSON(s.path(fileAttest), &a); err != nil || a == nil {
		return nil, err
	}
	k, err := s.Keys()
	if err != nil {
		return nil, err
	}
	if a.Fleet != k.ID() {
		return nil, nil
	}
	return a, nil
}

// Attest signs a statement binding this fleet's ID to GitHub user with the
// SSH private key at keyPath, checks it against keyPath.pub when that
// exists, saves it and queues it to every live pairing. It returns the
// aliases it was queued to.
func (s *Store) Attest(ctx context.Context, user, keyPath string) (*proto.Attest, []string, error) {
	user = strings.ToLower(strings.TrimSpace(user))
	if err := proto.ValidGitHubUser(user); err != nil {
		return nil, nil, err
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		return nil, nil, errors.New("ssh-keygen not found: install OpenSSH")
	}
	keyPath, err := filepath.Abs(keyPath)
	if err != nil {
		return nil, nil, err
	}
	if _, err := os.Stat(keyPath); err != nil {
		return nil, nil, fmt.Errorf("ssh key: %w", err)
	}
	k, err := s.Keys()
	if err != nil {
		return nil, nil, err
	}
	a := proto.Attest{GitHub: user, Fleet: k.ID(), Issued: proto.Now().Unix()}
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, "ssh-keygen", "-Y", "sign", "-q", "-f", keyPath, "-n", proto.AttestNamespace)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(a.Statement()), &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("ssh-keygen -Y sign: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	a.Sig = out.String()
	if err := a.Check(k.ID()); err != nil {
		return nil, nil, err
	}
	if pub, err := os.ReadFile(keyPath + ".pub"); err == nil {
		if err := verifySig(ctx, a, pub); err != nil {
			return nil, nil, fmt.Errorf("the signature does not check against %s.pub: %w", keyPath, err)
		}
	}
	if err := writeJSON(s.path(fileAttest), a); err != nil {
		return nil, nil, err
	}
	var sent []string
	err = s.update(func(t *tx) error {
		for i := range t.peers {
			p := &t.peers[i]
			if p.State != StateActive && p.State != StatePending {
				continue
			}
			if _, err := s.queue(t, k, p, proto.Header{Kind: proto.KindAttest}, proto.Body{Attest: &a}, nil); err != nil {
				return err
			}
			sent = append(sent, p.Alias)
		}
		return nil
	})
	if err != nil {
		return &a, nil, err
	}
	s.audit(auditRec{Direction: "local", Kind: proto.KindAttest, Decision: "attested", Reason: "github:" + user})
	return &a, sent, nil
}

// CheckGitHub verifies an attestation against the user's keys on GitHub.
// status is GitHubVerified, GitHubFailed (the check ran and failed) or
// GitHubUnverified (GitHub could not be asked).
func CheckGitHub(ctx context.Context, a proto.Attest, from string) (status, reason string) {
	if err := a.Check(from); err != nil {
		return GitHubFailed, err.Error()
	}
	keys, err := fetchKeys(ctx, a.GitHub)
	if err != nil {
		if _, ok := errors.AsType[notFound](err); ok {
			return GitHubFailed, err.Error()
		}
		return GitHubUnverified, err.Error()
	}
	if err := verifySig(ctx, a, keys); err != nil {
		return GitHubFailed, err.Error()
	}
	return GitHubVerified, ""
}

type notFound struct{ error }

// fetchKeys gets github.com/<user>.keys: short timeout, size limit, no
// redirects. user must already be valid.
func fetchKeys(ctx context.Context, user string) ([]byte, error) {
	if err := proto.ValidGitHubUser(user); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(GitHubBase, "/")+"/"+user+".keys", nil)
	if err != nil {
		return nil, err
	}
	resp, err := githubClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, notFound{fmt.Errorf("no GitHub user %s", user)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub keys: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxKeysBody+1))
	if err != nil {
		return nil, fmt.Errorf("GitHub keys: %w", err)
	}
	if len(b) > maxKeysBody {
		return nil, errors.New("GitHub keys: response too large")
	}
	return b, nil
}

// verifySig checks a.Sig over a.Statement() with ssh-keygen -Y verify,
// trusting only the public keys in keys (one "type base64 [comment]" per
// line, as in .keys and .pub files).
func verifySig(ctx context.Context, a proto.Attest, keys []byte) error {
	var allowed strings.Builder
	n := 0
	sc := bufio.NewScanner(bytes.NewReader(keys))
	for sc.Scan() && n < maxKeys {
		f := strings.Fields(sc.Text())
		if len(f) < 2 {
			continue
		}
		line := f[0] + " " + f[1]
		if !keyLineRe.MatchString(line) {
			continue
		}
		fmt.Fprintf(&allowed, "%s namespaces=%q %s\n", signerID, proto.AttestNamespace, line)
		n++
	}
	if n == 0 {
		return errors.New("no usable SSH keys")
	}
	dir, err := os.MkdirTemp("", "fleet-attest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	as, sig := filepath.Join(dir, "allowed_signers"), filepath.Join(dir, "sig")
	if err := os.WriteFile(as, []byte(allowed.String()), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(sig, []byte(a.Sig), 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var errb bytes.Buffer
	cmd := exec.CommandContext(ctx, "ssh-keygen", "-Y", "verify", "-f", as, "-I", signerID, "-n", proto.AttestNamespace, "-s", sig)
	cmd.Stdin, cmd.Stderr = bytes.NewReader(a.Statement()), &errb
	if err := cmd.Run(); err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			logx.For("peer").Info("attestation did not verify", "github", a.GitHub, "ssh_keygen", strings.TrimSpace(errb.String()))
			return errors.New("signature does not match any of the user's GitHub keys")
		}
		return fmt.Errorf("ssh-keygen: %w", err)
	}
	return nil
}

// takeAttest records a peer's attestation on p as unverified (or failed
// when its shape is wrong). An older statement than the one held is ignored.
func takeAttest(t *tx, p *Peer, a *proto.Attest) {
	if a == nil {
		return
	}
	st := t.st(p.ID)
	if st.Attest != nil && (a.Issued < st.Attest.Issued || *a == *st.Attest) {
		return
	}
	g := &GitHubID{Status: GitHubUnverified, Issued: time.Unix(a.Issued, 0).UTC()}
	if err := a.Check(p.ID); err != nil {
		g.Status, g.Reason = GitHubFailed, err.Error()
		if proto.ValidGitHubUser(a.GitHub) == nil {
			g.User = a.GitHub
		} else {
			g.User = "?"
		}
		st.Attest = nil
	} else {
		g.User = a.GitHub
		cp := *a
		st.Attest = &cp
	}
	p.GitHub = g
	t.mark(filePeers)
}

// Verify re-checks a peer's GitHub attestation now and records the result.
func (s *Store) Verify(ctx context.Context, alias string) (*Peer, error) {
	ps, err := s.Peers()
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if p.Alias == alias {
			if p.GitHub == nil {
				return &p, fmt.Errorf("peer %q sent no GitHub attestation", alias)
			}
			s.verifyPeers(ctx, func(q Peer) bool { return q.ID == p.ID })
			ps, err := s.Peers()
			if err != nil {
				return nil, err
			}
			for _, q := range ps {
				if q.ID == p.ID {
					return &q, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("no peer %q", alias)
}

// verifyDue checks attestations that were never checked, and unverified
// ones whose last try is over recheckAfter old. Sync runs it, so it only
// touches the network when the pump does (ADR-110).
func (s *Store) verifyDue(ctx context.Context) {
	now := time.Now()
	s.verifyPeers(ctx, func(p Peer) bool {
		g := p.GitHub
		return g != nil && p.State != StateRevoked &&
			(g.Checked.IsZero() || g.Status == GitHubUnverified && now.Sub(g.Checked) > recheckAfter)
	})
}

// verifyPeers checks the held attestation of every peer pick selects,
// outside the store lock, then records results whose attestation did not
// change meanwhile.
func (s *Store) verifyPeers(ctx context.Context, pick func(Peer) bool) {
	type job struct {
		id      string
		a       proto.Attest
		status  string
		reason  string
		checked time.Time
	}
	var jobs []*job
	_ = s.update(func(t *tx) error {
		for _, p := range t.peers {
			if !pick(p) || p.GitHub == nil {
				continue
			}
			if st := t.state[p.ID]; st != nil && st.Attest != nil {
				jobs = append(jobs, &job{id: p.ID, a: *st.Attest})
			}
		}
		return nil
	})
	if len(jobs) == 0 {
		return
	}
	for _, j := range jobs {
		j.status, j.reason = CheckGitHub(ctx, j.a, j.id)
		j.checked = time.Now().UTC()
	}
	err := s.update(func(t *tx) error {
		for _, j := range jobs {
			p := t.peerByID(j.id)
			st := t.state[j.id]
			if p == nil || p.GitHub == nil || st == nil || st.Attest == nil || *st.Attest != j.a {
				continue
			}
			p.GitHub.Status, p.GitHub.Reason, p.GitHub.Checked = j.status, j.reason, j.checked
			t.mark(filePeers)
			s.audit(auditRec{Direction: "local", Peer: p.Alias, PeerID: p.ID, Kind: proto.KindAttest, Decision: j.status, Reason: "github:" + j.a.GitHub + " " + j.reason})
		}
		return nil
	})
	if err != nil {
		logx.For("peer").Error("could not record attestation check", "err", err)
	}
}
