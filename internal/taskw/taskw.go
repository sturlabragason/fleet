// Package taskw is fleet's the task CLI adapter (ADR-126): everything
// fleet knows about the task CLI is in this file. It reads only `task
// export` and writes only through `task add`, `modify`, `annotate`,
// `start`, `stop` and `done`, never into the task CLI's data files. Fleet
// owns the tasks it tags with a fleet_thread user-defined attribute and
// matches on it, so every write is idempotent. the task CLI is an optional
// install: without it the feature is off and fleet doctor says how to get
// it. TASKDATA comes from [integrations.task] data.
package taskw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// Spec is the task CLI as a companion: $FLEET_TASK, then
// [integrations.task] path, then task on PATH. The fixtures are from 3.5.
var Spec = companion.Register(companion.Spec{
	Name:    "task",
	Env:     []string{"FLEET_TASK"},
	Version: []string{"--version"},
	Min:     "3.0",
	Feature: "keeping fleet threads in the task CLI",
	Hint:    "install the task CLI 3 with the system package manager",
})

// timeout bounds one task call; they take milliseconds on a local store.
const timeout = 10 * time.Second

// udas are the attributes fleet owns. They are declared on every call with
// rc overrides, so the user's taskrc needs no edit.
var udas = []struct{ name, label string }{
	{"fleet_thread", "Fleet thread"},
	{"fleet_agent", "Fleet agent"},
	{"fleet_session", "Fleet session"},
	{"fleet_branch", "Fleet branch"},
	{"fleet_result", "Fleet result"},
	// ADR-164's shared model: ctx on every task; fleet_for links an
	// admiral task or queue item to a thread (pro writes it).
	{"ctx", "Context"},
	{"fleet_for", "Fleet thread link"},
	{"fleet_queue", "Fleet queue"},
	{"fleet_kind", "Fleet kind"},
	{"fleet_admiral", "Fleet admiral"},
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
	Due         string       `json:"due,omitempty"` // 20261202T150000Z
	Tags        []string     `json:"tags,omitempty"`
	Depends     []string     `json:"depends,omitempty"`
	Start       string       `json:"start,omitempty"` // set while started
	Entry       string       `json:"entry,omitempty"`
	Modified    string       `json:"modified,omitempty"`
	Until       string       `json:"until,omitempty"` // the task CLI deletes the task after it
	Annotations []Annotation `json:"annotations,omitempty"`

	Thread  string `json:"fleet_thread,omitempty"`
	Agent   string `json:"fleet_agent,omitempty"`
	Session string `json:"fleet_session,omitempty"`
	Branch  string `json:"fleet_branch,omitempty"`
	Result  string `json:"fleet_result,omitempty"`

	Ctx     string  `json:"ctx,omitempty"`
	For     string  `json:"fleet_for,omitempty"`
	Queue   string  `json:"fleet_queue,omitempty"`
	Kind    string  `json:"fleet_kind,omitempty"`
	Admiral string  `json:"fleet_admiral,omitempty"`
	Urgency float64 `json:"urgency,omitempty"`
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

// Client runs task against one data dir.
type Client struct {
	tool companion.Tool
	data string // TASKDATA; "" = the task CLI's own default
}

// Open finds task and reads [integrations.task] data. The error is a
// *companion.Error when the task CLI is missing, off or too old.
func Open() (*Client, error) {
	t, err := companion.Find(Spec)
	if err != nil {
		return nil, err
	}
	p, _ := prefs.Load()
	return &Client{tool: t, data: p.Integration("task").Value("data")}, nil
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, error) {
	// rc.context=none: the user's active context never filters or
	// rewrites fleet's own reads and writes.
	rc := []string{"rc.confirmation=off", "rc.verbose=nothing", "rc.context=none"}
	for _, u := range udas {
		rc = append(rc, "rc.uda."+u.name+".type=string", "rc.uda."+u.name+".label="+u.label)
	}
	o := companion.Opts{Timeout: timeout}
	if c.data != "" {
		o.Env = []string{"TASKDATA=" + c.data}
	}
	return c.tool.Run(ctx, o, append(rc, args...)...)
}

// word is a value fleet puts into a filter or attribute: no spaces or
// quoting, so the task CLI's parser cannot read it as something else.
var word = regexp.MustCompile(`^[A-Za-z0-9._/@+-]+$`)

// Export runs `task <filter> export`.
func (c *Client) Export(ctx context.Context, filter ...string) ([]Task, error) {
	var ts []Task
	out, err := c.run(ctx, append(filter, "export")...)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(escapeControl(out), &ts); err != nil {
		return nil, fmt.Errorf("task export: unreadable output: %w", err)
	}
	return ts, nil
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

// Threads is every task fleet owns that is not deleted.
func (c *Client) Threads(ctx context.Context) ([]Task, error) {
	return c.Export(ctx, "fleet_thread.any:", "status.not:deleted")
}

// Thread is the task for thread id, nil when there is none.
func (c *Client) Thread(ctx context.Context, id string) (*Task, error) {
	if !word.MatchString(id) {
		return nil, fmt.Errorf("task: bad thread id %q", id)
	}
	// attr:value is a prefix match in the task CLI; .is is exact, and the
	// check below keeps "api" from ever answering for "api-fix".
	ts, err := c.Export(ctx, "fleet_thread.is:"+id, "status.not:deleted")
	if err != nil {
		return nil, err
	}
	for i := range ts {
		if ts[i].Thread == id {
			return &ts[i], nil
		}
	}
	return nil, nil
}

// Linked is every pending task linked to a thread (fleet_for) or queued
// for an agent (fleet_queue), most urgent first, then oldest.
func (c *Client) Linked(ctx context.Context) ([]Task, error) {
	ts, err := c.Export(ctx, "status:pending", "(", "fleet_for.any:", "or", "fleet_queue.any:", ")")
	if err != nil {
		return nil, err
	}
	sort.SliceStable(ts, func(i, j int) bool {
		if ts[i].Urgency != ts[j].Urgency {
			return ts[i].Urgency > ts[j].Urgency
		}
		return ts[i].Entry < ts[j].Entry
	})
	return ts, nil
}

// Upsert creates the task for t.Thread or brings the existing one's
// description, project, tags and fleet attributes up to date. It returns
// the task's uuid. Empty fields are left as they are; a tag is only added.
func (c *Client) Upsert(ctx context.Context, t Task) (string, error) {
	t.Description = clean(t.Description)
	if t.Description == "" {
		return "", errors.New("task: a thread needs a description")
	}
	attrs, err := attrs(t)
	if err != nil {
		return "", err
	}
	cur, err := c.Thread(ctx, t.Thread)
	if err != nil {
		return "", err
	}
	if cur != nil {
		args := append([]string{cur.UUID, "modify"}, attrs...)
		if t.Description != cur.Description {
			args = append(args, "description:"+t.Description)
		}
		_, err := c.run(ctx, args...)
		return cur.UUID, err
	}
	args := append(append([]string{"rc.verbose=new-uuid", "add"}, attrs...), "--", t.Description)
	out, err := c.run(ctx, args...)
	if err != nil {
		return "", err
	}
	if m := newUUID.FindStringSubmatch(string(out)); m != nil {
		return m[1], nil
	}
	return "", fmt.Errorf("task add: unreadable output: %q", companion.FirstLine(string(out)))
}

var newUUID = regexp.MustCompile(`Created task ([0-9a-f-]{36})`)

func attrs(t Task) ([]string, error) {
	var out []string
	add := func(k, v string) error {
		if v == "" {
			return nil
		}
		if !word.MatchString(v) {
			return fmt.Errorf("task: bad %s %q", k, v)
		}
		out = append(out, k+":"+v)
		return nil
	}
	for _, kv := range [][2]string{
		{"fleet_thread", t.Thread}, {"project", t.Project}, {"fleet_agent", t.Agent},
		{"fleet_session", t.Session}, {"fleet_branch", t.Branch}, {"fleet_result", t.Result},
		{"ctx", t.Ctx},
	} {
		if err := add(kv[0], kv[1]); err != nil {
			return nil, err
		}
	}
	if t.Thread == "" {
		return nil, errors.New("task: a fleet task needs a thread id")
	}
	for _, tag := range t.Tags {
		if !word.MatchString(tag) {
			return nil, fmt.Errorf("task: bad tag %q", tag)
		}
		out = append(out, "+"+tag)
	}
	return out, nil
}

// Annotate adds a note to a task, e.g. "next: write the adapter".
func (c *Client) Annotate(ctx context.Context, uuid, text string) error {
	if err := checkUUID(uuid); err != nil {
		return err
	}
	_, err := c.run(ctx, uuid, "annotate", "--", clean(text))
	return err
}

// Modify applies mods to a task: attr:value, +tag or -tag, each one
// word, e.g. "-paused", "status:pending", "until:2026-12-14".
func (c *Client) Modify(ctx context.Context, uuid string, mods ...string) error {
	if err := checkUUID(uuid); err != nil {
		return err
	}
	if len(mods) == 0 {
		return nil
	}
	for _, m := range mods {
		k, v, _ := strings.Cut(m, ":")
		if !word.MatchString(k) || strings.HasPrefix(k, "rc.") || v != "" && !word.MatchString(v) {
			return fmt.Errorf("task: bad modification %q", m)
		}
	}
	_, err := c.run(ctx, append([]string{uuid, "modify"}, mods...)...)
	return err
}

// Start, Stop and Done move a task; timewarrior's hook, when the user has
// it, times Start to Stop.
func (c *Client) Start(ctx context.Context, uuid string) error { return c.verb(ctx, uuid, "start") }
func (c *Client) Stop(ctx context.Context, uuid string) error  { return c.verb(ctx, uuid, "stop") }
func (c *Client) Done(ctx context.Context, uuid string) error  { return c.verb(ctx, uuid, "done") }

// Delete marks a task deleted (the task CLI keeps it, `task undo` brings
// it back).
func (c *Client) Delete(ctx context.Context, uuid string) error { return c.verb(ctx, uuid, "delete") }

func (c *Client) verb(ctx context.Context, uuid, verb string) error {
	if err := checkUUID(uuid); err != nil {
		return err
	}
	_, err := c.run(ctx, uuid, verb)
	return err
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func checkUUID(u string) error {
	if !uuidRe.MatchString(u) {
		return fmt.Errorf("task: bad uuid %q", u)
	}
	return nil
}
