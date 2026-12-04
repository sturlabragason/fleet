package peer

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/peer/proto"
)

func snapOf(calls *int, as ...BoardAgent) func() []BoardAgent {
	return func() []BoardAgent { *calls++; return as }
}

func boardOf(t *testing.T, s *Store, alias string) *RemoteBoard {
	t.Helper()
	for _, b := range must(s.Boards()) {
		if b.Peer == alias {
			return &b
		}
	}
	return nil
}

func TestBoardShareOnOffRateLimitAndChange(t *testing.T) {
	a, b, _ := pairUp(t, nil, nil, "")
	since := time.Now().Add(-5 * time.Minute)
	w1 := BoardAgent{Name: "w1", Status: "working", Profile: "claude", Goal: "GOAL-MARKER", Dir: "/nowhere", Since: since}
	calls := 0
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w1))); n != 0 || calls != 0 {
		t.Fatalf("not shared yet: queued %d, snapshot taken %d times", n, calls)
	}
	if r := must(a.SetShare("bob", true, false)); !r.Ready || r.Peer.Share == nil {
		t.Fatalf("share: %+v", r)
	}
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w1))); n != 1 {
		t.Fatalf("queued %d boards", n)
	}
	sync1(t, a)
	if got := sync1(t, b); len(got.Received) != 0 {
		t.Fatalf("a board reached the inbox: %+v", got.Received)
	}
	rb := boardOf(t, b, "alice")
	if rb == nil || len(rb.Agents) != 1 || rb.Agents[0].Name != "w1" || rb.Agents[0].Status != "working" || rb.Agents[0].Profile != "claude" ||
		rb.Agents[0].Goal != "" || rb.Goals || rb.Agents[0].Since.Unix() != since.Unix() {
		t.Fatalf("b's board of alice: %+v", rb)
	}
	if u := must(b.Unread()); len(u) != 0 {
		t.Fatalf("a board counts as mail: %v", u)
	}

	w1b := w1
	w1b.Status = "idle"
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w1b))); n != 0 {
		t.Fatal("sent twice within a minute")
	}
	at(t, 2*time.Minute)
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w1))); n != 0 {
		t.Fatal("sent an unchanged board")
	}
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w1b))); n != 1 {
		t.Fatal("changed board not sent after a minute")
	}
	sync1(t, a)
	sync1(t, b)
	if rb := boardOf(t, b, "alice"); rb == nil || len(rb.Agents) != 1 || rb.Agents[0].Status != "idle" {
		t.Fatalf("board not replaced: %+v", rb)
	}

	must(a.SetShare("bob", true, true))
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w1b))); n != 1 {
		t.Fatal("turning goals on did not send at once")
	}
	sync1(t, a)
	sync1(t, b)
	if rb := boardOf(t, b, "alice"); rb == nil || !rb.Goals || rb.Agents[0].Goal != "GOAL-MARKER" {
		t.Fatalf("goals not shared: %+v", rb)
	}

	must(a.SetShare("bob", false, false))
	sync1(t, a)
	sync1(t, b)
	if rb := boardOf(t, b, "alice"); rb != nil {
		t.Fatalf("board kept after share --off: %+v", rb)
	}
	at(t, 10*time.Minute)
	calls = 0
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w1))); n != 0 || calls != 0 {
		t.Fatalf("unshared board sent: %d, %d", n, calls)
	}
}

func TestBoardScopeLimitsAgents(t *testing.T) {
	in := t.TempDir()
	a, b, _ := pairUp(t, []string{in}, nil, "")
	must(a.SetShare("bob", true, false))
	calls := 0
	must(a.ShareBoard(t.Context(), snapOf(&calls,
		BoardAgent{Name: "inside", Status: "idle", Dir: filepath.Join(in)},
		BoardAgent{Name: "outside", Status: "idle", Dir: t.TempDir()})))
	sync1(t, a)
	sync1(t, b)
	rb := boardOf(t, b, "alice")
	if rb == nil || len(rb.Agents) != 1 || rb.Agents[0].Name != "inside" {
		t.Fatalf("scope not applied: %+v", rb)
	}
}

// A pass whose ctx ends mid-way may have dropped agents from the board, so
// it queues nothing and the next pass sends the whole board.
func TestBoardCancelledQueuesNothing(t *testing.T) {
	a, b, _ := pairUp(t, nil, nil, "")
	must(a.SetShare("bob", true, false))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	calls := 0
	w := BoardAgent{Name: "w", Status: "idle"}
	if n, err := a.ShareBoard(ctx, snapOf(&calls, w)); err == nil || n != 0 {
		t.Fatalf("cancelled pass: queued %d, err %v", n, err)
	}
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, w))); n != 1 {
		t.Fatalf("next pass queued %d boards", n)
	}
	sync1(t, a)
	sync1(t, b)
	if rb := boardOf(t, b, "alice"); rb == nil || len(rb.Agents) != 1 {
		t.Fatalf("board after a cancelled pass: %+v", rb)
	}
}

// A text-only pairing (scope "none") shares every agent, as "*" does
// (ADR-116 d): scope gates files, not the board.
func TestBoardTextOnlyScopeListsAll(t *testing.T) {
	a, b, _ := pairUp(t, []string{"none"}, nil, "")
	must(a.SetShare("bob", true, false))
	calls := 0
	must(a.ShareBoard(t.Context(), snapOf(&calls,
		BoardAgent{Name: "w1", Status: "idle", Dir: t.TempDir()},
		BoardAgent{Name: "w2", Status: "working"})))
	sync1(t, a)
	sync1(t, b)
	rb := boardOf(t, b, "alice")
	if rb == nil || len(rb.Agents) != 2 {
		t.Fatalf("text-only scope hid agents: %+v", rb)
	}
}

// injectBoard seals a board from a straight into b's relay queue, past
// a's own sanitising.
func injectBoard(t *testing.T, r *fakeRelay, a *Store, b Peer, seq uint64, kind string, bd *proto.Board) {
	t.Helper()
	env := must(proto.Seal(keys(t, a), b.ID, b.Box, proto.Header{Seq: seq, Kind: kind}, proto.Body{Board: bd}))
	r.inject(b.ID, *env)
}

func TestBoardSanitisedAndCappedOnReceive(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	bob := peerNamed(t, a, "bob")
	evil := "x\x1b[2J\u202eevil\nline" + strings.Repeat("n", 200)
	injectBoard(t, r, a, bob, 100, proto.KindBoard, &proto.Board{Agents: []proto.BoardAgent{
		{Name: evil, Status: "\x07working" + strings.Repeat("s", 100), Profile: "p\x00", Goal: "HIDDEN", Since: time.Now().Add(time.Hour).Unix()},
		{Name: "\x1b\x1b", Status: "idle"},
	}})
	sync1(t, b)
	rb := boardOf(t, b, "alice")
	if rb == nil || len(rb.Agents) != 1 {
		t.Fatalf("board: %+v", rb)
	}
	x := rb.Agents[0]
	for _, s := range []string{x.Name, x.Status, x.Profile} {
		if strings.ContainsAny(s, "\x1b\x07\x00\n\u202e") {
			t.Fatalf("control bytes kept: %q", s)
		}
	}
	if len([]rune(x.Name)) > maxBoardName || len([]rune(x.Status)) > maxBoardStatus || x.Goal != "" || x.Since.After(time.Now()) {
		t.Fatalf("not capped: %+v", x)
	}
	over := make([]proto.BoardAgent, MaxBoardAgents+1)
	for i := range over {
		over[i] = proto.BoardAgent{Name: "a", Status: "idle"}
	}
	injectBoard(t, r, a, bob, 101, proto.KindBoard, &proto.Board{Agents: over})
	sync1(t, b)
	if rb := boardOf(t, b, "alice"); len(rb.Agents) != 1 || r.queued(bob.ID) != 0 {
		t.Fatalf("oversized board kept or not acked: %d agents, %d queued", len(rb.Agents), r.queued(bob.ID))
	}
}

// An older fleet never gets a board, and an unknown kind (what a v1
// fleet sees in a board) is dropped and acked, not retried.
func TestBoardOlderPeer(t *testing.T) {
	a, b, r := pairUp(t, nil, nil, "")
	bob := peerNamed(t, a, "bob")
	must0(t, a.update(func(tx *tx) error {
		tx.st(bob.ID).Caps = []string{proto.CapRotate}
		return nil
	}))
	if res := must(a.SetShare("bob", true, false)); res.Ready {
		t.Fatal("older peer reported ready")
	}
	calls := 0
	if n := must(a.ShareBoard(t.Context(), snapOf(&calls, BoardAgent{Name: "w", Status: "idle"}))); n != 0 || calls != 0 {
		t.Fatalf("board sent to an older peer: %d", n)
	}
	injectBoard(t, r, a, bob, 100, "board-v9", &proto.Board{Agents: []proto.BoardAgent{{Name: "w"}}})
	sync1(t, b)
	if r.queued(bob.ID) != 0 || boardOf(t, b, "alice") != nil {
		t.Fatal("unknown kind not dropped and acked")
	}
}
