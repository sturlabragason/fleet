package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/threads"
)

// The overview's threads surfaces (ui.ThreadViewBackend): the threads View
// and the three card actions, through the operations fleet already has.

func (b *backend) ThreadsHome() string           { return b.f.Home }
func (b *backend) ThreadsConfig() threads.Config { return threads.Load() }
func (b *backend) ThreadsView(ctx context.Context) (threads.View, error) {
	return threads.Snapshot(ctx, b.f.Home, time.Now())
}

// ResumeThread wakes the thread's agent into the ▶ slot (what ⏎ on a tile
// does), else adopts its session, else spawns a new agent in its dir.
func (b *backend) ResumeThread(ctx context.Context, t threads.Thread) (string, error) {
	switch {
	case t.Live != "":
		ok, err := b.Show(t.Live)
		if err != nil {
			return "", err
		}
		if !ok {
			return "resumed " + t.Live + "; the wall is full", nil
		}
		return "resumed " + t.Live, nil
	case t.Session != "":
		ag, err := b.f.AdoptArgs(fleet.AdoptOpts{Dir: t.Dir}, []string{t.Session})
		if err != nil {
			return "", err
		}
		return "adopted " + t.Title + " as " + ag.Name, nil
	case t.Dir != "":
		name := threadSpawnName(t)
		profile, _ := b.f.DefaultProfile(t.Dir)
		if _, err := b.f.Spawn(name, profile, t.Dir, threadResumePrompt(t)); err != nil {
			return "", err
		}
		return "started " + name + " on " + t.Title, nil
	}
	return "", fmt.Errorf("%s has no agent, session or dir to resume", t.Title)
}

// ParkThread pauses the thread with its next step, and parks its agent
// when one is live.
func (b *backend) ParkThread(ctx context.Context, t threads.Thread) error {
	if t.Live != "" && !t.Parked {
		if err := b.f.Park(t.Live, "parked from the overview"); err != nil {
			return err
		}
	}
	return threads.Park(ctx, b.f.Home, t.ID, t.Next)
}

func (b *backend) LetGoThread(ctx context.Context, t threads.Thread, reason string) error {
	err := threads.Release(ctx, b.f.Home, t.ID, reason)
	if errors.Is(err, threads.ErrLinkedTasks) {
		return fmt.Errorf("%w; fleet threads letgo %s --tasks done|delete|keep <reason>", err, t.ID)
	}
	return err
}

var threadNameBad = regexp.MustCompile(`[^a-z0-9-]+`)

// threadSpawnName is the thread id as an agent name.
func threadSpawnName(t threads.Thread) string {
	n := strings.Trim(threadNameBad.ReplaceAllString(strings.ToLower(t.ID), "-"), "-")
	if len(n) > 30 {
		n = strings.TrimRight(n[:30], "-")
	}
	if n == "" {
		n = "thread"
	}
	return n
}

func threadResumePrompt(t threads.Thread) string {
	p := "Resume this thread of work: " + t.Title + "."
	if t.Stopped != "" {
		p += " Where it stopped: " + t.Stopped + "."
	}
	if t.Next != "" {
		p += " Next step: " + t.Next
	}
	return p
}
