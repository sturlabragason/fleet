package panels

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClean(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"\x1b[31mred\x1b[0m", "red"},
		{"\x1b]0;pwned\x07title", "title"},
		{"\x1b]8;;https://evil\x1b\\link\x1b]8;;\x1b\\", "link"},
		{"a\rb\x00c\x7fd\u009be", "abcde"},
		{"left\u202eright\u2066x", "leftrightx"},
		{"two\nlines\tand tab", "two\nlines    and tab"},
		{"dangling\x1b", "dangling"},
	} {
		if got := Clean(tc.in); got != tc.want {
			t.Errorf("Clean(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPutLimits(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	put := func(p Panel, at time.Time) error {
		t.Helper()
		_, err := Put(home, p, at)
		return err
	}
	for _, tc := range []struct {
		p    Panel
		want string
	}{
		{Panel{Owner: "a", Name: "Bad Name"}, "name must be"},
		{Panel{Owner: "../x", Name: "n"}, "bad owner"},
		{Panel{Owner: "a", Name: "n", Kind: "html"}, "kind must be"},
		{Panel{Owner: "a", Name: "n", Text: strings.Repeat("x", MaxText+1)}, "over 4000"},
		{Panel{Owner: "a", Name: "n", Kind: KindList, Items: make([]string, MaxItems+1)}, "over 40"},
		{Panel{Owner: "a", Name: "n", Kind: KindProgress, Done: 1}, "max > 0"},
	} {
		if err := put(tc.p, now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Put(%+v) = %v, want %q", tc.p, err, tc.want)
		}
	}
	if err := put(Panel{Owner: "a", Name: "p0", Title: "\x1b[2Jhi\nthere"}, now); err != nil {
		t.Fatal(err)
	}
	if ps, _ := List(home); ps[0].Title != "hi there" {
		t.Errorf("title %q, want escapes and newline gone", ps[0].Title)
	}
	if err := put(Panel{Owner: "a", Name: "p0"}, now.Add(time.Second)); err == nil || !strings.Contains(err.Error(), "at most every") {
		t.Errorf("second put within MinInterval: %v", err)
	}
	if err := put(Panel{Owner: "a", Name: "p0", Text: "v2"}, now.Add(MinInterval)); err != nil {
		t.Errorf("put after MinInterval: %v", err)
	}
	for i := 1; i < PerOwner; i++ {
		if err := put(Panel{Owner: "a", Name: "p" + string(rune('0'+i))}, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := put(Panel{Owner: "a", Name: "extra"}, now); err == nil || !strings.Contains(err.Error(), "the most one owner") {
		t.Errorf("over PerOwner: %v", err)
	}
	ps, err := List(home)
	if err != nil || len(ps) != PerOwner || ps[0].Text != "v2" {
		t.Fatalf("List = %+v, %v", ps, err)
	}
}

// A file not written by Put (bad owner, escape in the name, no max) is skipped.
func TestListSkipsInvalidFiles(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(Dir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{
		"x~a.json": `{"owner":"admiral.\u001b]0;pwn\u0007","name":"a","kind":"text"}`,
		"x~b.json": `{"owner":"x","name":"\u001b[2J","kind":"text"}`,
		"x~c.json": `{"owner":"x","name":"c","kind":"progress"}`,
		"x~d.json": `{"owner":"x","name":"d","kind":"text","text":"ok"}`,
	} {
		if err := os.WriteFile(filepath.Join(Dir(home), f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ps, err := List(home)
	if err != nil || len(ps) != 1 || ps[0].Name != "d" {
		t.Fatalf("List = %+v, %v; want only d", ps, err)
	}
}

func TestDropOwnerKeepsPinned(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	for _, p := range []Panel{{Owner: "a", Name: "x"}, {Owner: "a", Name: "y", Pin: true}, {Owner: "b", Name: "x"}} {
		if _, err := Put(home, p, now); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := DropOwner(home, "a"); n != 1 || err != nil {
		t.Fatalf("DropOwner = %d, %v", n, err)
	}
	ps, _ := List(home)
	var got []string
	for _, p := range ps {
		got = append(got, p.Owner+"/"+p.Name)
	}
	if strings.Join(got, " ") != "a/y b/x" {
		t.Errorf("left %v", got)
	}
	if err := Remove(home, "a", "x"); err == nil {
		t.Error("removing a dropped panel succeeded")
	}
}
