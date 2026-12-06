package page_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/trix"
)

// container matches the last opening <header> or <body> tag before the h1.
var container = regexp.MustCompile(`<(header|body)[\s>]`)

// TestNoKickerAboveTitle: the rendered brief page and trix catalog put
// nothing before the h1 in its header (the no-kicker rule). When
// FLEET_EYEBROW names agent-hub's style-lint eyebrow.py, the pages must also
// pass it, since artifact publish refuses what it flags.
func TestNoKickerAboveTitle(t *testing.T) {
	b, err := page.Load("../../examples/page-brief.json")
	if err != nil {
		t.Fatal(err)
	}
	brief, err := page.Render(b, "v1")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := trix.HTML(trix.Catalog{Built: time.Unix(0, 0), Tricks: []trix.Trick{
		{ID: "adr-1", Kind: trix.KindADR, Name: "A trick", Problem: "a problem", How: "do it", Tags: []string{"x"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for name, html := range map[string][]byte{"page": brief, "trix": cat} {
		t.Run(name, func(t *testing.T) {
			s := string(html)
			h1 := strings.Index(s, "<h1")
			if h1 < 0 {
				t.Fatal("no h1")
			}
			open := container.FindAllStringIndex(s[:h1], -1)
			if len(open) == 0 {
				t.Fatal("no header or body before the h1")
			}
			start := open[len(open)-1][0]
			start += strings.Index(s[start:], ">") + 1
			if before := strings.TrimSpace(s[start:h1]); before != "" {
				t.Errorf("element before the h1: %q", before)
			}
			eyebrow(t, html)
		})
	}
}

func eyebrow(t *testing.T, html []byte) {
	t.Helper()
	script := os.Getenv("FLEET_EYEBROW")
	if script == "" {
		return
	}
	f := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(f, html, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "python3", script, f).CombinedOutput()
	if err != nil {
		t.Errorf("eyebrow.py: %v\n%s", err, out)
	}
}
