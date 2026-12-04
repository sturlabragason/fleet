package peer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/peer/proto"
)

var ctx = context.Background()

func newStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("FLEET_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// must panics on err; the test fails with the stack.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func sync1(t *testing.T, s *Store) SyncResult {
	t.Helper()
	return must(s.Sync(ctx, 0))
}

func keys(t *testing.T, s *Store) *proto.Keys { t.Helper(); return must(s.Keys()) }

// pairUp pairs a (inviter, calls b "bob") with b (joiner, calls a "alice").
func pairUp(t *testing.T, scopeA, scopeB []string, admB string) (a, b *Store, r *fakeRelay) {
	t.Helper()
	r = newFakeRelay(t)
	a, b = pairAt(t, r.srv.URL, r.allow, scopeA, scopeB, admB)
	return a, b, r
}

// pairAt pairs two new stores through the relay at url; allow registers
// the inviter there.
func pairAt(t *testing.T, url string, allow func(id string), scopeA, scopeB []string, admB string) (a, b *Store) {
	t.Helper()
	a, b = newStore(t), newStore(t)
	allow(keys(t, a).ID())
	tok := must(a.Invite(ctx, url, scopeA, "alice", ""))
	p := must(b.Join(ctx, tok, JoinOpts{Alias: "alice", Label: "Bob Smith", Scope: scopeB, Admiral: admB}))
	aID, aFP := must2(t, a.Self)
	if p.ID != aID || p.Fingerprint != aFP || p.State != StatePending {
		t.Fatalf("joiner's view of inviter: %+v", p)
	}
	sync1(t, b)
	res := sync1(t, a)
	if len(res.Paired) != 1 || res.Paired[0] != "bob-smith" {
		t.Fatalf("inviter paired %v", res.Paired)
	}
	if _, err := a.Send(t.Context(), SendReq{To: "bob-smith", Text: "hi"}); err == nil {
		t.Fatal("send to a pending peer worked")
	}
	acc := must(a.Accept("bob-smith", "bob"))
	bID, bFP := must2(t, b.Self)
	if acc.ID != bID || acc.Fingerprint != bFP || acc.State != StateActive {
		t.Fatalf("inviter's view of joiner: %+v", acc)
	}
	sync1(t, a)
	if res := sync1(t, b); len(res.Paired) != 1 {
		t.Fatalf("joiner paired %v", res.Paired)
	}
	if ps := must(b.Peers()); ps[0].State != StateActive {
		t.Fatalf("joiner peer state %s", ps[0].State)
	}
	return a, b
}

func must2(t *testing.T, f func() (string, string, error)) (string, string) {
	t.Helper()
	x, y, err := f()
	if err != nil {
		t.Fatal(err)
	}
	return x, y
}

func TestPairAndTextBothWays(t *testing.T) {
	a, b, _ := pairUp(t, nil, nil, "work")
	res := must(a.Send(t.Context(), SendReq{To: "bob", Text: "hello bob", Thread: "t1"}))
	if !res.Queued {
		t.Fatal("text not queued")
	}
	sync1(t, a)
	got := sync1(t, b).Received
	if len(got) != 1 || got[0].Text != "hello bob" || got[0].Peer != "alice" || got[0].Admiral != "work" || got[0].Thread != "t1" {
		t.Fatalf("b received %+v", got)
	}
	if u := must(b.Unread()); u["work"] != 1 || u["main"] != 0 {
		t.Fatalf("b unread %v", u)
	}
	must(b.Send(t.Context(), SendReq{To: "alice", Text: "hi alice"}))
	sync1(t, b)
	sync1(t, a)
	in := must(a.Inbox(InboxOpts{Unread: true, MarkRead: true}))
	if len(in) != 1 || in[0].Text != "hi alice" || in[0].Admiral != "main" {
		t.Fatalf("a inbox %+v", in)
	}
	if u := must(a.Unread()); u["main"] != 0 {
		t.Fatalf("a unread after read %v", u)
	}
	if in := must(a.Inbox(InboxOpts{Unread: true})); len(in) != 0 {
		t.Fatalf("still unread %+v", in)
	}
}

func TestFileViaApproval(t *testing.T) {
	dir := must(filepath.EvalSymlinks(t.TempDir()))
	a, b, _ := pairUp(t, []string{dir}, nil, "")
	f := filepath.Join(dir, "notes.sh")
	os.WriteFile(f, []byte("#!/bin/sh\necho hi\n"), 0o755)
	res := must(a.Send(t.Context(), SendReq{To: "bob", Text: "a script", Files: []string{f}}))
	if res.Queued || res.Approval == "" {
		t.Fatalf("file send not parked: %+v", res)
	}
	ap := must(a.Approvals(true))
	if len(ap) != 1 || !strings.Contains(ap[0].Preview, "echo hi") || !strings.Contains(ap[0].Preview, "notes.sh") {
		t.Fatalf("approvals %+v", ap)
	}
	if n := sync1(t, a).Sent; n != 0 {
		t.Fatalf("sent %d before approval", n)
	}
	if err := a.Approve(t.Context(), res.Approval); err != nil {
		t.Fatal(err)
	}
	if len(must(a.Approvals(true))) != 0 {
		t.Fatal("approval still pending")
	}
	sync1(t, a)
	got := sync1(t, b).Received
	if len(got) != 1 || len(got[0].Files) != 1 || got[0].Text != "a script" {
		t.Fatalf("b received %+v", got)
	}
	sf := got[0].Files[0]
	fi := must(os.Stat(sf.Path))
	if fi.Mode().Perm() != 0o600 || sf.Name != "notes.sh" || !strings.HasPrefix(sf.Path, filepath.Join(b.Dir, "staging", "alice", got[0].ID)) {
		t.Fatalf("staged %+v mode %v", sf, fi.Mode())
	}
	if data, _ := os.ReadFile(sf.Path); string(data) != "#!/bin/sh\necho hi\n" {
		t.Fatalf("staged content %q", data)
	}
}

func TestApprovalRefusesChangedFile(t *testing.T) {
	dir := must(filepath.EvalSymlinks(t.TempDir()))
	a, _, _ := pairUp(t, []string{dir}, nil, "")
	f := filepath.Join(dir, "x.txt")
	os.WriteFile(f, []byte("one"), 0o644)
	res := must(a.Send(t.Context(), SendReq{To: "bob", Files: []string{f}}))
	os.WriteFile(f, []byte("two"), 0o644)
	if err := a.Approve(t.Context(), res.Approval); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("approve of changed file: %v", err)
	}
	if err := a.Deny(res.Approval); err != nil {
		t.Fatal(err)
	}
	if err := a.Approve(t.Context(), res.Approval); err == nil {
		t.Fatal("approved a denied send")
	}
}

func TestOutboundGate(t *testing.T) {
	dir := must(filepath.EvalSymlinks(t.TempDir()))
	out := must(filepath.EvalSymlinks(t.TempDir()))
	a, _, _ := pairUp(t, []string{dir}, nil, "")
	for _, txt := range []string{
		"here: api_key = " + strings.Repeat("q7", 10),
		"ghp_" + strings.Repeat("a", 36),
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"AKIA" + strings.Repeat("B", 16),
	} {
		if _, err := a.Send(t.Context(), SendReq{To: "bob", Text: txt}); err == nil || !strings.Contains(err.Error(), "secret") {
			t.Errorf("secret text %q: %v", txt, err)
		}
	}
	outside := filepath.Join(out, "x.txt")
	os.WriteFile(outside, []byte("x"), 0o644)
	link := filepath.Join(dir, "link.txt")
	os.Symlink(outside, link)
	env := filepath.Join(dir, ".env.local")
	os.WriteFile(env, []byte("X=1"), 0o644)
	sec := filepath.Join(dir, "conf.yaml")
	os.WriteFile(sec, []byte("password: hunter2hunter2hunter2"), 0o644)
	for _, f := range []string{outside, link, env, sec, dir} {
		if _, err := a.Send(t.Context(), SendReq{To: "bob", Files: []string{f}}); err == nil {
			t.Errorf("file %s was not refused", f)
		}
	}
	if ap := must(a.Approvals(false)); len(ap) != 0 {
		t.Fatalf("refused sends left approvals: %+v", ap)
	}
}

func TestRepoNameScope(t *testing.T) {
	root := must(filepath.EvalSymlinks(t.TempDir()))
	repo := filepath.Join(root, "myrepo")
	os.MkdirAll(filepath.Join(repo, "sub"), 0o755)
	if err := runGit(repo, "init", "-q"); err != nil {
		t.Skip("git not available")
	}
	f := filepath.Join(repo, "sub", "a.txt")
	os.WriteFile(f, []byte("x"), 0o644)
	if !inScope(t.Context(), f, []string{"myrepo"}) || inScope(t.Context(), f, []string{"other"}) || inScope(t.Context(), filepath.Join(root, "b"), []string{"myrepo"}) {
		t.Fatal("repo-name scope")
	}
}

func TestReplayAndStrangersDropped(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	bID := keys(t, b).ID()
	must(a.Send(t.Context(), SendReq{To: "bob", Text: "once"}))
	sync1(t, a)
	r.mu.Lock()
	saved := append([]proto.Envelope{}, r.envs[bID]...)
	r.mu.Unlock()
	if len(sync1(t, b).Received) != 1 {
		t.Fatal("first delivery")
	}
	r.inject(bID, saved[0])
	if got := sync1(t, b).Received; len(got) != 0 {
		t.Fatalf("replay delivered %+v", got)
	}
	// A fleet b never paired with.
	c := newStore(t)
	kc := keys(t, c)
	bBox := keys(t, b).BoxPub()
	env := must(proto.Seal(kc, bID, bBox, proto.Header{Seq: 1}, proto.Body{Parts: []proto.Part{{Text: "let me in"}}}))
	r.inject(bID, *env)
	// A pairing attempt with a made-up proof.
	pe := must(proto.Seal(kc, bID, bBox, proto.Header{Kind: proto.KindPair, Seq: 2}, proto.Body{Pair: &proto.Pair{Box: kc.BoxPub(), Proof: "bogus"}}))
	r.inject(bID, *pe)
	res := sync1(t, b)
	if len(res.Received) != 0 || len(res.Paired) != 0 || r.queued(bID) != 0 {
		t.Fatalf("stranger: %+v, %d left on relay", res, r.queued(bID))
	}
	if ps := must(b.Peers()); len(ps) != 1 {
		t.Fatalf("peers %+v", ps)
	}
	if in := must(b.Inbox(InboxOpts{})); len(in) != 1 {
		t.Fatalf("inbox %+v", in)
	}
}

func TestRevokeStopsDelivery(t *testing.T) {
	a, b, _ := pairUp(t, nil, nil, "")
	must(b.Send(t.Context(), SendReq{To: "alice", Text: "queued before revoke"}))
	sync1(t, b)
	if err := a.Revoke("bob"); err != nil {
		t.Fatal(err)
	}
	if got := sync1(t, a).Received; len(got) != 0 {
		t.Fatalf("revoked peer delivered %+v", got)
	}
	if _, err := a.Send(t.Context(), SendReq{To: "bob", Text: "x"}); err == nil {
		t.Fatal("send to revoked peer")
	}
	res := sync1(t, b)
	if len(res.Paired) != 1 {
		t.Fatalf("b did not see revoke: %+v", res)
	}
	if ps := must(b.Peers()); ps[0].State != StateRevoked {
		t.Fatalf("b peer %+v", ps[0])
	}
	if _, err := b.Send(t.Context(), SendReq{To: "alice", Text: "x"}); err == nil {
		t.Fatal("send after being revoked")
	}
}

func TestStagingSanitisesNames(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	ka, kb := keys(t, a), keys(t, b)
	var parts []proto.Part
	for _, n := range []string{"../../.bashrc", "/etc/passwd", "..", "a\x1b[31m.txt", "passwd"} {
		data := []byte("data " + n)
		ct, id, key := must3(t, data)
		r.mu.Lock()
		r.blobs[id] = ct
		r.mu.Unlock()
		parts = append(parts, proto.Part{File: &proto.FilePart{Name: n, Size: int64(len(data)), SHA256: sha(data), Blob: id, Key: key}})
	}
	env := must(proto.Seal(ka, kb.ID(), kb.BoxPub(), proto.Header{Kind: proto.KindFile, Seq: 50}, proto.Body{Parts: parts}))
	r.inject(kb.ID(), *env)
	got := sync1(t, b).Received
	if len(got) != 1 {
		t.Fatalf("received %+v", got)
	}
	var names []string
	for _, f := range got[0].Files {
		names = append(names, f.Name)
		if filepath.Dir(f.Path) != filepath.Join(b.Dir, "staging", "alice", env.ID) {
			t.Errorf("staged outside its dir: %s", f.Path)
		}
		if fi, err := os.Lstat(f.Path); err != nil || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
			t.Errorf("staged %s: %v %v", f.Path, fi.Mode(), err)
		}
	}
	want := "bashrc,passwd,file,a[31m.txt,passwd-2"
	if strings.Join(names, ",") != want {
		t.Fatalf("names %v, want %s", names, want)
	}
}

func TestBadBlobDropped(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	ka, kb := keys(t, a), keys(t, b)
	data := []byte("real")
	ct, id, key := must3(t, data)
	r.mu.Lock()
	r.blobs[id] = ct
	r.mu.Unlock()
	fp := &proto.FilePart{Name: "x", Size: 4, SHA256: sha([]byte("fake")), Blob: id, Key: key}
	env := must(proto.Seal(ka, kb.ID(), kb.BoxPub(), proto.Header{Kind: proto.KindFile, Seq: 60}, proto.Body{Parts: []proto.Part{{File: fp}}}))
	r.inject(kb.ID(), *env)
	if got := sync1(t, b).Received; len(got) != 0 {
		t.Fatalf("bad sha delivered %+v", got)
	}
	ents, _ := os.ReadDir(filepath.Join(b.Dir, "staging", "alice"))
	if len(ents) != 0 {
		t.Fatalf("left staging behind: %v", ents)
	}
}

func TestMalformedEnvIDDropped(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	ka, kb := keys(t, a), keys(t, b)
	stageFile := func(seq uint64, id string) *proto.Envelope {
		data := []byte("x")
		ct, bid, key := must3(t, data)
		r.mu.Lock()
		r.blobs[bid] = ct
		r.mu.Unlock()
		fp := &proto.FilePart{Name: "f", Size: 1, SHA256: sha(data), Blob: bid, Key: key}
		return must(proto.Seal(ka, kb.ID(), kb.BoxPub(), proto.Header{ID: id, Kind: proto.KindFile, Seq: seq}, proto.Body{Parts: []proto.Part{{File: fp}}}))
	}
	r.inject(kb.ID(), *stageFile(70, ""))
	first := sync1(t, b).Received
	if len(first) != 1 {
		t.Fatalf("first file: %+v", first)
	}
	for i, id := range []string{"..", ".", "a/b"} {
		r.inject(kb.ID(), *stageFile(uint64(71+i), id))
	}
	if got := sync1(t, b).Received; len(got) != 0 || r.queued(kb.ID()) != 0 {
		t.Fatalf("malformed ids delivered %+v, %d left", got, r.queued(kb.ID()))
	}
	if _, err := os.Stat(first[0].Files[0].Path); err != nil {
		t.Fatalf("earlier staged file gone: %v", err)
	}
}

func TestRedeliveryAfterCrashIsDeduped(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	bID := keys(t, b).ID()
	statePath := filepath.Join(b.Dir, "state.json")
	before := must(os.ReadFile(statePath))
	must(a.Send(t.Context(), SendReq{To: "bob", Text: "once"}))
	sync1(t, a)
	r.mu.Lock()
	saved := append([]proto.Envelope{}, r.envs[bID]...)
	r.mu.Unlock()
	sync1(t, b)
	// Crash after the inbox append, before state.json and unread.json: the
	// replay state forgets the envelope and the unread cache is stale.
	if err := os.WriteFile(statePath, before, 0o600); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(b.Dir, "unread.json"), []byte(`{"size":1,"counts":{}}`), 0o600)
	if got := must(b.Unread()); got["main"] != 1 {
		t.Fatalf("stale cache not rebuilt: %v", got)
	}
	r.inject(bID, saved[0])
	sync1(t, b)
	if in := must(b.Inbox(InboxOpts{})); len(in) != 1 {
		t.Fatalf("redelivery duplicated: %+v", in)
	}
	if got := must(b.Unread()); got["main"] != 1 {
		t.Fatalf("unread %v", got)
	}
}

func TestCorruptPeersFailsClosed(t *testing.T) {
	a, _, _ := pairUp(t, nil, nil, "")
	os.WriteFile(filepath.Join(a.Dir, "peers.json"), []byte("{nope"), 0o600)
	if _, err := a.Peers(); err == nil {
		t.Fatal("Peers on a broken file")
	}
	if _, err := a.Send(t.Context(), SendReq{To: "bob", Text: "x"}); err == nil {
		t.Fatal("Send on a broken file")
	}
	if _, err := a.Sync(ctx, 0); err == nil {
		t.Fatal("Sync on a broken file")
	}
	if b, _ := os.ReadFile(filepath.Join(a.Dir, "peers.json")); string(b) != "{nope" {
		t.Fatal("broken file was rewritten")
	}
}

func TestSanitizeName(t *testing.T) {
	for in, want := range map[string]string{
		"../x": "x", ".bashrc": "bashrc", `..\..\evil.exe`: "evil.exe", "": "file", "...": "file",
		"a/b/c.txt": "c.txt", "ok name.pdf": "ok name.pdf", "x\u202egpj.exe": "xgpj.exe",
		strings.Repeat("é", 80): strings.Repeat("é", 50),
	} {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHumanGate(t *testing.T) {
	home := t.TempDir()
	if err := board.NewStore(home).Update(func(b *board.Board) error {
		if b.Agents == nil {
			b.Agents = map[string]*board.Agent{}
		}
		b.Agents["a1"] = &board.Agent{Name: "a1", PaneID: "%5"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	envOf := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	noTags := func(string, string) (string, string, error) { return "", "", nil }
	sup := func(string, string) (string, string, error) { return "", "sup", nil }
	fleetTmux := "/tmp/tmux-1000/fleet-test-x,123,0"
	cases := []struct {
		name string
		tty  bool
		env  func(string) string
		tags func(string, string) (string, string, error)
		ok   bool
	}{
		{"plain terminal", true, envOf(), noTags, true},
		{"not a tty", false, envOf(), noTags, false},
		{"agent pane", true, envOf("TMUX_PANE", "%5", "TMUX", fleetTmux), noTags, false},
		{"agent pane, TMUX unset", true, envOf("TMUX_PANE", "%5"), noTags, false},
		{"admiral pane", true, envOf("TMUX_PANE", "%9", "TMUX", fleetTmux), sup, false},
		{"other fleet pane", true, envOf("TMUX_PANE", "%9", "TMUX", fleetTmux), noTags, true},
		{"user's own tmux", true, envOf("TMUX_PANE", "%5", "TMUX", "/tmp/tmux-1000/default,1,0"), noTags, true},
		{"claude env", true, envOf("CLAUDECODE", "1"), noTags, false},
		{"copilot env", true, envOf("COPILOT_CLI", "1"), noTags, false},
	}
	noAnc := func() (string, error) { return "", nil }
	for _, c := range cases {
		err := humanGate(home, c.tty, c.env, c.tags, noAnc)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok=%v", c.name, err, c.ok)
		}
	}
	// Environment cleared, but a parent process is an agent's pane.
	if err := humanGate(home, true, envOf(), noTags, func() (string, error) { return `agent "a1"`, nil }); err == nil {
		t.Error("agent ancestor: gate passed")
	}
	if err := humanGate(home, true, envOf(), noTags, func() (string, error) { return "", errors.New("ps failed") }); err == nil {
		t.Error("ancestry unknown: gate passed")
	}
}

func TestPumpBusyReturnsAtOnce(t *testing.T) {
	a, _, _ := pairUp(t, nil, nil, "")
	unlock, ok, err := a.flock(filePumpLock, true)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer unlock()
	done := make(chan struct{})
	go func() { a.Sync(ctx, 10*time.Second); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Sync waited for a busy pump")
	}
}

func must3(t *testing.T, data []byte) ([]byte, string, string) {
	t.Helper()
	ct, id, key, err := proto.SealBlob(data)
	if err != nil {
		t.Fatal(err)
	}
	return ct, id, key
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func runGit(dir string, args ...string) error {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Run()
}

// An inviter the relay does not know is told how to get registered.
func TestInviteNotRegisteredHint(t *testing.T) {
	r := newFakeRelay(t)
	a := newStore(t)
	_, err := a.Invite(ctx, r.srv.URL, nil, "", "")
	id := keys(t, a).ID()
	if err == nil || !strings.Contains(err.Error(), "FLEET_RELAY_ALLOW="+id) {
		t.Fatalf("invite error: %v", err)
	}
}
