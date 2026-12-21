package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/taskcli"
	"github.com/sturlabragason/fleet/internal/tools"
)

// todoOps run a todo row's key (ADR-295), by op; each gets the task's uuid.
var todoOps = map[string]func(ctx context.Context, f *fleet.Fleet, c *taskcli.Client, uuid string) (string, error){
	"done":  todoVerb("done", (*taskcli.Client).Done),
	"start": todoVerb("started", (*taskcli.Client).Start),
	"stop":  todoVerb("stopped", (*taskcli.Client).Stop),
	"spawn": todoSpawn,
}

// todoAct runs a todos target: todo:none and todo:nopage say there is
// nothing to open, todo:<op>:<uuid> runs op on the task through the task CLI.
func todoAct(ctx context.Context, f *fleet.Fleet, target string) (string, error) {
	switch target {
	case sidepane.NoLink:
		return "", errors.New("no linked work: no agent, session, page or URL on this todo")
	case sidepane.NoPage:
		return "", errors.New("no page or URL on this todo")
	case sidepane.Closed:
		return "", errors.New("this todo is done already")
	}
	op, uuid, _ := strings.Cut(strings.TrimPrefix(target, sidepane.TodoTarget), ":")
	run, ok := todoOps[op]
	if !ok || uuid == "" {
		return "", fmt.Errorf("unknown todo action %q", target)
	}
	c, err := taskcli.Open()
	if err != nil {
		return "", fmt.Errorf("task CLI: %w", err)
	}
	return run(ctx, f, c, uuid)
}

func todoVerb(did string, verb func(*taskcli.Client, context.Context, string) error) func(context.Context, *fleet.Fleet, *taskcli.Client, string) (string, error) {
	return func(ctx context.Context, _ *fleet.Fleet, c *taskcli.Client, uuid string) (string, error) {
		if err := verb(c, ctx, uuid); err != nil {
			return "", err
		}
		return did + " " + uuid[:min(len(uuid), 8)], nil
	}
}

// todoSpawn opens a popup to spawn an agent on the task: its description
// prefilled as the prompt, then name, profile and dir, all editable. The
// name is sidepane.TodoAgent, so the row links to the agent while it runs.
func todoSpawn(ctx context.Context, f *fleet.Fleet, c *taskcli.Client, uuid string) (string, error) {
	ts, err := c.Export(ctx, "uuid:"+uuid)
	if err != nil {
		return "", err
	}
	if len(ts) == 0 {
		return "", fmt.Errorf("task %.8s is gone", uuid)
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("spawn dir: %w", err)
	}
	name := sidepane.TodoAgent(uuid)
	profile, _ := f.DefaultProfile(dir)
	if _, err := f.T.Run(todoSpawnPopup(f.Exe, ts[0].Description, name, profile, dir)...); err != nil {
		return "", fmt.Errorf("spawn popup: %w", err)
	}
	if _, ok := f.Store.Load().Agents[name]; ok {
		return "spawned " + name + "; ⏎ on the todo opens it", nil
	}
	return "no agent spawned", nil
}

// todoSpawnScript reads the prompt and then "name profile dir" with
// readline, each prefilled, and spawns; Esc or Ctrl-C closes the popup.
const todoSpawnScript = `read -e -p 'prompt: ' -i "$1" p && [ -n "$p" ] || exit 0
read -e -p 'name profile dir: ' -i "$2 $3 $4" n pr d || exit 0
"$5" spawn "$n" "$pr" "$d" "$p" || { echo; read -n 1 -s -p 'spawn failed; press a key'; }`

// todoSpawnPopup is the tmux popup todoSpawn opens.
func todoSpawnPopup(exe, desc, name, profile, dir string) []string {
	args := []string{todoSpawnScript, "todo", oneLine(desc), name, cmp.Or(profile, "PROFILE"), dir, exe}
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = tools.Quote(a)
	}
	cmd := "bash -c " + strings.Join(q, " ") // tmux runs it as is: no format expansion
	return []string{"display-popup", "-E", "-b", "rounded", "-w", "90%", "-h", "6", "-T", " spawn an agent on this todo · ⏎ next · Ctrl-C cancel ", cmd}
}
