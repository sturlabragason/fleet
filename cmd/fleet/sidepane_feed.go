package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/sturlabragason/fleet/internal/board"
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
	cards := feed.FromReplies(rs, now.Add(-feedSince))
	b := f.Store.Load()
	for i := range cards {
		cards[i].Session = s.SessionID
		cards[i].Agents, cards[i].Files = sources(b, &cards[i])
		cards[i].Files = appendNew(cards[i].Files, localFiles(feed.Paths(cards[i].Body))...)
		cards[i].Mentions = namedAgents(b, cards[i].Body, cards[i].Agents)
	}
	return feed.Ingest(f.Home, cards, now)
}

// resultMax is how much of a result file a card reads for its links.
const resultMax = 64 << 10

// sources keeps the agents of a card that are on the board or closed
// recently, with the result files they wrote; the links in those files join
// the card's. A name that is no agent (the deck, a page) is dropped.
func sources(b *board.Board, c *feed.Card) (agents, files []string) {
	for _, n := range c.Agents {
		a, ok := b.Agents[n]
		if !ok {
			cl, closed := b.AnyClosed(n)
			if !closed {
				continue
			}
			a = &cl.Agent
		}
		agents = append(agents, n)
		path, written, ok := fleet.ResultPath(a)
		if !ok || !written {
			continue
		}
		files = append(files, path)
		if data, err := readHead(path, resultMax); err == nil {
			c.AddLinks(feed.Links(string(data)))
		}
	}
	return agents, files
}

// localFiles are the paths that name a file on this machine, ~ expanded.
func localFiles(paths []string) []string {
	home, _ := os.UserHomeDir() // no home: ~/ paths stay as written and fail the stat
	var out []string
	for _, p := range paths {
		if rest, ok := strings.CutPrefix(p, "~/"); ok && home != "" {
			p = filepath.Join(home, rest)
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			out = append(out, p)
		}
	}
	return out
}

func appendNew(xs []string, add ...string) []string {
	for _, x := range add {
		if !slices.Contains(xs, x) {
			xs = append(xs, x)
		}
	}
	return xs
}

// namedAgents are the board's agents body names as whole words, in the
// order it names them, other than the card's own agents (ADR-345).
func namedAgents(b *board.Board, body string, own []string) []string {
	var out []string
	words := strings.FieldsFunc(body, func(r rune) bool {
		return r != '-' && r != '_' && r != '.' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, w := range words {
		w = strings.TrimRight(w, ".")
		if _, ok := b.Agents[w]; ok && !slices.Contains(own, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func readHead(path string, n int64) ([]byte, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open result file: %w", err)
	}
	defer fh.Close()
	return io.ReadAll(io.LimitReader(fh, n))
}

// feedAct runs a card's key, button or click: go marks it read and shows
// the session behind it, x swipes it away, o opens its first link, f<n> its
// n-th file, u brings back the last swiped one, and r (with the typed
// text), y and n answer it (ADR-345).
func feedAct(ctx context.Context, f *fleet.Fleet, target string) (string, error) {
	target, text := sidepane.SplitInput(target)
	op, id, _ := sidepane.ParseFeedTarget(target)
	now := time.Now()
	if answer, ok := feedQuick[op]; ok {
		if op == "r" {
			answer = text
		}
		c, err := feedCard(f.Home, id)
		if err != nil {
			return "", err
		}
		to, err := f.FeedAnswer(c, answer, now)
		if err != nil {
			return "", err
		}
		return "✓ sent to " + to + ": " + clipHint(strings.TrimSpace(answer)), nil
	}
	if n, ok := strings.CutPrefix(op, "f"); ok && n != "" {
		c, err := feedCard(f.Home, id)
		if err != nil {
			return "", err
		}
		i, err := strconv.Atoi(n)
		if err != nil || i < 0 || i >= len(c.Files) {
			return "", fmt.Errorf("no result file %s on that card", n)
		}
		return actURL(ctx, f, c.Files[i])
	}
	switch op {
	case "go":
		if err := feed.Seen(f.Home, id, now); err != nil {
			return "", err
		}
		c, err := feedCard(f.Home, id)
		if err != nil {
			return "", err
		}
		return feedGo(ctx, f, c)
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
		c, err := feedCard(f.Home, id)
		if err != nil {
			return "", err
		}
		if len(c.Links) == 0 {
			return "", errors.New("no link on that card")
		}
		return actURL(ctx, f, c.Links[0].URL)
	}
	return "", fmt.Errorf("not a feed target: %s", target)
}

// feedQuick are the answer ops and what each sends; r sends what the user
// typed (ADR-345).
var feedQuick = map[string]string{"r": "", "y": "yes, go ahead with your default", "n": "no"}

func feedCard(home, id string) (feed.Card, error) {
	cards, _, err := feed.List(home)
	if err != nil {
		return feed.Card{}, err
	}
	for _, c := range cards {
		if c.ID == id {
			return c, nil
		}
	}
	return feed.Card{}, feed.ErrGone
}

// feedGo shows the session behind a card: the one agent its wake reported
// on (focused, resumed when closed, else its session adopted), or else the
// admiral that wrote it.
func feedGo(ctx context.Context, f *fleet.Fleet, c feed.Card) (string, error) {
	if len(c.Agents) != 1 {
		return focusAdmiral(f, c.Session)
	}
	name := c.Agents[0]
	b := f.Store.Load()
	if _, ok := b.Agents[name]; ok {
		return actAgent(ctx, f, name)
	}
	if _, ok := b.ClosedRecord(name, time.Now()); ok {
		_, held, err := f.Resume(name, "")
		if err != nil {
			return "", fmt.Errorf("resume %s: %w", name, err)
		}
		if held {
			return "queued " + name + " to resume (over max_working or low memory)", nil
		}
		return focusAgent(f, name, "resumed and ")
	}
	if cl, ok := b.AnyClosed(name); ok && cl.Agent.SessionID != "" {
		return actSession(ctx, f, cl.Agent.SessionID)
	}
	return "", fmt.Errorf("agent %s is gone and fleet kept no session for it", name)
}

// focusAdmiral moves focus to the main admiral's pane; session is the
// admiral session that wrote the card, named when it is no longer the one
// running.
func focusAdmiral(f *fleet.Fleet, session string) (string, error) {
	pane, err := supervisor.FindPaneOf(f.T, mainTarget(), supervisor.Main)
	if err != nil {
		return "", fmt.Errorf("admiral pane: %w", err)
	}
	if _, err := f.T.Run("select-window", "-t", pane); err != nil {
		return "", fmt.Errorf("show admiral: %w", err)
	}
	if _, err := f.T.Run("select-pane", "-t", pane); err != nil {
		return "", fmt.Errorf("show admiral: %w", err)
	}
	if cur := supervisor.CurrentOf(f.Home, f.T, mainTarget(), supervisor.Main).SessionID; session != "" && cur != session {
		return "showed the admiral; that reply came from its earlier session " + session, nil
	}
	return "showed the admiral", nil
}

func clipHint(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}
