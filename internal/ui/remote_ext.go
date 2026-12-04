package ui

import (
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/sturlabragason/fleet/internal/peer"
)

// remoteExt is the fleet-to-fleet state of one overview model (ADR-115/116),
// kept beside the public Model rather than in it.
type remoteExt struct {
	by    map[string]int        // unread remote mail per admiral
	taint map[string]peer.Taint // admirals tainted by remote text
	view  remoteView            // i: the remote inbox replaces the tiles
}

var remoteExts sync.Map // *Model -> *remoteExt

// rx is only used on the bubbletea loop, so the state needs no lock.
func (m *Model) rx() *remoteExt {
	v, _ := remoteExts.LoadOrStore(m, &remoteExt{})
	return v.(*remoteExt)
}

type remotePoll struct {
	by    map[string]int
	taint map[string]peer.Taint
}

type remoteInbox struct{}

func (remoteInbox) Open(m *Model) bool             { return m.rx().view.open }
func (remoteInbox) Key(m *Model, k string) tea.Cmd { return m.remoteKey(k) }
func (remoteInbox) Lines(m *Model) []string        { return m.remoteLines() }

func init() {
	Register(Extension{
		Name:   "peer",
		Poll:   func(be Backend) any { return remotePoll{by: remoteUnread(be), taint: taints(be)} },
		Apply:  remoteApply,
		Update: remoteUpdate,
		View:   remoteInbox{},
		Keys: map[string]func(*Model) tea.Cmd{"i": func(m *Model) tea.Cmd {
			m.rx().view = remoteView{open: true}
			return m.loadRemote()
		}},
		Badge: func(m *Model) string { return remoteBadge(m.rx().by) + taintBadge(m.rx().taint) },
	})
}

func remoteApply(m *Model, v any) {
	if p, ok := v.(remotePoll); ok {
		m.rx().by, m.rx().taint = p.by, p.taint
	}
}

func remoteUpdate(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	r := m.rx()
	switch msg := msg.(type) {
	case taintMsg:
		r.taint = msg.taint
		r.view.err = msg.info
		if msg.err != nil {
			r.view.err = msg.err.Error()
		}
		return nil, true
	case remoteMsg:
		r.view.peers = map[string]peer.Peer{}
		for _, p := range msg.peers {
			r.view.peers[p.Alias] = p
		}
		if msg.msgs != nil || msg.approvals != nil || msg.err == nil {
			r.view.msgs, r.view.approvals, r.view.boards = msg.msgs, msg.approvals, msg.boards
		}
		r.view.sel = min(r.view.sel, max(len(r.view.approvals)-1, 0))
		r.view.err = ""
		if msg.err != nil {
			r.view.err = msg.err.Error()
		}
		return nil, true
	}
	return nil, false
}
