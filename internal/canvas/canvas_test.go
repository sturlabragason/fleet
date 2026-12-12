package canvas

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/acp"
)

func TestPutListNewest(t *testing.T) {
	home := t.TempDir()
	if _, err := Put(home, "a1", "old.html", []byte("1")); err != nil {
		t.Fatal(err)
	}
	p, err := Put(home, "a1", "new.html", []byte("2"))
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := Put(home, "a2", "x.png", []byte("3")); err != nil {
		t.Fatal(err)
	}
	items, err := List(home)
	if err != nil || len(items) != 3 {
		t.Fatalf("List = %v, %v", items, err)
	}
	newest := Newest(items)
	if len(newest) != 2 || newest[0].Name != "new.html" || newest[0].Kind() != "html" {
		t.Fatalf("Newest = %+v", newest)
	}
	if newest[1].Kind() != "image" {
		t.Errorf("x.png kind = %s", newest[1].Kind())
	}
}

func TestBadNames(t *testing.T) {
	for _, n := range []string{"", ".hidden", "../x", "a/b", `a\b`, ".."} {
		if _, err := Put(t.TempDir(), "a1", n, nil); !errors.Is(err, ErrBadName) {
			t.Errorf("Put name %q: %v", n, err)
		}
		if _, err := Put(t.TempDir(), n, "x.html", nil); !errors.Is(err, ErrBadName) {
			t.Errorf("Put agent %q: %v", n, err)
		}
	}
}

func TestPutBlock(t *testing.T) {
	home := t.TempDir()
	now := time.UnixMilli(42)
	cases := []struct {
		b    acp.ContentBlock
		want string
	}{
		{acp.ImageBlock("image/png", []byte("png"), ""), "image-42.png"},
		{acp.ImageBlock("image/png", []byte("png"), "file:///tmp/shot.png"), "shot.png"},
		{acp.ContentBlock{Type: "resource", Resource: &acp.EmbeddedResource{URI: "file:///w/chart.html", Text: "<p>"}}, "chart.html"},
		{acp.ContentBlock{Type: "resource", Resource: &acp.EmbeddedResource{URI: "mem://", MimeType: "text/html", Blob: "PHA+"}}, "resource-42.html"},
	}
	for _, c := range cases {
		p, err := PutBlock(home, "a1", c.b, now)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := Path(home, "a1", c.want)
		if p != want {
			t.Errorf("PutBlock = %s, want %s", p, want)
		}
	}
}
