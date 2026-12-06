// Package taskcli is fleet's adapter for the user's `task` CLI (Taskwarrior),
// a companion (ADR-126); everything fleet knows about the task CLI is in
// this package. It reads only `task export` and `_get`, and writes only
// through `task add`, `modify`, `annotate`, `start`, `stop`, `done` and
// `delete`, never into the task CLI's data files.
//
// Readers: fleet burn's +burn queue and the live todos in the panels side
// pane (ADR-289) use Export, Get and Live. Fleet threads use a Client: fleet
// owns the tasks it tags with a fleet_thread user-defined attribute and
// matches on it, so every write is idempotent; TASKDATA comes from
// [integrations.task] data. Without the task CLI these features are off and
// fleet doctor says how to get it.
package taskcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
)

// Spec is the task CLI as a companion: $FLEET_TASK, then
// [integrations.task] path, then task on PATH. The fixtures are from 3.5.
// Min applies to fleet threads' Client; the readers take any version.
var Spec = companion.Register(companion.Spec{
	Name:    "task",
	Env:     []string{"FLEET_TASK"},
	Version: []string{"--version"},
	Min:     "3.0",
	Feature: "fleet threads, fleet burn's +burn queue and the live todos panel",
	Hint:    "install the task CLI 3 with the system package manager",
})

// findReader finds the task CLI for the read-only Export and Get, which
// also work with task 2.x, so it skips Spec's version check.
func findReader() (companion.Tool, error) {
	s := Spec
	s.Min = ""
	return companion.Find(s)
}

// readOnly are the rc overrides every export runs with: no prompts, no
// headers, no garbage collection and no hooks. Recurrence stays on, so a
// read still adds a recurring task's due copy (one write, then the panel's
// change watch settles).
var readOnly = []string{"rc.confirmation=off", "rc.verbose=nothing", "rc.gc=off", "rc.hooks=off"}

// Export runs the CLI's export with args and returns its JSON array.
func Export(ctx context.Context, args ...string) ([]byte, error) {
	tool, err := findReader()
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
	tool, err := findReader()
	if err != nil {
		return "", fmt.Errorf("find task companion: %w", err)
	}
	out, err := tool.Run(ctx, companion.Opts{Timeout: 5 * time.Second}, "rc.verbose=nothing", "rc.hooks=off", "_get", name)
	if err != nil {
		return "", fmt.Errorf("task _get %s: %w", name, err)
	}
	return string(bytes.TrimSpace(out)), nil
}

// Annotation is one timestamped note on a task.
type Annotation struct {
	Entry       string `json:"entry"`
	Description string `json:"description"`
}

// Task is the part of `task export` fleet reads. Unknown fields are ignored.
type Task struct {
	ID          int          `json:"id,omitempty"` // working-set number; 0 once completed
	UUID        string       `json:"uuid"`
	Description string       `json:"description"`
	Status      string       `json:"status"` // pending, completed, deleted, waiting, recurring
	Project     string       `json:"project,omitempty"`
	Priority    string       `json:"priority,omitempty"`
	Due         string       `json:"due,omitempty"` // 20261202T150000Z
	Tags        []string     `json:"tags,omitempty"`
	Depends     []string     `json:"depends,omitempty"`
	Start       string       `json:"start,omitempty"` // set while started
	End         string       `json:"end,omitempty"`
	Entry       string       `json:"entry,omitempty"`
	Modified    string       `json:"modified,omitempty"`
	Until       string       `json:"until,omitempty"` // the task CLI deletes the task after it
	Urgency     float64      `json:"urgency,omitempty"`
	Annotations []Annotation `json:"annotations,omitempty"`

	// Provenance UDAs: where the task came from.
	Source    string `json:"source,omitempty"`
	SourceID  string `json:"source_id,omitempty"`
	SourceURL string `json:"source_url,omitempty"`

	Thread  string `json:"fleet_thread,omitempty"`
	Agent   string `json:"fleet_agent,omitempty"` // the fleet agent the task belongs to
	Session string `json:"fleet_session,omitempty"`
	Branch  string `json:"fleet_branch,omitempty"`
	Result  string `json:"fleet_result,omitempty"`

	Ctx     string `json:"ctx,omitempty"`
	For     string `json:"fleet_for,omitempty"`
	Queue   string `json:"fleet_queue,omitempty"`
	Kind    string `json:"fleet_kind,omitempty"`
	Admiral string `json:"fleet_admiral,omitempty"`
	Close   string `json:"fleet_close,omitempty"`
}

// Active reports whether the task is started (and so timed by
// timewarrior's on-modify hook when the user has it).
func (t Task) Active() bool { return t.Start != "" }

// Next is the latest annotation that starts with "next:", without it.
func (t Task) Next() string {
	for _, v := range slices.Backward(t.Annotations) {
		if v, ok := strings.CutPrefix(v.Description, "next:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Parse decodes a JSON export; empty input is no tasks. Raw control bytes
// in strings are escaped first (see escapeControl).
func Parse(data []byte) ([]Task, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var ts []Task
	if err := json.Unmarshal(escapeControl(data), &ts); err != nil {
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

// escapeControl writes each raw control byte in a task export as a JSON
// \u escape. the task CLI 3.5 escapes tab, newline and the like but writes
// other control bytes (e.g. an attachment mark, \x1e) into strings as they
// are, which is invalid JSON. Outside a string the export holds only
// newlines and spaces, so every other control byte is inside one.
func escapeControl(b []byte) []byte {
	if !bytes.ContainsFunc(b, isRawControl) {
		return b
	}
	out := make([]byte, 0, len(b)+16)
	for _, c := range b {
		if isRawControl(rune(c)) {
			out = fmt.Appendf(out, `\u%04x`, c)
			continue
		}
		out = append(out, c)
	}
	return out
}

func isRawControl(r rune) bool { return r < 0x20 && r != '\t' && r != '\n' && r != '\r' }

// clean is text fleet writes into a task with each control byte
// the task CLI would export raw as a space, so the store never holds one.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if isRawControl(r) {
			return ' '
		}
		return r
	}, s)
}
