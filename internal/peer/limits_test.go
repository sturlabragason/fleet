package peer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// fileEnv seals a one-file envelope from a to b with its blob on r.
func fileEnv(t *testing.T, a, b *Store, r *fakeRelay, id string, seq uint64, data []byte) *proto.Envelope {
	t.Helper()
	ka, kb := keys(t, a), keys(t, b)
	ct, bid, key := must3(t, data)
	r.mu.Lock()
	r.blobs[bid] = ct
	r.mu.Unlock()
	fp := &proto.FilePart{Name: "f.txt", Size: int64(len(data)), SHA256: sha(data), Blob: bid, Key: key}
	return must(proto.Seal(ka, kb.ID(), kb.BoxPub(), proto.Header{ID: id, Kind: proto.KindFile, Seq: seq}, proto.Body{Parts: []proto.Part{{File: fp}}}))
}

func TestReusedEnvIDCannotReplaceStagedFiles(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	bID := keys(t, b).ID()
	statePath := filepath.Join(b.Dir, "state.json")
	before := must(os.ReadFile(statePath))
	first := fileEnv(t, a, b, r, "", 80, []byte("original"))
	r.inject(bID, *first)
	got := sync1(t, b).Received
	if len(got) != 1 {
		t.Fatalf("first: %+v", got)
	}
	// The replay window has passed for that id (simulated by forgetting it).
	if err := os.WriteFile(statePath, before, 0o600); err != nil {
		t.Fatal(err)
	}
	r.inject(bID, *fileEnv(t, a, b, r, first.ID, 81, []byte("replaced")))
	if got := sync1(t, b).Received; len(got) != 0 || r.queued(bID) != 0 {
		t.Fatalf("reused id delivered %+v, %d left", got, r.queued(bID))
	}
	if data := must(os.ReadFile(got[0].Files[0].Path)); string(data) != "original" {
		t.Fatalf("staged file now %q", data)
	}
}

func TestPerPeerLimits(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	bID := keys(t, b).ID()
	oldInbox, oldStaged := maxInboxPerPeer, maxStagedPerPeer
	t.Cleanup(func() { maxInboxPerPeer, maxStagedPerPeer = oldInbox, oldStaged })
	maxStagedPerPeer = 10
	r.inject(bID, *fileEnv(t, a, b, r, "", 90, []byte("sixsix")))
	r.inject(bID, *fileEnv(t, a, b, r, "", 91, []byte("sevens")))
	if got := sync1(t, b).Received; len(got) != 1 || r.queued(bID) != 0 {
		t.Fatalf("staging quota: received %d, %d left", len(got), r.queued(bID))
	}
	maxInboxPerPeer = 2
	for _, txt := range []string{"one", "two"} {
		must(a.Send(t.Context(), SendReq{To: "bob", Text: txt}))
	}
	sync1(t, a)
	if got := sync1(t, b).Received; len(got) != 1 || r.queued(bID) != 0 {
		t.Fatalf("inbox cap: received %d, %d left", len(got), r.queued(bID))
	}
	if in := must(b.Inbox(InboxOpts{})); len(in) != 2 {
		t.Fatalf("inbox %d", len(in))
	}
}

func TestMalformedBlobIDDropped(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	ka, kb := keys(t, a), keys(t, b)
	fp := &proto.FilePart{Name: "x", Size: 1, SHA256: sha([]byte("x")), Blob: "../../v1/env", Key: "k"}
	env := must(proto.Seal(ka, kb.ID(), kb.BoxPub(), proto.Header{Kind: proto.KindFile, Seq: 95}, proto.Body{Parts: []proto.Part{{File: fp}}}))
	r.inject(kb.ID(), *env)
	if got := sync1(t, b).Received; len(got) != 0 || r.queued(kb.ID()) != 0 {
		t.Fatalf("bad blob id: %+v, %d left", got, r.queued(kb.ID()))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.paths {
		if strings.HasPrefix(p, proto.PathBlob) {
			t.Fatalf("fetched %s for a malformed blob id", p)
		}
	}
}
