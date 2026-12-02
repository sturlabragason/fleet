package fleet

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/status"
)

// QueuePlaces is the help text for a queue place (ADR-269).
const QueuePlaces = `top, bottom, a position N (1 starts next), "before <agent>" or "after <agent>"`

// ErrNotQueued is QueueMove's error for an agent that is not waiting in
// the spawn queue.
var ErrNotQueued = errors.New("not in the spawn queue")

// queueKey sorts the spawn queue: a moved agent's QueueRank (1..n), else
// its Created time, which is far larger, so a later spawn queues last.
func queueKey(a *board.Agent) int64 {
	if a.QueueRank != 0 {
		return a.QueueRank
	}
	return a.Created.UnixNano()
}

// QueueMove puts queued agent name at place (QueuePlaces) in the spawn
// queue and returns the queue's names in their new start order.
func (f *Fleet) QueueMove(name, place string) ([]string, error) {
	var names []string
	err := f.Store.Update(func(b *board.Board) error {
		q := QueueOrder(b.Sorted())
		if err := moveInQueue(q, name, place); err != nil {
			return err
		}
		names = queueNames(QueueOrder(b.Sorted()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("queue move %s: %w", name, err)
	}
	return names, nil
}

// QueueNames is the spawn queue's names in start order.
func (f *Fleet) QueueNames() []string {
	return queueNames(QueueOrder(f.Store.Load().Sorted()))
}

// IsQueued reports whether name waits in the spawn queue.
func (f *Fleet) IsQueued(name string) bool {
	a, ok := f.Store.Load().Agents[name]
	return ok && a.Status == string(status.Queued)
}

func queueNames(q []*board.Agent) []string {
	names := make([]string, len(q))
	for i, a := range q {
		names[i] = a.Name
	}
	return names
}

// moveInQueue moves name within q (in start order) to place and numbers
// every entry's QueueRank 1..n, so the order holds until the next move.
func moveInQueue(q []*board.Agent, name, place string) error {
	from := queueAt(q, name)
	if from < 0 {
		return fmt.Errorf("%s: %w", name, ErrNotQueued)
	}
	a := q[from]
	rest := append(append([]*board.Agent{}, q[:from]...), q[from+1:]...)
	to, err := queueIndex(rest, name, place)
	if err != nil {
		return err
	}
	rest = append(rest[:to], append([]*board.Agent{a}, rest[to:]...)...)
	for i, x := range rest {
		x.QueueRank = int64(i + 1)
	}
	return nil
}

// queuePlace is a parsed place: word is top, bottom, before or after with
// other the agent named; word "" is position n (1-based).
type queuePlace struct {
	word, other string
	n           int
}

// parseQueuePlace reads a place (QueuePlaces).
func parseQueuePlace(place string) (queuePlace, error) {
	p := strings.TrimSpace(place)
	word, other, _ := strings.Cut(strings.ReplaceAll(p, ":", " "), " ")
	word, other = strings.ToLower(word), strings.TrimSpace(other)
	switch word {
	case "top", "first":
		return queuePlace{word: "top"}, nil
	case "bottom", "last":
		return queuePlace{word: "bottom"}, nil
	case "before", "after":
		if other != "" {
			return queuePlace{word: word, other: other}, nil
		}
	}
	if n, err := strconv.Atoi(p); err == nil && n >= 1 {
		return queuePlace{n: n}, nil
	}
	return queuePlace{}, fmt.Errorf("bad queue place %q: want %s", place, QueuePlaces)
}

// queueIndex is where place puts the moved agent name in rest, the queue
// without it: an index 0..len(rest).
func queueIndex(rest []*board.Agent, name, place string) (int, error) {
	p, err := parseQueuePlace(place)
	if err != nil {
		return 0, err
	}
	switch p.word {
	case "top":
		return 0, nil
	case "bottom":
		return len(rest), nil
	case "before", "after":
		if p.other == name {
			return 0, fmt.Errorf("can't move %s %s itself", name, p.word)
		}
		i := queueAt(rest, p.other)
		if i < 0 {
			return 0, fmt.Errorf("%s: %w", p.other, ErrNotQueued)
		}
		if p.word == "after" {
			i++
		}
		return i, nil
	}
	return min(p.n-1, len(rest)), nil
}

func queueAt(q []*board.Agent, name string) int {
	for i, a := range q {
		if a.Name == name {
			return i
		}
	}
	return -1
}

// placeQueued moves a just-queued spawn to place; a drain that already
// claimed it leaves nothing to move, so that is logged, not an error.
func (f *Fleet) placeQueued(a *board.Agent, place string) {
	if _, err := f.QueueMove(a.Name, place); err != nil {
		logx.For("fleet").Warn("queue place not applied", "agent", a.Name, "place", place, "err", err)
	}
}
