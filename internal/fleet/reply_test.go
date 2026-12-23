package fleet

import (
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/status"
)

func TestGate(t *testing.T) {
	t.Parallel()
	menu := Pending{Question: "Allow write to go.mod?", Options: []string{"1. Yes", "2. No"}}
	bare := Pending{Options: []string{"1. Yes, I trust this folder", "2. No, exit"}}
	ls := Pending{Question: "Do you want to proceed?", Target: "ls -la", Options: []string{"1. Yes", "2. No"}}
	rm := ls
	rm.Target = "rm -rf build"
	tests := []struct {
		name   string
		now    Pending
		expect string
		bad    string // "" = allowed; else a substring of the refusal
	}{
		{"same prompt", menu, "Allow write to go.mod? | 1. Yes | 2. No", ""},
		{"question changed", menu, "Allow write to main.go? | 1. Yes | 2. No", "prompt changed: now 'Allow write to go.mod? | 1. Yes | 2. No'"},
		{"options changed under the same question", menu, "Allow write to go.mod? | 1. Yes | 2. Yes, always | 3. No", "prompt changed"},
		{"question alone is not enough", menu, "Allow write to go.mod?", "prompt changed"},
		{"options only, same", bare, "1. Yes, I trust this folder | 2. No, exit", ""},
		{"options changed", bare, "1. Yes | 2. No", "prompt changed"},
		{"report", Pending{Question: "Teal or blue?", Report: "question"}, "Teal or blue?", ""},
		{"no expect", menu, "", "expect is required"},
		{"same command", ls, "Do you want to proceed? | ls -la | 1. Yes | 2. No", ""},
		{"same question, another command", rm, ls.Expect(), "prompt changed: now 'Do you want to proceed? | rm -rf build | 1. Yes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Gate(tt.now, tt.expect)
			switch {
			case tt.bad == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tt.bad != "" && (err == nil || !strings.Contains(err.Error(), tt.bad)):
				t.Fatalf("got %v, want a refusal with %q", err, tt.bad)
			}
		})
	}
}

// pick binds a pick to the target on screen and never approves a cut-off
// one (ADR-357); a deny still goes through.
func TestPick(t *testing.T) {
	t.Parallel()
	rm := status.Menu{Question: "Do you want to proceed?", Target: "rm -rf build", Options: []string{"1. Yes", "2. No"}}
	cut := rm
	cut.Target, cut.Cut = "rm -rf build && git push --fo…", true
	plain := status.Menu{Question: "Allow write to go.mod?", Options: []string{"1. Yes", "2. No"}}
	tests := []struct {
		name   string
		m      status.Menu
		option int
		expect string
		bad    string
	}{
		{"whole prompt", rm, 1, rm.Text(), ""},
		{"question and command, spacing aside", rm, 1, "do you want to proceed?|  rm -rf  build", ""},
		{"the command alone", rm, 1, "rm -rf build", "prompt changed"},
		{"a longer command's yes", rm, 1, "Do you want to proceed? | rm -rf build/cache | 1. Yes | 2. No", "prompt changed"},
		{"the question alone", rm, 1, "Do you want to proceed?", "prompt changed: now 'Do you want to proceed? | rm -rf build"},
		{"another command", rm, 1, "Do you want to proceed? | ls -la | 1. Yes | 2. No", "prompt changed"},
		{"no expect with a target", rm, 1, "", "pass expect"},
		{"cut-off approve", cut, 1, cut.Text(), "cut off"},
		{"cut-off deny", cut, 2, cut.Text(), ""},
		{"no target: part of the question", plain, 1, "go.mod", ""},
		{"no target: no expect", plain, 1, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := pick(tt.m, tt.option, tt.expect, status.Approves(tt.m.Options[tt.option-1]))
			switch {
			case tt.bad == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tt.bad != "" && (err == nil || !strings.Contains(err.Error(), tt.bad)):
				t.Fatalf("got %v, want a refusal with %q", err, tt.bad)
			}
		})
	}
}
