package main

import (
	"slices"
	"testing"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/tmux"
)

func TestHeadlessAdmirals(t *testing.T) {
	sup := func(id, adm string) tmux.PaneInfo {
		return tmux.PaneInfo{ID: id, Role: "sup", Session: fleet.Session, Admiral: adm}
	}
	// Pane %N runs pid N; each pid's environment below.
	envs := map[int]map[string]string{
		1: {}, // started at boot: no display
		2: {"WAYLAND_DISPLAY": "wayland-0"},
		3: {"DISPLAY": ":0"},
	}
	env := func(pid int, key string) (string, bool) {
		e, ok := envs[pid]
		return e[key], ok
	}
	pid := func(pane string) int { return int(pane[1] - '0') }
	tests := []struct {
		name  string
		panes []tmux.PaneInfo
		want  []string
	}{
		{"main without display", []tmux.PaneInfo{sup("%1", "")}, []string{"main"}},
		{"named admiral without display", []tmux.PaneInfo{sup("%1", "personal")}, []string{"personal"}},
		{"wayland or x11 is fine", []tmux.PaneInfo{sup("%2", ""), sup("%3", "x")}, nil},
		{"unreadable env is left alone", []tmux.PaneInfo{sup("%9", "")}, nil},
		{"agent pane", []tmux.PaneInfo{{ID: "%1", Session: fleet.Session}}, nil},
		{"other session", []tmux.PaneInfo{{ID: "%1", Role: "sup", Session: "wall"}}, nil},
		{"dead pane", []tmux.PaneInfo{{ID: "%1", Role: "sup", Session: fleet.Session, Dead: true}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := headlessAdmirals(tt.panes, pid, env); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
