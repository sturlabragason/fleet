package acphost

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
)

// queuedPrompt is a prompt held until the running turn ends. steer marks
// a line the admiral's pane held only for its fleet_wait to take (ADR-233).
type queuedPrompt struct {
	text, by string
	steer    bool
}

// prompt sends text as a prompt and says how (a Delivery value). Before
// the session is ready it is queued and sent once it is; during a turn it
// is held and sent when the turn ends, as a second session/prompt would
// cancel the running turn (copilot does) rather than steer it.
func (h *host) prompt(text, by string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping || h.exited {
		return "", errors.New("agent is stopping")
	}
	if by != ByPane {
		text = stripMarks(text)
	}
	if !h.ready {
		if by != "" { // drawn only: setup records it when it is sent
			h.emit(Entry{Kind: KindUser, Text: shown(text) + "  (queued until the session is ready)"}, false)
		}
		h.pending = append(h.pending, text)
		return DeliveryQueued, nil
	}
	if h.inflight > 0 {
		h.queued = append(h.queued, queuedPrompt{text: text, by: by})
		if h.con == nil {
			h.emit(Entry{Kind: KindUser, Text: shown(text) + "  (queued until the turn ends)"}, false)
		}
		h.showQueue()
		return DeliveryQueued, nil
	}
	h.sendBy(text, by)
	return DeliverySent, nil
}

// showQueue draws the held prompts above the input box. Caller holds mu.
func (h *host) showQueue() {
	if h.con == nil {
		return
	}
	texts := make([]string, len(h.queued))
	for i, q := range h.queued {
		texts[i] = shown(q.text)
	}
	h.con.setQueued(texts)
}

// sendQueued sends the held prompts as one prompt, recorded as typed by
// whoever typed them all. Caller holds mu.
func (h *host) sendQueued() {
	if texts, by := h.drainQueued(); len(texts) > 0 {
		h.sendBy(strings.Join(texts, "\n\n"), by)
	}
}

// drainQueued empties the queue and returns what it held and who typed it
// all ("" when not one typist). What the user typed in the pane comes
// first, then the rest in order: the user is ahead of fleet's notices
// (ADR-233). Caller holds mu.
func (h *host) drainQueued() (texts []string, by string) {
	if len(h.queued) == 0 {
		return nil, ""
	}
	slices.SortStableFunc(h.queued, func(a, b queuedPrompt) int {
		return cmp.Compare(paneRank(a.by), paneRank(b.by))
	})
	by = h.queued[0].by
	for _, q := range h.queued {
		texts = append(texts, q.text)
		if q.by != by {
			by = ""
		}
	}
	h.queued = nil
	h.showQueue()
	return texts, by
}

// take hands the held prompts to the agent's fleet_wait (OpTake) and
// records them as sent, as they reach the agent in that tool's result.
func (h *host) take() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tookAt = time.Now()
	texts, by := h.drainQueued()
	if len(texts) == 0 {
		return nil
	}
	for i, t := range texts {
		texts[i] = shown(t)
	}
	h.flush()
	h.emit(Entry{Kind: KindUser, Text: strings.Join(texts, "\n\n"), By: by}, true)
	return texts
}

// unqueueLast takes the newest held prompt back out of the queue, for the
// pane's Up key to edit it; ok is false when nothing is held.
func (h *host) unqueueLast() (text string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.queued)
	if n == 0 {
		return "", false
	}
	text = h.queued[n-1].text
	h.queued = h.queued[:n-1]
	h.showQueue()
	return text, true
}

// send records text and sends it as session/prompt. The turn ends when the
// last prompt in flight returns: then a question the agent left open is
// moot and is answered "cancelled", and the prompts held meanwhile are
// sent. Caller holds mu.
func (h *host) send(text string) { h.sendBy(text, "") }

// sendBy is send recording who typed the prompt (Entry.By).
func (h *host) sendBy(text, by string) {
	h.flush()
	h.emit(Entry{Kind: KindUser, Text: shown(text), By: by}, true)
	h.inflight++
	h.apply(h.tr.PromptSent())
	c, sid, pc := h.conn, h.sid, h.caps.PromptCapabilities
	go func() {
		r, err := c.PromptBlocks(h.bg, sid, blocks(text, pc, func(s string) { h.say("! " + s) }))
		h.mu.Lock()
		defer h.mu.Unlock()
		h.inflight--
		select {
		case <-c.Done():
			return // the exit is reported by run
		default:
		}
		if h.stopping {
			return
		}
		if err != nil {
			h.emit(Entry{Kind: KindError, Text: "prompt: " + err.Error()}, true)
		}
		if r.Usage != nil {
			h.emit(Entry{Kind: KindUsage, Usage: r.Usage}, true)
		}
		if h.inflight == 0 {
			for len(h.questions) > 0 {
				h.dropQuestion(h.questions[0], acp.CancelledOutcome(), "cancelled", "")
			}
		}
		h.apply(h.tr.PromptDone(r.StopReason, err))
		select {
		case h.kick <- struct{}{}:
		default:
		}
		if h.inflight == 0 {
			h.sendQueued()
		}
	}()
}

var errNotReady = errors.New("session not ready")

// sendNow sends text (may be empty) and the held prompts now, as one
// prompt (ADR-152). A running turn is cancelled first and the prompt
// follows at once rather than when the turn returns: a stuck turn may
// never return.
func (h *host) sendNow(text, by string) error {
	h.mu.Lock()
	if !h.ready || h.stopping || h.exited {
		h.mu.Unlock()
		return errNotReady
	}
	if text != "" && by != ByPane {
		text = stripMarks(text)
	}
	n, busy := len(h.queued), h.inflight > 0
	h.mu.Unlock()
	if n == 0 && text == "" {
		return errors.New("nothing queued")
	}
	if busy {
		if err := h.cancelTurn(by); err != nil {
			return fmt.Errorf("cancel turn: %w", err)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if text != "" { // queued only now, so a failed cancel sends nothing
		h.queued = append(h.queued, queuedPrompt{text: text, by: by})
	}
	h.sendQueued() // the held ones may already be gone with the cancelled turn's return
	return nil
}
