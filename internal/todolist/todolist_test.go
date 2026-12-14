package todolist

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAddKeepsListAndSkipsDuplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admiral", "main.md")
	if err := Add(path, "admiral main", []Entry{{Text: "ask: pick a date"}, {}, {Text: "promise: open the PR"}}); err != nil {
		t.Fatal(err)
	}
	if err := Add(path, "admiral main", []Entry{{Text: "ask:  pick a date"}, {Text: "request: page v2"}}); err != nil {
		t.Fatal(err)
	}
	l, ok, err := Read(path)
	var got []string
	for _, i := range l {
		got = append(got, i.Text)
	}
	if want := []string{"Inbox", "Inbox", "ask: pick a date", "promise: open the PR", "request: page v2"}; !ok || err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q (%v, %v), want %q", got, ok, err, want)
	}
}

func TestAddFilesUnderAreaAndProject(t *testing.T) {
	const tree = "# Todo: admiral main\n\n" +
		"- [ ] Acme Platform\n" +
		"  - [ ] Billing Wave 1 demo (Tue 15 Dec)\n" +
		"    - [ ] ask: sign in\n" +
		"      note under it\n" +
		"  - [ ] Service catalogue\n" +
		"    - [ ] PR 42\n" +
		"- [ ] Bjørnsen / Ltd\n" +
		"  - [ ] Estimates and deck\n" +
		"    - [ ] slide 16\n"
	tests := []struct {
		name string
		in   Entry
		want string // the list after tree's first line with "+ " marking added lines
	}{
		{"place matches area and project", Entry{"acme.2-wave1-billing", "ask: add Dana"},
			"- [ ] Acme Platform\n  - [ ] Billing Wave 1 demo (Tue 15 Dec)\n    - [ ] ask: sign in\n      note under it\n+    - [ ] ask: add Dana\n  - [ ] Service catalogue\n    - [ ] PR 42\n- [ ] Bjørnsen / Ltd\n  - [ ] Estimates and deck\n    - [ ] slide 16\n"},
		{"folded area, new project", Entry{"bjornsen.servicedesk", "promise: remind Lee"},
			"- [ ] Acme Platform\n  - [ ] Billing Wave 1 demo (Tue 15 Dec)\n    - [ ] ask: sign in\n      note under it\n  - [ ] Service catalogue\n    - [ ] PR 42\n- [ ] Bjørnsen / Ltd\n  - [ ] Estimates and deck\n    - [ ] slide 16\n+  - [ ] Servicedesk\n+    - [ ] promise: remind Lee\n"},
		{"new area", Entry{"globex.offers", "ask: contracting party"},
			"- [ ] Acme Platform\n  - [ ] Billing Wave 1 demo (Tue 15 Dec)\n    - [ ] ask: sign in\n      note under it\n  - [ ] Service catalogue\n    - [ ] PR 42\n- [ ] Bjørnsen / Ltd\n  - [ ] Estimates and deck\n    - [ ] slide 16\n+- [ ] Globex\n+  - [ ] Offers\n+    - [ ] ask: contracting party\n"},
		{"no place, text matches a project", Entry{"", "ask: service catalogue Excel sheet 2"},
			"- [ ] Acme Platform\n  - [ ] Billing Wave 1 demo (Tue 15 Dec)\n    - [ ] ask: sign in\n      note under it\n  - [ ] Service catalogue\n    - [ ] PR 42\n+    - [ ] ask: service catalogue Excel sheet 2\n- [ ] Bjørnsen / Ltd\n  - [ ] Estimates and deck\n    - [ ] slide 16\n"},
		{"no place, no match: Inbox", Entry{"", "answer the user's message: hi"},
			"- [ ] Acme Platform\n  - [ ] Billing Wave 1 demo (Tue 15 Dec)\n    - [ ] ask: sign in\n      note under it\n  - [ ] Service catalogue\n    - [ ] PR 42\n- [ ] Bjørnsen / Ltd\n  - [ ] Estimates and deck\n    - [ ] slide 16\n+- [ ] Inbox\n+  - [ ] Inbox\n+    - [ ] answer the user's message: hi\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.md")
			if err := os.WriteFile(path, []byte(tree), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := Add(path, "admiral main", []Entry{tc.in}); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := "# Todo: admiral main\n\n" + strings.ReplaceAll(strings.ReplaceAll(tc.want, "\n+", "\n"), "+- ", "- ")
			if string(b) != want {
				t.Fatalf("got\n%s\nwant\n%s", b, want)
			}
		})
	}
}

func TestAddFlatListTasksAreNoHeadings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.md")
	if err := os.WriteFile(path, []byte("# Todo: admiral main\n\n- [ ] ask: review the acme billing PR\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Add(path, "admiral main", []Entry{{"acme.2-wave1-billing", "ask: add Dana"}, {"", "ask: billing sign-in"}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	want := "# Todo: admiral main\n\n- [ ] ask: review the acme billing PR\n- [ ] Acme\n  - [ ] Wave1 billing\n    - [ ] ask: add Dana\n    - [ ] ask: billing sign-in\n"
	if string(b) != want {
		t.Fatalf("got\n%s\nwant\n%s", b, want)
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
