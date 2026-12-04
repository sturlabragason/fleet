// Package taskcli reads the user's todos through its `task` CLI, a companion
// (ADR-126): fleet burn's +burn queue and the live todos in the panels side
// pane (ADR-289). It only reads; ticking a task happens in the task CLI.
package taskcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
)

// Spec declares the task CLI companion.
var Spec = companion.Register(companion.Spec{
	Name:    "task",
	Bins:    []string{"task"},
	Env:     []string{"FLEET_TASK"},
	Feature: "fleet burn's +burn queue and the live todos panel",
	Hint:    "install the task CLI or set FLEET_TASK",
})

// readOnly are the rc overrides every export runs with: no prompts, no
// headers, no garbage collection and no hooks. Recurrence stays on, so a
// read still adds a recurring task's due copy (one write, then the panel's
// change watch settles).
var readOnly = []string{"rc.confirmation=off", "rc.verbose=nothing", "rc.gc=off", "rc.hooks=off"}

// Export runs the CLI's export with args and returns its JSON array.
func Export(ctx context.Context, args ...string) ([]byte, error) {
	tool, err := companion.Find(Spec)
	if err != nil {
		return nil, fmt.Errorf("find task companion: %w", err)
	}
	argv := append(append(append([]string(nil), readOnly...), args...), "export")
	out, err := tool.Run(ctx, companion.Opts{Timeout: 15 * time.Second}, argv...)
	if err != nil {
		return nil, fmt.Errorf("export tasks: %w", err)
	}
	return bytes.TrimSpace(out), nil
}

// Get runs the CLI's _get <name>, e.g. rc.data.location.
func Get(ctx context.Context, name string) (string, error) {
	tool, err := companion.Find(Spec)
	if err != nil {
		return "", fmt.Errorf("find task companion: %w", err)
	}
	out, err := tool.Run(ctx, companion.Opts{Timeout: 5 * time.Second}, "rc.verbose=nothing", "rc.hooks=off", "_get", name)
	if err != nil {
		return "", fmt.Errorf("task _get %s: %w", name, err)
	}
	return string(bytes.TrimSpace(out)), nil
}

// Task is the part of an exported task the todos panel draws.
type Task struct {
	UUID        string   `json:"uuid"`
	Description string   `json:"description"`
	Project     string   `json:"project"`
	Status      string   `json:"status"`
	Priority    string   `json:"priority"`
	Tags        []string `json:"tags"`
	Urgency     float64  `json:"urgency"`
	Start       string   `json:"start"`
	Due         string   `json:"due"`
	End         string   `json:"end"`
	// Provenance UDAs: where the task came from.
	Source    string `json:"source"`
	SourceID  string `json:"source_id"`
	SourceURL string `json:"source_url"`
	// Agent is the fleet agent the task belongs to, when fleet filed it.
	Agent string `json:"fleet_agent"`
}

// Parse decodes a JSON export; empty input is no tasks.
func Parse(data []byte) ([]Task, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var ts []Task
	if err := json.Unmarshal(data, &ts); err != nil {
		return nil, fmt.Errorf("parse tasks json: %w", err)
	}
	return ts, nil
}

// Time parses the task CLI's date format (20261204T091651Z); zero for "".
func Time(s string) time.Time {
	t, err := time.Parse("20060102T150405Z", s)
	if err != nil {
		return time.Time{}
	}
	return t
}
