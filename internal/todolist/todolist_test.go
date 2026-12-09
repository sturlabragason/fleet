package todolist

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestAddKeepsListAndSkipsDuplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admiral", "main.md")
	if err := Add(path, "admiral main", []string{"ask: pick a date", "", "promise: open the PR"}); err != nil {
		t.Fatal(err)
	}
	if err := Add(path, "admiral main", []string{"ask:  pick a date", "request: page v2"}); err != nil {
		t.Fatal(err)
	}
	l, ok, err := Read(path)
	var got []string
	for _, i := range l {
		got = append(got, i.Text)
	}
	if want := []string{"ask: pick a date", "promise: open the PR", "request: page v2"}; !ok || err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q (%v, %v), want %q", got, ok, err, want)
	}
}

func TestParseNestsAndCounts(t *testing.T) {
	tests := []struct {
		name, text, summary string
		depths              []int
	}{
		{"nested in order", "# Todo: w\n\nprose\n- [x] plan\n  - [ ] edit gate\n\t- [X] tests\n    - [ ] deep\n* [ ] ship\n",
			"3/5 open, next: edit gate", []int{0, 1, 1, 2, 0}},
		{"all ticked", "- [x] a\n  - [x] b\n", "all 2 done", []int{0, 1}},
		{"no boxes", "- a\n[ ] b\n", "all 0 done", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := Parse(tc.text)
			var ds []int
			for _, i := range l {
				ds = append(ds, i.Depth)
			}
			if !slices.Equal(ds, tc.depths) || l.Summary() != tc.summary {
				t.Fatalf("depths %v summary %q", ds, l.Summary())
			}
		})
	}
}

func TestSeedReadRoundTrip(t *testing.T) {
	p := AgentPath(t.TempDir(), "w")
	if _, ok, err := Read(p); ok || err != nil {
		t.Fatalf("missing list: ok %v err %v", ok, err)
	}
	if err := Seed(p, "w", "fix the gate"); err != nil {
		t.Fatal(err)
	}
	l, ok, err := Read(p)
	if !ok || err != nil || l.Summary() != "1/1 open, next: fix the gate" {
		t.Fatalf("seeded: %v %v %q", ok, err, l.Summary())
	}
	if got := l.Lines(0); !slices.Equal(got, []string{"- [ ] fix the gate"}) {
		t.Fatalf("lines %q", got)
	}
	if filepath.Base(filepath.Dir(AdmiralPath("/h", "main"))) != "admiral" {
		t.Fatal("admiral lists live apart from agents'")
	}
}

// #65: a done ticks the seeded goal, the first item, once its children are
// ticked; any other open box still counts, also one that replaced the goal.
func TestOpenAtDoneSkipsSeededGoal(t *testing.T) {
	tests := []struct {
		name, text string
		open       []string
	}{
		{"seed only", "- [ ] goal\n", nil},
		{"seed with ticked steps", "- [ ] goal\n  - [x] a\n    - [x] b\n", nil},
		{"open step under seed", "- [ ] goal\n  - [x] a\n  - [ ] b\n", []string{"goal", "b"}},
		{"open item after seed", "- [ ] goal\n  - [x] a\n- [ ] tweak\n", []string{"tweak"}},
		{"ticked seed, open step", "- [x] goal\n  - [ ] a\n", []string{"a"}},
		{"first item is not the goal", "- [ ] write it\n- [x] docs\n", []string{"write it"}},
		{"empty", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, i := range Parse(tc.text).OpenAtDone("goal") {
				got = append(got, i.Text)
			}
			if !slices.Equal(got, tc.open) {
				t.Fatalf("open %q, want %q", got, tc.open)
			}
		})
	}
}
