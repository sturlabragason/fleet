package fleet

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/followup"
	"github.com/sturlabragason/fleet/internal/todo"
	"github.com/sturlabragason/fleet/internal/waits"
)

// Extension is what a feature compiled in with a build tag adds to this
// package (DESIGN §15 "Extensions", ADR-126). It calls Register from its own
// init(); a default build registers nothing.
type Extension struct {
	Name string
	// Wake runs at the end of DeliverWake.
	Wake func(f *Fleet)
	// AdmiralBadge is extra border text per admiral name (pane option
	// @fleet_admiral_ext); a missing name shows nothing.
	AdmiralBadge func(f *Fleet) map[string]string
	// Todo opens the store for admiral open items and agent queues
	// (ADR-164); the first extension that sets it is used.
	Todo func() (todo.Store, error)
	// Waits adds items to the "waits on you" list (ADR-167), e.g. open
	// threads with their next step.
	Waits func(f *Fleet) []waits.Item
	// ThreadAction applies resume, pause or letgo (with a one-line reason)
	// to the thread id from the w view (ADR-168); the first extension that
	// sets it is used.
	ThreadAction func(f *Fleet, id, action, reason string) error
	// Threads lists the open, active threads (ADR-270): the away recap
	// names the one its agent works on, the radar heats their areas.
	Threads func(f *Fleet) []ThreadRef
	// Followup adds stalled work to the follow-up pass (ADR-268), e.g.
	// threads or the user's own todos; an item with a Thread is
	// resurfaced through ThreadAction when it is news.
	Followup func(f *Fleet) []followup.Item
}

// ThreadRef is one open thread as the away recap and the radar see it
// (ADR-270).
type ThreadRef struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	State   string    `json:"state"`
	Next    string    `json:"next,omitempty"`   // its next step
	Agent   string    `json:"agent,omitempty"`  // the agent working it; "" for none
	Area    string    `json:"area"`             // recall.Area of its dir
	Touched time.Time `json:"touched,omitzero"` // its last change
}

var exts []Extension

// Register adds an extension. Call it from init(); every registered
// extension's hooks run, in registration order.
func Register(e Extension) {
	if e.Name == "" {
		panic("fleet.Register: extension has no name")
	}
	for _, x := range exts {
		if x.Name == e.Name {
			panic("fleet.Register: extension " + e.Name + " registered twice")
		}
	}
	exts = append(exts, e)
}

func extWake(f *Fleet) {
	for _, e := range exts {
		if e.Wake != nil {
			e.Wake(f)
		}
	}
}

// extAdmiralBadge joins every extension's badge for an admiral with a space.
func extAdmiralBadge(f *Fleet) map[string]string {
	var out map[string]string
	for _, e := range exts {
		if e.AdmiralBadge == nil {
			continue
		}
		for a, s := range e.AdmiralBadge(f) {
			if s == "" {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			out[a] = strings.TrimSpace(out[a] + " " + s)
		}
	}
	return out
}

// TodoDo runs fn on the registered todo store (ADR-164); without one it is
// ok false with no error.
func TodoDo(fn func(ctx context.Context, s todo.Store) error) (ok bool, err error) {
	for _, e := range exts {
		if e.Todo != nil {
			return todo.Do(e.Todo, fn)
		}
	}
	return false, nil
}

// Thread actions the w view sends to Extension.ThreadAction (ADR-168).
const (
	ThreadResume = "resume"
	ThreadPause  = "pause"
	ThreadLetGo  = "letgo"
	// ThreadResurface brings stalled work back to the user (ADR-270); the follow-up pass uses it (ADR-268).
	ThreadResurface = "resurface"
)

// ErrNoThreads is ThreadAction in a build with no threads extension.
var ErrNoThreads = errors.New("thread actions need a threads extension, which this build does not have")

// ThreadAction runs the registered extension's thread action.
func (f *Fleet) ThreadAction(id, action, reason string) error {
	for _, e := range exts {
		if e.ThreadAction != nil {
			return e.ThreadAction(f, id, action, reason)
		}
	}
	return ErrNoThreads
}

// Threads is every registered extension's open threads; none in a
// default build.
func (f *Fleet) Threads() []ThreadRef {
	var out []ThreadRef
	for _, e := range exts {
		if e.Threads != nil {
			out = append(out, e.Threads(f)...)
		}
	}
	return out
}

// ThreadOf is the open thread agent works on, the most recently touched
// when there are several.
func (f *Fleet) ThreadOf(agent string) (ThreadRef, bool) {
	var best ThreadRef
	for _, t := range f.Threads() {
		if agent != "" && t.Agent == agent && (best.ID == "" || t.Touched.After(best.Touched)) {
			best = t
		}
	}
	return best, best.ID != ""
}
