package tmux

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/sturlabragason/fleet/internal/sysx"
)

func (st *hlState) find(t string) *hlPane {
	for _, p := range st.Panes {
		if p.matches(st, t) {
			return p
		}
	}
	return nil
}

func (p *hlPane) matchesPane(t string) bool {
	if i := strings.LastIndexByte(t, '%'); i >= 0 {
		t = t[i:]
	}
	return t == p.ID
}

// matches is a -t target: a pane id, window id, session, or session:window.
func (p *hlPane) matches(st *hlState, t string) bool {
	t = strings.TrimPrefix(t, "=")
	if p.matchesPane(t) || t == p.WindowID || t == p.Session || t == p.Session+":" {
		return true
	}
	s, w, ok := strings.Cut(t, ":")
	if !ok {
		return false
	}
	w, _, _ = strings.Cut(w, ".")
	return (s == "" || s == p.Session) && (w == p.Window || w == p.WindowID || w == "="+p.Window)
}

func (st *hlState) kill(match func(*hlPane) bool) error {
	keep := st.Panes[:0]
	found := false
	for _, p := range st.Panes {
		if !match(p) {
			keep = append(keep, p)
			continue
		}
		found = true
		if p.alive() {
			_ = sysx.KillTree(p.PID)
		}
		_ = os.Remove(p.Log)
	}
	st.Panes = keep
	if !found {
		return errors.New("can't find pane")
	}
	return nil
}

func (p *hlPane) alive() bool {
	if p.PID <= 0 {
		return false
	}
	err := sysx.Kill(p.PID, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// hlFormat expands #{name} in f for pane p (nil: server-level only).
func hlFormat(st *hlState, p *hlPane, f string) string {
	var b strings.Builder
	for {
		i := strings.Index(f, "#{")
		if i < 0 {
			b.WriteString(f)
			return b.String()
		}
		j := strings.IndexByte(f[i:], '}')
		if j < 0 {
			b.WriteString(f)
			return b.String()
		}
		b.WriteString(f[:i])
		b.WriteString(hlVar(st, p, f[i+2:i+j]))
		f = f[i+j+1:]
	}
}

func hlVar(st *hlState, p *hlPane, k string) string {
	if p != nil {
		switch k {
		case "pane_id":
			return p.ID
		case "session_name":
			return p.Session
		case "window_id":
			return p.WindowID
		case "window_name":
			return p.Window
		case "window_index", "pane_index":
			return "0"
		case "pane_pid":
			return strconv.Itoa(p.PID)
		case "pane_dead":
			if p.alive() {
				return "0"
			}
			return "1"
		case "pane_current_command":
			return p.Cmd
		case "pane_start_command":
			return p.Start
		case "pane_width", "window_width":
			return "200"
		case "pane_height", "window_height":
			return "50"
		}
		if v, ok := p.Opts[k]; ok {
			return v
		}
	}
	switch k {
	case "socket_path":
		return filepath.Join(os.TempDir(), "fleet-headless")
	case "pid":
		return strconv.Itoa(os.Getpid())
	}
	return st.Opts[k]
}
