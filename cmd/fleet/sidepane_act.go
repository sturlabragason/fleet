package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/pages"
	"github.com/sturlabragason/fleet/internal/panels"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/wall"
)

// targetActs run a panel row's target (ADR-287), by kind.
var targetActs = map[string]func(ctx context.Context, f *fleet.Fleet, v string) (string, error){
	panels.TargetAgent:   actAgent,
	panels.TargetSession: actSession,
	panels.TargetURL:     actURL,
	panels.TargetPage:    actPage,
}

// panelAct is the panels side pane's Activate: it runs in the pane's own
// process, so a wake or adopt starts the agent from there, and a pomodoro
// button runs the same op as `fleet pomodoro <op>`.
func panelAct(f *fleet.Fleet) sidepane.Activate {
	return func(ctx context.Context, target string) (string, error) {
		if op, ok := strings.CutPrefix(target, sidepane.PomodoroTarget); ok {
			return pomodoroOp(ctx, f, op) // the timer's own buttons, never a panel's target
		}
		if strings.HasPrefix(target, sidepane.FeedTarget) {
			msg, err := feedAct(ctx, f, target) // the feed cards' own keys (ADR-324), never a panel's target
			logx.For("sidepane").Info("feed key", "target", target, "err", err)
			return msg, err
		}
		if strings.HasPrefix(target, sidepane.TodoTarget) {
			msg, err := todoAct(ctx, f, target) // the todos' own keys (ADR-295), never a panel's target
			logx.For("sidepane").Info("todo key", "target", target, "err", err)
			return msg, err
		}
		t, err := panels.ParseTarget(target)
		if err != nil {
			return "", err
		}
		msg, err := targetActs[t.Kind](ctx, f, t.Value)
		logx.For("sidepane").Info("panel target", "target", target, "err", err)
		return msg, err
	}
}

// actAgent shows and focuses the agent's pane, waking it first when it is
// parked; the memory guard's refusal comes back as the error.
func actAgent(_ context.Context, f *fleet.Fleet, name string) (string, error) {
	ag, ok := f.Store.Load().Agents[name]
	if !ok {
		return "", fmt.Errorf("agent %s is gone (closed or not on this board)", name)
	}
	woke := ""
	if status.Asleep(ag.Status) {
		if _, err := f.Wake(name, false); err != nil {
			return "", err // the wake's own message (the memory guard's reason) is the hint
		}
		woke = "woke and "
	}
	return focusAgent(f, name, woke)
}

func focusAgent(f *fleet.Fleet, name, did string) (string, error) {
	pane, err := f.Pane(name)
	if err != nil {
		return "", err // its message names the agent and why
	}
	shown, err := wall.New(f.T, fleet.Session).Show(pane)
	if err != nil {
		return "", fmt.Errorf("show %s: %w", name, err)
	}
	if !shown {
		return "", errors.New(wall.FullMsg)
	}
	return did + "showed " + name, nil
}

// actSession adopts the session, or focuses the agent that already runs it.
func actSession(ctx context.Context, f *fleet.Fleet, id string) (string, error) {
	for _, ag := range f.Store.Load().Agents {
		if ag.SessionID == id {
			return actAgent(ctx, f, ag.Name)
		}
	}
	ag, err := f.AdoptArgs(fleet.AdoptOpts{}, []string{id})
	if err != nil {
		return "", fmt.Errorf("session %s: %w", id, err)
	}
	return focusAgent(f, ag.Name, "adopted and ")
}

// actURL opens u through the browser guard, which refuses while the user
// presents (ADR-200); its reason is the error.
func actURL(ctx context.Context, f *fleet.Fleet, u string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.Exe, "browser-guard", "xdg-open", u)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	// ErrWaitDelay: the browser kept the output pipe open, so it did open.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if why := strings.TrimSpace(string(out)); why != "" {
			return "", fmt.Errorf("not opened: %s", why)
		}
		return "", fmt.Errorf("open %s: %w", u, err)
	}
	return "opened " + u, nil
}

// actPage opens the artifact page name, its URL from `artifact list`.
func actPage(ctx context.Context, f *fleet.Fleet, name string) (string, error) {
	list, err := pages.List(ctx)
	if err != nil {
		return "", fmt.Errorf("page %s: %w", name, err)
	}
	for l := range strings.Lines(list) {
		fs := strings.Fields(l)
		if len(fs) > 1 && fs[0] == name && strings.HasPrefix(fs[len(fs)-1], "http") {
			return actURL(ctx, f, fs[len(fs)-1])
		}
	}
	return "", fmt.Errorf("page %s is gone (not in artifact list)", name)
}
