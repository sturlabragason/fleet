package acphost

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
)

// The agent's plan, notices, compaction and a tool call's diff sizes
// (ADR-229). The pane draws the current plan above the input, updated in
// place; notices and compactions are one line each in the conversation;
// a tool call that edits files shows `path +N −M`, never the diff body.

// planBook is what the host has seen of the agent's plans and compactions.
// The current plan is the one updated last. The zero value is empty.
type planBook struct {
	byID     map[string][]acp.PlanEntry
	cur      string
	has      bool
	compacts map[string]string // compaction id → its last status
}

// apply takes a plan, plan_update or plan_removed and returns the current
// plan's entries and whether they changed. A removal of an unknown plan is
// ignored, as ACP says.
func (p *planBook) apply(u acp.SessionUpdate) ([]acp.PlanEntry, bool) {
	if p.byID == nil {
		p.byID = map[string][]acp.PlanEntry{}
	}
	if u.Kind == acp.UpdatePlanRemoved {
		if _, ok := p.byID[u.PlanID]; !ok {
			return nil, false
		}
		delete(p.byID, u.PlanID)
		if !p.has || p.cur != u.PlanID {
			return nil, false
		}
		p.cur, p.has = "", false
		return nil, true
	}
	id, entries, ok := u.PlanEntries()
	if !ok || p.has && p.cur == id && slices.Equal(p.byID[id], entries) {
		return nil, false
	}
	p.byID[id], p.cur, p.has = entries, id, true
	return entries, true
}

// current is the current plan's entries; none when there is no plan.
func (p *planBook) current() []acp.PlanEntry {
	if !p.has {
		return nil
	}
	return p.byID[p.cur]
}

// planUpdate draws a changed plan and puts its progress in the state file.
// A replayed plan is drawn but neither recorded nor written: the next
// status change writes it. Caller holds mu.
func (h *host) planUpdate(u acp.SessionUpdate) {
	entries, changed := h.plans.apply(u)
	if !changed {
		return
	}
	h.emit(Entry{Kind: KindPlan, Plan: entries}, !h.replaying)
	if !h.replaying {
		h.writeState()
	}
}

// notice draws a notice as one line. Notices are live events, not session
// history: a replayed one is skipped. Caller holds mu.
func (h *host) notice(u acp.SessionUpdate) {
	if h.replaying || u.Title == "" {
		return
	}
	h.flush()
	h.emit(Entry{Kind: KindNotice, Status: u.Severity, Title: u.Title, Text: u.Description}, true)
}

// compaction draws a compaction's line, once per status: a summary chunk
// only starts it. Caller holds mu.
func (h *host) compaction(u acp.SessionUpdate) {
	id, st, errText := u.Compaction()
	if h.plans.compacts == nil {
		h.plans.compacts = map[string]string{}
	}
	last, seen := h.plans.compacts[id]
	if st == "" || st == last || seen && u.Kind == acp.UpdateCompactionSummary {
		return
	}
	h.plans.compacts[id] = st
	h.flush()
	h.emit(Entry{Kind: KindCompaction, ToolID: id, Status: st, Text: errText}, !h.replaying)
}

// diffs is a tool call's file changes, paths relative to the agent's dir.
func (h *host) diffs(u acp.SessionUpdate) []acp.DiffStat {
	ds := u.Diffs()
	for i := range ds {
		if r, err := filepath.Rel(h.cfg.Dir, ds[i].Path); err == nil && !strings.HasPrefix(r, "..") {
			ds[i].Path = r
		}
	}
	return ds
}

// writeState writes the tracker state and the plan's progress to the
// state file the wall reads (ADR-49). Caller holds mu.
func (h *host) writeState() {
	s := h.state
	if err := status.WriteState(status.StateDir(h.home), h.cfg.Name, status.State{
		Status: status.Status(s.Status), WaitingFor: s.WaitingFor, Event: s.Event, At: time.Now(),
		Plan: acp.PlanProgress(h.plans.current()),
	}); err != nil {
		logx.For("acphost").Warn("write state", "agent", h.cfg.Name, "err", err)
	}
}

// glyphNow marks the plan entry in progress.
const glyphNow = "▸"

// maxPlanRows is how many plan entries the pane lists under the plan's
// progress line, in a pane tall enough (planListH).
const (
	maxPlanRows = 5
	planListH   = 16
)

// setPlan takes the agent's current plan. A plan that has just finished
// leaves one line in the conversation. Caller holds mu.
func (v *view) setPlan(entries []acp.PlanEntry) {
	if acp.PlanProgress(v.plan) != "" && len(entries) > 0 && acp.PlanProgress(entries) == "" {
		v.push(&block{kind: KindPlan, text: fmt.Sprintf("plan done · %d/%d", len(entries), len(entries))})
	}
	v.plan = entries
}

// planNow is the index of the entry in progress, else the first pending
// one, else -1.
func planNow(p []acp.PlanEntry) int {
	if i := slices.IndexFunc(p, func(e acp.PlanEntry) bool { return e.Status == "in_progress" }); i >= 0 {
		return i
	}
	return slices.IndexFunc(p, func(e acp.PlanEntry) bool { return e.Status != "completed" })
}

// planRows draws an unfinished plan above the input: its progress and the
// entry in progress on one line, then, in a pane at least planListH rows
// high, up to maxPlanRows entries around the one in progress. Caller
// holds mu.
func (v *view) planRows(w, h int) []string {
	p, pl := v.plan, v.pal
	prog := acp.PlanProgress(p)
	if prog == "" {
		return nil
	}
	now := planNow(p)
	head := []seg{{"  plan " + prog, sty{fg: pl.sub}}}
	n := 0
	if h >= planListH {
		n = min(len(p), maxPlanRows)
	}
	if n == 0 && now >= 0 {
		head = append(head, seg{" · ", sty{fg: pl.faint}}, seg{glyphNow + " ", sty{fg: pl.working, bold: true}},
			seg{clean(firstLine(p[now].Content)), sty{fg: pl.text, bold: true}})
	}
	rows := []string{v.paintLine(segLine{segs: clipSegs(head, w)}, w)}
	start := max(min(now-1, len(p)-n), 0)
	for _, e := range p[start : start+n] {
		g, gs, ts := glyphPending, sty{fg: pl.faint}, sty{fg: pl.dim}
		switch e.Status {
		case "completed":
			g, gs = glyphDone, sty{fg: pl.dim}
		case "in_progress":
			g, gs, ts = glyphNow, sty{fg: pl.working, bold: true}, sty{fg: pl.text, bold: true}
		}
		segs := []seg{{"    " + g + " ", gs}, {clean(firstLine(e.Content)), ts}}
		rows = append(rows, v.paintLine(segLine{segs: clipSegs(segs, w)}, w))
	}
	return rows
}

// noticeSegs is a notice's one line: a severity mark, its title and its
// detail.
func (v *view) noticeSegs(b *block) []seg {
	pl := v.pal
	g, gc, tc := glyphNote, pl.faint, pl.dim
	switch b.status {
	case "error":
		g, gc, tc = glyphFailed, pl.err, pl.err
	case "warning":
		g, gc, tc = "!", pl.waiting, pl.text
	}
	segs := []seg{{"  ", sty{}}, {g + " ", sty{fg: gc, bold: true}}, {firstLine(b.title), sty{fg: tc}}}
	if d := firstLine(b.text); d != "" {
		segs = append(segs, seg{" · " + d, sty{fg: pl.dim}})
	}
	return segs
}

// compactionSegs is a compaction's one line, its status changing in place.
func (v *view) compactionSegs(b *block) []seg {
	pl := v.pal
	g, gc, text := glyphPending, pl.working, "compacting context"
	switch b.status {
	case "completed":
		g, gc, text = glyphDone, pl.dim, "context compacted"
	case "failed":
		g, gc, text = glyphFailed, pl.err, "compaction failed"
	case "cancelled":
		g, gc, text = "⊘", pl.dim, "compaction cancelled"
	case "in_progress":
	default:
		text = "compaction " + b.status
	}
	segs := []seg{{"  ", sty{}}, {g + " ", sty{fg: gc, bold: true}}, {text, sty{fg: pl.dim}}}
	if e := firstLine(b.text); e != "" {
		segs = append(segs, seg{": " + e, sty{fg: pl.err}})
	}
	return segs
}

// diffSegs is a tool call's file changes: `path +N −M` each.
func (v *view) diffSegs(ds []acp.DiffStat) []seg {
	pl := v.pal
	var segs []seg
	for _, d := range ds {
		segs = append(segs, seg{"  " + clean(d.Path) + " ", sty{fg: pl.dim}},
			seg{"+" + strconv.Itoa(d.Add), sty{fg: pl.working}}, seg{" ", sty{}},
			seg{"−" + strconv.Itoa(d.Del), sty{fg: pl.err}})
	}
	return segs
}

// diffText is diffSegs as plain text, for the plain pane and the tail.
func diffText(ds []acp.DiffStat) string {
	var b strings.Builder
	for _, d := range ds {
		fmt.Fprintf(&b, "  %s +%d −%d", d.Path, d.Add, d.Del)
	}
	return b.String()
}

// renderPlan is render for the kinds of ADR-229.
func renderPlan(e Entry) string {
	switch e.Kind {
	case KindPlan:
		if prog := acp.PlanProgress(e.Plan); prog != "" {
			s := "plan " + prog
			if i := planNow(e.Plan); i >= 0 {
				s += " · " + clip(firstLine(e.Plan[i].Content))
			}
			return s
		}
	case KindNotice:
		title := clip(firstLine(e.Title))
		if e.Status == "error" || e.Status == "warning" {
			return "! " + e.Status + ": " + title
		}
		return "notice: " + title
	case KindCompaction:
		s := "compaction " + e.Status
		if e.Text != "" {
			s += ": " + clip(firstLine(e.Text))
		}
		return s
	}
	return ""
}
