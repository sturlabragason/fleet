package threads

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/timew"
)

// minMessages: a session outside fleet shorter than this is a probe.
const minMessages = 4

// fleetPrompts are fleet's own first prompts; as a title they say nothing.
var fleetPrompts = []string{"# Fleet worker playbook", "You are taking over as fleet admiral", "# Fleet leader playbook", "[fleet] "}

// syntheticHeads start the reports fleet files for an agent (idle without
// a report, a recycle nudge); they do not replace the agent's own last
// report.
var syntheticHeads = []string{"no report:", "recycle:", "stuck:", "resurface:", "crashed ("}

func synthetic(head string) bool {
	head = strings.TrimSpace(head)
	for _, p := range syntheticHeads {
		if strings.HasPrefix(head, p) {
			return true
		}
	}
	return false
}

// derive turns the gathered records and the stored state into threads and
// ideas. It is pure: everything it reads is an argument.
func derive(in inputs, st *stored, cfg Config, now time.Time) View {
	cfg = cfg.withDefaults()
	if st == nil {
		st = &stored{}
	}
	d := newDeriver(in, cfg, now)
	d.addAgents()
	d.addReports()
	d.addNotes()
	d.addFleetSessions()
	d.addBranches()
	d.fillIn()
	d.addOutsideSessions()
	d.dropOneOffs(st)
	d.addStoredPaused(st)
	return d.view(st)
}

// deriver holds derive's working state while it adds one source at a time.
type deriver struct {
	in      inputs
	cfg     Config
	now     time.Time
	since   time.Time
	ts      map[string]*Thread
	nexts   map[string]nextLine
	agents  map[string]*agentRec      // newest record per agent name
	sessDir map[string]recall.Session // a dir for agents only their sessions name
	canon   func(string) string
}

func newDeriver(in inputs, cfg Config, now time.Time) *deriver {
	in.Sessions = foldSubagents(in.Sessions)
	d := &deriver{
		in: in, cfg: cfg, now: now,
		since:   now.Add(-time.Duration(cfg.Days) * 24 * time.Hour),
		ts:      map[string]*Thread{},
		nexts:   map[string]nextLine{},
		agents:  newestAgents(in.Agents),
		sessDir: newestSessions(in.Sessions),
	}
	d.canon = aliases(in, d.agents)
	return d
}

func (d *deriver) get(id string) *Thread {
	t := d.ts[id]
	if t == nil {
		t = &Thread{ID: id}
		d.ts[id] = t
	}
	return t
}

// newestAgents keeps one record per name: a live one over a closed one,
// else the newest.
func newestAgents(as []agentRec) map[string]*agentRec {
	agents := map[string]*agentRec{}
	for i := range as {
		a := &as[i]
		if cur := agents[a.Name]; cur == nil || a.Live && !cur.Live || a.Live == cur.Live && a.At.After(cur.At) {
			agents[a.Name] = a
		}
	}
	return agents
}

// newestSessions is each fleet agent's newest session.
func newestSessions(ss []recall.Session) map[string]recall.Session {
	by := map[string]recall.Session{}
	for _, s := range ss {
		if s.Agent != "" && s.At.After(by[s.Agent].At) {
			by[s.Agent] = s
		}
	}
	return by
}

// byBorn lists agents first spawned first, so a merged thread's fields
// never hang on map order.
func byBorn(agents map[string]*agentRec) []*agentRec {
	as := make([]*agentRec, 0, len(agents))
	for _, a := range agents {
		as = append(as, a)
	}
	sort.SliceStable(as, func(i, j int) bool {
		ci, cj := born(as[i]), born(as[j])
		if !ci.Equal(cj) {
			return ci.Before(cj)
		}
		return as[i].Name < as[j].Name
	})
	return as
}

// addAgents: live agents are threads whatever their age; records only in
// the window.
func (d *deriver) addAgents() {
	for _, a := range byBorn(d.agents) {
		if !a.Live && a.At.Before(d.since) {
			continue
		}
		t := d.get(d.canon(a.Name))
		addAgent(t, a.Name)
		takeLive(t, a)
		d.agentEvidence(t, a)
		ownFields(t, a)
	}
}

// takeLive: the thread's own agent wins Live, else the first working one,
// else the first live one.
func takeLive(t *Thread, a *agentRec) {
	if a.Live && (t.Live == "" || a.Name == t.ID || t.Parked && !a.Parked && t.Live != t.ID) {
		t.Live, t.Parked = a.Name, a.Parked
	}
}

func (d *deriver) agentEvidence(t *Thread, a *agentRec) {
	switch {
	case !a.Live:
		t.add(Evidence{Kind: "agent", Ref: a.Name, At: a.At, Text: "closed"})
	case a.Parked:
		t.add(Evidence{Kind: "parked", Ref: a.Name, At: a.At})
	default:
		t.add(Evidence{Kind: "agent", Ref: a.Name, At: a.At, Text: a.Status})
	}
	if !a.Created.IsZero() && a.Created.After(d.since) {
		t.add(Evidence{Kind: "agent", Ref: a.Name, At: a.Created, Text: "started"})
	}
}

// ownFields: the thread's own agent's fields win over a worker's.
func ownFields(t *Thread, a *agentRec) {
	own := a.Name == t.ID
	if a.Dir != "" && (t.Dir == "" || own) {
		t.Dir = a.Dir
	}
	if a.Branch != "" && (t.Branch == "" || own) {
		t.Branch = a.Branch
	}
	if g := taskTitle(a.Goal); g != "" && (t.Title == "" || own) {
		t.Title = g
	}
}

// addReports, oldest first: the last one wins Stopped.
func (d *deriver) addReports() {
	for _, m := range d.in.Reports {
		if m.T.Before(d.since) || notAgent(m.From) {
			continue
		}
		d.addReport(m)
	}
}

func (d *deriver) addReport(m recall.Msg) {
	r := parseReport(m)
	t := d.get(d.canon(m.From))
	addAgent(t, m.From)
	t.Links = addLinks(t.Links, m.Text)
	t.add(Evidence{Kind: "report", Ref: m.ID, At: m.T, Text: r.State + ": " + r.Head})
	// A squad worker's report is evidence on its lead's thread; the
	// lead's own reports say where the thread stopped.
	if d.in.Leads[m.From] != "" && t.ID != id(m.From) {
		return
	}
	if synthetic(r.Head) && t.last.At.After(time.Time{}) {
		return // fleet's own nudge after a real report says nothing new
	}
	t.Stopped = r.Head
	t.last = r
	if r.Next != "" {
		d.nexts[t.ID] = nextLine{r.Next, m.T}
	}
}

func (d *deriver) addNotes() {
	for _, n := range d.in.Notes {
		if n.At.Before(d.since) || n.Who == "" {
			continue
		}
		if t := d.ts[d.canon(n.Who)]; t != nil {
			t.add(Evidence{Kind: "note", Ref: n.Who, At: n.At, Text: oneLine(n.Text, 160)})
		}
	}
}

// addFleetSessions: sessions of fleet agents touch their thread.
func (d *deriver) addFleetSessions() {
	for _, s := range d.in.Sessions {
		if s.Agent == "" || s.At.Before(d.since) {
			continue
		}
		if t := d.ts[d.canon(s.Agent)]; t != nil {
			t.add(Evidence{Kind: "session", Ref: sessionID(s.Path), At: s.At})
			if t.Dir == "" {
				t.Dir = s.Dir
			}
		}
	}
}

// addBranches: unmerged branches join their agent's thread, else a thread
// of their own.
func (d *deriver) addBranches() {
	for _, b := range d.in.Branches {
		if b.Ahead > 0 {
			d.addUnpushed(b)
			continue
		}
		t := d.branchThread(b)
		if t == nil {
			continue
		}
		t.add(Evidence{Kind: "branch", Ref: filepath.Base(b.Repo) + ":" + b.Branch, At: b.At})
		if t.Branch == "" || t.Branch == b.Branch {
			t.Branch = b.Branch
			t.repo = b.Repo
		}
		t.unmerged = true
		if t.Dir == "" {
			t.Dir = b.Repo
		}
	}
}

// addUnpushed: commits on a repo's main checkout that are not pushed are
// open work of their own, whoever made them.
func (d *deriver) addUnpushed(b branchRec) {
	t := d.get("unpushed-" + word(filepath.Base(b.Repo)))
	t.Title = fmt.Sprintf("%s: %d commit(s) on %s not pushed", filepath.Base(b.Repo), b.Ahead, b.Branch)
	t.add(Evidence{Kind: "branch", Ref: filepath.Base(b.Repo) + ":" + b.Branch, At: b.At})
	t.Dir, t.repo, t.unmerged = b.Repo, b.Repo, true
	d.nexts[t.ID] = nextLine{"push " + b.Branch, b.At}
}

// branchThread is the thread b belongs to; nil for a stray branch older
// than the window.
func (d *deriver) branchThread(b branchRec) *Thread {
	name := strings.TrimPrefix(b.Branch, "fleet/")
	if t := d.ts[d.canon(name)]; t != nil {
		return t
	}
	// An agent on a branch named for another (a reused worktree).
	for _, o := range d.ts {
		if o.Branch == b.Branch {
			return o
		}
	}
	if b.At.Before(d.since) {
		return nil
	}
	t := d.get(d.canon(name))
	t.Title = name
	return t
}

// fillIn completes the fleet threads: own agent first, a dir and repo
// from its agent, the latest report's headline as the title when the task
// gave none, the id as a last resort.
func (d *deriver) fillIn() {
	for _, t := range d.ts {
		ownFirst(t)
		if t.Dir == "" {
			if s, ok := d.sessDir[firstAgent(t)]; ok {
				t.Dir = s.Dir
			}
		}
		if a := d.agents[firstAgent(t)]; a != nil && t.repo == "" {
			t.repo = a.Repo
		}
		if t.Title == "" && !synthetic(t.last.Head) {
			t.Title = t.last.Head
		}
		if t.Title == "" {
			t.Title = t.ID
		}
	}
}

// addOutsideSessions: sessions outside fleet group by repo and title words.
func (d *deriver) addOutsideSessions() {
	for _, s := range d.in.Sessions {
		if !d.outsideThread(s) {
			continue
		}
		k := titleKey(s.Title)
		if k == "" {
			continue
		}
		t := d.get(word("s-" + recall.Area(s.Dir) + "-" + k))
		t.add(Evidence{Kind: "session", Ref: sessionID(s.Path), At: s.At, Text: oneLine(s.Title, 160)})
		if s.At.After(t.sessAt) {
			t.sessAt, t.Session, t.Dir, t.Title = s.At, sessionID(s.Path), s.Dir, oneLine(s.Title, 100)
		}
		t.outside = true
	}
}

// outsideThread: s is a user's own session in the window worth a thread,
// not fleet's, a probe, a temp dir or fleet home.
func (d *deriver) outsideThread(s recall.Session) bool {
	title := strings.TrimSpace(s.Title)
	switch {
	case s.Agent != "" || s.At.Before(d.since) || s.Messages < minMessages:
		return false
	case isFleetPrompt(s.Title) || strings.HasPrefix(title, "<") || title == "":
		return false
	case inTemp(s.Dir) || d.in.Home != "" && under(s.Dir, d.in.Home):
		return false
	}
	return true
}

// dropOneOffs: a one-off chat outside fleet that went quiet is not a
// thread; one that recurs, is recent, or the user parked is.
func (d *deriver) dropOneOffs(st *stored) {
	for k, t := range d.ts {
		if t.outside && len(t.Evidence) == 1 && d.now.Sub(t.sessAt) > d.cfg.QuietAfter && st.Threads[k] == nil {
			delete(d.ts, k)
		}
	}
}

// addStoredPaused: stored threads nothing derived any more still show
// when paused or parked, so they can be found and resumed.
func (d *deriver) addStoredPaused(st *stored) {
	for idx, r := range st.Threads {
		if d.ts[idx] == nil && r.State.Resting() {
			t := d.get(idx)
			t.Title, t.Area = r.Title, r.Area
			t.add(Evidence{Kind: "note", Ref: string(r.State), At: r.At})
		}
	}
}

func (d *deriver) view(st *stored) View {
	v := View{Now: d.now, Focus: st.Focus, Notes: d.in.Problems}
	var finished []report
	for _, t := range d.ts {
		if len(t.Evidence) == 0 {
			continue
		}
		if r, ok := d.finish(t, st); ok {
			finished = append(finished, r)
		}
		v.Threads = append(v.Threads, *t)
	}
	sortThreads(v.Threads)
	v.count()
	v.Ideas = ideas(st.Ideas, finished, d.cfg, d.now)
	return v
}

// finish settles t's state and the fields that hang on it. A thread let
// go or closed returns its last next: as an idea.
func (d *deriver) finish(t *Thread, st *stored) (idea report, ok bool) {
	if t.Area == "" {
		t.Area = area(t)
	}
	if n, found := d.nexts[t.ID]; found {
		t.Next = n.Text
	}
	if !synthetic(t.last.Head) {
		t.LastState = t.last.State
	}
	r := st.Threads[t.ID]
	state(t, r, d.cfg, d.now, d.in.Scanned)
	if r != nil && r.State != LetGo {
		t.stored, t.mark = r.State, r.At
		// A resurface (State "") carries its next step and why.
		if r.State == "" && t.State.Open() {
			t.Reason = r.Reason
			if n, found := d.nexts[t.ID]; r.Next != "" && (!found || r.At.After(n.At)) {
				t.Next = r.Next
			}
		}
	}
	if t.State == LetGo || t.State == Done {
		if t.last.Next != "" {
			idea, ok = report{From: firstAgent(t), Area: t.Area, At: t.last.At, Next: t.last.Next, ID: t.last.ID}, true
		}
		t.Next = ""
	}
	t.Ctx = d.cfg.ctxFor(t.Dir)
	if r != nil && r.Ctx != "" {
		t.Ctx = r.Ctx
	}
	t.Tasks = tasksOf(t, st.Tasks)
	if t.State.Open() && t.Next == "" && len(t.Tasks) > 0 {
		t.Next = t.Tasks[0].Text
	}
	t.Resume = resume(t, d.agents, d.sessDir)
	if d.in.Timew != nil {
		t.Today = timew.Spent(d.in.Timew, timew.Midnight(d.now), d.now, t.ID, t.Title)
	}
	if r != nil {
		t.UUID = r.UUID
	}
	sort.SliceStable(t.Evidence, func(i, j int) bool { return t.Evidence[i].At.After(t.Evidence[j].At) })
	return idea, ok
}

// tasksOf are the tasks linked to t and those queued for its agent, in
// the store's order (most urgent first).
func tasksOf(t *Thread, all []Task) []Task {
	var out []Task
	for _, k := range all {
		if k.For == t.ID || k.For == "" && k.Queue != "" && (k.Queue == t.Live || k.Queue == firstAgent(t)) {
			out = append(out, k)
		}
	}
	return out
}

// sortThreads: open first, then most recently touched, then by id.
func sortThreads(ts []Thread) {
	sort.SliceStable(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if a.State.Open() != b.State.Open() {
			return a.State.Open()
		}
		if !a.Touched.Equal(b.Touched) {
			return a.Touched.After(b.Touched)
		}
		return a.ID < b.ID
	})
}

type nextLine struct {
	Text string
	At   time.Time
}

// state applies the rules (docs/design/threads-peer-deliver.md "Threads"): let go and paused
// from the store or a parked agent; done when the branch is merged (or
// there is none) and the last report is done, with no next: or with its
// agent gone; active while a live agent works on it, or within QuietAfter
// while one sits idle without a done report or for a session outside
// fleet; else quiet: a closed agent's thread is never active.
func state(t *Thread, r *record, cfg Config, now time.Time, scanned map[string]bool) {
	t.Working = t.Live != "" && working(t)
	if storedState(t, r) {
		return
	}
	switch {
	case t.Parked:
		t.State = Paused
		if t.Next == "" {
			t.Next = "parked; fleet wake " + t.Live + " resumes it"
		}
	case done(t, scanned):
		t.State = Done
	case t.Working,
		(t.Live != "" && t.last.State != "done" || t.outside) && now.Sub(t.Touched) < cfg.QuietAfter:
		t.State = Active
	default:
		t.State = Quiet
	}
}

// storedState applies a let go, a pause or a park from the store; a pause
// or park lasts until the thread is touched after it, so new activity
// resurfaces it by itself.
func storedState(t *Thread, r *record) bool {
	switch {
	case r == nil:
		return false
	case r.State == LetGo:
		t.State, t.Reason = LetGo, r.Reason
	case r.State.Resting() && !t.Touched.After(r.At.Add(time.Minute)):
		t.State, t.since, t.Reason = r.State, r.At, r.Reason
		if r.Next != "" {
			t.Next = r.Next
		}
	default:
		return false
	}
	return true
}

// done: the last report is done, the branch is merged (or there is none,
// or its repo is unknown) and nobody works on it. A done with a next:
// from an agent that is gone is a follow-up, not open work: the thread is
// done and derive moves the next: to the ideas.
func done(t *Thread, scanned map[string]bool) bool {
	merged := !t.unmerged && (t.Branch == "" || t.repo == "" || scanned[t.repo])
	if t.last.State != "done" || !merged || t.outside {
		return false
	}
	if t.last.Next != "" {
		return t.Live == ""
	}
	return t.Live == "" || !working(t)
}

// working: the live agent is not idle (it works, waits or asks).
func working(t *Thread) bool {
	for _, e := range t.Evidence {
		if e.Kind == "agent" && e.Ref == t.Live && e.Text != "" && e.Text != "closed" && e.Text != "started" {
			return e.Text != "idle" && e.Text != "parked" && e.Text != "lost" && e.Text != "gone"
		}
	}
	return false
}

// resume is the one command that picks the thread up again.
func resume(t *Thread, agents map[string]*agentRec, sess map[string]recall.Session) string {
	if t.State == Done || t.State == LetGo {
		return ""
	}
	if t.outside {
		if t.Session != "" {
			return "fleet adopt " + t.Session
		}
		return ""
	}
	name := firstAgent(t)
	if t.Live != "" {
		if t.Parked {
			return "fleet wake " + t.Live
		}
		return ""
	}
	a := agents[name]
	if a != nil && a.SessionID != "" {
		return "fleet adopt --name " + name + " " + a.SessionID
	}
	if s, ok := sess[name]; ok && s.Path != "" {
		return "fleet adopt --name " + name + " " + sessionID(s.Path)
	}
	if a != nil && a.Profile != "" && t.Dir != "" {
		return "fleet spawn " + name + " " + a.Profile + " " + t.Dir
	}
	return ""
}

func (t *Thread) add(e Evidence) {
	if e.At.IsZero() {
		return
	}
	t.Evidence = append(t.Evidence, e)
	if e.At.After(t.Touched) {
		t.Touched = e.At
	}
	if t.Started.IsZero() || e.At.Before(t.Started) {
		t.Started = e.At
	}
}

func addAgent(t *Thread, name string) {
	if slices.Contains(t.Agents, name) {
		return
	}
	t.Agents = append([]string{name}, t.Agents...)
}

// ownFirst puts the agent the thread is named for first in Agents, so
// resume and the cards use it rather than a worker or a successor.
func ownFirst(t *Thread) {
	for i, a := range t.Agents {
		if id(a) == t.ID && i > 0 {
			t.Agents = append(append([]string{a}, t.Agents[:i]...), t.Agents[i+1:]...)
			return
		}
	}
}

// notAgent: reports fleet files itself, and the admirals' own, are no
// agent's thread. An agent may be named admiral-x; an admiral is admiral
// or admiral.<name> (supervisor is its old name).
func notAgent(from string) bool {
	return from == "" || from == "fleet" || from == "user" || from == "admiral" || from == "supervisor" || strings.HasPrefix(from, "admiral.")
}

// aliases maps an agent name to the id of the thread it joins (proposal
// §4.1: a spawn is a thread or joins one): a later agent on the same
// repo and branch joins the branch's agent, a later agent on the same
// session the first one, a squad worker its lead. Anything else is
// its own thread.
func aliases(in inputs, agents map[string]*agentRec) func(string) string {
	al := aliaser{to: map[string]string{}, byBranch: map[string]string{}, bySession: map[string]string{}}
	// First spawned first, so the first agent on a branch or session owns it.
	for _, a := range byBorn(agents) {
		al.branch(a, agents)
		al.session(a)
	}
	for w, l := range in.Leads {
		if l != w && !notAgent(l) {
			al.link(w, l)
		}
	}
	return al.canon
}

// aliaser links agent names to the agent whose thread they join.
type aliaser struct {
	to                  map[string]string // agent -> the agent it joins
	byBranch, bySession map[string]string // the first agent on a repo+branch, a session
}

func (al aliaser) root(n string) string {
	for i := 0; i < 8 && al.to[n] != "" && al.to[n] != n; i++ {
		n = al.to[n]
	}
	return n
}

// link never closes a loop: an owner that already leads back stays put.
func (al aliaser) link(from, owner string) {
	if al.to[from] == "" && al.root(owner) != from {
		al.to[from] = owner
	}
}

// branch: a later agent on a branch joins the agent the branch is named
// for, else the first agent on it.
func (al aliaser) branch(a *agentRec, agents map[string]*agentRec) {
	if a.Branch == "" {
		return
	}
	k := a.Repo + "\x00" + a.Branch
	owner := strings.TrimPrefix(a.Branch, "fleet/")
	if agents[owner] == nil {
		owner = al.byBranch[k]
	}
	if owner != "" && owner != a.Name {
		al.link(a.Name, owner)
	} else if al.byBranch[k] == "" {
		al.byBranch[k] = a.Name
	}
}

// session: a later agent on a session joins its first one.
func (al aliaser) session(a *agentRec) {
	if a.SessionID == "" {
		return
	}
	if o := al.bySession[a.SessionID]; o != "" && o != a.Name {
		al.link(a.Name, o)
	} else {
		al.bySession[a.SessionID] = a.Name
	}
}

func (al aliaser) canon(name string) string { return id(al.root(name)) }

// born is when an agent was first spawned, else its record's time.
func born(a *agentRec) time.Time {
	if !a.Created.IsZero() {
		return a.Created
	}
	return a.At
}

func firstAgent(t *Thread) string {
	if len(t.Agents) > 0 {
		return t.Agents[0]
	}
	return ""
}

func area(t *Thread) string {
	if t.repo != "" {
		return filepath.Base(t.repo)
	}
	return recall.Area(t.Dir)
}

// report is a report's parts fleet reads: "state: headline", then lines,
// one of them "next: ...".
type report struct {
	ID, From, Area, State, Head, Next string
	At                                time.Time
}

func parseReport(m recall.Msg) report {
	r := report{ID: m.ID, From: m.From, At: m.T, State: strings.ToLower(strings.TrimSpace(m.State()))}
	lines := strings.Split(strings.TrimSpace(m.Text), "\n")
	_, head, ok := strings.Cut(lines[0], ":")
	if !ok {
		head, r.State = lines[0], ""
	}
	r.Head = oneLine(head, 160)
	for _, l := range lines[1:] {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-*"))
		k, v, ok := strings.Cut(l, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "next") && strings.TrimSpace(v) != "" {
			r.Next = oneLine(v, 200)
		}
	}
	return r
}

// id is a thread id from an agent or branch name: one word.
func id(name string) string { return word(name) }

var nonWord = regexp.MustCompile(`[^A-Za-z0-9._/@+-]+`)

// word makes s one the task CLI-safe word (taskcli's word regexp).
func word(s string) string {
	w := strings.Trim(nonWord.ReplaceAllString(s, "-"), "-")
	if len(w) > 60 {
		w = strings.TrimRight(w[:60], "-")
	}
	if w == "" {
		h := fnv.New32a()
		h.Write([]byte(s))
		return "t" + strconv.FormatUint(uint64(h.Sum32()), 36)
	}
	return w
}

// titleKey is the first three significant words of a session title, so
// sessions about the same thing in one repo group.
func titleKey(title string) string {
	var ws []string
	for _, w := range words(title) {
		ws = append(ws, w)
		if len(ws) == 3 {
			break
		}
	}
	return strings.Join(ws, "-")
}

var stop = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq(`a an and are as at be but by can could do does for from had has have how i if in into is it its
	it's me my of on or our please so that the their them then there these this to us was we what when where which who why will with
	would you your just also some any all should can't don't let's i'll we'll want need make get use using`) {
		stop[w] = true
	}
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}]+`)

// words are s's significant words, lower case, in order.
func words(s string) []string {
	var out []string
	for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
		if len([]rune(w)) < 3 || stop[w] {
			continue
		}
		out = append(out, w)
	}
	return out
}

func isFleetPrompt(title string) bool {
	for _, p := range fleetPrompts {
		if strings.HasPrefix(title, p) {
			return true
		}
	}
	return false
}

func inTemp(dir string) bool { return under(dir, os.TempDir(), "/tmp") }

func under(dir string, roots ...string) bool {
	for _, t := range roots {
		t = strings.TrimSuffix(filepath.Clean(t), "/")
		if dir == t || strings.HasPrefix(dir, t+"/") {
			return true
		}
	}
	return false
}

func sessionID(path string) string {
	if filepath.Base(path) == "events.jsonl" {
		return filepath.Base(filepath.Dir(path))
	}
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}

func oneLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func firstLine(s string) string { return oneLine(s, 200) }
