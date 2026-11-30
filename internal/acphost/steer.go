package acphost

import (
	"slices"
	"strings"
	"time"

	"errors"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/logx"
)

// steer delivers text to the running turn now (OpSteer, ADR-158) and says
// how: the agent's own steering when it advertises acp.MethodSteer, a
// second session/prompt when how is SteerPrompt (the tool steers with
// it), else the turn is cancelled and text sent at once after
// InterruptNote. An idle agent just gets the prompt; one whose session is
// not ready yet gets it when it is.
func (h *host) steer(text, how string) (string, error) { return h.steerBy(text, how, "") }

// steerBy is steer recording who typed the text (Entry.By). Text typed in
// the pane keeps its attachment marks.
func (h *host) steerBy(text, how, by string) (string, error) {
	h.mu.Lock()
	if h.stopping || h.exited {
		h.mu.Unlock()
		return "", errors.New("agent is stopping")
	}
	if by != ByPane {
		text = stripMarks(text)
	}
	switch {
	case !h.ready:
		h.mu.Unlock()
		return h.prompt(text, by)
	case h.inflight == 0:
		h.sendBy(text, by)
		h.mu.Unlock()
		return DeliverySent, nil
	case !h.steering && how == SteerPrompt:
		h.sendBy(text, by)
		h.mu.Unlock()
		return DeliverySteered, nil
	}
	ext, c, sid, pc := h.steering, h.conn, h.sid, h.caps.PromptCapabilities
	h.mu.Unlock()
	if ext {
		out, err := c.Steer(h.bg, sid, blocks(text, pc, func(s string) { h.say("! " + s) }))
		switch {
		case err == nil && out == acp.SteerInjected:
			h.mu.Lock()
			h.flush()
			h.emit(Entry{Kind: KindUser, Text: shown(text) + "  (steered into the running turn)", By: by}, true)
			h.mu.Unlock()
			return DeliverySteered, nil
		case err == nil && out == acp.SteerPromptRequired:
			// The turn ended before the steer reached it.
			return h.prompt(text, by)
		}
		logx.For("acphost").Warn("steer failed; cancelling the turn instead", "agent", h.cfg.Name, "outcome", out, "err", err)
	}
	if err := h.sendNow(InterruptNote+text, by); err != nil {
		return "", err
	}
	return DeliveryInterrupted, nil
}

// paneRank orders held prompts when they go out: what the user typed in
// the pane before what fleet sent (ADR-233).
func paneRank(by string) int {
	if by == ByPane {
		return 0
	}
	return 1
}

// waitHold is how long after the agent's fleet_wait last polled (OpTake)
// the host counts it as still waiting: the wait polls every second.
var waitHold = 3 * time.Second

// waitPolling reports whether the agent's fleet_wait took from the queue
// within waitHold. Caller holds mu.
func (h *host) waitPolling() bool {
	return !h.tookAt.IsZero() && time.Since(h.tookAt) < waitHold
}

// paneSteer is Enter in the admiral's pane during a turn (ADR-233), as in
// Copilot CLI's own window: the line reaches the running turn now. While
// the admiral blocks in fleet_wait the line is held and the wait takes it
// within a tick, so the turn and its tool go on; otherwise it steers
// (copilot: the turn is cancelled and the line sent at once). A line still
// held after waitHold, because the wait ended first, is sent now as well.
func (h *host) paneSteer(line string) (string, error) {
	h.mu.Lock()
	switch {
	case !h.ready || h.inflight == 0:
		h.mu.Unlock()
		return h.prompt(line, ByPane)
	case !h.waitPolling():
		h.mu.Unlock()
		return h.steerBy(line, "", ByPane)
	}
	defer h.mu.Unlock()
	h.queued = append(h.queued, queuedPrompt{text: line, by: ByPane, steer: true})
	h.showQueue()
	time.AfterFunc(waitHold, h.sendHeldPane)
	return DeliveryQueued, nil
}

// sendHeldPane steers the lines paneSteer held that fleet_wait has not
// taken, if a turn still runs and no wait is polling; Ctrl-Q's stay held.
func (h *host) sendHeldPane() {
	h.mu.Lock()
	if h.inflight == 0 || h.waitPolling() || h.stopping || h.exited {
		h.mu.Unlock()
		return
	}
	var mine []string
	h.queued = slices.DeleteFunc(h.queued, func(q queuedPrompt) bool {
		if q.steer {
			mine = append(mine, q.text)
		}
		return q.steer
	})
	h.showQueue()
	h.mu.Unlock()
	if len(mine) == 0 {
		return
	}
	if _, err := h.steerBy(strings.Join(mine, "\n\n"), "", ByPane); err != nil {
		logx.For("acphost").Warn("steer held pane prompts", "agent", h.cfg.Name, "err", err)
		h.say("! steer: " + err.Error())
	}
}
