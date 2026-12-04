package fleet

import (
	"fmt"
	"sync"
	"time"
)

// peerExt is the fleet-to-fleet state of one *Fleet (ADR-115). It lives
// beside the struct, not in it, so the public Fleet carries no a2a fields.
type peerExt struct {
	store PeerStore
	mu    sync.Mutex
	at    time.Time // last PeerPoll sync
}

var peerExts sync.Map // *Fleet -> *peerExt

func (f *Fleet) peerState() *peerExt {
	v, _ := peerExts.LoadOrStore(f, &peerExt{})
	return v.(*peerExt)
}

// Peer is the fleet-to-fleet store; nil while it is not set up. cmd/fleet
// opens it for the overview and the admiral's server.
func (f *Fleet) Peer() PeerStore {
	st := f.peerState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.store
}

// SetPeer sets (or, with nil, clears) the fleet-to-fleet store.
func (f *Fleet) SetPeer(s PeerStore) {
	st := f.peerState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.store = s
}

func init() {
	Register(Extension{
		Name: "peer",
		Wake: (*Fleet).deliverRemoteWakes,
		AdmiralBadge: func(f *Fleet) map[string]string {
			out := map[string]string{}
			for a, n := range f.RemoteUnreadBy() {
				if n > 0 { // the remote-unread badge on its border (ADR-115)
					out[a] = fmt.Sprintf("⇄ %d remote", n)
				}
			}
			return out
		},
	})
}
