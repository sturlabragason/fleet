package mcp

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/todo"
)

// The admiral's promises, open asks and the user's requests in flight are
// items in the todo store when the build has one (ADR-164), so a fresh admiral
// finds them in fleet_brief whatever the handoff says.

// briefTodoMax bounds the brief's open-items section.
const briefTodoMax = 2 << 10

// noteTask adds the admiral task a fleet_note asks for (open=, or text
// starting "promise:", "ask:" or "request:") and says so; "" for a plain note.
func (s *Server) noteTask(a args) string {
	kind, text := todo.Kind(a.Text)
	if a.Open != "" {
		kind = a.Open
		if k, rest := todo.Kind(a.Text); k != "" {
			text = rest
		}
	}
	if kind == "" {
		return ""
	}
	if a.Close != "" {
		if _, _, err := todo.ParseClose(a.Close); err != nil {
			return "; not added to the todo store: " + err.Error()
		}
	}
	it, ok, err := s.F.AddItem(s.Me(), kind, text, a.Agent, a.Ctx, a.Close)
	switch {
	case err != nil:
		return "; not added to the todo store: " + err.Error()
	case !ok && a.Open == "":
		return "" // a plain note that happens to start "ask:"; nothing changes without a store
	case !ok:
		return "; no todo store in this build, so it is in the notes only"
	}
	if kind == todo.Ask {
		s.openDeck()
	}
	return fmt.Sprintf("; open task [%s] (fleet_note done=%s closes it)", it.ID(), it.ID())
}

// noteDone is fleet_note done=<id>, or done=page:<page> for an open page
// answer (ADR-268).
// With answer=, the user's answer goes on the task first, so it keeps the
// question, the answer and who gave it (ADR-308 c).
func (s *Server) noteDone(a args) (string, error) {
	text := a.Text
	if ans := strings.TrimSpace(a.Answer); ans != "" {
		if err := s.F.NoteItem(a.Done, "answer from the user (via "+s.Me()+"): "+ans); err != nil {
			return "", err
		}
		text = strings.TrimSpace(text + " -- answer: " + ans)
	}
	return s.F.CloseItem(s.Me(), a.Agent, a.Done, text)
}

// chatAsks is the handoff's "Answered in chat?" section (ADR-308 d): the
// open asks, after their close conditions are checked, that the user typed
// to this admiral after; "" when there are none.
func (s *Server) chatAsks() string {
	mine, _, ok, err := s.todos()
	if !ok || err != nil {
		return ""
	}
	ls := s.F.AnsweredInChat(s.Me(), mine)
	if len(ls) == 0 {
		return ""
	}
	return "\n\nAnswered in chat? close or keep (fleet_note done=<id> answer=…):\n- " + strings.Join(ls, "\n- ")
}

// handoffTasks records fleet_handoff's open_items ("ask: …", "promise: …",
// "request: …"; no prefix is a request) and returns the lines the handoff
// gets, so the list is in the handoff too. It is idempotent (ADR-188): a
// line that starts with an open item's "[id]", as the brief shows it, keeps
// that item; one whose id is no longer open is not filed again; and AddItem
// returns an open item that says the same instead of a duplicate.
func (s *Server) handoffTasks(items []string) string {
	var open []todo.Item
	checked, err := fleet.TodoDo(func(c context.Context, st todo.Store) error {
		var err error
		open, err = st.Admiral(c, s.Me())
		return err
	})
	checked = checked && err == nil
	var b strings.Builder
	for _, raw := range items {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if id, ok := itemRef(raw); ok || refWithKind(raw, &id) {
			if !checked {
				fmt.Fprintf(&b, "\n- %s (not checked: the todo store is unavailable)", raw)
				continue
			}
			if i := slices.IndexFunc(open, func(it todo.Item) bool { return strings.HasPrefix(it.UUID, id) }); i >= 0 {
				b.WriteString("\n- " + open[i].Line())
			} else {
				fmt.Fprintf(&b, "\n- %s (not open any more: not filed again)", raw)
			}
			continue
		}
		kind, text := todo.Kind(raw)
		if kind == "" {
			kind = todo.Request
		}
		it, ok, err := s.F.AddItem(s.Me(), kind, text, "", "")
		switch {
		case err != nil:
			// The handoff must still be written: the item goes in it as text.
			fmt.Fprintf(&b, "\n- %s: %s (not stored: %v)", kind, text, err)
		case ok:
			b.WriteString("\n- " + it.Line())
		default:
			b.WriteString("\n- " + kind + ": " + text)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n\nOpen items:" + b.String()
}

// itemRe is a line that starts "[id]", as Item.Line writes it; a tag such
// as "[ADR-12]" or "[blocked]" is not an id.
var itemRe = regexp.MustCompile(`^\[([0-9a-f]{4,})\]`)

// refWithKind sets id to the item a "kind: [id] …" line names (ADR-339): an
// admiral that writes the kind before an item's id keeps that item, its
// filing time and close condition, instead of filing a copy.
func refWithKind(line string, id *string) bool {
	kind, text := todo.Kind(line)
	if kind == "" {
		return false
	}
	ref, ok := itemRef(text)
	if ok {
		*id = ref
	}
	return ok
}

// itemRef is the id a line starts with.
func itemRef(line string) (string, bool) {
	m := itemRe.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// briefFresh is how old an item may be and still be listed ahead of the
// older ones in the brief.
const briefFresh = 72 * time.Hour

// briefNow is how far back an item still counts as filed in the current
// session when it is from yesterday's calendar day (ADR-322): an
// evening session's items stay current past midnight.
const briefNow = 12 * time.Hour

// tier is how current an item is (ADR-322): 0 when it was filed today or
// in the last briefNow, or is tied to a live agent (live); 1 within
// briefFresh; 2 older.
func tier(it todo.Item, live map[string]bool, now time.Time) int {
	y1, m1, d1 := it.Entry.Local().Date()
	y2, m2, d2 := now.Local().Date()
	switch age := now.Sub(it.Entry); {
	case live[it.UUID], age < briefNow, y1 == y2 && m1 == m2 && d1 == d2:
		return 0
	case age <= briefFresh:
		return 1
	}
	return 2
}

// briefItemRunes cuts an item's text in the brief; file=todo has it whole.
const briefItemRunes = 120

// kindRank orders the brief's open items: what waits on the user first.
var kindRank = map[string]int{todo.Ask: 0, todo.Promise: 1, todo.Request: 2, todo.Followup: 3}

// rankItems is the admiral's items for the brief (ADR-188): one per text
// (todo.Same; the duplicates' ids are returned for closing), the user's
// items before followups, then by tier (current or tied to a live agent,
// the last briefFresh, older), then asks, promises and requests, newest
// first.
func rankItems(its []todo.Item, live map[string]bool, now time.Time) (out []todo.Item, dups map[string][]string) {
	its = slices.Clone(its)
	slices.SortStableFunc(its, func(a, b todo.Item) int { return b.Entry.Compare(a.Entry) })
	dups = map[string][]string{}
	for _, it := range its {
		if i := slices.IndexFunc(out, func(o todo.Item) bool { return todo.Same(o, it) }); i >= 0 {
			dups[out[i].UUID] = append(dups[out[i].UUID], it.ID())
			continue
		}
		out = append(out, it)
	}
	key := func(it todo.Item) (int, int, int) {
		f := 0
		if it.Kind == todo.Followup {
			f = 1
		}
		return f, tier(it, live, now), kindRank[it.Kind]
	}
	slices.SortStableFunc(out, func(a, b todo.Item) int {
		af, ao, ak := key(a)
		bf, bo, bk := key(b)
		return cmp.Or(cmp.Compare(af, bf), cmp.Compare(ao, bo), cmp.Compare(ak, bk))
	})
	return out, dups
}

// itemLines is rankItems' items, one line each, with their duplicates' ids;
// short drops the sessions and cuts the text, so the brief lists more.
func itemLines(ranked []todo.Item, dups map[string][]string, short bool) []string {
	out := make([]string, len(ranked))
	for i, it := range ranked {
		if short {
			it.Sessions = nil
			if r := []rune(it.Description); len(r) > briefItemRunes {
				it.Description = string(r[:briefItemRunes-1]) + "…"
			}
		}
		out[i] = it.Line()
		if d := dups[it.UUID]; len(d) > 0 {
			out[i] += " (also open as " + strings.Join(d, ", ") + ": close those)"
		}
	}
	return out
}

// openState is the admiral's open items, its agents' queue lengths, which
// items wait on an in-flight agent (ADR-290) and which are tied to a live
// one (ADR-322), read once per brief.
type openState struct {
	mine   []todo.Item
	queues map[string]int
	waits  map[string]string
	live   map[string]bool
	ok     bool
	err    error
}

func (s *Server) openState(now time.Time) openState {
	var o openState
	o.mine, o.queues, o.ok, o.err = s.todos()
	if o.ok && o.err == nil {
		agents := s.F.Store.Load().Agents
		o.waits = waitsOn(o.mine, agents, now)
		o.live = liveOn(o.mine, agents, o.waits)
	}
	return o
}

// todoBrief is fleet_brief's open items (openItemsBrief), then the queues
// of the admiral's agents; "" without a store.
func (s *Server) todoBrief(o openState, now time.Time) string {
	switch {
	case o.err != nil:
		return "## Needs the user now\nunreadable: " + o.err.Error() + "\n\n"
	case !o.ok:
		return ""
	}
	var b strings.Builder
	b.WriteString(openItemsBrief(o.mine, o.waits, o.live, now))
	b.WriteString(s.staleAsks(now))
	var qs []string
	for name, n := range o.queues {
		if s.F.OwnerOf(name) == s.Me() {
			qs = append(qs, fmt.Sprintf("%s %d", name, n))
		}
	}
	if len(qs) > 0 {
		slices.Sort(qs)
		b.WriteString("agent queues (fleet_info NAME lists one): " + strings.Join(qs, ", ") + "\n")
	}
	return b.String() + "\n"
}

// staleWindow is how long the brief asks "still true?" about an ask the
// stale sweep archived (ADR-308 f, ADR-266).
const staleWindow = 24 * time.Hour

// staleAsks is the brief's "still true?" line: the admiral's asks archived
// as stale in the last staleWindow, which a restore opens again; then its
// asks and promises archived as out of date (ADR-339) in that window, each
// with the evidence, so a fresh admiral does not relay them from a
// handoff; "" for none.
func (s *Server) staleAsks(now time.Time) string {
	recs, err := todo.ArchivedItems(s.F.ArchiveFile())
	if err != nil {
		return ""
	}
	var ls, out []string
	for _, r := range recs {
		if r.Item.Admiral != s.Me() || now.Sub(r.At) >= staleWindow {
			continue
		}
		switch {
		case r.Item.Kind == todo.Ask && strings.HasPrefix(r.Reason, "stale"):
			ls = append(ls, r.Item.Line())
		case strings.HasPrefix(r.Reason, "expired:") || strings.HasPrefix(r.Reason, "said done:"):
			out = append(out, r.Item.Line()+" -- "+r.Reason)
		}
	}
	var b strings.Builder
	if len(ls) > 0 {
		b.WriteString("## Still true? (asks archived after 3 days open; fleet_note restore=<id> opens one again)\n- " + strings.Join(ls, "\n- ") + "\n")
	}
	if len(out) > 0 {
		b.WriteString("## Out of date: do not relay (the user's messages since invalidate them; fleet_note restore=<id> if wrong)\n- " + strings.Join(out, "\n- ") + "\n")
	}
	return b.String()
}

// openItemsBrief is the admiral's pending items ranked (rankItems) in
// three groups (ADR-290): asks no in-flight agent is working on, which are
// what the user can act on now; items waiting on an agent, with its name;
// and the admiral's other promises, requests and followups. The groups
// share briefTodoMax: current items (tier 0, not followups) of every group
// get it before older ones (ADR-322), so days-old asks cannot crowd out
// today's; the cut ones are counted by kind.
func openItemsBrief(mine []todo.Item, waits map[string]string, live map[string]bool, now time.Time) string {
	ranked, dups := rankItems(mine, live, now)
	lines := itemLines(ranked, dups, true)
	groups := [3]struct {
		head  string
		items []int
	}{
		{head: "## Needs the user now (asks nothing in flight is working on; fleet_note done=<id> closes one)\n"},
		{head: "## Waiting on an agent (not on the user: relay or ask when it reports)\n"},
		{head: "## Your other open items\n"},
	}
	for i, it := range ranked {
		switch {
		case waits[it.UUID] != "":
			lines[i] += " <- " + waits[it.UUID]
			groups[1].items = append(groups[1].items, i)
		case it.Kind == todo.Ask:
			groups[0].items = append(groups[0].items, i)
		default:
			groups[2].items = append(groups[2].items, i)
		}
	}
	budget := briefTodoMax - 160
	for _, grp := range groups {
		budget -= len(grp.head)
	}
	shown := map[int]bool{}
	full := false
	for pass := range 2 {
		for _, grp := range groups {
			for _, i := range grp.items {
				current := ranked[i].Kind != todo.Followup && tier(ranked[i], live, now) == 0
				if full || current != (pass == 0) {
					continue
				}
				if budget -= len(lines[i]) + 1; budget < 0 {
					full = true
					continue
				}
				shown[i] = true
			}
		}
	}
	var b strings.Builder
	var cut []todo.Item
	for g, grp := range groups {
		if g == 0 || slices.ContainsFunc(grp.items, func(i int) bool { return shown[i] }) {
			b.WriteString(grp.head)
		}
		if len(grp.items) == 0 && g == 0 {
			b.WriteString("none\n")
		}
		for _, i := range grp.items {
			if !shown[i] {
				cut = append(cut, ranked[i])
				continue
			}
			b.WriteString(lines[i] + "\n")
		}
	}
	if len(cut) > 0 {
		b.WriteString(cutLine(cut, len(mine)-len(ranked)))
	}
	return b.String()
}

// cutLine counts the items the brief cut, by kind, and names where the full
// list is.
func cutLine(cut []todo.Item, dups int) string {
	n := map[string]int{}
	for _, it := range cut {
		n[it.Kind]++
	}
	var parts []string
	for _, k := range []string{todo.Ask, todo.Promise, todo.Request, todo.Followup} {
		if n[k] > 0 {
			parts = append(parts, fmt.Sprintf("%d %ss", n[k], k))
		}
	}
	l := fmt.Sprintf("(%d more not shown: %s", len(cut), strings.Join(parts, ", "))
	if dups > 0 {
		l += fmt.Sprintf("; %d duplicates folded", dups)
	}
	return l + "; fleet_brief file=todo lists every one)\n"
}

// noteRestore is fleet_note restore=<id>: an archived item open again.
func (s *Server) noteRestore(a args) (string, error) {
	it, err := s.F.RestoreItem(s.Me(), a.Restore)
	if err != nil {
		return "", err
	}
	return "restored as open task [" + it.ID() + "] " + it.Description, nil
}

// archivedLines is fleet_brief file=archived.
func (s *Server) archivedLines() []string {
	ls, err := s.F.ArchivedLines(s.Me())
	if err != nil {
		return []string{"archive unreadable: " + err.Error()}
	}
	return ls
}

// todos is the admiral's pending items, after the archive sweep (ADR-241),
// and every agent's queue length.
func (s *Server) todos() (mine []todo.Item, queues map[string]int, ok bool, err error) {
	ok, err = fleet.TodoDo(func(c context.Context, st todo.Store) error {
		var err error
		if mine, err = st.Admiral(c, s.Me()); err != nil {
			return err
		}
		mine = s.F.TidyItems(c, st, s.Me(), mine)
		queues, err = st.Queues(c)
		return err
	})
	return mine, queues, ok, err
}

// todoLines is fleet_brief file=todo: every pending item of the admiral,
// ranked as the brief ranks them, duplicates folded.
func (s *Server) todoLines() []string {
	mine, _, ok, err := s.todos()
	switch {
	case err != nil:
		return []string{"todo store unreadable: " + err.Error()}
	case !ok:
		return []string{"no todo store in this build"}
	}
	now := time.Now()
	agents := s.F.Store.Load().Agents
	waits := waitsOn(mine, agents, now)
	ranked, dups := rankItems(mine, liveOn(mine, agents, waits), now)
	lines := itemLines(ranked, dups, false)
	for i, it := range ranked {
		if w := waits[it.UUID]; w != "" {
			lines[i] += " <- " + w
		}
	}
	tag, tagged := s.tagged(mine)
	if len(tagged) > 0 {
		lines = append(lines, fmt.Sprintf("+%s tasks (%d, the user's burn queue):", tag, len(tagged)))
		for _, it := range tagged {
			lines = append(lines, "  "+it.Line())
		}
	}
	return lines
}

// tagged is the user's pending tasks with the burn tag that are not among
// mine, so fleet_brief file=todo and fleet_query select=todos count them
// too; nil when the store can't say.
func (s *Server) tagged(mine []todo.Item) (string, []todo.Item) {
	tag := s.F.Prefs.Burn().Tag
	var all []todo.Item
	if _, err := fleet.TodoDo(func(c context.Context, st todo.Store) error {
		var err error
		all, err = st.Tagged(c, tag)
		return err
	}); err != nil {
		return tag, nil
	}
	out := slices.DeleteFunc(all, func(it todo.Item) bool {
		return slices.ContainsFunc(mine, func(m todo.Item) bool { return m.UUID == it.UUID })
	})
	for i := range out {
		if out[i].Kind == "" {
			out[i].Kind = "+" + tag
		}
	}
	return tag, out
}
