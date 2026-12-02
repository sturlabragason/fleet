package fleet

import (
	"errors"
	"fmt"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
)

// paneOf finds the live pane for an agent by its @fleet_agent tag.
func (f *Fleet) paneOf(name string) string {
	ps, _ := f.T.ListPanes("")
	for _, p := range ps {
		if p.Agent == name {
			return p.ID
		}
	}
	return ""
}

// Pane returns the pane id of an agent or an error.
func (f *Fleet) Pane(name string) (string, error) {
	if name == "" {
		// paneOf("") would match the first pane with no agent: an admiral.
		return "", errors.New("agent name required")
	}
	if p := f.paneOf(name); p != "" {
		return p, nil
	}
	if a, ok := f.Store.Load().Agents[name]; ok {
		if pending(a.Status) {
			return "", fmt.Errorf("agent %q is %s, not started yet", name, a.Status)
		}
		if a.Status == string(status.Parked) {
			return "", fmt.Errorf("agent %q is parked; fleet wake %s resumes it", name, name)
		}
	}
	return "", fmt.Errorf("agent %q not running", name)
}

// SubmitPause is the wait between pasting and pressing Enter, and
// SubmitWait how long Send watches for a paste the tool did not submit.
var (
	SubmitPause = 150 * time.Millisecond
	SubmitWait  = 2 * time.Second
)

// Send pastes text into the agent and presses Enter. When the agent's
// patterns have `pending` and the paste still sits unsubmitted after
// SubmitWait, it presses Enter once more, then gives up with an error.
func (f *Fleet) Send(name, text string) error {
	if f.isACP(name) {
		_, err := f.acpSend(name, text)
		return err
	}
	p, err := f.Pane(name)
	if err != nil {
		return err
	}
	logx.For("fleet").Info("send", "agent", name, "bytes", len(text))
	f.markSent(name, text)
	if err := f.T.Paste(p, text, false); err != nil {
		return err
	}
	time.Sleep(SubmitPause)
	if err := f.T.SendKeys(p, "Enter"); err != nil {
		return err
	}
	f.notePrompt(name)
	set := f.setOf(name)
	if len(set.Pending) == 0 || !f.unsubmitted(p, set, SubmitWait) {
		return nil
	}
	// Enter on a prompt that came up meanwhile would answer it (ADR-9).
	if w, _ := f.Prompting(name); w != "" {
		return fmt.Errorf("pasted but not submitted; try fleet_send keys=[Enter]")
	}
	logx.For("fleet").Warn("paste not submitted; pressing Enter again", "agent", name)
	if err := f.T.SendKeys(p, "Enter"); err != nil {
		return err
	}
	time.Sleep(SubmitPause)
	if f.unsubmitted(p, set, 0) {
		return fmt.Errorf("pasted but not submitted; try fleet_send keys=[Enter]")
	}
	return nil
}

// notePrompt records that the agent was just handed work, so a turn that
// ends without a report after it shows as "no report" (ADR-68).
func (f *Fleet) notePrompt(name string) {
	now := time.Now()
	err := f.Store.Update(func(b *board.Board) error {
		if a, ok := b.Agents[name]; ok {
			a.PromptAt = now
			if r := a.Report; r != nil && r.State == "done" && r.At.After(a.TaskAt) {
				a.TaskAt = now // work after a done is a new task (ADR-237)
			}
		}
		return nil
	})
	if err != nil {
		logx.For("fleet").Warn("note prompt", "agent", name, "err", err)
	}
}

// unsubmitted polls the pane for up to wait and reports whether the pending
// pattern is still on screen at the end.
func (f *Fleet) unsubmitted(pane string, set status.Set, wait time.Duration) bool {
	end := time.Now().Add(wait)
	for {
		text, err := f.T.Capture(pane, 0)
		if err != nil {
			return false
		}
		if _, ok := set.Unsubmitted(text); !ok {
			return false
		}
		if time.Now().After(end) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// setOf is the status pattern set of an agent on the board.
func (f *Fleet) setOf(name string) status.Set {
	if a, ok := f.Store.Load().Agents[name]; ok {
		return f.Patterns[a.Patterns]
	}
	return status.Set{}
}

// Peek returns raw pane text (last n lines).
func (f *Fleet) Peek(name string, n int) (string, error) {
	p, err := f.Pane(name)
	if err != nil {
		return "", err
	}
	if f.isACP(name) {
		return f.acpScreen(name, n), nil
	}
	return f.T.Capture(p, n)
}

// PeekColor returns the pane with its SGR colour escapes (last n lines of
// scrollback plus the screen), for front ends that draw colour (fleet web).
func (f *Fleet) PeekColor(name string, n int) (string, error) {
	p, err := f.Pane(name)
	if err != nil {
		return "", err
	}
	if f.isACP(name) {
		return f.acpScreen(name, n), nil
	}
	return f.T.Run("capture-pane", "-e", "-p", "-t", p, "-S", fmt.Sprint(-n))
}
