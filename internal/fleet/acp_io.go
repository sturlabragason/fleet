package fleet

import (
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
)

// acpSend sends text as a prompt (queued by the host while a turn runs)
// and returns the host's Delivery: "" from a host older than ADR-158.
func (f *Fleet) acpSend(name, text string) (string, error) {
	if _, err := f.Pane(name); err != nil {
		return "", err
	}
	logx.For("fleet").Info("send", "agent", name, "bytes", len(text), "driver", "acp")
	resp, err := f.acpCall(name, acphost.Request{Op: acphost.OpPrompt, Text: text})
	if err != nil {
		return "", err
	}
	f.notePrompt(name)
	return resp.Delivery, nil
}

// SendNow sends text (may be empty) and the prompts an ACP agent's host
// holds now, cancelling its running turn first (ADR-152).
func (f *Fleet) SendNow(name, text string) error {
	if !f.isACP(name) {
		return fmt.Errorf("%s does not run over ACP: send now needs an ACP agent", name)
	}
	if _, err := f.Pane(name); err != nil {
		return err
	}
	logx.For("fleet").Info("send now", "agent", name, "bytes", len(text), "driver", "acp")
	if _, err := f.acpCall(name, acphost.Request{Op: acphost.OpSendNow, Text: text}); err != nil {
		return err
	}
	f.notePrompt(name)
	return nil
}

// QueuedTaker is what an agent's or an ACP admiral's fleet_wait polls for
// prompts held by its ACP host while its turn stays open in the wait: each
// call takes them out of the host's queue (ADR-233 for the admiral, name
// its mailbox). nil for one that does not run over ACP.
func (f *Fleet) QueuedTaker(name string) func() []string {
	if !f.isACP(name) && !f.admiralOnACP(name) {
		return nil
	}
	return func() []string {
		r, err := acphost.Call(f.Home, name, acphost.Request{Op: acphost.OpTake}, ACPTakeTimeout)
		if err != nil {
			if !errors.Is(err, acphost.ErrNoHost) {
				logx.For("fleet").Warn("acp: take queued", "agent", name, "err", err)
			}
			return nil
		}
		return r.Queued
	}
}

// ACPTakeTimeout bounds one QueuedTaker call, made every wait tick.
var ACPTakeTimeout = 2 * time.Second

// acpKeys maps the keys fleet_send allows onto control requests: text with
// Enter is a prompt, Escape cancels the turn, a digit answers the open
// question. There is no input box to type into without submitting.
func (f *Fleet) acpKeys(name, text string, keys []string) error {
	switch {
	case text != "" && len(keys) == 1 && keys[0] == "Enter":
		_, err := f.acpSend(name, text)
		return err
	case text == "" && len(keys) == 1 && keys[0] == "Escape":
		if _, err := f.Pane(name); err != nil {
			return err
		}
		_, err := f.acpCall(name, acphost.Request{Op: acphost.OpCancel})
		return err
	case text == "" && len(keys) == 1 && len(keys[0]) == 1 && keys[0] >= "1" && keys[0] <= "9":
		// A key press answers the question on screen, as in a tmux pane.
		q, err := f.acpQuestion(name)
		if err != nil {
			return err
		}
		if q == nil {
			return fmt.Errorf("%s has no permission question to answer", name)
		}
		_, err = f.Choose(name, int(keys[0][0]-'0'), acpMenu(q).Text())
		return err
	}
	return fmt.Errorf("%s runs over ACP: send text alone (a prompt), keys=[Escape] to cancel, or answer with fleet_answer", name)
}

// acpQuestion is the host's open permission request, nil when none.
func (f *Fleet) acpQuestion(name string) (*acphost.Question, error) {
	if _, err := f.Pane(name); err != nil {
		return nil, err
	}
	r, err := f.acpCall(name, acphost.Request{Op: acphost.OpState})
	if err != nil {
		return nil, err
	}
	return r.Question, nil
}

// acpMenu shows an ACP question as a numbered menu, so fleet_answer,
// waiting_for and the web view need nothing new.
func acpMenu(q *acphost.Question) status.Menu {
	// The title is the tool call as the agent named it, usually with its
	// command: it is the target too, and the host's stand-in is no target.
	m := status.Menu{Question: q.Title, Target: q.Title, Selected: 1, Numbered: true, Cut: q.Title == "permission"}
	for i, o := range q.Options {
		m.Options = append(m.Options, fmt.Sprintf("%d. %s", i+1, status.Cut(o.Name, status.LabelMax)))
	}
	return m
}

// acpChoose answers option (1-based) by its id, read fresh, so a question
// that changed since the menu was shown is checked against expect again.
func (f *Fleet) acpChoose(name string, option int, expect, gone string) (Choice, error) {
	q, err := f.acpQuestion(name)
	if err != nil {
		return Choice{}, err
	}
	if q == nil {
		return Choice{}, fmt.Errorf("%s", gone)
	}
	return f.acpAnswerIn(name, q, option, expect)
}

// acpAnswerIn answers option (1-based) of q, the question just read, by its
// option id, so the answer can't land on a different question's option.
func (f *Fleet) acpAnswerIn(name string, q *acphost.Question, option int, expect string) (Choice, error) {
	m := acpMenu(q)
	if option < 1 || option > len(m.Options) {
		return Choice{}, fmt.Errorf("option %d not offered (have 1-%d)", option, len(m.Options))
	}
	o := q.Options[option-1]
	c, err := pick(m, option, expect, !strings.HasPrefix(o.Kind, "reject") && status.Approves(o.Name))
	if err != nil {
		return Choice{}, err
	}
	if _, err := f.acpCall(name, acphost.Request{Op: acphost.OpAnswer, OptionID: q.Options[option-1].ID}); err != nil {
		return Choice{}, err
	}
	logx.For("fleet").Info("chose", "agent", name, "option", c.Label, "question", c.Question, "driver", "acp")
	return c, nil
}

// acpAnswer answers y or n by the options' ACP kinds: y the first allow,
// n the first reject.
func (f *Fleet) acpAnswer(name, yn, expect string) (Choice, error) {
	q, err := f.acpQuestion(name)
	if err != nil {
		return Choice{}, err
	}
	if q == nil {
		return Choice{}, fmt.Errorf("no open question")
	}
	want := "allow"
	if yn == "n" {
		want = "reject"
	}
	for i, o := range q.Options {
		if strings.HasPrefix(o.Kind, want) {
			return f.acpAnswerIn(name, q, i+1, expect)
		}
	}
	return Choice{}, fmt.Errorf("no %s option in %s; use option", want, strings.Join(acpMenu(q).Options, " | "))
}

// classifyACP is classify for an acp agent: the host's state file and
// transcript, never the screen.
// parkSettle is how long after ACPStopWait a park is still taking: the
// pane kill and its process-tree grace follow the wait.
const parkSettle = 5 * time.Second

func (f *Fleet) classifyACP(a *board.Agent, dead bool, pane string, now time.Time) string {
	// Park flips the entry to parked with no pane, then waits for the host
	// before it kills the pane. Reading the stopping host's state now would
	// undo the park and put the pane back, and the agent would go gone.
	if a.Status == string(status.Parked) && a.PaneID == "" && now.Sub(a.StatusSince) < ACPStopWait+parkSettle {
		a.Plan = ""
		return a.Status
	}
	a.PaneID = pane
	tr := readTranscript(acphost.TranscriptPath(f.Home, a.Name), a.SessionID == "")
	if tr.SessionID != "" {
		a.SessionID = tr.SessionID
	}
	// A prompt, answer or cancel typed in the pane is the user's key press,
	// whichever tmux client sent it (ADR-82).
	if tr.UserAt.After(a.UserAt) && tr.UserAt.After(a.Created) {
		a.UserAt = tr.UserAt
	}
	noteSessionLimit(a, tr.SessionLimit, now)
	if dead {
		a.Stuck, a.Plan = nil, ""
		a.LastLine = "process exited"
		if tr.Error != "" {
			a.LastLine = status.Cut(tr.Error, 200)
		}
		return string(status.Error)
	}
	if tr.Line != "" {
		a.LastLine = tr.Line
	}
	s, ok := status.ReadState(status.StateDir(f.Home), a.Name)
	a.Plan = s.Plan
	h := fnv.New64a()
	fmt.Fprint(h, tr.Size, s.At.UnixNano(), s.Status)
	sum := h.Sum64()
	changed := sum != a.Hash
	if changed {
		a.Hash, a.LastChange = sum, now
	}
	st := status.Status(a.Status)
	switch {
	case ok:
		st = s.Status
		if s.WaitingFor != "" {
			a.LastLine = status.Cut(s.WaitingFor, 200)
		}
	case st == "" || st == status.Gone || status.Asleep(string(st)):
		st = status.Unknown
	}
	errLine := ""
	if st == status.Error {
		errLine = a.LastLine
	}
	st, a.Stuck = status.NextStuck(a.Stuck, status.StuckIn{
		Status:  st,
		Line:    errLine,
		Changed: changed,
		Still:   now.Sub(a.LastChange),
		After:   f.Prefs.For(a.Profile).StuckAfter,
		Now:     now,
	})
	return string(st)
}
