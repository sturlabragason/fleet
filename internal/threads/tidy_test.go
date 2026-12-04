package threads

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/recall"
)

func TestTaskTitle(t *testing.T) {
	cases := []struct{ name, prompt, want string }{
		{"rules block then the task", "Rules:\n- Fix it, don't file an issue.\n- Run it all the way through.\n\nYou own ADR-153. Sturla wants a visual way to review his threads (fleet_thread). Today it's a list.", "Sturla wants a visual way to review his threads (fleet_thread)."},
		{"role sentence first", "You are a team lead. Deadline: the quota ends tonight. Build the launcher page for Fable.", "Build the launcher page for Fable."},
		{"skill line first", "Use the fable-brief skill for this task.\n\nRules:\n- Follow FRAMEWORK.md.\n\nBuild one overview artifact for a new colleague. Sturla onboards them tomorrow.", "Build one overview artifact for a new colleague."},
		{"instruction sentences then a label", "Read-only review. Do not write prompts and do not draw anything.\n\nContext: Sturla wants C4 diagrams for the deliverables.", "Sturla wants C4 diagrams for the deliverables."},
		{"semicolon instructions", "Sturla will discuss this with you directly in this pane. Read-only until he decides; don't install a model.\n\nTopic: better recall over his chat history", "better recall over his chat history"},
		{"a long line ending in a colon is the task", "You own ADR-151. Sturla can't see a usage bar in ACP panes. In a tool's own TUI he sees a status line like:\n`5h 100%`", "Sturla can't see a usage bar in ACP panes."},
		{"a one-line card goal", "Fix the API timeout", "Fix the API timeout"},
		{"numbered list is skipped", "Do this:\n1. Survey first.\n2. Then build.", ""},
		{"nothing but rules", "Rules:\n- Never log into a closed week.", ""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := taskTitle(c.prompt); got != c.want {
				t.Errorf("taskTitle = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSubagentsFoldIntoParent(t *testing.T) {
	const proj = "/h/.claude/projects/-w-p/"
	parent := recall.Session{At: now.Add(-3 * time.Hour), Dir: "/w/p", Title: "Launch a business that makes money", Path: proj + "pid.jsonl", Messages: 30}
	sub := func(n string, ago time.Duration) recall.Session {
		return recall.Session{At: now.Add(-ago), Dir: "/w/p", Title: "Focused web research only. Do NOT spawn subagents", Path: proj + "pid/subagents/agent-" + n + ".jsonl", Messages: 50}
	}
	orphan := recall.Session{At: now.Add(-time.Hour), Dir: "/w/p", Title: "Read-only skim of the repo docs", Path: proj + "gone/subagents/agent-c.jsonl", Messages: 40}
	v := derive(inputs{Sessions: []recall.Session{parent, sub("a", 2*time.Hour), sub("b", time.Hour), orphan}}, nil, Config{}, now)
	if len(v.Threads) != 1 {
		t.Fatalf("threads: %v", ids(v.Threads))
	}
	th := v.Threads[0]
	if th.Title != parent.Title || !th.Touched.Equal(now.Add(-time.Hour)) || th.State != Active {
		t.Errorf("parent thread: title %q touched %v state %q", th.Title, th.Touched, th.State)
	}
}

func TestLinksAndLastState(t *testing.T) {
	in := inputs{Reports: []recall.Msg{
		rep("a", "progress: draft at https://pages.example/a-draft/.\nsee https://github.com/o/r/pull/1)", 3*time.Hour),
		rep("a", "question: pick one on https://pages.example/a-pick/\nalso https://pages.example/a-draft/", 2*time.Hour),
		rep("a", "blocked: stuck: no output for 20 min", time.Hour),
	}}
	th := derive(in, nil, Config{}, now).Threads[0]
	want := []string{"https://pages.example/a-pick/", "https://pages.example/a-draft/", "https://github.com/o/r/pull/1"}
	if strings.Join(th.Links, " ") != strings.Join(want, " ") {
		t.Errorf("links %q, want %q", th.Links, want)
	}
	if th.LastState != "question" || th.Title != "pick one on https://pages.example/a-pick/" {
		t.Errorf("last state %q title %q", th.LastState, th.Title)
	}
}
