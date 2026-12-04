package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/peer"
)

type peerStore struct {
	unread   map[string]int
	approved []string
	boards   []peer.RemoteBoard
}

func (p *peerStore) Peers() ([]peer.Peer, error) {
	return []peer.Peer{{Alias: "bob", Fingerprint: "fp-bob", State: peer.StateActive}}, nil
}
func (p *peerStore) Inbox(o peer.InboxOpts) ([]peer.Message, error) {
	if o.MarkRead {
		panic("the board must not mark remote mail read")
	}
	return []peer.Message{{ID: "m1", Peer: "bob", Text: "REMOTE-TEXT-MARKER", Files: []peer.StagedFile{{Path: "/staged/x.txt", Size: 3}}}}, nil
}
func (p *peerStore) Unread() (map[string]int, error) { return p.unread, nil }
func (p *peerStore) Send(context.Context, peer.SendReq) (peer.SendResult, error) {
	return peer.SendResult{}, nil
}
func (p *peerStore) Approvals(bool) ([]peer.Approval, error) {
	return []peer.Approval{{ID: "ap1", Peer: "bob", From: "main", Preview: "send x.txt to bob", Files: []string{"/tmp/x.txt"}}}, nil
}
func (p *peerStore) ShareBoard(context.Context, func() []peer.BoardAgent) (int, error) { return 0, nil }
func (p *peerStore) Boards() ([]peer.RemoteBoard, error)                               { return p.boards, nil }
func (p *peerStore) Approve(_ context.Context, id string) error {
	p.approved = append(p.approved, id)
	return nil
}
func (p *peerStore) Deny(string) error { return nil }
func (p *peerStore) Sync(context.Context, time.Duration) (peer.SyncResult, error) {
	return peer.SyncResult{}, nil
}

type peerBE struct {
	fakeBE
	st *peerStore
}

func (b *peerBE) Peer() fleet.PeerStore { return b.st }

// run feeds a command's message (and any message it yields) back to m.
func runCmd(m *Model, c tea.Cmd) {
	for c != nil {
		msg := c()
		if msg == nil {
			return
		}
		_, c = m.Update(msg)
		if _, ok := msg.(agentsMsg); ok {
			return
		}
	}
}

func TestRemoteBadgeAndInbox(t *testing.T) {
	zone.NewGlobal()
	st := &peerStore{unread: map[string]int{"main": 2}}
	be := &peerBE{st: st}
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	runCmd(m, m.poll())
	if h := m.header(); !strings.Contains(h, "⇄ 2 remote") {
		t.Fatalf("no remote badge: %q", h)
	}
	runCmd(m, m.key("i"))
	v := m.View().Content
	for _, want := range []string{"remote inbox", "ap1", "file /tmp/x.txt", "send x.txt to bob", "bob", "fp-bob", "/staged/x.txt"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "REMOTE-TEXT-MARKER") {
		t.Fatalf("board shows remote text:\n%s", v)
	}
	runCmd(m, m.key("y"))
	if len(st.approved) != 1 || st.approved[0] != "ap1" || !strings.Contains(m.View().Content, "approved ap1") {
		t.Fatalf("approve: %v\n%s", st.approved, m.View().Content)
	}
	m.key("esc")
	if m.rx().view.open {
		t.Fatal("esc did not close the remote inbox")
	}
}

func TestRemoteBadgeSplitsByAdmiral(t *testing.T) {
	if got := remoteBadge(map[string]int{"main": 1, "print": 2}); got != "  ⇄ remote main 1 · print 2" {
		t.Fatalf("%q", got)
	}
	if remoteBadge(nil) != "" {
		t.Fatal("badge with nothing unread")
	}
}

type taintBE struct {
	peerBE
	t       map[string]peer.Taint
	cleared []string
}

func (b *taintBE) Taints() map[string]peer.Taint { return b.t }
func (b *taintBE) ClearTaint(a string) error {
	b.cleared = append(b.cleared, a)
	delete(b.t, a)
	return nil
}

func TestTaintBadgeAndClear(t *testing.T) {
	zone.NewGlobal()
	be := &taintBE{peerBE: peerBE{st: &peerStore{}}, t: map[string]peer.Taint{"main": {Admiral: "main", Peers: []string{"bob"}, Since: time.Now()}}}
	m := New(be, "")
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	runCmd(m, m.poll())
	if h := m.header(); !strings.Contains(h, "⚠ tainted main") {
		t.Fatalf("no taint badge: %q", h)
	}
	runCmd(m, m.key("i"))
	if v := m.View().Content; !strings.Contains(v, "tainted admirals") || !strings.Contains(v, "from bob") || !strings.Contains(v, "c clear taint") {
		t.Fatalf("view:\n%s", v)
	}
	runCmd(m, m.key("c"))
	if len(be.cleared) != 1 || be.cleared[0] != "main" || len(m.rx().taint) != 0 || !strings.Contains(m.View().Content, "cleared the taint of main") {
		t.Fatalf("clear: %v %v\n%s", be.cleared, m.rx().taint, m.View().Content)
	}
}

// The `i` view shows each paired fleet's shared board, with remote names
// stripped of escape sequences and the list capped (ADR-116 d).
func TestRemoteBoardSection(t *testing.T) {
	zone.NewGlobal()
	var as []peer.RemoteAgent
	as = append(as, peer.RemoteAgent{Name: "evil\x1b[2Jname", Status: "working", Profile: "copilot", Since: time.Now().Add(-5 * time.Minute), Goal: "fix the parser"})
	for i := range boardRows + 5 {
		as = append(as, peer.RemoteAgent{Name: fmt.Sprintf("w%d", i), Status: "idle"})
	}
	st := &peerStore{boards: []peer.RemoteBoard{{Peer: "bob", Received: time.Now().Add(-2 * time.Minute), Agents: as}}}
	m := New(&peerBE{st: st}, "")
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 80})
	runCmd(m, m.key("i"))
	v := strings.Join(m.remoteLines(), "\n")
	for _, want := range []string{"remote boards", "bob", "26 agents · 2m ago", "evil [2Jname", "working", "5m", "copilot", "fix the parser", "… 6 more"} {
		if !strings.Contains(v, want) {
			t.Errorf("board lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "\x1b[2J") {
		t.Fatal("a remote escape sequence reached the view")
	}
}
