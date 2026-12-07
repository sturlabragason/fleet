// Package clara reads a repo's Clara board (ADR-310): the .clara folder of
// the clara-ipm CLI, one Markdown file per card, shared through git. Fleet
// reads the cards itself so the admiral can see and delegate them without
// Node; every change to the board goes through the clara CLI, a companion.
package clara

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/worktree"
)

// Spec is the clara CLI (npm package clara-ipm) as a companion.
var Spec = companion.Register(companion.Spec{
	Name:    "clara",
	Bins:    []string{"clara", "clara-ipm"},
	Env:     []string{"FLEET_CLARA"},
	Version: []string{"--version"},
	Feature: "fleet clara init (a repo's Clara board); reading a board needs no CLI",
	Hint:    `npm install -g clara-ipm (Node 22+), or [integrations.clara] path = "npx -y clara-ipm"`,
})

// ErrNoBoard means neither the repo's main checkout nor dir has a board.
var ErrNoBoard = errors.New("no Clara board (.clara/config.json)")

// Card is one ticket file's front matter, the fields fleet shows.
type Card struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Type      string   `json:"type"`
	Status    string   `json:"status"`
	Priority  string   `json:"priority"`
	Points    string   `json:"points,omitempty"`
	Assignee  string   `json:"assignee,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"`
	Rank      string   `json:"rank,omitempty"`
	Branch    string   `json:"branch,omitempty"`
	Question  string   `json:"blocked_question,omitempty"`
	Ready     bool     `json:"ready"`
}

// Board is a loaded .clara folder.
type Board struct {
	Dir      string   `json:"dir"` // the checkout that holds .clara
	Key      string   `json:"key"`
	Name     string   `json:"name"`
	Cards    []Card   `json:"cards"`
	Problems []string `json:"problems,omitempty"`
}

// Root is the checkout whose board counts for dir: the repo's main checkout
// when it has one (a worktree's copy is a branch's), else dir itself.
func Root(dir string) (string, error) {
	var cands []string
	if m, err := worktree.Main(dir); err == nil {
		cands = append(cands, m)
	}
	cands = append(cands, dir)
	for _, d := range cands {
		if _, err := os.Stat(filepath.Join(d, ".clara", "config.json")); err == nil {
			return d, nil
		}
	}
	return "", fmt.Errorf("%s: %w", dir, ErrNoBoard)
}

// Load reads the board that counts for dir. A card file that does not parse
// is a problem, not an error: the rest of the board still loads.
func Load(dir string) (Board, error) {
	root, err := Root(dir)
	if err != nil {
		return Board{}, err
	}
	b := Board{Dir: root}
	raw, err := os.ReadFile(filepath.Join(root, ".clara", "config.json"))
	if err != nil {
		return b, fmt.Errorf("read board config: %w", err)
	}
	var cfg struct{ Key, Name string }
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return b, fmt.Errorf("parse board config: %w", err)
	}
	b.Key, b.Name = cfg.Key, cfg.Name
	files, err := filepath.Glob(filepath.Join(root, ".clara", "tickets", "*.md"))
	if err != nil {
		return b, fmt.Errorf("list cards: %w", err)
	}
	for _, f := range files {
		c, err := readCard(f)
		if err != nil {
			b.Problems = append(b.Problems, fmt.Sprintf("%s: %v", filepath.Base(f), err))
			continue
		}
		b.Cards = append(b.Cards, c)
	}
	markReady(b.Cards, archivedDone(root))
	sortCards(b.Cards)
	return b, nil
}

func readCard(path string) (Card, error) {
	f, err := os.Open(path)
	if err != nil {
		return Card{}, fmt.Errorf("open card: %w", err)
	}
	defer f.Close()
	c := Card{Type: "task", Status: "backlog", Priority: "p2"}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	if !sc.Scan() || strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff")) != "---" {
		return c, errors.New("no front matter")
	}
	closed, key := false, ""
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "---" {
			closed = true
			break
		}
		// A block list item ("  - GEN-1") under a key written with no value.
		if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok && key == "depends_on" {
			c.DependsOn = append(c.DependsOn, unquote(strings.TrimSpace(item)))
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") {
			continue
		}
		key = strings.TrimSpace(k)
		set(&c, key, unquote(strings.TrimSpace(v)))
	}
	if err := sc.Err(); err != nil {
		return c, fmt.Errorf("read card: %w", err)
	}
	if !closed || c.ID == "" {
		return c, errors.New("front matter has no end or no id")
	}
	if want := strings.TrimSuffix(filepath.Base(path), ".md"); c.ID != want {
		return c, fmt.Errorf("id %s does not match the file name", c.ID)
	}
	return c, nil
}

func set(c *Card, k, v string) {
	if v == "" {
		return
	}
	fields := map[string]*string{
		"id": &c.ID, "title": &c.Title, "type": &c.Type, "status": &c.Status,
		"priority": &c.Priority, "points": &c.Points, "assignee": &c.Assignee,
		"rank": &c.Rank, "branch": &c.Branch, "blocked_question": &c.Question,
	}
	if p := fields[k]; p != nil {
		*p = v
	} else if k == "depends_on" {
		c.DependsOn = list(v)
	}
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}

// list reads a flow list, "[GEN-1, GEN-2]".
func list(v string) []string {
	var out []string
	for s := range strings.SplitSeq(strings.Trim(v, "[]"), ",") {
		if s = unquote(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// archivedDone is the ids of archived cards that were done: a dependency
// on one is met, as Clara counts it.
func archivedDone(root string) map[string]string {
	status := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(root, ".clara", "archive", "*.md")) // a fixed pattern: Glob cannot fail
	for _, f := range files {
		if c, err := readCard(f); err == nil && c.Status == "done" {
			status[c.ID] = "done"
		}
	}
	return status
}

// markReady sets Ready on cards anyone may claim now: todo, not an epic,
// nobody holds it and every dependency is done (Clara's own claim rules).
// status starts with the archived cards' states.
func markReady(cards []Card, status map[string]string) {
	for _, c := range cards {
		status[c.ID] = c.Status
	}
	for i := range cards {
		c := &cards[i]
		c.Ready = c.Status == "todo" && c.Type != "epic" && c.Assignee == ""
		for _, d := range c.DependsOn {
			if status[d] != "done" {
				c.Ready = false
			}
		}
	}
}

// statusOrder is the order a board is shown in: what needs someone first.
var statusOrder = map[string]int{"blocked": 0, "in_review": 1, "todo": 2, "in_progress": 3, "backlog": 4, "done": 5}

func sortCards(cards []Card) {
	sort.SliceStable(cards, func(i, j int) bool {
		a, b := cards[i], cards[j]
		if statusOrder[a.Status] != statusOrder[b.Status] {
			return statusOrder[a.Status] < statusOrder[b.Status]
		}
		if a.Ready != b.Ready {
			return a.Ready
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		return a.Rank < b.Rank
	})
}
