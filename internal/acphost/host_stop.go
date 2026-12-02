package acphost

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/proc"
)

// cancel sends session/cancel and answers open questions "cancelled", as
// ACP asks of a client that cancels.
func (h *host) cancel(by string) error {
	err := h.cancelTurn(by)
	if errors.Is(err, errNotReady) {
		return err
	}
	h.mu.Lock()
	var back []string // Esc in the pane: what it typed returns to the box
	if by == ByPane && h.con != nil {
		kept := h.queued[:0]
		for _, q := range h.queued {
			if q.by == ByPane {
				back = append(back, q.text)
			} else {
				kept = append(kept, q)
			}
		}
		h.queued = kept
		h.showQueue()
	}
	h.mu.Unlock()
	if len(back) > 0 {
		h.con.restore(strings.Join(back, "\n\n"))
	}
	return err
}

// cancelTurn sends session/cancel, records it and answers open questions
// "cancelled". The held prompts stay held.
func (h *host) cancelTurn(by string) error {
	h.mu.Lock()
	c, sid := h.conn, h.sid
	h.mu.Unlock()
	if c == nil || sid == "" {
		return errNotReady
	}
	err := c.Cancel(sid)
	h.mu.Lock()
	defer h.mu.Unlock()
	if by != "" {
		h.flush()
		h.emit(Entry{Kind: KindCancel, By: by}, true)
	}
	for len(h.questions) > 0 {
		h.resolveBy(h.questions[0], acp.CancelledOutcome(), "cancelled", by)
	}
	return err
}

func (h *host) requestStop() { h.once.Do(func() { close(h.stopC) }) }

// shutdown closes the session if the agent offers it, closes the client and
// waits for the child, killing it when it doesn't exit in time.
func (h *host) shutdown(cmd *exec.Cmd, exited <-chan struct{}) {
	h.mu.Lock()
	h.stopping = true
	for len(h.questions) > 0 {
		h.resolve(h.questions[0], acp.CancelledOutcome(), "cancelled")
	}
	h.flush()
	c, sid, caps := h.conn, h.sid, h.caps
	h.mu.Unlock()
	if c == nil {
		return
	}
	// Read the child's tree while it is still parented to it: once the
	// child exits, its helpers (MCP servers, background shells) are
	// reparented away and fleet's pane kill can no longer find them (#48).
	var tree []proc.Proc
	if cmd != nil && cmd.Process != nil {
		tree = proc.Tree(cmd.Process.Pid)
	}
	defer proc.Kill(tree, exitTimeout)
	if sid != "" && caps.CanClose() {
		ctx, cancel := context.WithTimeout(h.bg, closeTimeout)
		if err := c.CloseSession(ctx, sid); err != nil {
			logx.For("acphost").Info("close session", "agent", h.cfg.Name, "err", err)
		}
		cancel()
	}
	_ = c.Close()
	select {
	case <-exited:
		return
	case <-time.After(exitTimeout):
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	select {
	case <-exited:
	case <-time.After(exitTimeout):
	}
}

// childExited reports the child's end: status error, an error entry and
// the error Run returns.
func (h *host) childExited(werr error) error {
	msg := "agent exited"
	if werr != nil {
		msg += ": " + werr.Error()
	}
	h.mu.Lock()
	h.exited = true
	for len(h.questions) > 0 {
		h.resolve(h.questions[0], acp.CancelledOutcome(), "cancelled")
	}
	h.flush()
	h.emit(Entry{Kind: KindError, Text: msg}, true)
	h.keepUnsent()
	h.apply(h.tr.Exited(werr))
	h.mu.Unlock()
	return errors.New("acp-host: " + msg)
}

// fail records a setup failure: an error entry and status error.
func (h *host) fail(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.emit(Entry{Kind: KindError, Text: err.Error()}, true)
	h.keepUnsent()
	h.apply(h.tr.Exited(err))
}

// keepUnsent saves the prompts of a host that ends before its session was
// ready (the first prompt and any queued since) in the prompt file, where
// the next host for the agent finds them, and says so in the transcript.
// Caller holds mu.
func (h *host) keepUnsent() {
	if h.ready {
		return
	}
	var all []string
	if h.cfg.Prompt != "" {
		all = append(all, h.cfg.Prompt)
	}
	for _, p := range h.pending {
		all = append(all, shown(p))
	}
	h.pending = nil
	if len(all) == 0 {
		return
	}
	path := PromptPath(h.home, h.cfg.Name)
	text := fmt.Sprintf("%d prompt(s) not sent; kept in %s for the next start", len(all), path)
	if err := os.WriteFile(path, []byte(strings.Join(all, "\n\n")), 0o600); err != nil {
		text = fmt.Sprintf("%d prompt(s) not sent and not kept (%v)", len(all), err)
	}
	for _, p := range all {
		text += "\n  > " + clip(firstLine(p))
	}
	h.emit(Entry{Kind: KindError, Text: text}, true)
}

// input reads typed lines (In is not a terminal): a digit answers the
// open question, anything else is a prompt.
func (h *host) input(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		h.submit(sc.Text(), false)
	}
}

// snapshot is the host's state for a control response.
func (h *host) snapshot() Response {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := Response{OK: true, Status: h.state.Status, SessionID: h.sid}
	if len(h.questions) > 0 {
		q := h.questions[0]
		r.Question = &Question{Title: q.title, Options: options(q.p)}
	}
	return r
}
