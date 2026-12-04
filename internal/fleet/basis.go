package fleet

import (
	"regexp"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/status"
)

var basisLine = regexp.MustCompile(`(?mi)^[\s>*#-]*basis:`)

// BasisNote warns the spawner that a task for a standard or pro worker has
// no BASIS: line naming the sources or standard it rests on (ADR-288). It
// warns and never refuses, so an errand is not blocked.
func BasisNote(a *board.Agent, prompt string) string {
	if a == nil || prompt == "" || basisLine.MatchString(prompt) {
		return ""
	}
	lvl := effortOf(a)
	if a.Effort == "" && a.Status == string(status.Queued) {
		// A queued agent has no worktree yet; it gets one unless NoWorktree.
		lvl = playbook.DefaultLevel(!a.NoWorktree)
	}
	if lvl == playbook.Light {
		return ""
	}
	return "\nbrief has no BASIS line; add one or `BASIS: not needed`"
}
