package taskcli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/companion"
)

// fake serves canned output per subcommand and records each call's args
// after the rc overrides.
type fake struct {
	calls [][]string
	out   map[string]string
	env   []string
}

func (f *fake) run(_ context.Context, _ string, args []string, o companion.Opts) ([]byte, error) {
	var rest []string
	for _, a := range args {
		if !strings.HasPrefix(a, "rc.") {
			rest = append(rest, a)
		}
	}
	f.calls = append(f.calls, rest)
	f.env = o.Env
	for _, a := range rest {
		if v, ok := f.out[a]; ok {
			return []byte(v), nil
		}
	}
	return nil, nil
}

func client(t *testing.T, f *fake) *Client {
	t.Helper()
	orig := companion.Runner
	companion.Runner = f.run
	t.Cleanup(func() { companion.Runner = orig })
	return &Client{tool: companion.Tool{Spec: Spec, Path: "/bin/task"}, data: "/tmp/td"}
}

func TestExportFixture(t *testing.T) {
	fx, err := os.ReadFile("testdata/3/export.json")
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{out: map[string]string{"export": string(fx)}}
	c := client(t, f)
	tk, err := c.Thread(context.Background(), "ext-lead")
	if err != nil || tk == nil {
		t.Fatalf("thread: %v %v", tk, err)
	}
	if tk.Agent != "ext-x" || tk.Project != "fleet.ext" || !tk.Active() || tk.Next() != "write the adapter +x" || tk.Tags[0] != "fleet" {
		t.Errorf("parsed: %+v", tk)
	}
	if got := strings.Join(f.calls[0], " "); got != "fleet_thread.is:ext-lead status.not:deleted export" {
		t.Errorf("filter: %s", got)
	}
	if len(f.env) != 1 || f.env[0] != "TASKDATA=/tmp/td" {
		t.Errorf("env: %v", f.env)
	}
}

func TestUpsertAddsThenModifies(t *testing.T) {
	f := &fake{out: map[string]string{"export": "[]", "add": "Created task d18350f7-3ff5-4ea9-b86f-be32f3230b29.\n"}}
	c := client(t, f)
	u, err := c.Upsert(context.Background(), Task{Thread: "t1", Description: "Do X +notatag", Project: "fleet", Tags: []string{"fleet"}, Agent: "a1"})
	if err != nil || u != "d18350f7-3ff5-4ea9-b86f-be32f3230b29" {
		t.Fatalf("add: %q %v", u, err)
	}
	if got := strings.Join(f.calls[1], " "); got != "add fleet_thread:t1 project:fleet fleet_agent:a1 +fleet -- Do X +notatag" {
		t.Errorf("add args: %s", got)
	}

	f.out["export"] = `[{"uuid":"d18350f7-3ff5-4ea9-b86f-be32f3230b29","description":"Do X +notatag","status":"pending","fleet_thread":"t1"}]`
	f.calls = nil
	if _, err := c.Upsert(context.Background(), Task{Thread: "t1", Description: "Do Y", Agent: "a2"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls[1], " "); got != "d18350f7-3ff5-4ea9-b86f-be32f3230b29 modify fleet_thread:t1 fleet_agent:a2 description:Do Y" {
		t.Errorf("modify args: %s", got)
	}
}

func TestRefusesUnsafeValues(t *testing.T) {
	c := client(t, &fake{out: map[string]string{"export": "[]"}})
	ctx := context.Background()
	for _, tk := range []Task{
		{Thread: "a b", Description: "x"},
		{Thread: "t", Description: "x", Tags: []string{"two words"}},
		{Thread: "t", Description: "x", Project: "p status:deleted"},
		{Description: "x"},
		{Thread: "t"},
	} {
		if _, err := c.Upsert(ctx, tk); err == nil {
			t.Errorf("accepted %+v", tk)
		}
	}
	if err := c.Start(ctx, "1 or 2"); err == nil {
		t.Error("accepted a non-uuid")
	}
}

func TestMissingIsCompanionError(t *testing.T) {
	t.Setenv("FLEET_TASK", "off")
	_, err := Open()
	if !errors.Is(err, companion.ErrOff) {
		t.Errorf("off: %v", err)
	}
}

// TestContract runs the real task against a temp TASKDATA. Opt-in:
// TASKW_CONTRACT=1 with task 3 on PATH or in $FLEET_TASK.
func TestContract(t *testing.T) {
	if os.Getenv("TASKW_CONTRACT") != "1" {
		t.Skip("set TASKW_CONTRACT=1 to run against the real task")
	}
	tool, err := companion.Find(Spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TASKRC", os.DevNull)
	c := &Client{tool: tool, data: t.TempDir()}
	ctx := context.Background()
	u, err := c.Upsert(ctx, Task{Thread: "c1", Description: "Contract +x project:y", Project: "fleet.test", Tags: []string{"fleet"}, Branch: "fleet/c1"})
	if err != nil {
		t.Fatal(err)
	}
	if u2, err := c.Upsert(ctx, Task{Thread: "c1", Description: "Contract renamed", Agent: "c1"}); err != nil || u2 != u {
		t.Fatalf("second upsert: %q %v", u2, err)
	}
	if err := c.Annotate(ctx, u, "next: check it"); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(ctx, u); err != nil {
		t.Fatal(err)
	}
	ts, err := c.Threads(ctx)
	if err != nil || len(ts) != 1 {
		t.Fatalf("threads: %v %v", ts, err)
	}
	tk := ts[0]
	if tk.Description != "Contract renamed" || tk.Branch != "fleet/c1" || tk.Agent != "c1" || !tk.Active() || tk.Next() != "check it" || tk.Project != "fleet.test" {
		t.Errorf("round trip: %+v", tk)
	}
	if err := c.Done(ctx, u); err != nil {
		t.Fatal(err)
	}
}

func TestModify(t *testing.T) {
	f := &fake{}
	c := client(t, f)
	ctx := context.Background()
	u := "0b1c2d3e-0000-4000-8000-000000000001"
	if err := c.Modify(ctx, u, "-paused", "status:pending", "until:2026-12-14", "+idea"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls[0], " "); got != u+" modify -paused status:pending until:2026-12-14 +idea" {
		t.Errorf("args: %s", got)
	}
	for _, bad := range []string{"description:two words", "rc.x:1", "a:b:c d", ""} {
		if err := c.Modify(ctx, u, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := c.Modify(ctx, "nope", "+x"); err == nil {
		t.Error("accepted a bad uuid")
	}
}

func TestThreadIsExact(t *testing.T) {
	f := &fake{out: map[string]string{"export": `[{"uuid":"d18350f7-3ff5-4ea9-b86f-be32f3230b29","description":"x","status":"pending","fleet_thread":"api-fix"}]`}}
	c := client(t, f)
	tk, err := c.Thread(context.Background(), "api")
	if err != nil || tk != nil {
		t.Errorf("api answered with %+v %v", tk, err)
	}
}

// the task CLI 3.5 writes control bytes other than tab and newline raw into
// export strings (testdata/3/export-ctrl.json, a real capture); reading
// keeps them, and fleet's own writes never store one.
func TestControlBytes(t *testing.T) {
	fx, err := os.ReadFile("testdata/3/export-ctrl.json")
	if err != nil {
		t.Fatal(err)
	}
	c := client(t, &fake{out: map[string]string{"export": string(fx)}})
	ts, err := c.Export(context.Background())
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if len(ts) != 1 || ts[0].Description != "user: see \x1e/tmp/a.png\x1e and\x01 this" ||
		len(ts[0].Annotations) != 1 || ts[0].Annotations[0].Description != "note \x1fx\ty" {
		t.Errorf("parsed: %+v", ts)
	}

	f := &fake{out: map[string]string{"add": "Created task d18350f7-3ff5-4ea9-b86f-be32f3230b29.\n"}}
	c = client(t, f)
	if _, err := c.Add(context.Background(), "user: see \x1e/tmp/a.png\x1e\tok"); err != nil {
		t.Fatal(err)
	}
	if err := c.Annotate(context.Background(), "d18350f7-3ff5-4ea9-b86f-be32f3230b29", "a\x1fb"); err != nil {
		t.Fatal(err)
	}
	add, ann := f.calls[0], f.calls[1]
	if got := add[len(add)-1]; got != "user: see  /tmp/a.png \tok" {
		t.Errorf("add desc: %q", got)
	}
	if got := ann[len(ann)-1]; got != "a b" {
		t.Errorf("annotate: %q", got)
	}
}
