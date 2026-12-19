package fleet

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
)

// mapShown is how many changed files the map reply names.
const mapShown = 5

// mapBounce is the code-map half of the done gate (ADR-282): a done whose
// branch changed code since spawn, in a repo with a fresh code graph, from
// an agent with no graph read in reads.jsonl since its baseline goes back
// once per task with the command that reads it. It has its own flag
// (MapNudged), so it never uses up one of the MaxDoneBounces for work left
// behind. ok false lets the done on to the rest of the gate: no baseline, a
// remote agent, no fresh graph, no code changed, a read on record, or
// already sent back once.
func (f *Fleet) mapBounce(a *board.Agent, summary string) (gateVerdict, bool) {
	files := f.mapUnread(a)
	if len(files) == 0 {
		return gateVerdict{}, false
	}
	if err := f.Store.Update(func(b *board.Board) error {
		if cur := b.Agents[a.Name]; cur != nil {
			cur.MapNudged = true
		}
		return nil
	}); err != nil {
		logx.For("fleet").Warn("code-map nudge not recorded", "agent", a.Name, "err", err)
		return gateVerdict{}, false // unrecorded, it could repeat; let the done through
	}
	f.Store.AppendEvent(board.Intervention(time.Now(), a, board.KindDoneRefused, board.RefusedNoMapRead))
	reason := fmt.Sprintf("%d code file(s) changed and the code map was not read", len(files))
	shown := files[:min(len(files), mapShown)]
	return gateVerdict{
		state:   "progress",
		summary: board.DoneRefusedPrefix + " (code map): " + reason + ". " + summary,
		reply: DoneRefused + "you changed code without consulting the code map (no `fleet recall`, `fleet graph find|show`, `fleet touching <files>` or" +
			" `fleet merge --dry-run` since spawn). Run `fleet recall " + strings.Join(shown, " ") +
			"`, check that what uses them still works, then report done again. This goes back to you once per task.",
	}, true
}

// mapUnread are the code files a done's agent changed without a code-map
// read, nil when the gate does not apply.
func (f *Fleet) mapUnread(a *board.Agent) []string {
	if a.Where != "" || a.Baseline == nil || a.Baseline.Head == "" || a.MapNudged {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), GitTimeout)
	defer cancel()
	if _, err := graph.Fresh(ctx, f.Home, a.Dir); err != nil {
		return nil // fleet's own reads only happen on a fresh graph
	}
	if graph.ReadsBy(f.Home, a.Name, readsSince(ctx, a)) > 0 {
		return nil
	}
	return codeChanged(ctx, a.Dir, a.Baseline.Head)
}

// readsSince is when a's code-map reads start to count: its baseline
// commit's time, not a.Created alone, because a resumed agent gets a new
// Created but keeps its baseline and its earlier reads. a.Created when that
// is earlier or git can't say.
func readsSince(ctx context.Context, a *board.Agent) time.Time {
	out, err := exec.CommandContext(ctx, "git", "-C", a.Dir, "log", "-1", "--format=%cI", a.Baseline.Head).Output()
	if err != nil {
		return a.Created
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(out)))
	if err != nil || !t.Before(a.Created) {
		return a.Created
	}
	return t
}

// codeExt are the source extensions the code map is about (#76). Docs,
// diagrams, images, data and config files don't count.
var codeExt = map[string]bool{
	".go": true, ".py": true, ".sh": true, ".bash": true, ".ps1": true,
	".js": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".rs": true, ".java": true, ".kt": true, ".cs": true, ".rb": true, ".php": true,
	".swift": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true,
	".lua": true, ".scala": true,
}

// codeChanged are the code files the agent in dir changed since base,
// committed or not. The diff starts at HEAD's merge-base with main when that
// is past base, so commits pulled in from main after spawn (a rebase, a
// merge, a fast-forward) are not counted as the agent's own (#76). nil when
// git can't say.
func codeChanged(ctx context.Context, dir, base string) []string {
	if mb, err := exec.CommandContext(ctx, "git", "-C", dir, "merge-base", "HEAD", "main").Output(); err == nil {
		mb := strings.TrimSpace(string(mb))
		if exec.CommandContext(ctx, "git", "-C", dir, "merge-base", "--is-ancestor", base, mb).Run() == nil {
			base = mb
		}
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "diff", "--name-only", base).Output()
	if err != nil {
		return nil
	}
	var files []string
	for f := range strings.FieldsSeq(string(out)) {
		if codeExt[strings.ToLower(filepath.Ext(f))] {
			files = append(files, f)
		}
	}
	return files
}
