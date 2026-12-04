package peer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/peer/proto"
)

// Remote board (ADR-116 d): a read-only, metadata-only view of a paired
// fleet's board, sent only after the sharing side's user ran
// `fleet peer share`. The receiver keeps the latest snapshot per pairing and
// shows it to the user (overview `i`, `fleet peer board`); an admiral sees
// only how many agents it lists.

// Limits on a board, applied by the sender and again by the receiver.
const (
	MaxBoardAgents = 100
	maxBoardName   = 40
	maxBoardStatus = 24
	maxBoardProf   = 32
	maxBoardGoal   = 120
)

// BoardEvery is the least time between two boards sent to one peer.
var BoardEvery = time.Minute

// BoardAgent is one local agent as the pump offers it for sharing. Dir is
// used for the pairing's scope and never sent.
type BoardAgent struct {
	Name, Status, Profile, Goal, Dir string
	Since                            time.Time // last status change
}

// RemoteBoard is a peer's latest board as received. Every string in it is
// untrusted remote text, already cleaned of control characters and capped.
type RemoteBoard struct {
	Peer     string        `json:"peer"` // local alias
	PeerID   string        `json:"peer_id"`
	Received time.Time     `json:"received"`
	Goals    bool          `json:"goals,omitempty"`
	Agents   []RemoteAgent `json:"agents"`
}

// RemoteAgent is one agent on a remote board.
type RemoteAgent struct {
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Profile string    `json:"profile,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	Goal    string    `json:"goal,omitempty"`
}

// ShareResult says what SetShare did. Ready is false when the peer has not
// shown it keeps boards (an older fleet): nothing goes out until it does.
type ShareResult struct {
	Peer  Peer
	Ready bool
}

// SetShare turns sharing this fleet's board with a peer on or off. It is a
// human act: the CLI calls it behind HumanGate. Turning it off tells the
// peer to forget the last snapshot.
func (s *Store) SetShare(alias string, on, goals bool) (ShareResult, error) {
	var res ShareResult
	k, err := s.Keys()
	if err != nil {
		return res, err
	}
	err = s.update(func(t *tx) error {
		p := t.peerByAlias(alias)
		if p == nil {
			return fmt.Errorf("no peer %q", alias)
		}
		if p.State == StateRevoked {
			return fmt.Errorf("peer %q is revoked", alias)
		}
		st := t.st(p.ID)
		res.Ready = slices.Contains(st.Caps, proto.CapBoard)
		wasShared := p.Share != nil
		if on {
			p.Share = &Share{Goals: goals, Since: time.Now().UTC()}
		} else {
			p.Share = nil
		}
		t.mark(filePeers)
		// A new setting goes out on the next pump pass, whatever was sent before.
		st.BoardHash, st.BoardAt = "", 0
		if !on && wasShared && res.Ready && p.State == StateActive {
			if _, err := s.queue(t, k, p, proto.Header{Kind: proto.KindBoard}, proto.Body{Board: &proto.Board{Off: true}}, nil); err != nil {
				return err
			}
		}
		res.Peer = *p
		return nil
	})
	if err != nil {
		return res, err
	}
	what := "board shared"
	if !on {
		what = "board unshared"
	} else if goals {
		what = "board shared with goals"
	}
	s.audit(auditRec{Direction: "local", Peer: alias, PeerID: res.Peer.ID, Kind: proto.KindBoard, Decision: what})
	return res, nil
}

// ShareBoard queues this fleet's board to every active peer it is shared
// with that keeps boards, at most once per BoardEvery per peer and only
// when the snapshot changed. snap is called only when some peer is due.
// It returns how many boards it queued.
func (s *Store) ShareBoard(ctx context.Context, snap func() []BoardAgent) (int, error) {
	ps, err := s.Peers()
	if err != nil {
		return 0, err
	}
	var state map[string]*peerState
	if err := readJSON(s.path(fileState), &state); err != nil {
		return 0, err
	}
	now := proto.Now()
	due := map[string]*proto.Board{}
	var agents []BoardAgent
	loaded := false
	for _, p := range ps {
		st := state[p.ID]
		if p.Share == nil || p.State != StateActive || st == nil || !slices.Contains(st.Caps, proto.CapBoard) {
			continue
		}
		if st.BoardAt != 0 && now.Sub(time.Unix(st.BoardAt, 0)) < BoardEvery {
			continue
		}
		if !loaded {
			agents, loaded = snap(), true
		}
		due[p.ID] = boardFor(ctx, agents, p.Scope, p.Share.Goals)
	}
	if len(due) == 0 {
		return 0, nil
	}
	// A cancelled repo lookup drops agents from a board; queue none of them.
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("share board: %w", err)
	}
	k, err := s.Keys()
	if err != nil {
		return 0, err
	}
	n := 0
	err = s.update(func(t *tx) error {
		for id, b := range due {
			p := t.peerByID(id)
			if p == nil || p.Share == nil || p.State != StateActive || p.Share.Goals != b.Goals {
				continue // changed since the read above; the next pass sends
			}
			h := boardHash(b)
			if ps := t.state[id]; ps != nil && ps.BoardHash == h {
				continue
			}
			if _, err := s.queue(t, k, p, proto.Header{Kind: proto.KindBoard}, proto.Body{Board: b}, nil); err != nil {
				return err
			}
			st := t.st(id)
			st.BoardHash, st.BoardAt = h, now.Unix()
			n++
		}
		return nil
	})
	return n, err
}

func boardHash(b *proto.Board) string {
	j, _ := json.Marshal(b)
	sum := sha256.Sum256(j)
	return hex.EncodeToString(sum[:])
}

// boardFor is the snapshot one peer gets: agents inside its scope when the
// scope names dirs or repos, metadata only, goals only when shared. A
// text-only scope ("none") lists every agent, as "*" does (ADR-116 d).
func boardFor(ctx context.Context, agents []BoardAgent, scope []string, goals bool) *proto.Board {
	b := &proto.Board{Goals: goals}
	scope = slices.DeleteFunc(slices.Clone(scope), func(e string) bool { return e == "none" })
	all := len(scope) == 0 || slices.Contains(scope, "*")
	for _, a := range agents {
		if len(b.Agents) >= MaxBoardAgents {
			break
		}
		if !all && !dirInScope(ctx, a.Dir, scope) {
			continue
		}
		x := proto.BoardAgent{Name: safeField(a.Name, maxBoardName), Status: safeField(a.Status, maxBoardStatus),
			Profile: safeField(a.Profile, maxBoardProf)}
		if x.Name == "" {
			continue
		}
		if !a.Since.IsZero() {
			x.Since = a.Since.Unix()
		}
		if goals {
			x.Goal = safeField(a.Goal, maxBoardGoal)
		}
		b.Agents = append(b.Agents, x)
	}
	sort.Slice(b.Agents, func(i, j int) bool { return b.Agents[i].Name < b.Agents[j].Name })
	return b
}

// dirInScope is inScope for a directory: inScope resolves a repo name from
// the path's parent, so it is given a name inside dir.
func dirInScope(ctx context.Context, dir string, scope []string) bool {
	if dir == "" {
		return false
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	return inScope(ctx, filepath.Join(resolved, ".fleet-board"), scope)
}

// safeField is one remote or shared metadata string made inert: no control
// or bidi characters, no invalid UTF-8, one line, at most n runes.
func safeField(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == utf8.RuneError, unicode.Is(unicode.Bidi_Control, r):
			return -1
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

// recvBoard keeps a peer's board, replacing the last one, or forgets it on
// Off. A board never wakes anyone and never enters the inbox.
func (s *Store) recvBoard(env *proto.Envelope, body *proto.Body, rec auditRec, drop func(string) recvResult) recvResult {
	if body.Board == nil || body.Pair != nil || len(body.Parts) > 0 {
		return drop("board envelope without a board, or with other content")
	}
	if len(body.Board.Agents) > MaxBoardAgents {
		return drop(fmt.Sprintf("board lists %d agents, over the %d limit", len(body.Board.Agents), MaxBoardAgents))
	}
	var why string
	var first bool
	err := s.update(func(t *tx) error {
		p := t.peerFrom(env)
		if p == nil || p.State != StateActive {
			why = "sender is not an active peer"
			return nil
		}
		if p.ID != env.From {
			why = "board from a retired key" // only mail is accepted from one
			return nil
		}
		st := t.st(p.ID)
		if err := st.Replay.Accept(env); err != nil {
			why = err.Error()
			return nil //nolint:nilerr // a replayed envelope is dropped; why records it
		}
		noteCaps(st, body)
		p.LastSeen = time.Now().UTC()
		t.mark(filePeers)
		boards := map[string]RemoteBoard{}
		if err := readJSON(s.path(fileBoards), &boards); err != nil {
			logx.For("peer").Warn("boards.json unreadable; starting it again", "err", err)
			boards = map[string]RemoteBoard{}
		}
		_, had := boards[p.Alias]
		if body.Board.Off {
			delete(boards, p.Alias)
			rec.Decision = "board withdrawn"
		} else {
			boards[p.Alias] = cleanBoard(p, body.Board)
			first = !had
			rec.Decision = "board"
		}
		rec.Peer = p.Alias
		return writeJSON(s.path(fileBoards), boards)
	})
	if err != nil {
		logx.For("peer").Error("could not keep remote board; will retry", "env", env.ID, "err", err)
		return recvResult{}
	}
	if why != "" {
		return drop(why)
	}
	// One audit line when a board appears or goes, not one a minute.
	if first || body.Board.Off {
		s.audit(rec)
	}
	return recvResult{ack: true}
}

func cleanBoard(p *Peer, b *proto.Board) RemoteBoard {
	now := time.Now().UTC()
	rb := RemoteBoard{Peer: p.Alias, PeerID: p.ID, Received: now, Goals: b.Goals, Agents: []RemoteAgent{}}
	for _, a := range b.Agents {
		x := RemoteAgent{Name: safeField(a.Name, maxBoardName), Status: safeField(a.Status, maxBoardStatus),
			Profile: safeField(a.Profile, maxBoardProf)}
		if x.Name == "" {
			continue
		}
		if b.Goals {
			x.Goal = safeField(a.Goal, maxBoardGoal)
		}
		if a.Since > 0 {
			x.Since = time.Unix(a.Since, 0).UTC()
			if x.Since.After(now) {
				x.Since = now // a peer's clock ahead of ours
			}
		}
		rb.Agents = append(rb.Agents, x)
	}
	return rb
}

// Boards is the latest board of every live pairing that shares one, by
// alias. A board kept for a pairing since revoked or replaced is not shown.
func (s *Store) Boards() ([]RemoteBoard, error) {
	boards := map[string]RemoteBoard{}
	if err := readJSON(s.path(fileBoards), &boards); err != nil {
		return nil, err
	}
	if len(boards) == 0 {
		return nil, nil
	}
	ps, err := s.Peers()
	if err != nil {
		return nil, err
	}
	var out []RemoteBoard
	for _, p := range ps {
		b, ok := boards[p.Alias]
		if !ok || p.State != StateActive || !samePeer(p, b.PeerID) {
			continue
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Peer < out[j].Peer })
	return out, nil
}

// samePeer: id is p's fleet ID now or one it rotated away from.
func samePeer(p Peer, id string) bool {
	if p.ID == id {
		return true
	}
	for _, r := range p.Retired {
		if r.ID == id {
			return true
		}
	}
	return false
}

// Board is one pairing's latest board.
func (s *Store) Board(alias string) (*RemoteBoard, error) {
	bs, err := s.Boards()
	if err != nil {
		return nil, err
	}
	for i := range bs {
		if bs[i].Peer == alias {
			return &bs[i], nil
		}
	}
	return nil, errors.New("no board from " + alias + ": the other side shares it with `fleet peer share`")
}
