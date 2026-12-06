package taskcli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/prefs"
)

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
	// ADR-308: the fact that closes an item, <kind>:<arg>.
	{"fleet_close", "Fleet close"},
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

// safeMod reports whether m is one attr:value, +tag or -tag that the task
// CLI can only read as that: each part one word, never an rc override.
func safeMod(m string) bool {
	k, v, _ := strings.Cut(strings.TrimLeft(m, "+-"), ":")
	return word.MatchString(k) && !strings.HasPrefix(k, "rc.") && (v == "" || word.MatchString(v))
}

// word is a value fleet puts into a filter or attribute: no spaces or
// quoting, so the task CLI's parser cannot read it as something else.
var word = regexp.MustCompile(`^[A-Za-z0-9._/@+-]+$`)

// Export runs `task <filter> export`.
func (c *Client) Export(ctx context.Context, filter ...string) ([]Task, error) {
	out, err := c.run(ctx, append(filter, "export")...)
	if err != nil {
		return nil, err
	}
	// Unlike Parse, empty output is an error here: reading it as no tasks
	// would make Upsert add a second task for an existing thread.
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, errors.New("task export: unreadable output: empty")
	}
	ts, err := Parse(out)
	if err != nil {
		return nil, fmt.Errorf("task export: %w", err)
	}
	return ts, nil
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
	return c.add(ctx, t.Description, attrs)
}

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
		if !safeMod(m) {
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
