package sidepane

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/panels"
)

func TestPanelsBody(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ps := []panels.Panel{
		{Owner: "a1", Name: "notes", Kind: panels.KindText, Text: "# Plan\n- **build** it\n```\nx\n```", Updated: now.Add(-time.Minute)},
		{Owner: "a1", Name: "todo", Title: "To do", Kind: panels.KindList, Items: []string{"one", "two"}, Updated: now},
		{Owner: "a2", Name: "env", Kind: panels.KindKV, Items: []string{"branch: main", "ci: green"}, Pin: true, Updated: now},
		{Owner: "a2", Name: "tests", Kind: panels.KindProgress, Done: 3, Total: 4, Text: "suites", Updated: now},
	}
	got := ansi.Strip(rowsText(panelRows(ps, now, 60)))
	for _, want := range []string{
		"▸ notes · a1 · 1m", "  Plan\n", "  • build it\n", "  x\n",
		"▸ To do · a1", "  • one\n",
		"▸ env · a2 · 0s · pinned", "  branch  main\n", "  ci      green\n",
		"3/4 suites",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("body lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "```") || strings.Contains(got, "**") {
		t.Errorf("markdown markers left:\n%s", got)
	}
}

func TestBarNoTotal(t *testing.T) {
	for _, tc := range [][2]float64{{0, 0}, {5, 0}, {-1, 4}, {9, 4}} {
		if got := ansi.Strip(bar(tc[0], tc[1], 10)); ansi.StringWidth(got) < 10 {
			t.Errorf("bar(%v) = %q", tc, got)
		}
	}
}

func TestLive(t *testing.T) {
	ps := []panels.Panel{{Owner: "on", Name: "a"}, {Owner: "gone", Name: "b"}, {Owner: "gone", Name: "c", Pin: true}, {Owner: panels.AdmiralOwner("main"), Name: "d"}}
	var got []string
	for _, p := range Live(ps, map[string]*board.Agent{"on": {}}) {
		got = append(got, p.Name)
	}
	if strings.Join(got, "") != "acd" {
		t.Errorf("Live kept %v, want a c d", got)
	}
}

func rowsText(rows []Row) string {
	var sb strings.Builder
	for _, r := range rows {
		sb.WriteString(r.Text + "\n")
	}
	return sb.String()
}
