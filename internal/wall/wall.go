// Package wall manages the main fleet window: admiral, overview and the
// live wall of agent panes moved in with join-pane / out with break-pane.
// All state lives in tmux (window options and pane @role/@fleet_used tags),
// so the TUI and `fleet wall ...` key bindings can both drive it.
package wall

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/layout"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/tmux"
)

// Wall drives one main window.
type Wall struct {
	T      *tmux.Client
	Target string // e.g. "fleet:main"
	Cfg    layout.Config
	Now    func() time.Time // clock for the emphasis hysteresis (default time.Now)
	// KeepFocus makes Show, Place and Add leave keyboard focus where it is
	// (the overview sets it, so a second key press still reaches the overview,
	// not the agent it just put on the wall). @fleet_target is set explicitly.
	KeepFocus bool
	// Snap, when set, answers the read-only hot path (Read, OnWall,
	// Pinned, TargetAgent, ApplyCached) from the watcher's shared snapshot
	// instead of tmux (ADR-98). Only copies made by WithSnapshot set it.
	Snap  *tmux.Snapshot
	wrote *bool // set when a snapshot-backed plan wanted to write
}

// WithSnapshot returns a copy of w that reads s instead of tmux. A cached
// apply on it goes to tmux only when the snapshot shows something to do.
func (w *Wall) WithSnapshot(s *tmux.Snapshot) *Wall {
	c := *w
	c.Snap, c.wrote = s, nil
	return &c
}

// live is w reading tmux.
func (w *Wall) live() *Wall {
	c := *w
	c.Snap, c.wrote = nil, nil
	return &c
}

// snapWindow is the main window's fields in the snapshot.
func (w *Wall) snapWindow() (map[string]string, bool) {
	if w.Snap == nil {
		return nil, false
	}
	return w.Snap.Window(w.Target)
}

// listPanes is ListPanes, answered by the snapshot when there is one.
func (w *Wall) listPanes(target string) ([]tmux.PaneInfo, error) {
	if w.Snap != nil {
		return w.Snap.PanesOf(target), nil
	}
	return w.T.ListPanes(target)
}

// New returns a wall for session:main.
func New(t *tmux.Client, session string) *Wall {
	return &Wall{T: t, Target: session + ":main", Cfg: layout.Default}
}

// State is the parsed main window.
type State struct {
	W, H      int
	Sups      []string        // admiral panes, main first
	SupNames  []string        // admiral names, parallel to Sups ("main" for the main one)
	SupRows   []int           // admiral heights now, parallel to Sups
	Panes     []string        // every pane id in the window
	Ov        string          // the overview, or in two-monitor mode the idle pane (ADR-316)
	Idle      bool            // Ov is the idle pane
	Side      []string        // side pane column, in window order (ADR-261); not wall slots
	SideRows  []int           // each side pane's fixed height, 0 to share, parallel to Side (ADR-336)
	Wall      []tmux.PaneInfo // in window order
	Preset    string
	Cfg       layout.Config
	SupHidden string // pane id of hidden admiral, if any
}

func (w *Wall) opt(name string) string {
	if win, ok := w.snapWindow(); ok {
		if v, ok := win[name]; ok {
			return v
		}
	}
	s, _ := w.T.Run("show-options", "-wqv", "-t", w.Target, name)
	return strings.TrimSpace(s)
}

func (w *Wall) setOpt(name, val string) {
	if w.wrote != nil {
		*w.wrote = true // a snapshot-backed plan: the live apply writes it
		return
	}
	w.T.Run("set-option", "-w", "-t", w.Target, name, val)
}

// Read loads the current state. A main window that lost its name is found
// again and renamed back (heal) before Read gives up.
func (w *Wall) Read() (*State, error) { return w.read(false) }

func (w *Wall) read(healed bool) (*State, error) {
	var dims string
	if w.Snap != nil {
		win, ok := w.snapWindow()
		if !ok {
			return w.live().read(healed)
		}
		dims = win["window_width"] + " " + win["window_height"]
	} else {
		var err error
		if dims, err = w.T.Run("display-message", "-p", "-t", w.Target, "#{window_width} #{window_height}"); err != nil {
			return nil, err
		}
	}
	s := &State{Cfg: w.Cfg, Preset: w.opt("@fleet_wall")}
	_, _ = fmt.Sscan(dims, &s.W, &s.H) // tmux printed two numbers; a bad parse leaves 0x0
	if s.Preset == "" {
		s.Preset = "4"
	}
	if v := w.opt("@fleet_sup_side"); v != "" {
		s.Cfg.SupSide = v
	}
	s.Cfg.ChipsOnly = w.opt("@fleet_chips") == "1"
	s.Cfg.SideFolded = w.SideFolded()
	panes, err := w.listPanes(w.Target)
	if err != nil {
		// display-message falls back to another window when the target is
		// gone, so a missing main window shows up here first.
		if healed || w.Snap != nil {
			return nil, err
		}
		if herr := w.heal(); herr != nil {
			return nil, herr
		}
		return w.read(true)
	}
	for _, p := range panes {
		s.Panes = append(s.Panes, p.ID)
		switch p.Role {
		case "sup":
			if p.Admiral == "" || p.Admiral == "main" {
				s.Sups = append([]string{p.ID}, s.Sups...)
				s.SupNames = append([]string{"main"}, s.SupNames...)
				s.SupRows = append([]int{p.Height}, s.SupRows...)
			} else {
				s.Sups = append(s.Sups, p.ID)
				s.SupNames = append(s.SupNames, p.Admiral)
				s.SupRows = append(s.SupRows, p.Height)
			}
		case "ov":
			s.Ov, s.Idle = p.ID, false
		case IdleRole:
			if s.Ov == "" {
				s.Ov, s.Idle = p.ID, true
			}
		case SideRole:
			s.Side, s.SideRows = append(s.Side, p.ID), append(s.SideRows, p.SideRows)
		default:
			s.Wall = append(s.Wall, p)
		}
	}
	return s, nil
}

// SetPreset changes the wall layout, evicting panes that no longer fit.
func (w *Wall) SetPreset(p string) error {
	p = strings.ToLower(p)
	if _, ok := layout.Presets[p]; !ok {
		return fmt.Errorf("unknown preset %q (1 2 4 6 9 m)", p)
	}
	w.setOpt("@fleet_wall", p)
	s, err := w.Read()
	if err != nil {
		return err
	}
	// Shrinking evicts only evictable panes; protected panes stay even if that
	// leaves more panes than the cap (the grid resizes to fit them).
	slots := s.Slots()
	if s.Capped() {
		w.T.Run("display-message", "-t", w.Target, steppedMsg(p, slots))
	}
	b := w.newBatch(s)
	target := w.opt("@fleet_target")
	for len(s.Wall) > slots {
		id, ok := EvictCandidate(s.Wall)
		if !ok {
			break
		}
		b.breakOut(id)
		if id == target {
			w.setOpt("@fleet_target", "") // a target off the wall is no target
		}
		s.Wall = remove(s.Wall, id)
	}
	added := w.fill(s, slots, b)
	logx.For("wall").Info("preset", "preset", p, "slots", slots, "on_wall", len(s.Wall), "added", added)
	_, err = b.commit(s)
	return err
}

// fill joins hidden agent panes onto the wall until it has slots panes,
// most recently used first. Returns how many were added.
func (w *Wall) fill(s *State, slots int, b *batch) int {
	if len(s.Wall) >= slots {
		return 0
	}
	all, err := w.T.ListPanes("")
	if err != nil {
		return 0
	}
	session, _, _ := strings.Cut(w.Target, ":")
	var hidden []tmux.PaneInfo
	for _, p := range all {
		if p.Session == session && p.Agent != "" && !p.Dead && strings.HasPrefix(p.Window, "ag-") {
			hidden = append(hidden, p)
		}
	}
	sort.SliceStable(hidden, func(i, j int) bool { return hidden[i].Used > hidden[j].Used })
	added := 0
	for _, p := range hidden {
		if len(s.Wall) >= slots {
			break
		}
		target := s.Ov
		if len(s.Wall) > 0 {
			target = s.Wall[len(s.Wall)-1].ID
		}
		b.join(p.ID, target)
		p.Role = "wall"
		s.Wall = append(s.Wall, p)
		added++
	}
	return added
}

// ToggleSup hides or shows the admiral pane.
func (w *Wall) ToggleSup() error {
	s, err := w.Read()
	if err != nil {
		return err
	}
	session, _, _ := strings.Cut(w.Target, ":")
	if len(s.Sups) > 0 {
		for _, id := range s.Sups {
			if _, err := w.T.Run("break-pane", "-d", "-s", id, "-t", session+":", "-n", "sup-hidden"); err != nil {
				return err
			}
		}
		return w.Apply()
	}
	panes, _ := w.T.ListPanes("")
	sups := panes[:0:0]
	for _, p := range panes {
		if p.Role == "sup" && p.Session == session && (isMainAdmiral(p.Admiral) || w.T.PaneOption(p.ID, HiddenAdmiralOption) != "1") {
			sups = append(sups, p)
		}
	}
	sort.SliceStable(sups, func(i, j int) bool { return sups[i].Admiral == "" && sups[j].Admiral != "" })
	for i, p := range sups {
		{
			target := s.anchor()
			if i > 0 {
				target = sups[i-1].ID
			}
			flag := "-b"
			if s.Cfg.SupSide == "right" {
				flag = ""
			}
			args := []string{"join-pane", "-d", "-h", "-l", strconv.Itoa(s.Cfg.SupCols(s.W)), "-s", p.ID, "-t", target}
			if i > 0 {
				args = []string{"join-pane", "-d", "-v", "-s", p.ID, "-t", target}
			} else if flag != "" {
				args = append(args, flag)
			}
			if _, err := w.T.Run(args...); err != nil {
				return err
			}
		}
	}
	if len(sups) > 0 {
		return w.Apply()
	}
	return fmt.Errorf("no admiral pane")
}

// SwapSide moves the admiral to the other side.
func (w *Wall) SwapSide() error {
	s, err := w.Read()
	if err != nil {
		return err
	}
	side := "right"
	if s.Cfg.SupSide == "right" {
		side = "left"
	}
	w.setOpt("@fleet_sup_side", side)
	return w.Apply()
}

// ToggleChips switches the overview between tiles and chips-only.
func (w *Wall) ToggleChips() error {
	v := "1"
	if w.opt("@fleet_chips") == "1" {
		v = "0"
	}
	w.setOpt("@fleet_chips", v)
	return w.Apply()
}

// OnWall returns agent names currently on the wall.
func (w *Wall) OnWall() map[string]bool {
	out := map[string]bool{}
	panes, err := w.listPanes(w.Target)
	if err != nil {
		return out
	}
	for _, p := range panes {
		if p.Agent != "" {
			out[p.Agent] = true
		}
	}
	return out
}
