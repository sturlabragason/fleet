package wall

import (
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Apply recomputes and applies the full layout (never `tiled`), ignoring the
// `@fleet_layout` cache. Explicit `fleet wall ...` commands and the tmux hooks
// use this: `mouse on` lets the user drag borders and tmux clamps sizes after
// select-layout, so the real layout drifts from the cached string and a cached
// apply would wedge the wall in the drifted shape forever.
func (w *Wall) Apply() error { return w.apply(true) }

// ApplyCached is Apply for the hot path (the TUI refresh loop): it skips the
// whole tmux round trip when the rendered layout equals `@fleet_layout`.
func (w *Wall) ApplyCached() error { return w.apply(false) }

func (w *Wall) apply(force bool) error {
	if w.Snap != nil {
		if !force && w.snapUnchanged() {
			return nil
		}
		return w.live().apply(force)
	}
	s, err := w.Read()
	if err != nil {
		return err
	}
	if w.unpark(s) {
		if s, err = w.Read(); err != nil {
			return err
		}
	}
	// Only a forced apply looks outside the window for stranded admirals:
	// the cached path runs on every refresh and must stay one window read.
	if force && w.gather(s) > 0 {
		if s, err = w.Read(); err != nil {
			return err
		}
	}
	// break-pane mutates the window, so shedding panes takes the apply lock
	// too. The state is reread under the lock -- a pane may have been pinned
	// or started waiting since the first read, and evicting on that stale
	// snapshot would take away a protected pane -- and again afterwards,
	// because the pane list changed.
	if len(s.Wall) > s.MaxPanes() {
		if !w.lock() {
			return nil
		}
		if fresh, err := w.Read(); err == nil {
			s = fresh
		}
		dropped := w.enforceFloor(s)
		w.unlock()
		if dropped > 0 {
			if fresh, err := w.Read(); err == nil {
				s = fresh
			}
		}
	}
	p := w.plan(s)
	session, _, _ := strings.Cut(w.Target, ":")
	for _, id := range p.hide {
		w.T.Run("break-pane", "-d", "-s", id, "-t", session+":", "-n", "sup-hidden")
	}
	if p.park != "" {
		w.T.Run(w.parkArgs(p.park)...)
	}
	lay, leaves, adopted := p.lay, p.leaves, p.adopted
	remember := func() { w.remember(s, p) }
	// An unchanged layout is never re-applied: agent TUIs reflow on every resize.
	if !force && lay == w.opt("@fleet_layout") {
		return nil
	}
	// The refresh loop adopting a drag the window already shows has nothing
	// to apply.
	if !force && adopted && lay == w.windowLayout() {
		remember()
		return nil
	}
	// The TUI poll loop, the tmux hooks and `fleet wall ...` are separate
	// processes: two reorders from independent snapshots would scramble pane
	// order. Whoever holds the lock wins; the loser's state is stale anyway.
	if !w.lock() {
		return nil
	}
	defer w.unlock()
	w.reorder(leaves)
	if _, err := w.T.Run("select-layout", "-t", w.Target, lay); err != nil {
		logx.For("wall").Error("select-layout", "layout", lay, "err", err)
		return err
	}
	remember()
	if len(s.Sups) > 0 {
		w.T.Run("resize-pane", "-t", s.Sups[0], "-x", strconv.Itoa(s.Cfg.SupCols(s.W)))
	}
	return nil
}

// snapUnchanged reports whether the snapshot proves a cached apply has
// nothing to do: no pane to shed or hide, no option to write, and the plan's
// layout is the one last applied. Anything else is left to a live apply,
// which reads tmux again before it changes a thing (ADR-98).
func (w *Wall) snapUnchanged() bool {
	s, err := w.Read()
	if err != nil || len(s.Wall) > s.MaxPanes() || s.Ov == "" && len(s.Wall) == 0 {
		return false
	}
	c := *w
	wrote := false
	c.wrote = &wrote
	p := c.plan(s)
	return !wrote && len(p.hide) == 0 && p.park == "" && p.lay == c.opt("@fleet_layout")
}

// lock takes the apply lock, a window option holding the owner's deadline. It
// returns false when another process holds it. A stale lock (an apply that
// crashed) expires after applyLockTTL.
func (w *Wall) lock() bool {
	now := w.now()
	if v := w.opt("@fleet_applying"); v != "" {
		if until, err := strconv.ParseInt(v, 10, 64); err == nil && now.UnixNano() < until {
			return false
		}
	}
	w.setOpt("@fleet_applying", strconv.FormatInt(now.Add(applyLockTTL).UnixNano(), 10))
	return true
}

func (w *Wall) unlock() { w.setOpt("@fleet_applying", "") }

// windowLayout is the window's current tmux layout string.
func (w *Wall) windowLayout() string {
	if win, ok := w.snapWindow(); ok {
		return win["window_layout"]
	}
	s, _ := w.T.Run("display-message", "-p", "-t", w.Target, "#{window_layout}")
	return strings.TrimSpace(s)
}

// applyLockTTL bounds how long a crashed apply can block the next one.
const applyLockTTL = 5 * time.Second

// reorder swaps panes so window order matches layout leaf order. A chain of
// `swap-pane -d` can leave the focus on a different pane, so the focus is
// restored. The restore is deliberately narrow — it only fires when the focus
// both started and ended on panes this call swapped — because a select-pane
// that fought a concurrent focus change would move the user (and, through the
// pane-focus-in hook, the target slot).
func (w *Wall) reorder(want []string) {
	before, _ := w.T.Run("display-message", "-p", "-t", w.Target, "#{pane_id}")
	before = strings.TrimSpace(before)
	swapped := map[string]bool{}
	defer func() {
		after, _ := w.T.Run("display-message", "-p", "-t", w.Target, "#{pane_id}")
		after = strings.TrimSpace(after)
		if before == "" || after == before || !swapped[before] || !swapped[after] {
			return
		}
		w.T.Run("select-pane", "-t", before)
	}()
	panes, _ := w.T.ListPanes(w.Target)
	cur := make([]string, len(panes))
	for i, p := range panes {
		cur[i] = p.ID
	}
	for _, sw := range swaps(cur, want) {
		w.T.Run("swap-pane", "-d", "-s", sw[0], "-t", sw[1])
		swapped[sw[0]], swapped[sw[1]] = true, true
	}
}

// swaps lists the `swap-pane -s A -t B` pairs that put the panes in cur into
// want's order. cur is reordered in place.
func swaps(cur, want []string) [][2]string {
	var out [][2]string
	for i, id := range want {
		if i >= len(cur) || cur[i] == id {
			continue
		}
		j := index(cur, id)
		if j < 0 {
			continue
		}
		out = append(out, [2]string{cur[i], id})
		cur[i], cur[j] = cur[j], cur[i]
	}
	return out
}

func index(l []string, s string) int {
	for i, v := range l {
		if v == s {
			return i
		}
	}
	return -1
}
