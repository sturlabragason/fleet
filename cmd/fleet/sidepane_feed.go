package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/feed"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sidepane"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// feedEvery is how often the panels pane reads the admiral's session log
// for new cards (ADR-324); it draws every second.
const feedEvery = 5 * time.Second

// feedSince is how far back a first read takes turns, so a new pane does
// not fill with a day of old wakes.
const feedSince = 12 * time.Hour

// bindPanels makes the panels pane read the main admiral's replies into
// the feed before each draw, at most every feedEvery.
func bindPanels(f *fleet.Fleet, v sidepane.View) (sidepane.View, sidepane.Activate) {
	rows := v.Rows
	var mu sync.Mutex
	var last time.Time
	v.Rows = func(ctx context.Context, r sidepane.Req) ([]sidepane.Row, error) {
		mu.Lock()
		due := r.Now.Sub(last) >= feedEvery
		if due {
			last = r.Now
		}
		mu.Unlock()
		if due {
			if err := ingestFeed(f, r.Now); err != nil {
				logx.For("sidepane").Warn("feed ingest", "err", err)
			}
		}
		return rows(ctx, r)
	}
	return v, panelAct(f)
}

// ingestFeed turns the main admiral's recent turns into cards.
func ingestFeed(f *fleet.Fleet, now time.Time) error {
	s := supervisor.CurrentOf(f.Home, f.T, mainTarget(), supervisor.Main)
	if s.SessionID == "" {
		return nil // no admiral running: nothing new to read
	}
	rs, ok := fleet.LogReplies(f.Profiles[s.Profile], s.SessionID)
	if !ok {
		return nil // a tool with no log fleet reads gives no cards
	}
	return feed.Ingest(f.Home, feed.FromReplies(rs, now.Add(-feedSince)), now)
}

// feedAct runs a card's key, button or click: show marks it read, x swipes
// it away, o opens its first link, u brings back the last swiped one.
func feedAct(ctx context.Context, f *fleet.Fleet, target string) (string, error) {
	op, id, _ := sidepane.ParseFeedTarget(target)
	now := time.Now()
	switch op {
	case "show":
		return "x read · o open link · u undo", feed.Seen(f.Home, id, now)
	case "x":
		c, err := feed.Dismiss(f.Home, id, now)
		if err != nil {
			return "", err
		}
		return "swiped: " + clipHint(c.Title) + " · u undo", nil
	case "u":
		c, err := feed.Undo(f.Home)
		if errors.Is(err, feed.ErrGone) {
			return "nothing to undo", nil
		}
		if err != nil {
			return "", err
		}
		return "back: " + clipHint(c.Title), nil
	case "o":
		cards, _, err := feed.List(f.Home)
		if err != nil {
			return "", err
		}
		for _, c := range cards {
			if c.ID == id && len(c.Links) > 0 {
				return actURL(ctx, f, c.Links[0].URL)
			}
		}
		return "", errors.New("no link on that card")
	}
	return "", fmt.Errorf("not a feed target: %s", target)
}

func clipHint(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}
