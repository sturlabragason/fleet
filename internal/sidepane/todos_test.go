package sidepane

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/taskcli"
)

func TestTodoRowsGroupProgress(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	ts := []taskcli.Task{
		{UUID: "a", Project: "work.d5", Description: "code access", Status: "pending", Urgency: 5, SourceURL: "https://example.com/a"},
		{UUID: "b", Project: "work.d2", Description: "D2 flags", Status: "pending", Urgency: 4, Agent: "a2"},
		{UUID: "c", Project: "work.d5", Description: "reply page", Status: "pending", Priority: "H", Urgency: 9},
		{UUID: "d", Project: "home", Description: "wash", Status: "pending", Urgency: 1},
	}
	draw := func() string { return ansi.Strip(rowsText(todoRowsOf(ts, now))) }
	if got := draw(); !strings.Contains(got, "work ░░░░░ 0/3") || !strings.Contains(got, "✦ next reply page") {
		t.Fatalf("before tick:\n%s", got)
	}
	ts[0].Status, ts[0].End = "completed", "20261204T110000Z"
	got := draw()
	for _, want := range []string{"work ██░░░ 1/3", "✓ d5 › code access", "home ░░░░░ 0/1", "1 done today"} {
		if !strings.Contains(got, want) {
			t.Errorf("after tick lacks %q:\n%s", want, got)
		}
	}
	if strings.Index(got, "work") > strings.Index(got, "home") {
		t.Errorf("most urgent project not first:\n%s", got)
	}
	rows := todoRowsOf(ts, now)
	var targets []string
	for _, r := range rows {
		if r.Target != "" {
			targets = append(targets, r.Target)
		}
	}
	if !strings.Contains(strings.Join(targets, " "), "url:https://example.com/a") || !strings.Contains(strings.Join(targets, " "), "agent:a2") {
		t.Errorf("targets = %v", targets)
	}
}
