package mcp

// Handlers of the admiral tools that have no file of their own.

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/todolist"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/wall"
)

func (s *Server) statusCall(a args) (string, error) {
	if a.Plan != "" {
		return s.F.PlanStatus(strings.TrimPrefix(a.Plan, "*"))
	}
	st, err := s.status(a.shape)
	st += s.F.CapacityLine() + "\n"
	if l := s.F.AccountLines(); len(l) > 0 {
		st = strings.Join(l, "\n") + "\n" + st
	}
	if off, since := s.F.Offline(); off {
		st = fleet.OfflineNote(since) + "\n" + st
	}
	return s.admiralHeader() + "\n" + st, err
}

func (s *Server) briefCall(a args) (string, error) {
	if a.File != "" {
		return s.readFile(a)
	}
	br, err := s.brief()
	return s.admiralHeader() + "\n" + br, err
}

func (s *Server) spawnCall(_ string, a args, raw json.RawMessage) (string, error) {
	var set struct{ Interactive *bool }
	_ = json.Unmarshal(raw, &set)
	a.interactiveSet = set.Interactive != nil
	if a.Plan != "" {
		return s.planCall(a)
	}
	if a.First && a.Position == "" {
		a.Position = "top"
	}
	if a.Position != "" && s.F.IsQueued(a.Name) {
		q, err := s.F.QueueMove(a.Name, a.Position)
		if err != nil {
			return "", err
		}
		return "spawn queue: " + strings.Join(q, ", "), nil
	}
	via, err := s.applyRoute(&a)
	if err != nil {
		return "", err
	}
	for f, v := range map[string]string{"name": a.Name, "dir": a.Dir} {
		if err := need(v, f); err != nil {
			return "", err
		}
	}
	prof, steered, err := s.spawnProfile(a.Profile, a.Dir, "fleet_profiles")
	if err != nil {
		return "", err
	}
	via += steered
	ag, err := s.F.SpawnWith(fleet.SpawnOpts{Worktree: a.Worktree, Card: a.card(), Role: fleet.Role{Leader: a.Leader, Interactive: a.Interactive, Admiral: s.Me()}, Effort: a.Effort, Driver: a.Driver, Model: a.Model, Mode: a.Mode, Place: a.Position}, a.Name, prof, a.Dir, a.Prompt)
	if err != nil {
		return "", err
	}
	basis := fleet.BasisNote(ag, a.Prompt)
	if ag.Status == string(status.Queued) {
		return s.queuedReply(ag) + cardNote(ag) + basis + steered, nil
	}
	if w := ag.Worktree; w != nil {
		return fmt.Sprintf("spawned %s (%s) in its own worktree %s on branch %s (of %s)", ag.Name, s.spawnLabel(ag), w.Path, w.Branch, w.Repo) + s.F.AccountNote(ag.Profile) + cardNote(ag) + leaderNote(ag) + s.mapNote(ag) + basis + via, nil
	}
	return fmt.Sprintf("spawned %s (%s) in %s%s", ag.Name, s.spawnLabel(ag), ag.Dir, s.dirNote(ag.Dir)) + s.F.AccountNote(ag.Profile) + cardNote(ag) + leaderNote(ag) + s.mapNote(ag) + basis + via, nil
}

func (s *Server) adoptCall(a args) (string, error) {
	o := fleet.AdoptOpts{Profile: a.Profile, Dir: a.Dir, Name: a.Name, Admiral: s.Me(), Driver: a.Driver}
	id, q := strings.TrimSpace(a.SessionID), strings.TrimSpace(a.Query)
	var res sessions.Session
	switch {
	case (id == "") == (q == ""):
		return "", fmt.Errorf("pass exactly one of session_id or query")
	case q != "":
		r, err := s.F.ResolveWords(a.Profile, strings.Fields(q))
		if err != nil {
			return "", err
		}
		res = r
	default:
		r, ok, err := s.F.ResolveID(a.Profile, id)
		if err != nil {
			return "", err
		}
		if !ok && a.Profile == "" {
			return "", fmt.Errorf("no session %s; try fleet_sessions", id)
		}
		res = r
		if !ok { // not in the store: Adopt reports it
			res = sessions.Session{ID: id, Profile: a.Profile}
		}
	}
	ag, err := s.F.AdoptResolved(o, res)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("adopted %s (%s) session %s in %s%s", ag.Name, ag.Profile, ag.SessionID, ag.Dir, s.dirNote(ag.Dir)), nil
}

func (s *Server) parkCall(a args) (string, error) {
	if err := need(a.Name, "name"); err != nil {
		return "", err
	}
	scope := s.scope(a.Name)
	if a.Action == "wake" {
		scope = s.F.MayWake(s.Me(), a.Name) // a lost agent of an admiral that is not running (ADR-297)
	}
	if scope != nil {
		return "", scope
	}
	switch a.Action {
	case "wake":
		ag, err := s.F.Wake(a.Name, a.Force)
		if err != nil {
			return "", err
		}
		if ag.Status == string(status.Queued) {
			return fmt.Sprintf("queued %s again from its goal: it had no session to resume", ag.Name), nil
		}
		return fmt.Sprintf("woke %s (%s), session %s, in %s", ag.Name, ag.Profile, ag.SessionID, ag.Dir), nil
	case "", "park":
		if err := s.F.Park(a.Name, ""); err != nil {
			return "", err
		}
		return fmt.Sprintf("parked %s; fleet_park name=%s action=wake resumes it", a.Name, a.Name), nil
	}
	return "", fmt.Errorf("action must be park or wake")
}

func (s *Server) wallCall(a args) (string, error) {
	switch a.Action {
	case "preset":
		return "wall preset " + a.Preset, s.W.SetPreset(a.Preset)
	case "show", "hide":
		p, err := s.F.Pane(a.Name)
		if err != nil {
			return "", err
		}
		if a.Action == "show" {
			ok, err := s.W.Show(p)
			if err != nil || !ok {
				return wall.FullMsg, err
			}
			return a.Name + " on wall", nil
		}
		return a.Name + " off wall", s.W.Hide(p)
	case "hide_all":
		n, err := s.W.HideAll()
		return wall.HiddenAllMsg(n), err
	case "restore":
		n, err := s.W.Restore()
		return wall.RestoredMsg(n), err
	case "admiral_hide":
		return wall.AdmiralMsg(a.Name, false), s.W.HideAdmiral(a.Name)
	case "present", "present_on", "present_off":
		return s.presentCall(a.Action)
	case "sidepane_open", "sidepane_close", "sidepane_fold", "sidepane_unfold":
		return sidepane.Do(s.F.T, s.W, fleet.Session, s.F.Exe, strings.TrimPrefix(a.Action, "sidepane_"), a.Name)
	case "admiral_show":
		shown, err := s.W.ShowAdmiral(a.Name)
		if err != nil {
			return "", err
		}
		if !shown {
			return wall.NoRoomMsg, nil
		}
		return wall.AdmiralMsg(a.Name, true), nil
	}
	if out, ok, err := s.doCall(a); ok {
		return out, err
	}
	return "", fmt.Errorf("action must be show, hide, preset, hide_all, restore, admiral_show, admiral_hide, present, present_on, present_off, sidepane_open, sidepane_close, sidepane_fold, sidepane_unfold, panel_put, panel_remove, panel_list, %s", strings.Join(doActions(), ", "))
}

func (s *Server) noteCall(a args) (string, error) {
	if a.Done != "" {
		return s.noteDone(a)
	}
	if a.Restore != "" {
		return s.noteRestore(a)
	}
	if a.Retire != "" && strings.TrimSpace(a.Text) == "" {
		return s.retirePin(a.Retire, "")
	}
	if err := need(strings.TrimSpace(a.Text), "text"); err != nil {
		return "", err
	}
	if err := todo.CheckOpen(a.Open); err != nil {
		return "", err
	}
	if err := checkRule(a.Rule, a.Text); err != nil {
		return "", err // refused before anything is logged
	}
	sc := supervisor.PinScope{Topic: strings.TrimSpace(a.Topic), Until: strings.TrimSpace(a.Until)}
	if !a.Pin && sc != (supervisor.PinScope{}) {
		return "", fmt.Errorf("topic and until need pin=true")
	}
	out, add := "noted", supervisor.AppendNoteBy
	if a.Pin {
		out = "pinned"
		add = func(home, adm, agent, text string) error {
			return supervisor.AppendPinnedScoped(home, adm, agent, text, sc)
		}
	}
	if a.Retire != "" && !a.Pin {
		return "", fmt.Errorf("retire with text needs pin=true: the new pin replaces the retired one")
	}
	if a.Retire != "" {
		if err := sc.Check(); err != nil {
			return "", err // checked before the retire so a bad scope loses no pin
		}
		r, err := s.retirePin(a.Retire, a.Text)
		if err != nil {
			return "", err // nothing pinned or retired
		}
		out = r + "; pinned"
	}
	if err := add(s.F.Home, s.Me(), a.Agent, a.Text); err != nil {
		return out, err
	}
	out += s.noteTask(a)
	if !a.Rule {
		return out, nil
	}
	return ruleNote(out, s.F.Home, a.Text)
}

// retirePin is fleet_note retire=<match> (ADR-344).
func (s *Server) retirePin(match, by string) (string, error) {
	line, err := supervisor.RetirePinBy(s.F.Home, s.Me(), match, by)
	if err != nil {
		return "", err
	}
	return "retired " + line, nil
}

func (s *Server) accessCall(a args) (string, error) {
	out := PolicyLine(s.F.MailPolicy()) + "\n" + RenderPairs(s.F.Mail().All())
	if a.Limit > 0 {
		out = strings.TrimRight(out, "\n") + "\n\n" + RenderLog(s.F.Mail().Log(a.Limit))
	}
	return out, nil
}

func (s *Server) accessDecideCall(a args) (string, error) {
	if a.Action != "grant" && a.Action != "deny" && a.Action != "revoke" {
		return "", fmt.Errorf("action must be grant, deny or revoke")
	}
	g := gate{tool: "fleet_access_decide", ask: fmt.Sprintf("%s access between %s and %s?", strings.ToUpper(a.Action[:1])+a.Action[1:], a.A, a.B)}
	if err := s.confirm(g, a); err != nil {
		return "", err
	}
	if err := s.scope(a.A, a.B); err != nil {
		return "", err
	}
	if err := s.F.AccessDecide(a.A, a.B, a.Action); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s: %s and %s", a.Action, a.A, a.B), nil
}

func (s *Server) handoffCall(a args) (string, error) {
	if s.External {
		return "", errExternalReplace
	}
	if err := need(strings.TrimSpace(a.Summary.Text), "summary"); err != nil {
		return "", err
	}
	tasks := s.handoffTasks(a.OpenItems) + s.chatAsks()
	// The fresh admiral starts from the same todo list (ADR-319).
	if err := todolist.Add(todolist.AdmiralPath(s.F.Home, s.Me()), "admiral "+s.Me(), s.handoffEntries(a.OpenItems)); err != nil {
		logx.For("mcp").Warn("carry todo list", "err", err)
	}
	if err := supervisor.WriteHandoffOf(s.F.Home, s.Me(), a.Summary.Text+tasks); err != nil {
		return "", err
	}
	if err := s.Reset(); err != nil {
		return "", fmt.Errorf("handoff saved, but reset failed: %w", err)
	}
	return "handoff saved; a fresh admiral takes over once this turn ends. End your turn now (in autopilot: call task_complete) and don't call fleet_handoff again.", nil
}

// queueNote adds the memory guard's reason to a "queued" reply when that is
// what held the spawn back, not the working cap.
func queueNote(ag *board.Agent) string {
	if ag.LastLine == "" {
		return ""
	}
	return " (" + ag.LastLine + ")"
}

// profiles lists the tool profiles a spawn accepts, one line each with
// its model support; with profile, the models its tool offers (ADR-112).
func (s *Server) profiles(profile string) (string, error) {
	if profile != "" {
		pm, err := s.F.ProfileModels(profile)
		if err != nil {
			return "", err
		}
		return modelList(pm), nil
	}
	var b strings.Builder
	for _, n := range tools.Names(s.F.Profiles) {
		p := s.F.Profiles[n]
		argv, _ := p.Argv(tools.Vars{Fleet: "fleet", Name: "<name>", PeerMCP: "<peer-mcp>", PeerMCPClaude: "<peer-mcp>"}, tools.Launch{})
		fmt.Fprintf(&b, "%s: %s", n, strings.Join(argv, " "))
		if pm, err := s.F.ModelSupport(n); err == nil {
			b.WriteString(modelSummary(pm))
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

func modelSummary(pm fleet.ProfileModels) string {
	if !pm.Selectable {
		return " | model: fixed (no model flag)"
	}
	def := pm.Default
	if def == "" {
		def = "the tool's own"
	}
	return " | model: selectable, default " + def
}

func modelList(pm fleet.ProfileModels) string {
	var b strings.Builder
	b.WriteString(pm.Profile + modelSummary(pm) + "\n")
	if pm.Note != "" {
		b.WriteString(pm.Note + "\n")
	}
	if pm.Listed {
		fmt.Fprintf(&b, "the tool offers (its current: %s):\n", pm.Current)
	}
	for _, m := range pm.Models {
		b.WriteString(m.ModelID)
		if m.Name != "" && m.Name != m.ModelID {
			b.WriteString(" | " + m.Name)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// sessions lists sessions to adopt, one line each.
func (s *Server) sessions(query string, limit int) (string, error) {
	if limit <= 0 {
		limit = 15
	}
	ss, err := s.F.Sessions(sessions.Opts{Words: strings.Fields(query), Limit: limit})
	if err != nil {
		return "", err
	}
	if len(ss) == 0 {
		return "no sessions match", nil
	}
	var b strings.Builder
	b.WriteString("id | age | profile | dir | title | flags\n")
	for _, x := range ss {
		var flags []string
		if x.InUse {
			flags = append(flags, "in use")
		}
		if x.OnBoard {
			flags = append(flags, "on board")
		}
		fmt.Fprintf(&b, "%s | %s | %s | %s | %s | %s\n", x.ID, sessions.Age(time.Since(x.Updated)), x.Profile, x.Dir, sessions.OneLine(x.Title, 80), strings.Join(flags, ", "))
	}
	return b.String(), nil
}

// unpinned drops from notes the lines already shown as pinned.
func unpinned(notes, pinned []string) []string {
	if len(pinned) == 0 {
		return notes
	}
	pin := map[string]bool{}
	for _, p := range pinned {
		pin[p] = true
	}
	var out []string
	for _, n := range notes {
		if !pin[n] {
			out = append(out, n)
		}
	}
	return out
}

// dirNote tells the caller when fleet did not start the agent where it was
// asked to: a home-directory spawn goes to a scratch dir of its own (ADR-47).
func (s *Server) dirNote(dir string) string {
	if !s.F.InScratch(dir) {
		return ""
	}
	return " — " + fleet.RedirectNote()
}
