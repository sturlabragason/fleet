package acp

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Plans, notices, compaction and tool-call diffs (ACP schema v1, ADR-229).

// Session update kinds of ADR-229.
const (
	UpdatePlanUpdate        = "plan_update"
	UpdatePlanRemoved       = "plan_removed"
	UpdateNotice            = "notice"
	UpdateCompaction        = "compaction_update"
	UpdateCompactionSummary = "compaction_summary_chunk"
)

// PlanEntry is one task of a plan: status is pending, in_progress or
// completed; priority high, medium or low.
type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

// PlanContent is a plan_update's plan: structured entries (type "items")
// or the whole plan as Markdown (type "markdown").
type PlanContent struct {
	Type    string      `json:"type"`
	PlanID  string      `json:"planId"`
	Entries []PlanEntry `json:"entries,omitempty"`
	Content string      `json:"content,omitempty"`
}

// PlanEntries reads a plan or plan_update: the plan's id ("" for the
// unnamed plan of a plain `plan` update) and its entries, all of them with
// their current status. A Markdown plan's entries are its task-list items
// ("- [x] done", "- [ ] todo"); one without any has none. ok is false for
// an update that is neither.
func (u SessionUpdate) PlanEntries() (id string, entries []PlanEntry, ok bool) {
	switch u.Kind {
	case UpdatePlan:
		_ = json.Unmarshal(u.Entries, &entries) // unreadable entries are an empty plan
		return "", entries, true
	case UpdatePlanUpdate:
		var p PlanContent
		if json.Unmarshal(u.Plan, &p) != nil {
			return "", nil, false
		}
		if p.Type == "markdown" {
			return p.PlanID, markdownTasks(p.Content), true
		}
		return p.PlanID, p.Entries, true
	}
	return "", nil, false
}

// markdownTasks reads a Markdown task list as plan entries.
func markdownTasks(md string) []PlanEntry {
	var out []PlanEntry
	for l := range strings.SplitSeq(md, "\n") {
		l = strings.TrimSpace(l)
		l = strings.TrimLeft(l, "-*+ ")
		var st string
		switch {
		case strings.HasPrefix(l, "[x]"), strings.HasPrefix(l, "[X]"):
			st = "completed"
		case strings.HasPrefix(l, "[ ]"):
			st = "pending"
		default:
			continue
		}
		out = append(out, PlanEntry{Content: strings.TrimSpace(l[3:]), Status: st})
	}
	return out
}

// PlanProgress is how many of entries are completed, as "3/7"; "" when
// there are none or all are completed, as a finished plan needs no
// progress mark.
func PlanProgress(entries []PlanEntry) string {
	done := 0
	for _, e := range entries {
		if e.Status == "completed" {
			done++
		}
	}
	if len(entries) == 0 || done == len(entries) {
		return ""
	}
	return fmt.Sprintf("%d/%d", done, len(entries))
}

// Compaction is a compaction_update or compaction_summary_chunk: its id,
// and for an update its status (in_progress, completed, failed,
// cancelled) and error. A summary chunk's first sighting starts an
// in-progress compaction.
func (u SessionUpdate) Compaction() (id, status, errText string) {
	if u.Kind == UpdateCompactionSummary {
		return u.CompactionID, "in_progress", ""
	}
	return u.CompactionID, u.Status, u.Error
}

// DiffStat is a tool call's file change as line counts.
type DiffStat struct {
	Path string `json:"path"`
	Add  int    `json:"add"`
	Del  int    `json:"del"`
}

// diffContent is a tool call content item of type diff.
type diffContent struct {
	Type    string  `json:"type"`
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

// Diffs reads a tool call's diff content items as line counts. Other items
// (content, terminal) are skipped.
func (u SessionUpdate) Diffs() []DiffStat {
	if u.Kind != UpdateToolCall && u.Kind != UpdateToolCallUpdate {
		return nil
	}
	var items []diffContent
	if json.Unmarshal(u.Content, &items) != nil {
		return nil
	}
	var out []DiffStat
	for _, it := range items {
		if it.Type != "diff" || it.Path == "" {
			continue
		}
		old := ""
		if it.OldText != nil {
			old = *it.OldText
		}
		add, del := lineDiff(splitLines(old), splitLines(it.NewText))
		out = append(out, DiffStat{Path: it.Path, Add: add, Del: del})
	}
	return out
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// lcsCells bounds the exact count's work; a bigger change counts every
// line between the common head and tail as changed.
const lcsCells = 4 << 20

// lineDiff counts the lines added and removed from a to b: the common head
// and tail are cut, then the rest is matched by longest common subsequence.
func lineDiff(a, b []string) (add, del int) {
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	if len(a)*len(b) > lcsCells {
		return len(b), len(a)
	}
	prev, cur := make([]int, len(b)+1), make([]int, len(b)+1)
	for i := range a {
		for j := range b {
			if a[i] == b[j] {
				cur[j+1] = prev[j] + 1
			} else {
				cur[j+1] = max(cur[j], prev[j+1])
			}
		}
		prev, cur = cur, prev
	}
	common := prev[len(b)]
	return len(b) - common, len(a) - common
}
