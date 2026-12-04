package peer

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// sshKey makes a throwaway ed25519 key and returns its private key path.
func sshKey(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	p := filepath.Join(t.TempDir(), "id")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", p).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	return p
}

func pubOf(t *testing.T, key string) string {
	t.Helper()
	return string(must(os.ReadFile(key + ".pub")))
}

// fakeGitHub serves <user>.keys from a map the test changes.
type fakeGitHub struct {
	mu   sync.Mutex
	keys map[string]string
	hits int
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{keys: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.hits++
		k, ok := g.keys[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".keys")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(k))
	}))
	old := GitHubBase
	GitHubBase = srv.URL
	t.Cleanup(func() { GitHubBase = old; srv.Close() })
	return g
}

func (g *fakeGitHub) set(user, keys string) { g.mu.Lock(); g.keys[user] = keys; g.mu.Unlock() }

func peerNamed(t *testing.T, s *Store, alias string) Peer {
	t.Helper()
	for _, p := range must(s.Peers()) {
		if p.Alias == alias {
			return p
		}
	}
	t.Fatalf("no peer %s", alias)
	return Peer{}
}

func TestAttestTravelsWithPairing(t *testing.T) {
	gh := newFakeGitHub(t)
	ka, kb := sshKey(t), sshKey(t)
	gh.set("alice-gh", pubOf(t, ka))
	gh.set("bob-gh", "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ== other\n"+pubOf(t, kb))
	r := newFakeRelay(t)
	a, b := newStore(t), newStore(t)
	if _, _, err := a.Attest(ctx, "Alice-GH", ka); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Attest(ctx, "bob-gh", kb); err != nil {
		t.Fatal(err)
	}
	r.allow(keys(t, a).ID())
	tok := must(a.Invite(ctx, r.srv.URL, nil, "", ""))
	must(b.Join(ctx, tok, JoinOpts{Alias: "alice", Label: "bob"}))
	sync1(t, b)
	sync1(t, a)
	if p := peerNamed(t, a, "bob"); p.State != StatePending || p.Identity() != "github:bob-gh ✓ verified" {
		t.Fatalf("inviter sees %q (%+v)", p.Identity(), p.GitHub)
	}
	must(a.Accept("bob", ""))
	sync1(t, a)
	sync1(t, b)
	if p := peerNamed(t, b, "alice"); p.Identity() != "github:alice-gh ✓ verified" {
		t.Fatalf("joiner sees %q (%+v)", p.Identity(), p.GitHub)
	}
	// The key leaves GitHub: verify on demand marks it failed, not fatal.
	gh.set("alice-gh", pubOf(t, kb))
	p := must(b.Verify(ctx, "alice"))
	if p.GitHub.Status != GitHubFailed || !strings.Contains(p.Identity(), "✗ failed") {
		t.Fatalf("after key removal: %q", p.Identity())
	}
	if p.State != StateActive {
		t.Fatalf("failed check changed the pairing: %s", p.State)
	}
}

func TestAttestResentToExistingPeer(t *testing.T) {
	gh := newFakeGitHub(t)
	a, b, _ := pairUp(t, nil, nil, "")
	if p := peerNamed(t, a, "bob"); p.GitHub != nil || p.Identity() != "Bob Smith (unverified)" {
		t.Fatalf("v1 pairing: %q", p.Identity())
	}
	kb := sshKey(t)
	gh.set("bob-gh", pubOf(t, kb))
	_, sent, err := b.Attest(ctx, "bob-gh", kb)
	if err != nil || len(sent) != 1 || sent[0] != "alice" {
		t.Fatalf("attest: %v %v", sent, err)
	}
	sync1(t, b)
	sync1(t, a)
	if p := peerNamed(t, a, "bob"); p.Identity() != "github:bob-gh ✓ verified" {
		t.Fatalf("after re-send: %q", p.Identity())
	}
	// Already checked: the next pass does not ask GitHub again.
	n := gh.hits
	sync1(t, a)
	if gh.hits != n {
		t.Fatal("verified attestation re-fetched on every sync")
	}
}

func TestCheckGitHub(t *testing.T) {
	gh := newFakeGitHub(t)
	k, other := sshKey(t), sshKey(t)
	a, b := newStore(t), newStore(t)
	att, _, err := a.Attest(ctx, "carol", k)
	if err != nil {
		t.Fatal(err)
	}
	aID, bID := keys(t, a).ID(), keys(t, b).ID()
	gh.set("carol", pubOf(t, k))
	if st, why := CheckGitHub(ctx, *att, aID); st != GitHubVerified {
		t.Fatalf("good attestation: %s %s", st, why)
	}
	cases := []struct {
		name string
		a    proto.Attest
		from string
		want string
	}{
		{"another fleet replays it", *att, bID, GitHubFailed},
		{"user swapped", func() proto.Attest { x := *att; x.GitHub = "dave"; return x }(), aID, GitHubFailed},
		{"fleet swapped", func() proto.Attest { x := *att; x.Fleet = bID; return x }(), bID, GitHubFailed},
		{"issued changed", func() proto.Attest { x := *att; x.Issued--; return x }(), aID, GitHubFailed},
		{"no such user", func() proto.Attest { x := *att; x.GitHub = "nobody"; return x }(), aID, GitHubFailed},
	}
	gh.set("dave", pubOf(t, k))
	for _, c := range cases {
		if st, why := CheckGitHub(ctx, c.a, c.from); st != c.want {
			t.Errorf("%s: %s %s", c.name, st, why)
		}
	}
	gh.set("carol", pubOf(t, other))
	if st, _ := CheckGitHub(ctx, *att, aID); st != GitHubFailed {
		t.Errorf("key not on GitHub: %s", st)
	}
	gh.set("carol", "cert-authority "+pubOf(t, k))
	if st, _ := CheckGitHub(ctx, *att, aID); st != GitHubFailed {
		t.Errorf("key line with options was trusted: %s", st)
	}
	GitHubBase = "http://127.0.0.1:1"
	if st, _ := CheckGitHub(ctx, *att, aID); st != GitHubUnverified {
		t.Errorf("unreachable GitHub: %s", st)
	}
}

func TestValidGitHubUser(t *testing.T) {
	for _, u := range []string{"a", "octo-cat", "a1-b2-c3"} {
		if err := proto.ValidGitHubUser(u); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	for _, u := range []string{"", "-f", "a-", "a--b", "a/b", "../x", "a b", "Upper", "a\nb", strings.Repeat("a", 40)} {
		if proto.ValidGitHubUser(u) == nil {
			t.Errorf("%q accepted", u)
		}
	}
}
