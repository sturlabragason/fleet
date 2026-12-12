package acphost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/canvas"
	"github.com/sturlabragason/fleet/internal/logx"
)

// apply records a tracker state when it differs from the last one. Caller
// holds mu.
func (h *host) apply(s trackState) {
	if s == h.state {
		return
	}
	if s.Status != "working" {
		h.flush()
	}
	h.state = s
	h.writeState()
	h.emit(Entry{Kind: KindStatus, Status: s.Status, Text: s.Event}, true)
}

// emit draws e and, when record is set, appends it to the transcript.
// Caller holds mu.
func (h *host) emit(e Entry, record bool) {
	if record {
		if err := h.tx.add(e); err != nil {
			logx.For("acphost").Warn("transcript", "agent", h.cfg.Name, "err", err)
		}
	}
	if h.con != nil {
		h.con.add(e)
		return
	}
	if s := render(e); s != "" {
		fmt.Fprintln(h.out, s)
	}
}

// flush ends the message being collected from chunks. Caller holds mu.
func (h *host) flush() {
	if h.buf.kind == "" {
		return
	}
	e := Entry{Kind: h.buf.kind, Text: h.buf.text.String()}
	replay := h.buf.replay
	h.buf.kind = ""
	h.buf.text.Reset()
	if strings.TrimSpace(e.Text) == "" {
		return
	}
	h.emit(e, !replay)
}

func (h *host) collect(kind, text string) {
	if h.buf.kind != kind || h.buf.replay != h.replaying {
		h.flush()
		h.buf.kind, h.buf.replay = kind, h.replaying
	}
	h.buf.text.WriteString(text)
}

// SessionUpdate is acp.Handler: collect message chunks, record tool calls
// and feed the tracker. A session/load replay is drawn but not recorded
// (the transcript already has it) and doesn't move the status.
func (h *host) SessionUpdate(n acp.SessionNotification) {
	h.mu.Lock()
	defer h.mu.Unlock()
	u := n.Update
	if !h.replaying {
		h.toCanvas(u)
	}
	switch u.Kind {
	case acp.UpdateAgentMessage:
		h.collect(KindAgent, u.Text())
	case acp.UpdateAgentThought:
		h.collect(KindThought, u.Text())
	case acp.UpdateUserMessage:
		if !h.replaying {
			return // fleet records its own prompts
		}
		h.collect(KindUser, u.Text())
	case acp.UpdateUsage:
		if h.con != nil {
			h.con.setMeter(func(m *meter) { m.usage(u) })
		}
	case acp.UpdateConfigOption:
		if h.con != nil {
			h.con.setMeter(func(m *meter) { m.config(u.ConfigOptions) })
		}
	case acp.UpdateCommands:
		if h.con != nil {
			h.con.setCommands(u.AvailableCommands)
		}
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		h.flush()
		title := u.Title
		if title != "" {
			h.titles[u.ToolCallID] = title
		} else {
			title = h.titles[u.ToolCallID]
		}
		sub := h.subs[u.ToolCallID]
		if s, ok := u.Subagent(); ok && sub == "" {
			sub = s
			h.subs[u.ToolCallID] = s
		}
		diffs := h.diffs(u)
		if u.Kind == acp.UpdateToolCall || u.Status != "" || u.Title != "" || len(diffs) > 0 {
			if title == "" {
				title = u.ToolCallID
			}
			h.emit(Entry{Kind: KindTool, Title: title, Status: u.Status, ToolID: u.ToolCallID, Sub: sub, Diffs: diffs}, !h.replaying)
		}
	case acp.UpdatePlan, acp.UpdatePlanUpdate, acp.UpdatePlanRemoved:
		h.planUpdate(u)
	case acp.UpdateNotice:
		h.notice(u)
	case acp.UpdateCompaction, acp.UpdateCompactionSummary:
		h.compaction(u)
	}
	if !h.replaying {
		h.apply(h.tr.Update(u))
	}
}

// CopilotEvent is acp.Handler.
func (h *host) CopilotEvent(e acp.CopilotEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.apply(h.tr.Copilot(e))
}

// RequestPermission is acp.Handler: open a question and block until it is
// answered (OpAnswer, a typed digit), cancelled (OpCancel, stop) or the
// client closes.
func (h *host) RequestPermission(ctx context.Context, p acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	h.mu.Lock()
	h.flush()
	title := p.ToolCall.Title
	if title == "" {
		title = h.titles[p.ToolCall.ToolCallID]
	}
	if title == "" {
		title = "permission"
	}
	q := &question{p: p, title: title, answer: make(chan acp.RequestPermissionResult, 1)}
	if h.stopping {
		h.mu.Unlock()
		return acp.CancelledOutcome(), nil
	}
	h.questions = append(h.questions, q)
	h.apply(h.tr.PermissionAsked(p))
	h.emit(Entry{Kind: KindPermission, Title: title, ToolID: p.ToolCall.ToolCallID, Options: options(p)}, true)
	h.mu.Unlock()
	select {
	case r := <-q.answer:
		return r, nil
	case <-ctx.Done():
		h.mu.Lock()
		h.resolve(q, acp.CancelledOutcome(), "cancelled")
		h.mu.Unlock()
		return acp.CancelledOutcome(), ctx.Err()
	}
}

func options(p acp.RequestPermissionParams) []Option {
	out := make([]Option, len(p.Options))
	for i, o := range p.Options {
		out[i] = Option{ID: o.OptionID, Name: o.Name, Kind: o.Kind}
	}
	return out
}

// resolve answers q once: it leaves the open questions, the tracker and
// transcript hear of it and RequestPermission returns r. Caller holds mu.
func (h *host) resolve(q *question, r acp.RequestPermissionResult, label string) {
	h.resolveBy(q, r, label, "")
}

// resolveBy is resolve recording who answered (Entry.By).
func (h *host) resolveBy(q *question, r acp.RequestPermissionResult, label, by string) {
	if h.dropQuestion(q, r, label, by) {
		h.apply(h.tr.PermissionAnswered(q.p.ToolCall.ToolCallID))
	}
}

// dropQuestion is resolve without writing the resulting state, for a
// caller that writes the state it ends in. It reports whether q was open.
func (h *host) dropQuestion(q *question, r acp.RequestPermissionResult, label, by string) bool {
	i := -1
	for j, o := range h.questions {
		if o == q {
			i = j
		}
	}
	if i < 0 {
		return false
	}
	h.questions = append(h.questions[:i], h.questions[i+1:]...)
	q.answer <- r
	h.emit(Entry{Kind: KindAnswer, Text: label, ToolID: q.p.ToolCall.ToolCallID, By: by}, true)
	h.tr.PermissionAnswered(q.p.ToolCall.ToolCallID)
	return true
}

// answer answers the oldest open question by 1-based option number or by
// option id.
func (h *host) answer(n int, id, by string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.questions) == 0 {
		return errors.New("no open question")
	}
	q := h.questions[0]
	opts := q.p.Options
	var pick *acp.PermissionOption
	switch {
	case id != "":
		for i := range opts {
			if opts[i].OptionID == id {
				pick = &opts[i]
			}
		}
		if pick == nil {
			return fmt.Errorf("no option %q", id)
		}
	case n >= 1 && n <= len(opts):
		pick = &opts[n-1]
	default:
		return fmt.Errorf("option %d out of range 1-%d", n, len(opts))
	}
	h.resolveBy(q, acp.Selected(pick.OptionID), pick.Name, by)
	return nil
}

// toCanvas saves the images and embedded files an agent sends in a message
// or tool call to the live canvas (ADR-332); the pane shows a placeholder.
func (h *host) toCanvas(u acp.SessionUpdate) {
	if u.Kind != acp.UpdateAgentMessage && u.Kind != acp.UpdateToolCall && u.Kind != acp.UpdateToolCallUpdate {
		return
	}
	for _, b := range u.Visuals() {
		if _, err := canvas.PutBlock(h.home, h.cfg.Name, b, time.Now()); err != nil {
			logx.For("acphost").Warn("canvas put failed", "agent", h.cfg.Name, "err", err)
		}
	}
}
