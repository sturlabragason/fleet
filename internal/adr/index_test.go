package adr

import (
	"strings"
	"testing"
)

const indexDesign = `## 14. Decisions

**ADR-2: Textual for the overview** (R3). *Replaced by ADR-10.*
Decision: the overview is a Textual app. Why: CSS.

**ADR-9: a plan** (§6) — proposed 2026-11-01.

**Decision.**
(a) *Seam.* risky actions become cards; more text.

**ADR-10: Go, one binary** (R9). *Replaces ADR-7 and ADR-8.*
Decision: write it in Go; one binary.

**ADR-7: old one**
Why: no decision here.

## 15. Tests

Decision: not part of ADR-7.
`

func TestEntriesReadTitleStatusAndGist(t *testing.T) {
	got := Entries(indexDesign, entry)
	want := []Entry{
		{N: 2, Title: "Textual for the overview", Status: "replaced by ADR-10", Gist: "the overview is a Textual app"},
		{N: 9, Title: "a plan", Status: "proposed", Gist: "risky actions become cards"},
		{N: 10, Title: "Go, one binary", Status: "accepted", Gist: "write it in Go"},
		{N: 7, Title: "old one", Status: "replaced by ADR-10"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries %+v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestRenderIndexClipsLongLines(t *testing.T) {
	long := strings.Repeat("word ", 60)
	out := RenderIndex("DESIGN.md", "docs/adr-index.md", []Entry{
		{N: 1, Title: "short", Status: "accepted", Gist: long},
		{N: 2, Title: strings.Repeat("t", 140), Status: "accepted", Gist: "dropped"},
	})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	tail := lines[len(lines)-2:]
	if !strings.HasSuffix(tail[0], "…") || len([]rune(tail[0])) > lineMax {
		t.Errorf("long gist not clipped to %d runes: %q", lineMax, tail[0])
	}
	if strings.Contains(tail[1], "dropped") {
		t.Errorf("gist kept with no room left: %q", tail[1])
	}
}
