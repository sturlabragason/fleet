package fleet

import (
	"os"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/feed"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// The user's agents leave things for the user (ADR-324 amendment). Fleet
// types nothing into an agent the user talks to (ADR-61), and such an agent
// may report only to its coordinator or not at all, so when one of its
// turns ends with something new for the user while the user is not looking
// at its pane, fleet itself puts a "For you" card in the panels pane and
// files a progress report with the admiral.

// Delivered is what a finished turn left for the user.
type Delivered struct {
	Body   string      // the turn's last reply
	Links  []feed.Link // URLs in Body that no earlier turn gave
	Result string      // the result file, when written in the turn
	Ticked []string    // top-level todo items ticked since the last turn end
}

// Empty reports whether the turn left nothing for the user.
func (d Delivered) Empty() bool { return len(d.Links) == 0 && d.Result == "" && len(d.Ticked) == 0 }

// deliverNote is a copy of a user's agent whose turn just ended, taken
// under the board lock.
type deliverNote struct {
	agent   board.Agent
	start   time.Time // when the working stretch that just ended began
	at      time.Time
	focused bool // a tmux client has its pane open: the user sees it
}

// userTurnEnded is the note for a's turn that just ended (working to idle)
// while it is the user's; ok is false for any other transition. Call it
// before a.StatusSince moves on: the stretch it ends began there. TurnAt is
// no turn start here, as it survives a short idle (newTurn).
func userTurnEnded(a *board.Agent, prev, next string, cs []ClientSeen, pane string, now time.Time) (deliverNote, bool) {
	if prev != string(status.Working) || next != string(status.Idle) || !a.WithUser(now) {
		return deliverNote{}, false
	}
	open, _ := userOn(cs, pane)
	return deliverNote{agent: *a, start: a.StatusSince, at: now, focused: open}, true
}

// findDelivered reads a working stretch that began at start from the
// session's replies rs and the agent's todo list l, of which told top-level
// items were ticked at the last turn end. It returns what is new and the
// number of top-level items ticked now. A link counts when the stretch's
// last reply gives it and no reply before the stretch did.
func findDelivered(rs []status.Reply, start time.Time, l todolist.List, told int) (Delivered, int) {
	var d Delivered
	if n := len(rs); n > 0 && !rs[n-1].T.Before(start) {
		var earlier strings.Builder
		for _, r := range rs {
			if !r.T.Before(start) {
				break
			}
			earlier.WriteString(r.Text + "\n")
		}
		d.Body = rs[n-1].Text
		for _, k := range feed.Links(d.Body) {
			if !strings.Contains(earlier.String(), k.URL) {
				d.Links = append(d.Links, k)
			}
		}
	}
	var top []string
	for _, it := range l {
		if it.Depth == 0 && it.Done {
			top = append(top, it.Text)
		}
	}
	if len(top) > told {
		d.Ticked = slices.Clone(top[told:])
	}
	return d, len(top)
}

// surfaceDelivered makes the card and the report for n's turn when it left
// something for the user and the user was not on its pane. It counts the
// ticked milestones either way. Nothing is sent to the agent.
func (f *Fleet) surfaceDelivered(n deliverNote) {
	a := &n.agent
	log := logx.For("fleet")
	var rs []status.Reply
	if a.SessionID != "" {
		rs, _ = LogReplies(f.Profiles[a.Profile], a.SessionID) // no log fleet reads: no links, the rest still counts
	}
	l, _, err := todolist.Read(todolist.AgentPath(f.Home, a.Name))
	if err != nil {
		log.Warn("todo list not read", "agent", a.Name, "err", err)
	}
	d, top := findDelivered(rs, n.start, l, a.Milestones)
	if path, _, ok := ResultPath(a); ok {
		if st, err := os.Stat(path); err == nil && !st.ModTime().Before(n.start) {
			d.Result = path
		}
	}
	if top != a.Milestones {
		if err := f.Store.Update(func(b *board.Board) error {
			if cur, ok := b.Agents[a.Name]; ok {
				cur.Milestones = top
			}
			return nil
		}); err != nil {
			log.Warn("milestones not stored", "agent", a.Name, "err", err)
		}
	}
	if d.Empty() || n.focused {
		return
	}
	act := deliveredAct(d)
	var files []string
	if d.Result != "" {
		files = []string{d.Result}
	}
	card := feed.AgentCard(a.Name, n.start, n.at, d.Body, d.Links, files, act)
	if err := feed.Ingest(f.Home, []feed.Card{card}, n.at); err != nil {
		log.Warn("for-you card not added", "agent", a.Name, "err", err)
	}
	log.Info("turn left something for the user", "agent", a.Name, "links", len(d.Links), "result", d.Result != "", "ticked", len(d.Ticked))
	box := f.AdmiralBoxOf(a.Name)
	if r := a.Report; r != nil && !r.At.Before(n.start) && f.ReportBox(a.Name) == box {
		return // it told the admiral itself this turn
	}
	text := deliveredReport(a.Name, d, act)
	m, err := f.Mail().ReportTo(a.Name, box, "progress", text)
	if err != nil {
		log.Warn("progress report not filed", "agent", a.Name, "err", err)
		return
	}
	f.wakeBox(box, m.ID, a.Name, "progress", ReportLineTo(box, a.Name, "progress", text))
}

// deliveredAct is the one thing a card asks the user to do.
func deliveredAct(d Delivered) string {
	switch {
	case len(d.Links) > 0:
		return "look at " + d.Links[0].URL
	case d.Result != "":
		return "read its result file " + d.Result
	}
	return "milestone done: " + d.Ticked[0]
}

// deliveredReport is the progress report fleet files for the agent: the
// ask first, then every link, the result file and the ticked items.
func deliveredReport(name string, d Delivered, act string) string {
	ls := []string{"for the user: " + act, "(fleet's note: " + name + " is the user's and ended a turn with this while the user was elsewhere; nothing was sent to it)"}
	for _, k := range d.Links {
		ls = append(ls, "link: "+k.URL)
	}
	if d.Result != "" {
		ls = append(ls, "result: "+d.Result)
	}
	for _, t := range d.Ticked {
		ls = append(ls, "milestone: "+t)
	}
	return strings.Join(ls, "\n")
}
