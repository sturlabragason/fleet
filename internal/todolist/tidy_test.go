package todolist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const tidyList = `# Todo: admiral main

- [ ] Work
  - [ ] Demo
    - [ ] ask: [aaaaaaaa] close port 22 now or after the demo
    - [ ] ask: [aaaaaaaa] close port 22 after the demo
    - [ ] promise: [bbbbbbbb] relay the check (merged [cccccccc])
    - [ ] request: [dddddddd] storage needs
    - [ ] no id here
    - [x] ask: [eeeeeeee] already ticked
  - [ ] Emptied project
    - [x] ask: [ffffffff] closed
`

func TestTidy(t *testing.T) {
	open := func(id string) bool { return id == "aaaaaaaa" || id == "cccccccc" }
	for _, c := range []struct {
		name, only string
		want       []string // ticked lines' text prefixes
	}{
		{"all", "", []string{"ask: [aaaaaaaa] close port 22 now", "request: [dddddddd]"}},
		{"only a closed id", "dddddddd", []string{"request: [dddddddd]"}},
		{"only an open id", "bbbbbbbb", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.md")
			if err := os.WriteFile(path, []byte(tidyList), 0o600); err != nil {
				t.Fatal(err)
			}
			dry, err := Tidy(path, open, c.only, false)
			if b, _ := os.ReadFile(path); err != nil || string(b) != tidyList {
				t.Fatalf("dry run changed the file or failed: %v", err)
			}
			got, err := Tidy(path, open, c.only, true)
			if err != nil || len(got) != len(c.want) || len(dry) != len(got) {
				t.Fatalf("got %+v, dry %+v, %v", got, dry, err)
			}
			l, _, _ := Read(path)
			for i, w := range c.want {
				if !strings.HasPrefix(got[i].Text, w) {
					t.Errorf("tick %d = %q, want %q", i, got[i].Text, w)
				}
			}
			if n := len(l.Open()); n != 8-len(c.want) {
				t.Errorf("%d open after tidy, want %d", n, 8-len(c.want))
			}
		})
	}
}

func TestAddSkipsAnOpenID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.md")
	if err := os.WriteFile(path, []byte(tidyList), 0o600); err != nil {
		t.Fatal(err)
	}
	err := Add(path, "admiral main", []Entry{
		{Text: "ask: [aaaaaaaa] close port 22, reworded"}, // open line has it
		{Text: "ask: [eeeeeeee] reopened wording"},        // only a ticked line has it
		{Text: "ask: new, no id"},
	})
	b, _ := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "reworded") || !strings.Contains(string(b), "reopened wording") || !strings.Contains(string(b), "new, no id") {
		t.Fatalf("%v:\n%s", err, b)
	}
}

func TestRecent(t *testing.T) {
	l := Parse(tidyList)
	rank := func(s string) int64 {
		if strings.Contains(s, "bbbbbbbb") {
			return 1
		}
		return 0
	}
	skip := func(s string) bool { return strings.Contains(s, "dddddddd") }
	got, more, hidden := l.Recent(3, rank, skip)
	want := []string{"promise: [bbbbbbbb]", "no id here", "ask: [aaaaaaaa] close port 22 after"}
	if more != 1 || hidden != 1 || len(got) != 3 {
		t.Fatalf("got %+v, more %d, hidden %d", got, more, hidden)
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i].Text, w) || got[i].Depth != 0 {
			t.Errorf("%d = %+v, want %q", i, got[i], w)
		}
	}
}
