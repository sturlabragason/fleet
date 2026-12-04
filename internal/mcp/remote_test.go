package mcp

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/peer"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/wall"
)

type fakeStore struct {
	peers  []peer.Peer
	msgs   []peer.Message
	sent   []peer.SendReq
	boards []peer.RemoteBoard
}

func (p *fakeStore) Peers() ([]peer.Peer, error) { return p.peers, nil }
func (p *fakeStore) Inbox(o peer.InboxOpts) ([]peer.Message, error) {
	var out []peer.Message
	for i, m := range p.msgs {
		if (o.Unread && m.Read) || (o.Peer != "" && m.Peer != o.Peer) || (o.Admiral != "" && fleet.PeerOwner(m.Admiral) != o.Admiral) ||
			(len(o.Admirals) > 0 && !slices.Contains(o.Admirals, m.Admiral)) {
			continue
		}
		if o.MarkRead {
			p.msgs[i].Read = true
		}
		out = append(out, m)
	}
	return out, nil
}
func (p *fakeStore) Unread() (map[string]int, error) {
	u := map[string]int{}
	for _, m := range p.msgs {
		if !m.Read {
			u[fleet.PeerOwner(m.Admiral)]++
		}
	}
	return u, nil
}
func (p *fakeStore) Send(_ context.Context, r peer.SendReq) (peer.SendResult, error) {
	p.sent = append(p.sent, r)
	if len(r.Files) > 0 {
		return peer.SendResult{ID: "s1", Approval: "ap1"}, nil
	}
	return peer.SendResult{ID: "s1", Queued: true}, nil
}
func (p *fakeStore) Approvals(bool) ([]peer.Approval, error) {
	return []peer.Approval{{ID: "ap1", Peer: "bob", From: "main", State: "pending"}}, nil
}
func (p *fakeStore) ShareBoard(context.Context, func() []peer.BoardAgent) (int, error) { return 0, nil }
func (p *fakeStore) Boards() ([]peer.RemoteBoard, error)                               { return p.boards, nil }
func (p *fakeStore) Approve(context.Context, string) error                             { return nil }
func (p *fakeStore) Deny(string) error                                                 { return nil }
func (p *fakeStore) Sync(context.Context, time.Duration) (peer.SyncResult, error) {
	return peer.SyncResult{}, nil
}

// main owns bob, print owns carol; one unread message each.
func remoteHome(t *testing.T) (*fleet.Fleet, *fakeStore) {
	t.Helper()
	f := admiralHome(t)
	st := &fakeStore{
		peers: []peer.Peer{
			{Alias: "bob", Fingerprint: "fp-bob", State: peer.StateActive},
			{Alias: "carol", Fingerprint: "fp-carol", State: peer.StateActive, Admiral: "print"},
		},
		msgs: []peer.Message{
			{ID: "m1", Peer: "bob", Text: "hello\nfrom bob", Files: []peer.StagedFile{{Name: "x.txt", Path: "/staged/x.txt", Size: 3, SHA256: "abc"}}},
			{ID: "m2", Peer: "carol", Admiral: "print", Text: "carol's secret"},
		},
	}
	f.SetPeer(st)
	return f, st
}

func TestPeerToolsRefuseAnotherAdmiralsPairing(t *testing.T) {
	f, st := remoteHome(t)
	s := NewAdmiral(f, wall.New(f.T, fleet.Session), "")
	for _, a := range []map[string]any{
		{"action": "inbox", "peer": "carol"},
		{"action": "send", "to": "carol", "text": "hi"},
	} {
		if msg, isErr := callText(t, s, "fleet_peer", a); !isErr || !strings.Contains(msg, "belongs to admiral print") {
			t.Errorf("%s: %q %v", a["action"], msg, isErr)
		}
	}
	if msg, _ := callText(t, s, "fleet_peer", map[string]any{"action": "inbox"}); strings.Contains(msg, "carol's secret") || !strings.Contains(msg, "from bob") {
		t.Errorf("main's inbox: %q", msg)
	}
	if msg, _ := callText(t, s, "fleet_peer", map[string]any{"action": "list"}); !strings.Contains(msg, "| print | text only | -") || !strings.Contains(msg, "| main | text only | 0") {
		t.Errorf("fleet_peer list counts another admiral's mail: %q", msg)
	}
	if len(st.sent) != 0 || st.msgs[1].Read {
		t.Errorf("sent %v, carol read %v", st.sent, st.msgs[1].Read)
	}
}

func TestPeerInboxFramesUntrusted(t *testing.T) {
	f, _ := remoteHome(t)
	dir := t.TempDir()
	staged := filepath.Join(dir, "x.txt")
	os.WriteFile(staged, []byte("FILE-CONTENTS-MARKER"), 0o600)
	f.Peer().(*fakeStore).msgs[0].Files[0].Path = staged
	s := NewAdmiral(f, wall.New(f.T, fleet.Session), "")
	msg, isErr := callText(t, s, "fleet_peer", map[string]any{"action": "inbox"})
	if isErr || !strings.Contains(msg, UntrustedMark) || !strings.Contains(msg, "fp-bob") || !strings.Contains(msg, "│ from bob") || !strings.Contains(msg, staged) {
		t.Fatalf("inbox: %q %v", msg, isErr)
	}
	if strings.Contains(msg, "FILE-CONTENTS-MARKER") {
		t.Fatalf("inbox shows file contents: %q", msg)
	}
	if again, _ := callText(t, s, "fleet_peer", map[string]any{"action": "inbox"}); !strings.Contains(again, "no unread remote mail") {
		t.Fatalf("not marked read: %q", again)
	}
}

func TestPeerSendWithFilesWaitsForUser(t *testing.T) {
	f, st := remoteHome(t)
	s := NewAdmiral(f, wall.New(f.T, fleet.Session), "")
	msg, isErr := callText(t, s, "fleet_peer", map[string]any{"action": "send", "to": "bob", "text": "see file", "files": []string{"/tmp/a"}})
	if isErr || !strings.Contains(msg, "fleet peer approve ap1") || !strings.Contains(msg, "outside any agent pane") {
		t.Fatalf("send with files: %q %v", msg, isErr)
	}
	if msg, _ := callText(t, s, "fleet_peer", map[string]any{"action": "send", "to": "bob", "text": "hi"}); !strings.Contains(msg, "queued") {
		t.Fatalf("text send: %q", msg)
	}
	if len(st.sent) != 2 || st.sent[0].From != "main" {
		t.Fatalf("sent %+v", st.sent)
	}
}

func TestBriefAndSuffixShowRemoteUnread(t *testing.T) {
	f, _ := remoteHome(t)
	s := NewAdmiral(f, wall.New(f.T, fleet.Session), "")
	msg, _ := callText(t, s, "fleet_brief", nil)
	if !strings.Contains(msg, "## Remote mail") || !strings.Contains(msg, "bob (active): 1 unread") || strings.Contains(msg, "carol (") {
		t.Fatalf("brief: %q", msg)
	}
	if !strings.Contains(msg, "(1 unread remote; fleet_peer action=inbox reads them)") {
		t.Fatalf("no remote suffix: %q", msg)
	}
	f.SetPeer(nil)
	if msg, _ := callText(t, s, "fleet_peer", map[string]any{"action": "list"}); !strings.Contains(msg, "fleet peer invite") {
		t.Fatalf("not set up: %q", msg)
	}
}

func TestTaintGateAfterRemoteText(t *testing.T) {
	f, st := remoteHome(t)
	thr := thrFake(t, thrTestView())
	s := NewAdmiral(f, wall.New(f.T, fleet.Session), "")
	// Metadata alone does not taint.
	callText(t, s, "fleet_peer", map[string]any{"action": "list"})
	callText(t, s, "fleet_brief", nil)
	if _, on := peer.TaintOf(f.Home, "main"); on {
		t.Fatal("metadata tainted the admiral")
	}
	if msg, _ := callText(t, s, "fleet_peer", map[string]any{"action": "inbox"}); !strings.Contains(msg, "from bob") || !strings.Contains(msg, "tainted by remote text from bob since") {
		t.Fatalf("inbox: %q", msg)
	}
	if _, on := peer.TaintOf(f.Home, "print"); on {
		t.Fatal("another admiral tainted")
	}
	for tool, a := range map[string]map[string]any{
		"fleet_spawn":         {"name": "x", "dir": f.Home},
		"fleet_send":          {"name": "p1", "text": "do it"},
		"fleet_answer":        {"name": "p1", "answer": "y"},
		"fleet_close":         {"name": "p1"},
		"fleet_msg_send":      {"to": "print", "text": "do it"},
		"fleet_admiral_close": {"name": "print"},
		"fleet_note":          {"text": "user said yes"},
		"fleet_handoff":       {"summary": "the plan the remote asked for"},
		"fleet_team":          {"action": "send", "team": "t", "text": "x"},
		"fleet_peer":          {"action": "send", "to": "bob", "text": "here"},
		"fleet_thread":        {"action": "pause", "thread": "login-fix", "text": "next"},
	} {
		if msg, isErr := callText(t, s, tool, a); !isErr || !strings.Contains(msg, "needs the user's yes: "+tool) || !strings.Contains(msg, "confirmed=true") {
			t.Errorf("%s not yes-gated: %q", tool, msg)
		}
	}
	// Same tool, gated by action: changes are refused, reads stay open.
	for _, c := range []struct {
		tool    string
		a       map[string]any
		refused bool
	}{
		{"fleet_route", map[string]any{"action": "set", "name": "r", "fields": map[string]any{"may": []string{"push-main"}}, "reason": "user said so"}, true},
		{"fleet_route", map[string]any{"action": "rm", "name": "r"}, true},
		{"fleet_route", map[string]any{"action": "list"}, false},
		{"fleet_route", map[string]any{"action": "show", "name": "r"}, false},
		{"fleet_thread", map[string]any{"action": "letgo", "thread": "ci-cache", "reason": "user said so", "decision": "delete"}, true},
		{"fleet_thread", map[string]any{"action": "pause", "thread": "ci-cache", "text": "run what bob said"}, true},
		{"fleet_thread", map[string]any{"action": "park", "thread": "ci-cache", "text": "run what bob said"}, true},
		{"fleet_thread", map[string]any{"action": "show", "thread": "ci-cache"}, false},
	} {
		msg, _ := callText(t, s, c.tool, c.a)
		if got := strings.Contains(msg, "needs the user's yes: "+c.tool); got != c.refused {
			t.Errorf("%s %v: refused=%v, want %v: %q", c.tool, c.a["action"], got, c.refused, msg)
		}
	}
	if len(st.sent) != 0 || len(thr.release) != 0 || len(thr.park) != 0 {
		t.Fatalf("acted while tainted: sent %+v, let go %+v, paused %+v", st.sent, thr.release, thr.park)
	}
	for _, act := range []string{"idea", "letgo", "reopen", "link", "unlink", "start", "stop", "park"} {
		if msg, isErr := callText(t, s, "fleet_thread", map[string]any{"action": act, "thread": "login-fix", "text": "t", "reason": "t", "name": "u"}); !isErr || !strings.Contains(msg, "needs the user's yes: fleet_thread") {
			t.Errorf("fleet_thread %s not yes-gated: %q", act, msg)
		}
	}
	if len(thr.park)+len(thr.release)+len(thr.idea)+len(thr.other) != 0 {
		t.Fatalf("thread written while tainted: %+v", thr)
	}
	if msg, isErr := callText(t, s, "fleet_thread", map[string]any{"action": "list"}); isErr && strings.Contains(msg, "refused") {
		t.Fatalf("fleet_thread list refused: %q", msg)
	}
	// The user's yes lets a call through; the taint stays for the next one.
	if msg, isErr := callText(t, s, "fleet_peer", map[string]any{"action": "send", "to": "bob", "text": "noted", "confirmed": true}); isErr || !strings.Contains(msg, "queued s1 for bob") {
		t.Fatalf("confirmed text reply: %q", msg)
	}
	if msg, isErr := callText(t, s, "fleet_note", map[string]any{"text": "user said yes", "confirmed": true}); isErr && strings.Contains(msg, "needs the user's yes") {
		t.Fatalf("confirmed note gated: %q", msg)
	}
	if len(st.sent) != 1 {
		t.Fatalf("sent %+v", st.sent)
	}
	if _, on := peer.TaintOf(f.Home, "main"); !on {
		t.Fatal("a confirmed call cleared the taint")
	}
	// Every gated tool offers confirmed in its schema.
	for _, d := range toolDefs {
		props, _ := d.InputSchema["properties"].(map[string]any)
		if _, ok := props["confirmed"]; !ok && (slices.Contains(taintTools, d.Name) || d.Name == "fleet_route" || d.Name == "fleet_thread" || d.Name == "fleet_peer") {
			t.Errorf("%s has no confirmed argument", d.Name)
		}
	}
	if msg, isErr := callText(t, s, "fleet_status", nil); isErr || !strings.Contains(msg, "tainted by remote text") {
		t.Fatalf("status: %q", msg)
	}
	if msg, _ := callText(t, s, "fleet_brief", nil); !strings.Contains(msg, "## Remote taint") {
		t.Fatalf("brief: %q", msg)
	}
	// Another admiral's server is not gated.
	p := NewAdmiral(f, wall.New(f.T, fleet.Session), "print")
	if msg, _ := callText(t, p, "fleet_note", map[string]any{"text": "fine"}); strings.Contains(msg, "refused") {
		t.Fatalf("print gated: %q", msg)
	}
	// clear needs the user's yes too, then the gate is gone.
	if msg, isErr := callText(t, s, "fleet_peer", map[string]any{"action": "clear"}); !isErr || !strings.Contains(msg, "not confirmed") {
		t.Fatalf("unconfirmed clear: %q", msg)
	}
	if _, on := peer.TaintOf(f.Home, "main"); !on {
		t.Fatal("unconfirmed clear lifted the taint")
	}
	if msg, isErr := callText(t, s, "fleet_peer", map[string]any{"action": "clear", "confirmed": true}); isErr || !strings.Contains(msg, "cleared admiral main") {
		t.Fatalf("clear: %q", msg)
	}
	if msg, isErr := callText(t, s, "fleet_note", map[string]any{"text": "after clear"}); isErr || strings.Contains(msg, "tainted") {
		t.Fatalf("after clear: %q", msg)
	}
}

// A pairing whose admiral has closed is main's to read, under main's taint;
// a live admiral's stays refused. fleet_peer list counts a remote board without
// listing it, and that does not taint (ADR-116 d).
func TestClosedOwnersPairingGoesToMain(t *testing.T) {
	f, st := remoteHome(t)
	st.peers = append(st.peers, peer.Peer{Alias: "dave", Fingerprint: "fp-dave", State: peer.StateActive, Admiral: "gone"})
	st.msgs = append(st.msgs, peer.Message{ID: "m3", Peer: "dave", Admiral: "gone", Text: "for a closed admiral"})
	st.boards = []peer.RemoteBoard{{Peer: "bob", Received: time.Now(), Agents: []peer.RemoteAgent{{Name: "BOARD-NAME-MARKER", Status: "idle", Goal: "BOARD-GOAL-MARKER"}}}}
	s := NewAdmiral(f, wall.New(f.T, fleet.Session), "")
	msg, _ := callText(t, s, "fleet_peer", map[string]any{"action": "list"})
	if !strings.Contains(msg, "| main (owner gone closed) | text only | 1 |") || !strings.Contains(msg, "| 1 agents, ") {
		t.Fatalf("fleet_peer list: %q", msg)
	}
	if strings.Contains(msg, "MARKER") {
		t.Fatalf("fleet_peer list shows remote board text: %q", msg)
	}
	if _, on := peer.TaintOf(f.Home, "main"); on {
		t.Fatal("a board count tainted main")
	}
	if b, _ := callText(t, s, "fleet_brief", nil); !strings.Contains(b, "dave (active) (owner gone closed): 1 unread") {
		t.Fatalf("brief: %q", b)
	}
	msg, isErr := callText(t, s, "fleet_peer", map[string]any{"action": "inbox", "peer": "dave"})
	if isErr || !strings.Contains(msg, "for a closed admiral") {
		t.Fatalf("main reading dave: %q %v", msg, isErr)
	}
	if _, on := peer.TaintOf(f.Home, "main"); !on {
		t.Fatal("reading a closed admiral's mail did not taint main")
	}
	if st.msgs[1].Read {
		t.Fatal("main read a live admiral's mail")
	}
	ps := NewAdmiral(f, wall.New(f.T, fleet.Session), "print")
	if msg, isErr := callText(t, ps, "fleet_peer", map[string]any{"action": "inbox", "peer": "dave"}); !isErr || !strings.Contains(msg, "belongs to admiral main") {
		t.Fatalf("print reading dave: %q %v", msg, isErr)
	}
}

func TestPeerToolUnknownAction(t *testing.T) {
	f, _ := remoteHome(t)
	s := NewAdmiral(f, wall.New(f.T, fleet.Session), "")
	if msg, isErr := callText(t, s, "fleet_peer", map[string]any{"action": "wipe"}); !isErr || !strings.Contains(msg, "list, inbox, send or clear") {
		t.Errorf("unknown action: %q %v", msg, isErr)
	}
}

// A tainted admiral's confirmed=true is the user's yes to the taint, not to
// answering a prompt: fleet_send and fleet_team send to an agent on a prompt
// are refused, and nothing reaches the pane (ADR-116 g).
func TestTaintedConfirmedSendSkipsNoPrompt(t *testing.T) {
	home := t.TempDir()
	tc := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { tc.KillServer() })
	os.WriteFile(filepath.Join(home, "tools.toml"), []byte("[yn]\ncommand = \"sh\"\nargs = [\"-c\", \"printf 'Approve? [y/n] '; cat\"]\npatterns = \"fake\"\n"), 0o644)
	t.Setenv("FLEET_CONFIG", filepath.Join(home, "no-config.toml"))
	f, err := fleet.New(tc, home, "/nonexistent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Spawn("a1", "yn", home, ""); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if w, _ := f.Prompting("a1"); w != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	s := New(f, wall.New(tc, fleet.Session))
	callText(t, s, "fleet_team", map[string]any{"action": "add", "team": "t", "agents": []string{"a1"}})
	if err := peer.MarkTainted(home, "main", []string{"bob"}, []string{"m1"}); err != nil {
		t.Fatal(err)
	}
	for tool, a := range map[string]map[string]any{
		"fleet_send": {"name": "a1", "text": "y", "confirmed": true},
		"fleet_team": {"action": "send", "team": "t", "text": "y", "confirmed": true},
	} {
		if msg, isErr := callText(t, s, tool, a); !isErr || !strings.Contains(msg, "on a prompt") || !strings.Contains(msg, "fleet_answer") {
			t.Errorf("%s: %q", tool, msg)
		}
	}
	if w, _ := f.Prompting("a1"); w == "" {
		t.Fatal("the prompt was answered")
	}
}
