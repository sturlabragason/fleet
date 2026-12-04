package main

// The threads behind public fleet.Extension (ADR-168, ADR-270, ADR-272): the
// w view's thread actions, the follow-up pass's resurface, the open threads
// the away recap and the radar read, and the tidy that pauses, parks and
// resurfaces threads on the watcher's poll.
import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/threads"
	"github.com/sturlabragason/fleet/internal/ui"
)

func init() {
	fleet.Register(fleet.Extension{Name: "threads", Wake: threadsWake, ThreadAction: threadAction, Threads: threadRefs})
}

// threadRefs is the open, active threads from the overview's poll cache:
// none until its first Snapshot is in.
func threadRefs(f *fleet.Fleet) []fleet.ThreadRef {
	v, ok := ui.CachedView(&backend{f: f})
	if !ok {
		return nil
	}
	var out []fleet.ThreadRef
	for _, t := range v.Threads {
		if t.State != threads.Active {
			continue
		}
		out = append(out, fleet.ThreadRef{ID: t.ID, Title: t.Title, State: string(t.State), Next: t.Next,
			Agent: t.Live, Area: t.Area, Touched: t.Touched})
	}
	return out
}

func threadAction(f *fleet.Fleet, id, action, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch action {
	case fleet.ThreadResume:
		return threads.Reopen(ctx, f.Home, id)
	case fleet.ThreadPause:
		return threads.Park(ctx, f.Home, id, reason)
	case fleet.ThreadLetGo:
		return threads.Release(ctx, f.Home, id, reason)
	case fleet.ThreadResurface:
		return threads.Resurface(ctx, f.Home, id, reason)
	}
	return fmt.Errorf("thread action %q: want resume, pause, letgo or resurface", action)
}

// tidying keeps one tidy at a time in this process.
var tidying atomic.Bool

// threadsWake starts the tidy when one is due. It runs off the poll: the
// first run on a big home writes many tasks.
func threadsWake(f *fleet.Fleet) {
	if f.Home == "" || tidying.Load() || !threads.TidyDue(f.Home, time.Now()) || !tidying.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer tidying.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		done, err := threads.Tidy(ctx, f.Home, time.Now())
		log := logx.For("threads")
		for _, d := range done {
			log.Info("tidy", "change", d)
		}
		if err != nil {
			log.Warn("tidy", "err", err)
		}
	}()
}
