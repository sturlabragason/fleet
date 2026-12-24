package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fence"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/todo"
)

// summaryWait bounds fleet_peek summary=true, so an MCP call never hangs on
// the model: comfortably inside a typical client tool timeout.
const summaryWait = 50 * time.Second

// waitingFor is the waiting_for cell: the prompt line, plus the options of
// a numbered menu on screen (" [1 Yes | 2 Yes, and … | 3 No…]"), at most
// 200 runes. Only waiting agents' panes are captured.
func (s *Server) waitingFor(a *board.Agent) string {
	wf := status.Cut(a.LastLine, 70)
	if a.Status != "waiting" || a.PaneID == "" {
		return wf
	}
	var m status.Menu
	var ok bool
	if a.ACP() {
		// An acp agent's question comes from its host, not the screen.
		m, ok, _ = s.F.Menu(a.Name)
	} else {
		text, err := s.F.T.Capture(a.PaneID, 0)
		if err != nil {
			return wf
		}
		m, ok = s.F.Patterns[a.Patterns].Menu(text)
	}
	if !ok {
		return wf
	}
	return status.Cut(wf+MenuCell(m), 200)
}

// MenuCell renders menu options compactly: " [1 Yes | 2 No, and …]", after
// the command the menu approves, if any (ADR-357). An unnumbered ❯ list
// says so, because those numbers are ours and the user
// cannot see them on screen; answer it by label or option index.
func MenuCell(m status.Menu) string {
	var opts []string
	for _, o := range m.Options {
		n, l, _ := strings.Cut(o, ". ")
		opts = append(opts, n+" "+status.Cut(l, 30))
	}
	out := " [" + strings.Join(opts, " | ") + "]"
	if m.Target != "" && m.Target != m.Question {
		out = " `" + strings.ReplaceAll(m.Target, "\n", " ⏎ ") + "`" + out
	}
	if m.Cut {
		out += " (command cut off: deny only, approve in the pane)"
	}
	if !m.Numbered {
		out += " (unnumbered: answer by label)"
	}
	return out
}

// send runs fleet_send: text and/or keys to name, names or a team.
func (s *Server) send(a args) (string, error) {
	n := 0
	for _, set := range []bool{a.Name != "", len(a.Names) > 0, a.Team != ""} {
		if set {
			n++
		}
	}
	if n != 1 {
		return "", fmt.Errorf("pass exactly one of name, names or team")
	}
	if a.Text == "" && len(a.Keys) == 0 && !a.Now {
		return "", fmt.Errorf("text or keys is required")
	}
	if a.Now && (len(a.Keys) > 0 || a.Resume) {
		return "", fmt.Errorf("now takes text only, no keys or resume")
	}
	if a.Queue && (a.Now || len(a.Keys) > 0) {
		return "", fmt.Errorf("queue takes text only, no keys or now")
	}
	if err := fleet.CheckKeys(a.Keys); err != nil {
		return "", err
	}
	if a.Resume {
		return s.resume(a)
	}
	if a.Name != "" {
		d, err := s.sendOne(a, a.Name, false)
		if err != nil {
			return "", err
		}
		out := fleet.DeliveryNote(a.Name, d)
		if adv := s.F.SendAdvice(a.Name, time.Now()); adv != "" && len(a.Keys) == 0 {
			out += "\n" + adv
		}
		return out, nil
	}
	names := a.Names
	if a.Team != "" {
		ms, err := s.F.Teams.Members(a.Team)
		if err != nil {
			return "", err
		}
		if len(ms) == 0 {
			return "team has no members", nil
		}
		names = ms
	}
	asked, err := s.sendDialog(a, "fleet_send", strings.Join(names, ", "), names)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, name := range names {
		d, err := s.sendOne(a, name, asked[name])
		if errors.Is(err, errCancelled) { // the client cancelled the call in a dialog: ask nobody else
			return "", err
		}
		if err != nil {
			fmt.Fprintf(&b, "%s: skipped (%v)\n", name, err)
			continue
		}
		fmt.Fprintf(&b, "%s: %s\n", name, fleet.DeliveryWord(d))
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// sendOne sends to one agent and says what happened to the text (a
// fleet.DeliveryNote value). Text or keys to an agent on a prompt need
// confirmed=true: Enter on a picker approves it (ADR-9). Text or keys to a
// pane the user is typing in need force=true (ADR-61). Text alone to a
// queued agent is held for its start (fleet#33); to a working agent it
// steers the running turn unless queue=true (ADR-158). Text goes on the
// agent's queue (ADR-164). asked: the user already said yes to answering
// its prompt in a multi-target send's dialog (sendDialog).
func (s *Server) sendOne(a args, name string, asked bool) (string, error) {
	if err := s.scope(name); err != nil {
		return "", err
	}
	if err := s.F.ClosedError(name, "pass resume=true"); err != nil {
		return "", err
	}
	if len(a.Keys) == 0 && a.Text != "" && !a.Now {
		held, err := s.F.HoldForQueued(name, a.Text)
		if err != nil {
			return "", err
		}
		if held {
			s.F.Tweak(name, todo.Queued, a.Text)
			s.F.Intervene(name, board.KindDeliver, fleet.DeliveryHeld)
			return fleet.DeliveryHeld, nil
		}
	}
	if !a.Force {
		if r, code := s.F.SendBlock(name, a.Text != "" || slices.Contains(a.Keys, "Enter")); r != "" {
			s.F.Intervene(name, board.KindSendRefused, code)
			return "", fleet.UserError(r)
		}
	}
	if !asked && (!a.Confirmed || s.elicits()) {
		w, err := s.F.Prompting(name)
		if err != nil {
			return "", err
		}
		if w != "" {
			// confirmed=true asks to answer the prompt; for a client with
			// fleet's dialog the dialog is then the yes (ADR-213).
			g := gate{tool: "fleet_send", agent: name, what: "send", err: errors.New(s.dialogHint(fleet.WaitingError(w).Error())),
				ask: fmt.Sprintf("Send to %s? It is waiting on a prompt and this answers it. Prompt: %s", name, status.Cut(w, 120))}
			if !a.Confirmed {
				return "", s.refuse(g)
			}
			if err := s.confirm(g, a); err != nil {
				return "", err
			}
		}
	}
	if len(a.Keys) > 0 {
		return "", s.F.SendKeys(name, a.Text, a.Keys)
	}
	return s.F.Deliver(name, a.Text, a.Now, a.Queue)
}

// resume is fleet_send resume=true: a closed agent of the caller's comes
// back on its last session and gets text (ADR-95). One still on the board
// just gets the send.
func (s *Server) resume(a args) (string, error) {
	if a.Name == "" || len(a.Names) > 0 || a.Team != "" || a.Text == "" || len(a.Keys) > 0 {
		return "", fmt.Errorf("resume=true takes one name and text, no keys")
	}
	if err := s.scope(a.Name); err != nil {
		return "", err
	}
	if s.F.ClosedError(a.Name, "") == nil {
		a.Resume = false
		return s.send(a)
	}
	ag, held, err := s.F.Resume(a.Name, a.Text)
	if err != nil {
		return "", err
	}
	if held {
		return "resumed " + a.Name + ": " + fleet.HeldNote(a.Name), nil
	}
	return "resumed " + a.Name + " (session " + ag.SessionID + "); the text was pasted once it looked ready: check with fleet_status", nil
}

// answer runs fleet_answer: y/n, a numbered option, or an option picked by
// its label (menus whose options are not numbered on screen).
func (s *Server) answer(a args) (string, error) {
	if a.Name == "" {
		return "", fmt.Errorf("name is required")
	}
	if err := s.scope(a.Name); err != nil {
		return "", err
	}
	given := 0
	for _, b := range []bool{a.Answer != "", a.Option != 0, a.Label != ""} {
		if b {
			given++
		}
	}
	if given != 1 {
		return "", fmt.Errorf(`pass exactly one of answer ("y" or "n"), option (1-9) or label`)
	}
	if a.Answer != "" && a.Answer != "y" && a.Answer != "n" {
		return "", fmt.Errorf(`answer must be "y" or "n"`)
	}
	if a.Option != 0 && (a.Option < 1 || a.Option > 9) {
		return "", fmt.Errorf("option must be 1-9")
	}
	if err := s.confirm(gate{tool: "fleet_answer", agent: a.Name, what: "answer", ask: answerAsk(a)}, a); err != nil {
		return "", err
	}
	var c fleet.Choice
	var err error
	switch {
	case a.Option != 0:
		c, err = s.F.Choose(a.Name, a.Option, a.Expect)
	case a.Label != "":
		c, err = s.F.ChooseLabel(a.Name, a.Label, a.Expect)
	default:
		c, err = s.F.Answer(a.Name, a.Answer, a.Expect)
	}
	if err != nil {
		return "", err
	}
	what := a.Answer
	if c.Label != "" {
		what = fmt.Sprintf("%q", c.Label)
	}
	out := "answered " + what + " to " + a.Name
	if c.Question != "" {
		out += fmt.Sprintf(" (prompt: %q)", status.Cut(c.Question, 120))
	}
	return out, nil
}

// peek runs fleet_peek (and fleet_squad_peek): another agent's output,
// headed by PeekHeader and fenced because that text is untrusted. Errors
// stay bare.
func (s *Server) peek(a args) (string, error) {
	if a.Name == "" {
		return "", fmt.Errorf("name is required")
	}
	out, err := s.peekBody(a)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(PeekHeader, a.Name) + "\n" + fence.Wrap("output of "+a.Name, out), nil
}

// peekBody is the cleaned screen by default, raw on request, a summary, or
// the last assistant message from the session log.
func (s *Server) peekBody(a args) (string, error) {
	if a.LastMessage {
		return s.F.LastMessage(a.Name)
	}
	if a.Summary.Flag {
		return s.peekSummary(s.callCtx(), a.Name)
	}
	n := a.Lines
	if n <= 0 {
		n = 20
	}
	if n > 80 {
		n = 80
	}
	if a.Raw {
		out, err := s.F.Peek(a.Name, 0)
		if err != nil {
			return "", err
		}
		return lastLines(strings.TrimRight(out, "\n "), n), nil
	}
	out, err := s.F.Peek(a.Name, min(4*n, 400))
	if err != nil {
		return "", err
	}
	return lastLines(status.CleanScreen(out), n), nil
}

// peekSummary is fleet_peek summary=true: a few lines from the cheap model
// (DESIGN §6.2, ADR-40); a cancel from the client ends it. It fails open — when no summary can be made the
// admiral is told to peek at the screen instead.
func (s *Server) peekSummary(ctx context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, summaryWait)
	defer cancel()
	r, err := s.F.PeekSummary(ctx, name)
	if err != nil {
		return "", fmt.Errorf("no summary for %s: %w. Call fleet_peek without summary to read the screen", name, err)
	}
	switch {
	case r.Stale:
		return r.Text + "\n\n(cached " + sessions.Age(time.Since(r.At)) + " ago; the screen has changed since)", nil
	case r.Cached:
		return r.Text + "\n\n(cached; the screen has not changed for " + sessions.Age(time.Since(r.At)) + ")", nil
	}
	return r.Text, nil
}

func lastLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// close runs fleet_close: one agent (name) or several (names) behind one
// question, so a batch of closes is one dialog (ADR-221). Both the refusal
// and the result name what the closes could lose. With [confirm] close =
// false it closes without asking.
func (s *Server) close(a args) (string, error) {
	names := a.Names
	if a.Name != "" {
		names = append([]string{a.Name}, names...)
	}
	if len(names) == 0 {
		return "", errors.New("name or names is required")
	}
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			return "", errors.New("names has an empty name")
		}
		if err := s.scope(n); err != nil {
			return "", err
		}
	}
	asks := prefs.Confirm("close")
	notes := make([]string, len(names))
	var warn strings.Builder
	for i, n := range names {
		notes[i] = s.closeNote(n, a, asks)
		if notes[i] != "" && len(names) > 1 {
			warn.WriteString(". " + n + ": " + strings.TrimPrefix(notes[i], ". "))
		} else {
			warn.WriteString(notes[i])
		}
	}
	if asks {
		g := gate{tool: "fleet_close", what: "close", warn: warn.String(), ask: closeAsk(names, a.Squad)}
		if len(names) == 1 {
			g.agent = names[0]
		}
		if err := s.confirm(g, a); err != nil {
			return "", err
		}
	}
	var out []string
	var failed error
	for i, n := range names {
		line, err := s.closeOne(n, notes[i], a.Squad)
		if err != nil {
			failed = err
			line = "not closed " + n + ": " + err.Error()
		}
		out = append(out, line)
	}
	if len(names) == 1 && failed != nil {
		return "", failed
	}
	return strings.Join(out, "\n"), nil
}

// closeNote is what closing name could lose: uncommitted or unmerged work,
// and a leader's squad left running unless squad=true (ADR-53).
func (s *Server) closeNote(name string, a args, asks bool) string {
	note := s.F.CloseNote(name)
	if note != "" {
		note = ". " + note
	}
	if sq := fleet.SquadNote(name, s.F.Squad(name)); sq != "" && !a.Squad {
		note += ". " + sq
		if asks && !a.Confirmed && !s.elicits() {
			note += ", or close again with squad=true"
		}
	}
	return note
}

// closeAsk is fleet_close's dialog question.
func closeAsk(names []string, squad bool) string {
	if len(names) == 1 {
		if squad {
			return "Close agent " + names[0] + " and its squad?"
		}
		return "Close agent " + names[0] + "?"
	}
	if squad {
		return "Close agents " + strings.Join(names, ", ") + " and their squads?"
	}
	return "Close agents " + strings.Join(names, ", ") + "?"
}

// closeOne closes one agent (and its squad with squad) after the yes.
func (s *Server) closeOne(name, note string, squad bool) (string, error) {
	closed := ""
	if squad {
		if rs := s.F.SquadCloseAll(name); len(rs) > 0 {
			closed = ". squad: " + fleet.FormatResults("closed", rs)
		}
	}
	if err := s.F.Close(name); err != nil {
		return "", err
	}
	return "closed " + name + note + closed, nil
}

// info runs fleet_info.
func (s *Server) info(a args) (string, error) {
	if a.Name == "" {
		return "", fmt.Errorf("name is required")
	}
	if _, err := s.F.Refresh(); err != nil {
		return "", err
	}
	return s.F.Info(a.Name)
}

// answerAsk is fleet_answer's dialog question.
func answerAsk(a args) string {
	what := a.Answer
	switch {
	case a.Option != 0:
		what = fmt.Sprintf("option %d", a.Option)
	case a.Label != "":
		what = fmt.Sprintf("%q", a.Label)
	}
	ask := fmt.Sprintf("Answer %s's prompt with %s?", a.Name, what)
	if a.Expect != "" {
		ask += fmt.Sprintf(" The prompt: %q.", a.Expect)
	}
	return ask
}
