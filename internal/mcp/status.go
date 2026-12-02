package mcp

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/spend"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/team"
)

// status is fleet_status's table, shaped by sa (ADR-239).
func (s *Server) status(sa shapeArgs) (string, error) {
	as, err := s.F.Refresh()
	if err != nil {
		return "", err
	}
	if len(as) == 0 {
		return "no agents", nil
	}
	hdr := []string{"name", "team", "squad", "profile", "driver", "status", "progress", "subagents", "wall", "age", "spend", "waiting_for", "report"}
	many := len(s.F.AdmiralNames()) > 1 // several admirals: say whose each agent is (§6.12)
	if many {
		hdr = append(hdr, "admiral")
	}
	remote := slices.ContainsFunc(as, func(a *board.Agent) bool { return a.Where != "" })
	if remote {
		hdr = append(hdr, "where") // local or cluster:<context>, once an agent runs off this machine (ADR-150)
	}
	var total spend.Spend
	r := statusRows{on: s.W.OnWall(), teams: s.F.Teams.ByAgent(), queues: fleet.QueueCounts(), bars: board.Bars(as), spawnQ: map[string]int{}}
	for i, q := range fleet.QueueOrder(as) {
		r.spawnQ[q.Name] = i + 1
	}
	rows := make([][]string, 0, len(as))
	for _, a := range as {
		row := s.statusRow(a, r, &total)
		if many {
			row = append(row, s.F.OwnerOf(a.Name))
		}
		if remote {
			row = append(row, a.WhereName())
		}
		rows = append(rows, row)
	}
	lines, notes, err := shapeTable(hdr, rows, sa, shapes["fleet_status"].limit, needsAdmiral)
	if err != nil {
		return "", err
	}
	if total.Any() {
		lines = append(lines, fmt.Sprintf("fleet spend so far: %s over %d model calls (%s); %s",
			total.Short(), total.Calls, spend.Tokens(total.Total())+" tokens", fleet.SpendNote))
	}
	return strings.Join(append(lines, notes...), "\n") + "\n", nil
}

// statusRows is what every fleet_status row reads.
type statusRows struct {
	on     map[string]bool
	teams  map[string]team.Info
	queues map[string]int
	bars   map[string]board.Bar
	// spawnQ is each queued agent's place in the spawn queue, 1 next.
	spawnQ map[string]int
}

// statusRow is one agent's cells, name to report; its spend adds to total.
func (s *Server) statusRow(a *board.Agent, r statusRows, total *spend.Spend) []string {
	wf := ""
	if a.Status == "waiting" || a.Status == "error" || a.Status == "stuck" {
		wf = s.waitingFor(a)
	}
	w := ""
	if r.on[a.Name] {
		w = "yes"
	}
	sub := ""
	if n := status.RunningCount(a.Subagents); n > 0 {
		sub = strconv.Itoa(n)
	}
	sp := ""
	if x, ok := s.F.SpendOf(a); ok {
		sp = x.Short()
		total.Add(x)
	}
	st := statusWord(a)
	if n := r.spawnQ[a.Name]; n > 0 {
		st += fmt.Sprintf(" #%d", n)
	}
	if a.WithUser(time.Now()) {
		st += " (interactive)"
	}
	if a.Status != "working" {
		if q := s.F.Mail().UnreadFYI(a.Name); q > 0 {
			st += fmt.Sprintf(" (%d FYI queued)", q)
		}
	}
	if q := r.queues[a.Name]; q > 0 {
		st += fmt.Sprintf(" (queue %d)", q)
	}
	st += s.F.TodoCell(a.Name)
	switch a.NoReportTag(time.Now()) {
	case "1":
		st += " (no report)"
	case "user":
		st += " (no report, the user's: don't send)"
	}
	return []string{a.Name, r.teams[a.Name].Team, squadCell(s.F, a), a.Profile, a.DriverName(), st, r.bars[a.Name].String(), sub, w,
		time.Since(a.StatusSince).Round(time.Second).String(), sp, wf, reportCell(a)}
}

// needsAdmiral marks the fleet_status rows a limit never cuts: an agent
// waiting, stuck or in error, or whose last report is blocked or a question.
func needsAdmiral(row []string) bool {
	st, rep := row[5], row[12]
	if _, after, ok := strings.Cut(rep, "] "); ok && strings.HasPrefix(rep, "[") {
		rep = after
	}
	return strings.HasPrefix(st, "waiting") || strings.HasPrefix(st, "error") || strings.HasPrefix(st, "stuck") ||
		strings.HasPrefix(rep, "blocked") || strings.HasPrefix(rep, "question")
}
