package fleet

import (
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/tmux"
	"github.com/sturlabragason/fleet/internal/wall"
)

// RoleMirror is the @role of the mirror overview that anchors the main
// window in two-monitor mode while the wall is empty (ADR-316); the one
// overview is "ov".
const RoleMirror = wall.IdleRole

// ovRespawnGap keeps an overview that dies at start from respawning on every
// tick.
const ovRespawnGap = 10 * time.Second

// watchOverview runs in the resident poll: a dead overview pane (it quit or
// crashed; remain-on-exit keeps the pane) gets its process back, so the
// wall never shows a dead overview (DESIGN.md §5e).
func (f *Fleet) watchOverview(panes []tmux.PaneInfo, now time.Time) {
	for _, p := range panes {
		if (p.Role != "ov" && p.Role != RoleMirror) || !p.Dead || p.Session != Session {
			continue
		}
		last := f.ovRespawned.Load()
		if now.UnixNano()-last < int64(ovRespawnGap) || !f.ovRespawned.CompareAndSwap(last, now.UnixNano()) {
			return
		}
		log := logx.For("overview")
		log.Warn("overview pane exited; respawning it", "pane", p.ID, "exit", exitHow(exitOf(p, now)))
		// No command: tmux runs the pane's own start command again.
		if _, err := f.T.Run("respawn-pane", "-t", p.ID); err != nil {
			log.Error("respawn overview", "pane", p.ID, "err", err)
		}
		return
	}
}
