package main

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/keys"
	"github.com/sturlabragason/fleet/internal/threads"
)

var cliT0 = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

func cliView() threads.View {
	return threads.View{Now: cliT0, Active: 1, Quiet: 1, Focus: "epic", Threads: []threads.Thread{
		{ID: "epic", Title: "Threads", Area: "fleet-web", State: threads.Active, Touched: cliT0.Add(-3 * time.Hour), Live: "tm-cli", Today: 90 * time.Minute},
		{ID: "cli", Title: "CLI surface", Area: "fleet-web", State: threads.Paused, Parent: "epic", Next: "write the recipes"},
		{ID: "old", Title: "Old refactor", Area: "app", State: threads.Quiet, Touched: cliT0.Add(-72 * time.Hour)},
	}, Ideas: []threads.Idea{{Text: "export as svg", Seen: 3, Promoted: true}}}
}

// cliFake points the engine seams at v, captures stdout and records writes.
func cliFake(t *testing.T, v threads.View) (*bytes.Buffer, *[]string) {
	t.Helper()
	t.Setenv("FLEET_HOME", t.TempDir())
	var out bytes.Buffer
	var calls []string
	snap, park, idea, stdout, stdin := cliThrSnapshot, cliThrPark, cliThrAddIdea, cliStdout, cliStdin
	t.Cleanup(func() {
		cliThrSnapshot, cliThrPark, cliThrAddIdea, cliStdout, cliStdin = snap, park, idea, stdout, stdin
	})
	cliThrSnapshot = func(context.Context, string, time.Time) (threads.View, error) { return v, nil }
	cliThrPark = func(_ context.Context, _, id, next string) error {
		calls = append(calls, "park "+id+"|"+next)
		return nil
	}
	cliThrAddIdea = func(_ context.Context, _, text, from, _ string) (threads.Idea, error) {
		calls = append(calls, "idea "+from+"|"+text)
		return threads.Idea{Text: text, Seen: 1}, nil
	}
	cliStdout = &out
	return &out, &calls
}

func TestFleetTree(t *testing.T) {
	got := ansi.Strip(renderTree(cliView(), false))
	for _, w := range []string{"threads: 1 active · 1 quiet · 0 paused", "\napp\n", "\nfleet-web\n", "Threads · tm-cli · 3h · in focus", "CLI surface", "next: write the recipes", "└─ "} {
		if !strings.Contains(got, w) {
			t.Errorf("tree lacks %q:\n%s", w, got)
		}
	}
	// The child sits under its parent: indented one level.
	if !strings.Contains(got, "   └─ paused  CLI surface") {
		t.Errorf("child not under its parent:\n%s", got)
	}
	out, _ := cliFake(t, cliView())
	if err := cmdTree([]string{"--mermaid"}); err != nil || !strings.HasPrefix(out.String(), "graph LR\n") || !strings.Contains(out.String(), "t_epic --> t_cli") {
		t.Fatalf("tree --mermaid: %v\n%s", err, out)
	}
}

func TestFleetThreadsVerbs(t *testing.T) {
	out, calls := cliFake(t, cliView())
	if err := cmdThreads([]string{"pause", "epic", "finish", "the", "day", "section"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*calls, ","); got != "park epic|finish the day section" {
		t.Fatalf("park calls %q", got)
	}
	if !strings.Contains(out.String(), "tm-cli still runs on it: fleet park tm-cli") {
		t.Fatalf("park output %q", out)
	}
	if err := cmdThreads([]string{"letgo", "old"}); err == nil || !strings.Contains(err.Error(), "why") {
		t.Fatalf("letgo without a reason: %v", err)
	}
	if err := cmdThreads([]string{"show", "nothing-like-it"}); err == nil {
		t.Fatal("show of an unknown thread")
	}
	out.Reset()
	if err := cmdThreads([]string{"--json"}); err != nil || !strings.Contains(out.String(), `"id": "epic"`) {
		t.Fatalf("--json: %v %s", err, out)
	}
	out.Reset()
	if err := cmdThreads([]string{"--all"}); err != nil || !strings.Contains(out.String(), "old [quiet] Old refactor · 3d") || !strings.Contains(out.String(), "export as svg (seen 3×, from ) ★") {
		t.Fatalf("--all: %v\n%s", err, out)
	}
}

// The card has the resume line already; show printed it twice.
func TestFleetThreadsShowResumeOnce(t *testing.T) {
	v := cliView()
	v.Threads[0].Resume = "fleet wake tm-cli"
	out, _ := cliFake(t, v)
	if err := cmdThreads([]string{"show", v.Threads[0].ID}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "resume: "); n != 1 {
		t.Fatalf("resume lines: %d\n%s", n, out)
	}
}

func TestFleetIdea(t *testing.T) {
	out, calls := cliFake(t, cliView())
	cliStdin = strings.NewReader("  try a smaller popup \n")
	if err := cmdIdea(nil); err != nil {
		t.Fatal(err)
	}
	if err := cmdIdea([]string{"sync", "to", "the", "phone"}); err != nil {
		t.Fatal(err)
	}
	cliStdin = strings.NewReader("\n")
	if err := cmdIdea(nil); err != nil {
		t.Fatal(err)
	}
	if err := cmdIdea([]string{"--help"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*calls, ","); got != "idea popup|try a smaller popup,idea cli|sync to the phone" {
		t.Fatalf("idea calls %q", got)
	}
	if !strings.Contains(out.String(), "idea noted") {
		t.Fatalf("output %q", out)
	}
}

func TestThreadsDaySection(t *testing.T) {
	got := renderThreadsDay(cliView())
	for _, w := range []string{"## Threads\n", "Active threads: 1 · 1h30m0s today", "epic [active] Threads", "Ideas worth a look:\n- export as svg (seen 3×)"} {
		if !strings.Contains(got, w) {
			t.Errorf("day lacks %q:\n%s", w, got)
		}
	}
	// A busy day lists at most three active threads, then points at the rest.
	busy := threads.View{Now: cliT0}
	for i := range 7 {
		busy.Threads = append(busy.Threads, threads.Thread{ID: fmt.Sprintf("t%d", i), Title: "work", State: threads.Active, Touched: cliT0})
		busy.Active++
	}
	got = renderThreadsDay(busy)
	if n := strings.Count(got, "[active]"); n != 3 || !strings.Contains(got, "… 4 more: fleet threads") {
		t.Fatalf("busy day lists %d active:\n%s", n, got)
	}
	if renderThreadsDay(threads.View{Now: cliT0}) != "" {
		t.Fatal("an empty view adds a section")
	}
}

func TestIdeaPopupBinding(t *testing.T) {
	want := append([]string{"bind-key", "-n", "M-I"}, ideaPopupArgs("/opt/my fleet/fleet")...)
	if !slices.ContainsFunc(extTmux(&fleet.Fleet{Exe: "/opt/my fleet/fleet"}), func(c []string) bool { return slices.Equal(c, want) }) {
		t.Fatal("no M-I popup in the extension's tmux commands")
	}
	if got := want[len(want)-1]; got != "'/opt/my fleet/fleet' idea" {
		t.Fatalf("popup command %q", got)
	}
	if !keys.TmuxKeys()["M-I"] {
		t.Fatal("M-I is not in the keys registry")
	}
	for _, c := range []string{"  fleet threads [--json]", "  fleet idea [text]", "  fleet tree [--mermaid]"} {
		if !strings.Contains(usage, c) {
			t.Errorf("usage lacks %q", c)
		}
	}
}
