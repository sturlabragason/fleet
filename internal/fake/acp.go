package fake

// The fake's ACP server mode (`fakeagent --acp`, DESIGN §7d, ADR-74): a
// deterministic agent speaking newline-delimited JSON-RPC 2.0 so fleet's ACP
// driver can be tested without a real tool. The prompt text picks the
// scenario:
//
//	(default)  agent_message_chunk "fake: <prompt>", one completed tool_call, end_turn
//	[ask]      request_permission allow_once "Allow" / reject_once "Reject" before the
//	           tool call; reject → message "rejected"; cancelled outcome → cancelled
//	[slow N]   N ms between updates (200 without N)
//	[hang]     runs until session/cancel (stopReason cancelled) or a steering prompt
//	[crash]    exits 3 mid-turn
//	[error]    a JSON-RPC error on the prompt
//	[subagent] a turn_start/idle Copilot event pair with agentId "sub1"
//	[invoke]   an agy invoke_subagent tool call (Role "helper"): in_progress,
//	           then completed after the [slow] gap
//	[rich]     a thought, a tool call pending then completed after the [slow]
//	           gap, and a markdown reply, for looking at the pane (ADR-85)
//	[plan]     a plan_update, a tool call with a diff, a notice, a compaction,
//	           then the plan completed (ADR-229)
//
// While the file named by FAKE_ACP_NET exists, session/new, load, resume
// and prompt fail with the error copilot gives without a network (the
// fake failing transport of ADR-110's tests).
//
// Every prompt's response carries usage, as agy's does: 100 input and 10
// output tokens.
//
// Copilot session events are sent only to a client that opted in through
// initialize's _meta, as copilot does. A prompt arriving while a turn runs
// steers it (agy): its work runs inside the running turn, which then ends
// end_turn, answering every prompt of the turn in arrival order.

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/sturlabragason/fleet/internal/acp"
)

// ACPOptions configures ServeACP.
type ACPOptions struct {
	Name     string         // agentInfo title
	Resume   bool           // offer session/resume
	NoLoad   bool           // do not offer session/load
	StateDir string         // where sessions persist as <id>.json
	Exit     func(code int) // how [crash] exits; os.Exit when nil
	NewID    func() string  // session ids; random when nil
	// Models, when set, are the models the fake offers in session results
	// (ADR-112). Model is the one --model picked; like copilot, one the
	// fake doesn't offer falls back to the first.
	Models []string
	Model  string
}

// ErrCrashed is returned by ServeACP when a [crash] turn called Exit and Exit
// returned (only in tests).
var ErrCrashed = errors.New("fake: crashed")

// DefaultStateDir is where sessions persist without --state.
func DefaultStateDir() string {
	if d := os.Getenv("FAKE_ACP_STATE"); d != "" {
		return d
	}
	return filepath.Join(os.TempDir(), "fleet-fake-acp")
}

type server struct {
	opt    ACPOptions
	out    io.Writer
	wmu    sync.Mutex
	mu     sync.Mutex
	events map[string]bool // Copilot events the client opted in to
	sess   map[string]*session
	pend   map[string]chan acp.Message // our requests awaiting a response
	nextID int
	nCall  int
	done   chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
}

// ServeACP serves one ACP client on in/out until in ends (nil) or a [crash]
// turn exits.
func ServeACP(in io.Reader, out io.Writer, opt ACPOptions) error {
	if opt.Exit == nil {
		opt.Exit = os.Exit
	}
	if opt.NewID == nil {
		opt.NewID = randomID
	}
	if opt.StateDir == "" {
		opt.StateDir = DefaultStateDir()
	}
	s := &server{opt: opt, out: out, sess: map[string]*session{},
		pend: map[string]chan acp.Message{}, done: make(chan struct{})}
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for sc.Scan() {
			b := append([]byte(nil), sc.Bytes()...)
			select {
			case lines <- b:
			case <-s.done:
				return
			}
		}
	}()
	for {
		select {
		case <-s.done:
			return ErrCrashed
		case b, ok := <-lines:
			if !ok {
				s.shutdown()
				return nil
			}
			s.handle(b)
		}
	}
}

// NetDownError is copilot's error with no network (captured 2026-11-11).
const NetDownError = "error sending request for url (https://api.example.org/meta): client error (Connect): tcp connect error: Network is unreachable (os error 101)"

func netDown() bool {
	p := os.Getenv("FAKE_ACP_NET")
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "fake-" + hex.EncodeToString(b[:])
}

// shutdown cancels running turns and waits for them at EOF.
func (s *server) shutdown() {
	s.mu.Lock()
	for _, ss := range s.sess {
		if ss.turn != nil {
			closeOnce(ss.turn.cancel)
		}
	}
	for k, ch := range s.pend {
		close(ch)
		delete(s.pend, k)
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func closeOnce(c chan struct{}) {
	select {
	case <-c:
	default:
		close(c)
	}
}

func (s *server) write(m acp.Message) {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, _ = s.out.Write(append(b, '\n'))
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (s *server) reply(id json.RawMessage, result any) {
	s.write(acp.Message{ID: id, Result: raw(result)})
}

func (s *server) fail(id json.RawMessage, code int, msg string) {
	s.write(acp.Message{ID: id, Error: &acp.RPCError{Code: code, Message: msg}})
}

func (s *server) notify(method string, params any) {
	s.write(acp.Message{Method: method, Params: raw(params)})
}

func (s *server) handle(b []byte) {
	var m acp.Message
	if err := json.Unmarshal(b, &m); err != nil {
		return
	}
	if m.Method == "" { // a response to our request
		s.mu.Lock()
		ch := s.pend[string(m.ID)]
		delete(s.pend, string(m.ID))
		s.mu.Unlock()
		if ch != nil {
			ch <- m
		}
		return
	}
	isReq := len(m.ID) > 0
	if isReq && netDown() {
		switch m.Method {
		case acp.MethodSessionNew, acp.MethodSessionLoad, acp.MethodSessionResume, acp.MethodSessionPrompt:
			s.fail(m.ID, -32603, NetDownError)
			return
		}
	}
	switch m.Method {
	case acp.MethodInitialize:
		s.initialize(m)
	case acp.MethodSessionNew:
		var p acp.NewSessionParams
		_ = json.Unmarshal(m.Params, &p)
		id := s.opt.NewID()
		f := sessionFile{ID: id, Cwd: p.Cwd, History: []histEntry{}, MCP: p.MCPServers, Env: recordEnv(), Model: s.launchModel()}
		s.mu.Lock()
		s.sess[id] = &session{sessionFile: f}
		s.mu.Unlock()
		s.save(f)
		s.reply(m.ID, s.withModels(map[string]any{"sessionId": id}, f.Model))
		s.commands(id)
	case acp.MethodSessionLoad:
		if s.opt.NoLoad {
			s.fail(m.ID, acp.CodeMethodNotFound, "method not found: "+m.Method)
			return
		}
		s.open(m, true)
	case acp.MethodSessionResume:
		if !s.opt.Resume {
			s.fail(m.ID, acp.CodeMethodNotFound, "method not found: "+m.Method)
			return
		}
		s.open(m, false)
	case acp.MethodSessionPrompt:
		s.prompt(m)
	case acp.MethodSessionSetModel:
		if len(s.opt.Models) == 0 {
			s.fail(m.ID, acp.CodeMethodNotFound, "method not found: "+m.Method)
			return
		}
		s.setModel(m)
	case acp.MethodSessionSetMode:
		var p acp.SetModeParams
		_ = json.Unmarshal(m.Params, &p)
		s.mu.Lock()
		ss := s.sess[p.SessionID]
		var f sessionFile
		if ss != nil {
			ss.Mode = p.ModeID
			f = ss.sessionFile
			f.History = append([]histEntry(nil), ss.History...)
		}
		s.mu.Unlock()
		if ss == nil || p.ModeID == "" {
			s.fail(m.ID, acp.CodeInvalidParams, "unknown session or mode")
			return
		}
		s.save(f)
		s.reply(m.ID, struct{}{})
		s.update(p.SessionID, acp.SessionUpdate{Kind: acp.UpdateModeChange, ModeID: p.ModeID})
	case acp.MethodSessionCancel:
		var p acp.SessionIDParams
		_ = json.Unmarshal(m.Params, &p)
		s.mu.Lock()
		if ss := s.sess[p.SessionID]; ss != nil && ss.turn != nil {
			closeOnce(ss.turn.cancel)
		}
		s.mu.Unlock()
	case acp.MethodSessionClose:
		var p acp.SessionIDParams
		_ = json.Unmarshal(m.Params, &p)
		s.mu.Lock()
		ss := s.sess[p.SessionID]
		if ss != nil {
			if ss.turn != nil {
				closeOnce(ss.turn.cancel)
			}
			delete(s.sess, p.SessionID)
		}
		s.mu.Unlock()
		if ss == nil {
			s.fail(m.ID, acp.CodeInvalidParams, "unknown session "+p.SessionID)
			return
		}
		s.reply(m.ID, struct{}{})
	default:
		if isReq {
			s.fail(m.ID, acp.CodeMethodNotFound, "method not found: "+m.Method)
		}
	}
}

func (s *server) initialize(m acp.Message) {
	var p struct {
		ClientCapabilities struct {
			Meta map[string]struct {
				Events []string `json:"events"`
			} `json:"_meta"`
		} `json:"clientCapabilities"`
	}
	_ = json.Unmarshal(m.Params, &p)
	ev := map[string]bool{}
	for _, e := range p.ClientCapabilities.Meta["github.com/copilot"].Events {
		ev[e] = true
	}
	s.mu.Lock()
	s.events = ev
	s.mu.Unlock()
	caps := acp.AgentCapabilities{LoadSession: !s.opt.NoLoad,
		SessionCapabilities: acp.SessionCapabilities{Close: json.RawMessage(`{}`)}}
	if s.opt.Resume {
		caps.SessionCapabilities.Resume = json.RawMessage(`{}`)
	}
	s.reply(m.ID, acp.InitializeResult{ProtocolVersion: acp.ProtocolVersion,
		AgentCapabilities: caps, AgentInfo: &acp.Implementation{Name: "fakeagent", Title: s.opt.Name, Version: "1"}})
}
