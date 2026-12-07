package fake

// Prompt turns of the fake ACP server: a prompt starts a turn or steers
// the running one, and the prompt text picks the scenario (see acp.go).

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
)

type turn struct {
	ids    []json.RawMessage // prompt request ids, arrival order
	queue  []string          // texts still to work through
	steer  chan struct{}     // a steering prompt was queued
	cancel chan struct{}     // closed by session/cancel
}

func (s *server) update(id string, u acp.SessionUpdate) {
	s.notify(acp.MethodSessionUpdate, acp.SessionNotification{SessionID: id, Update: u})
}

func (s *server) copilot(id, typ, agent string, data any) {
	s.mu.Lock()
	on := s.events[typ]
	s.mu.Unlock()
	if !on {
		return
	}
	s.notify(acp.MethodCopilotEvent, acp.CopilotEvent{SessionID: id, Type: typ, AgentID: agent, Data: raw(data)})
}

func promptText(p acp.PromptParams) string {
	var parts []string
	for _, b := range p.Prompt {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (s *server) prompt(m acp.Message) {
	var p acp.PromptParams
	_ = json.Unmarshal(m.Params, &p)
	text := promptText(p)
	s.mu.Lock()
	ss := s.sess[p.SessionID]
	if ss == nil {
		s.mu.Unlock()
		s.fail(m.ID, acp.CodeInvalidParams, "unknown session "+p.SessionID)
		return
	}
	if strings.Contains(text, "[error]") {
		s.mu.Unlock()
		s.fail(m.ID, acp.CodeInternal, "fake: error")
		return
	}
	ss.History = append(ss.History, histEntry{"user", text})
	if t := ss.turn; t != nil { // steer the running turn
		t.ids = append(t.ids, m.ID)
		t.queue = append(t.queue, text)
		select {
		case t.steer <- struct{}{}:
		default:
		}
		s.mu.Unlock()
		return
	}
	t := &turn{ids: []json.RawMessage{m.ID}, queue: []string{text},
		steer: make(chan struct{}, 1), cancel: make(chan struct{})}
	ss.turn = t
	s.wg.Add(1)
	s.mu.Unlock()
	go s.run(ss, t)
}

var slowRe = regexp.MustCompile(`\[slow(?:\s+(\d+))?\]`)

// run works through a turn's texts, steering prompts included, then answers
// every prompt of the turn.
func (s *server) run(ss *session, t *turn) {
	defer s.wg.Done()
	id := ss.ID
	s.copilot(id, "assistant.turn_start", "", struct{}{})
	stop := acp.StopEndTurn
	for {
		s.mu.Lock()
		if len(t.queue) == 0 {
			ss.turn = nil
			s.mu.Unlock()
			break
		}
		text := t.queue[0]
		t.queue = t.queue[1:]
		s.mu.Unlock()
		if r := s.work(ss, t, text); r != "" {
			stop = r
			if r == "crash" {
				return
			}
			s.mu.Lock()
			if ss.turn == t {
				ss.turn = nil
			}
			s.mu.Unlock()
			break
		}
	}
	s.mu.Lock()
	ids := t.ids
	f := ss.sessionFile
	f.History = append([]histEntry(nil), ss.History...)
	s.mu.Unlock()
	s.save(f)
	s.copilot(id, "assistant.idle", "", map[string]bool{"aborted": stop == acp.StopCancelled})
	s.copilot(id, "session.idle", "", struct{}{})
	for _, rid := range ids {
		s.reply(rid, acp.PromptResult{StopReason: stop, Usage: &acp.Usage{InputTokens: 100, OutputTokens: 10, TotalTokens: 110}})
	}
}

// work does one text's updates. It returns "" to go on, cancelled, or
// "crash".
func (s *server) work(ss *session, t *turn, text string) acp.StopReason {
	id := ss.ID
	var gap time.Duration
	if m := slowRe.FindStringSubmatch(text); m != nil {
		gap = 200 * time.Millisecond
		if n, err := strconv.Atoi(m[1]); err == nil {
			gap = time.Duration(n) * time.Millisecond
		}
	}
	pause := func() bool {
		if gap == 0 {
			select {
			case <-t.cancel:
				return false
			default:
				return true
			}
		}
		select {
		case <-t.cancel:
			return false
		case <-time.After(gap):
			return true
		}
	}
	say := func(msg string) {
		s.mu.Lock()
		ss.History = append(ss.History, histEntry{"agent", msg})
		s.mu.Unlock()
		s.update(id, acp.SessionUpdate{Kind: acp.UpdateAgentMessage, Content: raw(acp.TextBlock(msg))})
	}
	if strings.Contains(text, "[subagent]") {
		s.copilot(id, "assistant.turn_start", "sub1", struct{}{})
		s.copilot(id, "assistant.idle", "sub1", map[string]bool{"aborted": false})
	}
	say("fake: " + text)
	if strings.Contains(text, "[crash]") {
		s.opt.Exit(3)
		s.once.Do(func() { close(s.done) })
		return "crash"
	}
	if strings.Contains(text, "[hang]") {
		select {
		case <-t.cancel:
			return acp.StopCancelled
		case <-t.steer:
		}
	}
	if !pause() {
		return acp.StopCancelled
	}
	s.mu.Lock()
	s.nCall++
	call := fmt.Sprintf("call_%d", s.nCall)
	s.mu.Unlock()
	if strings.Contains(text, "[ask]") {
		res, ok := s.ask(id, call, t)
		if !ok || res.Outcome.Outcome == "cancelled" {
			return acp.StopCancelled
		}
		if res.Outcome.OptionID != "allow" {
			say("rejected")
			return ""
		}
		if !pause() {
			return acp.StopCancelled
		}
	}
	if strings.Contains(text, "[invoke]") {
		in := json.RawMessage(`{"Prompt":"help","Role":"helper","TypeName":"research"}`)
		s.update(id, acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: call, Name: acp.SubagentTool,
			RawInput: in, Title: "Run invoke_subagent", ToolKind: "other", Status: "in_progress"})
		if !pause() {
			return acp.StopCancelled
		}
		s.update(id, acp.SessionUpdate{Kind: acp.UpdateToolCallUpdate, ToolCallID: call, Name: acp.SubagentTool,
			RawInput: in, Status: "completed"})
		return ""
	}
	if strings.Contains(text, "[plan]") {
		return s.planTurn(id, call, pause)
	}
	if strings.Contains(text, "[rich]") {
		s.update(id, acp.SessionUpdate{Kind: acp.UpdateAgentThought, Content: raw(acp.TextBlock(
			"I'm weighing whether to build the board as one HTML file or as a page per section, " +
				"since the reviewers open it offline and one file travels better."))})
		s.update(id, acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: call,
			Title: "Build reference board HTML", ToolKind: "execute", Status: "pending"})
		if !pause() {
			return acp.StopCancelled
		}
		s.update(id, acp.SessionUpdate{Kind: acp.UpdateToolCallUpdate, ToolCallID: call, Status: "completed"})
		say("## Reference board\n**DO-NOT list:** no gradients, no `box-shadow`, one accent.\n" +
			"- one self-contained file, see [the style guide](docs/style.md)\n" +
			"- images inlined with `scripts/inline-html.py`, so it renders offline in the sandboxed browser\n" +
			"1. build\n2. check it renders")
		return ""
	}
	s.update(id, acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: call,
		Title: "fake tool", ToolKind: "execute", Status: "completed"})
	return ""
}

// ask sends request_permission and waits for the answer; ok is false when
// the turn was cancelled first or the input ended. A JSON-RPC error answer
// counts as a rejection.
func (s *server) ask(id, call string, t *turn) (acp.RequestPermissionResult, bool) {
	ch := make(chan acp.Message, 1)
	s.mu.Lock()
	s.nextID++
	rid := json.RawMessage(strconv.Itoa(s.nextID))
	s.pend[string(rid)] = ch
	s.mu.Unlock()
	s.write(acp.Message{ID: rid, Method: acp.MethodRequestPermission, Params: raw(acp.RequestPermissionParams{
		SessionID: id,
		ToolCall:  acp.ToolCallRef{ToolCallID: call, Title: "fake tool", Kind: "execute"},
		Options: []acp.PermissionOption{
			{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
			{OptionID: "reject", Name: "Reject", Kind: "reject_once"},
		},
	})})
	select {
	case <-t.cancel:
		s.mu.Lock()
		delete(s.pend, string(rid))
		s.mu.Unlock()
		return acp.RequestPermissionResult{}, false
	case m, open := <-ch:
		if !open {
			return acp.RequestPermissionResult{}, false
		}
		var r acp.RequestPermissionResult
		if m.Error != nil || json.Unmarshal(m.Result, &r) != nil {
			return acp.Selected("reject"), true
		}
		return r, true
	}
}
