package sessions

import (
	"strings"
	"testing"
)

func TestHandoffText(t *testing.T) {
	req := strings.Repeat("build the thing ", 20)
	ins := "carry on in a fresh session"
	steps := []Step{
		{User: "first ask"},
		{Tool: "bash", Text: "make build", Done: true},
		{Tool: "bash", Text: "go vet ./...", Done: true, Failed: true},
		{Tool: "fleet-fleet_send", Target: "w1", Text: "rebase", Done: false},
	}
	full := Handoff{Request: req, Instruction: ins, Steps: steps, Log: "/x/events.jsonl"}
	keep := Handoff{Request: req, Instruction: ins, Log: "/x/events.jsonl"}.Text(0)
	all := full.Text(1 << 20)
	line := func(i int) string { return turnLine(steps[i]) }

	for _, c := range []struct {
		name    string
		h       Handoff
		budget  int
		want    []string // in this order
		notWant []string
		max     int // 0: no size check
	}{
		{"budget below the must-keep parts keeps them whole and drops every turn", full, 10,
			[]string{"## Original request\n\n" + strings.TrimSpace(req), "## New instruction\n\n" + ins, "## Full log\n\n/x/events.jsonl"},
			[]string{"## Recent turns"}, 0},
		{"exact fit keeps every turn", full, len(all),
			[]string{line(3), line(2), line(1), line(0)}, []string{"left out"}, len(all)},
		{"one byte short drops the oldest first, and more to make room for the note", full, len(all) - 1,
			[]string{line(3), line(2), "(2 older turns left out", "## Full log"}, []string{line(0), line(1)}, len(all) - 1},
		{"tight budget keeps only the newest", full, len(keep) + 2 + len("## Recent turns\n\n") + len("(3 older turns left out: see the full log)\n") + len(line(3)) + 1,
			[]string{line(3), "(3 older turns left out", "## Full log"}, []string{line(2)}, 0},
		{"outcomes are one line each", full, 1 << 20,
			[]string{`- fleet_send w1: "rebase" → not finished`, `- bash: "go vet ./..." → failed`, `- bash: "make build" → ok`, `- user: "first ask"`}, nil, 0},
		{"state stays whole at the top of recent turns", Handoff{Request: "r", State: "branch fleet/x", Steps: steps, Log: "l"}, 10,
			[]string{"## Original request\n\nr", "## Recent turns\n\nbranch fleet/x", "## Full log\n\nl"}, []string{line(3)}, 0},
		{"empty parts are left out", Handoff{Instruction: ins}, 100,
			[]string{"## New instruction"}, []string{"## Original request", "## Full log", "## Recent turns"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := c.h.Text(c.budget)
			at := 0
			for _, w := range c.want {
				i := strings.Index(got[at:], w)
				if i < 0 {
					t.Fatalf("missing or out of order %q in:\n%s", w, got)
				}
				at += i + len(w)
			}
			for _, w := range c.notWant {
				if strings.Contains(got, w) {
					t.Errorf("has %q:\n%s", w, got)
				}
			}
			if c.max > 0 && len(got) > c.max {
				t.Errorf("%d bytes, budget %d", len(got), c.max)
			}
		})
	}
}

func TestHandoffBudget(t *testing.T) {
	for _, c := range []struct {
		env  string
		want int
	}{{"", DefaultHandoffBudget}, {"8000", 8000}, {"0", DefaultHandoffBudget}, {"x", DefaultHandoffBudget}} {
		t.Setenv("FLEET_HANDOFF_BUDGET", c.env)
		if got := HandoffBudget(); got != c.want {
			t.Errorf("%q: %d, want %d", c.env, got, c.want)
		}
	}
}
