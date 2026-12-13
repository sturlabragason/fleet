package layout

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestChecksumKnown(t *testing.T) {
	// From a real tmux 3.x session: "bb62,159x48,0,0{79x48,0,0,79x48,80,0}"
	if got := Checksum("159x48,0,0{79x48,0,0,79x48,80,0}"); got != "bb62" {
		t.Errorf("checksum %s", got)
	}
}

func TestBuildShapes(t *testing.T) {
	c := Default
	cases := []struct {
		name   string
		in     Input
		leaves []string
		want   string
	}{
		{"no wall", Input{W: 300, H: 80, Sups: []string{"%1"}, Ov: "%2"}, []string{"%1", "%2"},
			"300x80,0,0{90x80,0,0,1,209x80,91,0,2}"},
		{"narrow sup", Input{W: 200, H: 50, Sups: []string{"%1"}, Ov: "%2"}, []string{"%1", "%2"},
			"200x50,0,0{64x50,0,0,1,135x50,65,0,2}"},
		{"4 wall", Input{W: 300, H: 80, Sups: []string{"%1"}, Ov: "%2", Wall: []string{"%3", "%4", "%5", "%6"}, Preset: "4"},
			[]string{"%1", "%2", "%3", "%4", "%5", "%6"}, ""},
		{"no sup", Input{W: 300, H: 80, Ov: "%2", Wall: []string{"%3"}, Preset: "1"}, []string{"%2", "%3"},
			"300x80,0,0[300x14,0,0,2,300x65,0,15,3]"},
	}
	for _, tc := range cases {
		s, leaves := c.Render(tc.in)
		if !reflect.DeepEqual(leaves, tc.leaves) {
			t.Errorf("%s leaves %v", tc.name, leaves)
		}
		if tc.want != "" && !strings.HasSuffix(s, ","+tc.want) {
			t.Errorf("%s: %s", tc.name, s)
		}
	}
	right := Default
	right.SupSide = "right"
	_, leaves := right.Render(Input{W: 300, H: 80, Sups: []string{"%1"}, Ov: "%2"})
	if leaves[1] != "%1" {
		t.Errorf("right side leaves %v", leaves)
	}
}

// Applies generated layouts to a real tmux window on a throwaway socket.
func TestApplyInTmux(t *testing.T) {
	sock := fmt.Sprintf("fleet-test-%d", rand.Int63())
	tm := func(a ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", sock, "-f", "/dev/null"}, a...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() { p, _ := tm("display", "-p", "#{socket_path}"); tm("kill-server"); os.Remove(p) })
	if _, err := tm("new-session", "-d", "-s", "t", "-x", "300", "-y", "80", "cat"); err != nil {
		t.Skip("no tmux")
	}
	for range 6 {
		tm("split-window", "-t", "t", "cat")
		tm("select-layout", "-t", "t", "even-vertical")
	}
	ids, _ := tm("list-panes", "-t", "t", "-F", "#{pane_id}")
	p := strings.Split(ids, "\n")
	for _, preset := range []string{"1", "2", "4", "6", "9", "m"} {
		wall := p[2:]
		s, _ := Default.Render(Input{W: 300, H: 80, Sups: []string{p[0]}, Ov: p[1], Wall: wall, Preset: preset})
		if out, err := tm("select-layout", "-t", "t", s); err != nil {
			t.Errorf("preset %s: %v %s (%s)", preset, err, out, s)
		}
		w, _ := tm("display", "-p", "-t", p[0], "#{pane_width}")
		if w != "90" {
			t.Errorf("preset %s: sup width %s", preset, w)
		}
	}
}

// Real tmux must accept the new grid shapes (5 and 7 panes) and emphasis.
func TestApplyNewShapesInTmux(t *testing.T) {
	sock := fmt.Sprintf("fleet-test-%d", rand.Int63())
	tm := func(a ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", sock, "-f", "/dev/null"}, a...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	t.Cleanup(func() { p, _ := tm("display", "-p", "#{socket_path}"); tm("kill-server"); os.Remove(p) })
	for _, n := range []int{2, 3, 5, 7} {
		sess := fmt.Sprintf("s%d", n)
		if _, err := tm("new-session", "-d", "-s", sess, "-x", "300", "-y", "80", "cat"); err != nil {
			t.Skip("no tmux")
		}
		for range n + 1 { // sup + overview + n wall panes
			tm("split-window", "-t", sess, "cat")
			tm("select-layout", "-t", sess, "even-vertical")
		}
		ids, _ := tm("list-panes", "-t", sess, "-F", "#{pane_id}")
		p := strings.Split(ids, "\n")
		hs, _ := tm("display", "-p", "-t", sess, "#{window_height}")
		var h int
		fmt.Sscan(hs, &h)
		for _, focus := range []string{"", p[2]} {
			in := Input{W: 300, H: h, Sups: []string{p[0]}, Ov: p[1], Wall: p[2:], Preset: "9", Focus: focus}
			s, _ := Default.Render(in)
			if out, err := tm("select-layout", "-t", sess, s); err != nil {
				t.Errorf("n=%d focus=%q: %v %s (%s)", n, focus, err, out, s)
			}
		}
	}
}

// Several admirals stack in the left column, equal rows, and the column
// only holds as many as keep SupMinRows (DESIGN §6.12).
func TestSupsStack(t *testing.T) {
	c := Default
	for _, n := range []int{1, 2, 3} {
		var sups []string
		for i := range n {
			sups = append(sups, fmt.Sprintf("%%%d", i+1))
		}
		root := c.Build(Input{W: 300, H: 60, Sups: sups, Ov: "%9"})
		place(root)
		col := root.Kids[0]
		if n == 1 {
			if col.Pane != "%1" {
				t.Fatalf("n=1: %+v", col)
			}
			continue
		}
		if len(col.Kids) != n {
			t.Fatalf("n=%d: %d rows", n, len(col.Kids))
		}
		sum := n - 1
		for _, k := range col.Kids {
			sum += k.H
		}
		if sum != 60 {
			t.Errorf("n=%d rows+borders=%d, want 60", n, sum)
		}
	}
	if got := c.SupFit(20, 3); got != 2 {
		t.Errorf("SupFit(20,3)=%d, want 2", got)
	}
	if got := c.SupFit(5, 3); got != 1 {
		t.Errorf("SupFit(5,3)=%d, want 1", got)
	}
	if got := c.SupFit(60, 3); got != 3 {
		t.Errorf("SupFit(60,3)=%d, want 3", got)
	}
}

func TestSupRowsFor(t *testing.T) {
	cases := []struct {
		want    []int
		n, h    int
		expects []int
	}{
		{[]int{76, 3}, 2, 80, []int{76, 3}},   // fits: kept as is
		{[]int{76, 3}, 2, 60, []int{56, 3}},   // shorter window: a minimized pane keeps its rows
		{[]int{38, 41}, 2, 40, []int{18, 21}}, // proportional, remainder to the largest
		{nil, 2, 80, []int{40, 39}},           // nothing stored: equal rows
		{[]int{40}, 2, 80, []int{40, 39}},     // stale: another admiral count
		{[]int{1, 1, 1}, 3, 4, nil},           // no room
	}
	for _, tc := range cases {
		got := Default.SupRowsFor(tc.want, tc.n, tc.h)
		if fmt.Sprint(got) != fmt.Sprint(tc.expects) {
			t.Errorf("SupRowsFor(%v, %d, %d) = %v, want %v", tc.want, tc.n, tc.h, got, tc.expects)
		}
	}
}

func TestRenderKeepsAdmiralRows(t *testing.T) {
	lay, _ := Default.Render(Input{W: 300, H: 80, Sups: []string{"%1", "%2"}, SupRows: []int{76, 3}, Ov: "%3"})
	if !strings.Contains(lay, "90x76,0,0,1,90x3,0,77,2") {
		t.Errorf("layout %s does not keep the admiral rows 76/3", lay)
	}
}

// Side panes stack in a full-height column on the edge opposite the
// admirals, outside the wall's width; folded, the column is a thin strip
// and the wall takes the rest (ADR-261).
func TestSideColumn(t *testing.T) {
	cases := []struct {
		name    string
		supSide string
		folded  bool
		side    []string
		wantX   int // the side column's left edge
		wantW   int
	}{
		{"opposite a left admiral", "left", false, []string{"%7"}, 300 - 90, 90},
		{"opposite a right admiral", "right", false, []string{"%7"}, 0, 90},
		{"two stack", "left", false, []string{"%7", "%8"}, 300 - 90, 90},
		{"folded", "left", true, []string{"%7"}, 300 - 3, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default
			c.SupSide, c.SideFolded = tc.supSide, tc.folded
			root := c.Build(Input{W: 300, H: 60, Sups: []string{"%1"}, Ov: "%2", Side: tc.side, Wall: []string{"%3", "%4"}, Preset: "4"})
			place(root)
			rows := len(tc.side) - 1
			for _, id := range tc.side {
				n := leafNode(root, id)
				if n == nil {
					t.Fatalf("no leaf %s", id)
				}
				if n.X != tc.wantX || n.W != tc.wantW {
					t.Errorf("%s at x=%d w=%d, want x=%d w=%d", id, n.X, n.W, tc.wantX, tc.wantW)
				}
				rows += n.H
			}
			if rows != 60 {
				t.Errorf("side column rows+borders = %d, want the full 60", rows)
			}
			ww, _ := c.WallRect(300, 60, true, true)
			if wall := leafNode(root, "%2"); wall.W != ww {
				t.Errorf("overview width %d, want the wall rect's %d", wall.W, ww)
			}
		})
	}
}

// A side pane with a fixed height keeps it and the others share the rest;
// one that would squeeze them below sideRowsMin gives equal rows (ADR-336).
func TestSideHeights(t *testing.T) {
	tests := []struct {
		name string
		rows []int
		n, h int
		want []int
	}{
		{"none fixed", nil, 2, 60, nil},
		{"one fixed", []int{5, 0}, 2, 60, []int{5, 54}},
		{"fixed in the middle", []int{0, 5, 0}, 3, 60, []int{27, 5, 26}},
		{"all fixed, the last takes the rest", []int{5, 5}, 2, 60, []int{5, 54}},
		{"too tall", []int{58, 0}, 2, 60, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sideHeights(tt.rows, tt.n, tt.h); !slices.Equal(got, tt.want) {
				t.Errorf("sideHeights(%v, %d, %d) = %v, want %v", tt.rows, tt.n, tt.h, got, tt.want)
			}
		})
	}
	root := Default.Build(Input{W: 300, H: 60, Ov: "%2", Side: []string{"%7", "%8"}, SideRows: []int{0, 5}, Wall: []string{"%3"}, Preset: "1"})
	place(root)
	if a, b := leafNode(root, "%7"), leafNode(root, "%8"); a.H != 54 || b.H != 5 || b.Y != 55 {
		t.Errorf("side panes %d rows and %d rows at y=%d, want 54 and 5 at y=55", a.H, b.H, b.Y)
	}
}

func leafNode(n *Node, id string) *Node {
	if n.Pane == id {
		return n
	}
	for _, k := range n.Kids {
		if f := leafNode(k, id); f != nil {
			return f
		}
	}
	return nil
}
