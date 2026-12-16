package mcp

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/routes"
	"github.com/sturlabragason/fleet/internal/rules"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// briefBudget keeps fleet_brief inline: an MCP client saves a larger tool
// result to a file (Copilot CLI's limit is about 20 KB), which the admiral
// can only read back with fleet_brief file=…. The handoff comes first and
// whole (it is capped when written); the pinned notes get what fits after
// briefReserve; the other sections share the rest, and each cut one names
// the tool with the rest.
const briefBudget = 12 << 10

// briefNotices is kept from the sections for the admiral header and the
// notices the server appends to any tool reply (unread reports, upgrades).
const briefNotices = 1 << 10

// briefReserve is kept from the pinned notes for the other sections' short
// forms and some of their lines.
const briefReserve = 2 << 10

// pinnedWarn is when the pinned notes alone crowd out the rest of the
// brief and the admiral should retire stale rules itself.
const pinnedWarn = briefBudget / 2

// lastSession is the session admiral name's current one replaced ("" =
// none known).
func lastSession(home, name string) string {
	sess, _ := supervisor.LoadOf(home, name)
	return sess.Previous
}

// maxBriefNotes is the most recent notes the brief shows when they fit.
const maxBriefNotes = 30

// briefNotesFloor is kept for the recent notes before the pinned notes,
// reports and extension sections take theirs: today's decisions are what a
// fresh admiral most needs, and they got none (ADR-188).
const briefNotesFloor = 1536

// brief is the open page answers, the handoff, the open asks, the pinned notes that fit, then the unread report
// headlines, extensions, routes, recent notes and agents within briefBudget.
func (s *Server) brief() (string, error) {
	var head strings.Builder
	now := time.Now()
	open := s.openState(now)
	head.WriteString(s.answersBrief(now))
	if h, at, ok := supervisor.ReadHandoffOf(s.F.Home, s.Me()); ok {
		if open.ok && open.err == nil {
			h = freshHandoff(h, open.mine, open.waits)
		}
		h = markTimeBound(h, at)
		fmt.Fprintf(&head, "## Handoff (%s)\n%s\n\n", at.Format("2006-01-02 15:04"), h)
	} else {
		head.WriteString("## Handoff\nnone\n\n")
	}
	if w, ok := supervisor.ReadLastWordsOf(s.F.Home, s.Me(), lastSession(s.F.Home, s.Me())); ok {
		head.WriteString(w + "\n\n")
	}
	head.WriteString(s.handoverBrief())
	head.WriteString(s.todoBrief(open, now))
	head.WriteString(s.listBrief())
	head.WriteString(s.burnBrief())
	pins := supervisor.Pins(s.F.Home)
	pinned, topics := splitPins(pins)
	head.WriteString(s.rulesBrief(min(briefRulesMax, briefBudget-briefNotices-briefReserve-briefNotesFloor-head.Len())))
	head.WriteString(pinnedBrief(pinned, topics, briefBudget-briefNotices-briefReserve-briefNotesFloor-head.Len()))
	left := briefBudget - briefNotices - briefNotesFloor - head.Len()
	take := func(full, short string) string {
		if len(full) <= left || len(full) <= len(short) {
			left -= len(full)
			return full
		}
		left -= len(short)
		return short
	}

	reports := take(s.unreadReports(), s.unreadCount())
	ext := extBrief(s)
	left -= len(ext)
	feats := s.featuresBrief()
	left -= len(feats)
	agents, err := s.agentsBrief()
	if err != nil {
		return "", err
	}
	agents = take(agents, "## Agents\nnot shown here: call fleet_status for the table\n")
	rs := s.routesBrief(left)
	left -= len(rs)
	all := make([]string, 0, len(pins))
	for _, p := range pins {
		all = append(all, p.Line) // topic pins stay out of the recent notes too
	}
	notes := s.notesBrief(all, max(left, 0)+briefNotesFloor)

	return head.String() + rs + notes + reports + ext + feats + agents + s.tipBrief(), nil
}

// briefAnswersMax bounds the open page answers section.
const briefAnswersMax = 2 << 10

// answersBrief is the page answers still open (ADR-268), first in the
// brief because each is the user's time already spent; "" when none, and
// for an admiral other than the main one, which page answers never reach.
func (s *Server) answersBrief(now time.Time) string {
	if s.box() != mail.Admiral {
		return ""
	}
	open, err := pages.OpenAnswers(s.F.Home)
	const h = "## Page answers still open (top priority; fleet_note done=page:<page> closes one)\n"
	switch {
	case err != nil:
		return h + "unreadable: " + err.Error() + "\n\n"
	case len(open) == 0:
		return ""
	}
	var b strings.Builder
	b.WriteString(h)
	for i, o := range open {
		l := "- " + o.Brief(now) + "\n"
		if b.Len()+len(l) > briefAnswersMax {
			fmt.Fprintf(&b, "(%d more in answers.json in the fleet home)\n", len(open)-i)
			break
		}
		b.WriteString(l)
	}
	return b.String() + "\n"
}

// burnBrief is the last burn window's figures and report link and the
// morning review link (ADR-235), for the main admiral only; "" before burn
// published anything.
func (s *Server) burnBrief() string {
	if s.box() != mail.Admiral {
		return ""
	}
	p, ok := burn.ReadPublished(s.F.Home)
	if !ok {
		return ""
	}
	l := p.BriefLines()
	if l == "" {
		return ""
	}
	return "## Burn (give the user these links)\n" + l + "\n"
}

// tipBrief is the tip on show as the brief's last line, once per tip
// (ADR-259); "" when there is none to pass on.
func (s *Server) tipBrief() string {
	cfg, _ := prefs.LoadTips() // a broken config file is reported by the poll
	t, ok := tips.ForAdmiral(s.F.Home, cfg, time.Now())
	if !ok {
		return ""
	}
	return tips.AdmiralLine(t) + "\n"
}

// unreadCount is the unread section when the headlines don't fit.
func (s *Server) unreadCount() string {
	return fmt.Sprintf("## Unread reports\n%d unread: call fleet_reports for them.\n\n", len(s.F.Mail().Peek(s.box())))
}

// agentsBrief is one line per agent: name, status and its last report
// state; fleet_status has the full table.
func (s *Server) agentsBrief() (string, error) {
	as, err := s.F.Refresh()
	if err != nil {
		return "", err
	}
	if len(as) == 0 {
		return "## Agents\nno agents\n", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## Agents (%d; fleet_status for the table)\n", len(as))
	for _, a := range as {
		fmt.Fprintf(&b, "%s: %s", a.Name, statusWord(a))
		if r := a.Report; r != nil {
			fmt.Fprintf(&b, ", last report %s", r.State)
			if !r.At.IsZero() {
				fmt.Fprintf(&b, " %s ago", ago(time.Since(r.At)))
			}
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

// routesBrief is fleet_brief's route index: one "- name: hint" line per
// route, else the names alone, else a pointer to fleet_route list.
func (s *Server) routesBrief(room int) string {
	rs, err := routes.Load(s.F.Home)
	if err != nil {
		return "## Routes\n" + err.Error() + "\n\n"
	}
	if len(rs) == 0 {
		return ""
	}
	const h = "## Routes (match the request here before asking where; fleet_spawn route=NAME, fleet_route show NAME)\n"
	if full := h + routes.Index(rs) + "\n"; len(full) <= room {
		return full
	}
	names := make([]string, len(rs))
	for i, r := range rs {
		names[i] = r.Name
	}
	if short := h + strings.Join(names, ", ") + "\n(names only: fleet_route list for the hints)\n\n"; len(short) <= room {
		return short
	}
	return fmt.Sprintf("## Routes\n%d routes: call fleet_route list before asking the user where a request goes.\n\n", len(rs))
}

// notesBrief is the newest unpinned notes that fit in room, at most
// maxBriefNotes, oldest first.
func (s *Server) notesBrief(pinned []string, room int) string {
	notes := unpinned(supervisor.TailNotes(s.F.Home, maxBriefNotes+len(pinned)), pinned)
	if len(notes) > maxBriefNotes {
		notes = notes[len(notes)-maxBriefNotes:]
	}
	if len(notes) == 0 {
		return "## Notes\nnone\n\n"
	}
	const more = "(older notes: fleet_recall QUERY searches them all)\n"
	room -= len("## Notes\n") + len(more) + 1
	n, used := 0, 0
	for i := len(notes) - 1; i >= 0 && used+len(notes[i])+1 <= room; i-- {
		used += len(notes[i]) + 1
		n++
	}
	kept := notes[len(notes)-n:]
	var b strings.Builder
	b.WriteString("## Notes\n")
	if n > 0 {
		b.WriteString(strings.Join(kept, "\n") + "\n")
	}
	b.WriteString(more)
	b.WriteString("\n")
	return b.String()
}

// briefRulesMax bounds the standing user rules section: the whole file is
// often as big as the brief (ADR-188), so the newest rules come first.
const briefRulesMax = 2 << 10

// rulesBrief is the newest standing user rules every worker gets that fit
// in room, whole and in file order, ahead of the pinned notes: a rule added
// with fleet_note rule=true reached every worker and never the admiral
// (ADR-304). The older ones are counted and read with fleet_brief
// file=rules; "" when there are none.
func (s *Server) rulesBrief(room int) string {
	rs, err := rules.List(rules.UserFile(s.F.Home))
	if err != nil || len(rs) == 0 {
		return ""
	}
	const h = "## Standing user rules (every worker gets them; they apply to you too)\n"
	for i, r := range rs {
		rs[i] = "- " + r
	}
	n, _ := newestFit(rs, room-len(h)-90)
	var b strings.Builder
	b.WriteString(h)
	if n < len(rs) {
		fmt.Fprintf(&b, "(%d older rules not shown: read them with fleet_brief file=rules)\n", len(rs)-n)
	}
	for _, r := range rs[len(rs)-n:] {
		b.WriteString(r + "\n")
	}
	b.WriteString("\n")
	return b.String()
}

// newestFit is how many of the last lines fit in room, one newline each,
// and the bytes they take.
func newestFit(lines []string, room int) (n, used int) {
	for n < len(lines) && used+len(lines[len(lines)-1-n])+1 <= room {
		used += len(lines[len(lines)-1-n]) + 1
		n++
	}
	return n, used
}

// pinnedBrief is the newest pinned notes that fit in room, in file order:
// a new rule must not be the first one cut (ADR-188). The cut older ones
// are at the start of fleet_brief file=pinned.
// Topic pins (ADR-241) show with their route; the brief only counts them.
func pinnedBrief(pinned []string, topics string, room int) string {
	if len(pinned) == 0 {
		if topics == "" {
			return ""
		}
		return "## Pinned\n" + topics + "\n"
	}
	size := 0
	for _, p := range pinned {
		size += len(p) + 1
	}
	var warn string
	if size > pinnedWarn {
		warn = fmt.Sprintf("(pinned notes are %.1f KB, crowding the rest of this brief out: retire stale or superseded ones with fleet_note retire=<timestamp>, or pin=true retire=<old> to replace one)\n", float64(size)/1024)
	}
	const h = "## Pinned\n"
	room -= len(h) + len(warn) + len(topics) + 120
	n, used := newestFit(pinned, room)
	var b strings.Builder
	b.WriteString(h)
	if n < len(pinned) {
		fmt.Fprintf(&b, "(%d older pinned notes, %.1f KB, not shown: read them with fleet_brief file=pinned)\n", len(pinned)-n, float64(size-used)/1024)
	}
	for _, p := range pinned[len(pinned)-n:] {
		b.WriteString(p + "\n")
	}
	b.WriteString(topics + warn + "\n")
	return b.String()
}

// splitPins is the global pins' lines and one count line per topic.
func splitPins(ps []supervisor.Pin) (global []string, topics string) {
	n := map[string]int{}
	for _, p := range ps {
		if p.Topic == "" {
			global = append(global, p.Line)
		} else {
			n[p.Topic]++
		}
	}
	var b strings.Builder
	for _, t := range slices.Sorted(maps.Keys(n)) {
		fmt.Fprintf(&b, "%d %s for %s: fleet_route show %s\n", n[t], map[bool]string{true: "pin", false: "pins"}[n[t] == 1], t, t)
	}
	return global, b.String()
}

// listBrief is the admiral's own nested todo list (ADR-283): the one list it
// works from, in order, with the path it edits.
func (s *Server) listBrief() string {
	path := todolist.AdmiralPath(s.F.Home, s.Me())
	l, ok, err := todolist.Read(path)
	h := "## Your todo list (" + path + ")\n"
	switch {
	case err != nil:
		return h + "unreadable: " + err.Error() + "\n\n"
	case !ok || len(l) == 0:
		return h + "none yet: write one before your next action\n\n"
	}
	open, store := s.F.OpenItems(s.Me())
	closed := func(t string) bool {
		ids := todolist.IDs(t)
		return store && len(ids) > 0 && !slices.ContainsFunc(ids, open.Has)
	}
	newest := func(t string) int64 {
		var n int64
		for _, id := range todolist.IDs(t) {
			n = max(n, open[id].Unix())
		}
		return n
	}
	recent, more, hidden := l.Recent(listBriefMax, newest, closed)
	var b strings.Builder
	b.WriteString(h + l.Summary() + "\n")
	if hidden > 0 {
		fmt.Fprintf(&b, "(%d open lines name only closed tasks, not shown: `fleet prune` lists them)\n", hidden)
	}
	b.WriteString("Newest first:\n" + strings.Join(recent.Lines(0), "\n") + "\n")
	if more > 0 {
		fmt.Fprintf(&b, "… %d more in the file\n", more)
	}
	return b.String() + "\n"
}

// listBriefMax is how many open todo lines the brief shows (ADR-344 b).
const listBriefMax = 25
