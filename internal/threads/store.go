package threads

import (
	"context"
	"errors"
	"time"

	"github.com/sturlabragason/fleet/internal/taskcli"
)

// record is what the store keeps about one thread: the part that cannot
// be derived.
type record struct {
	ID     string    `json:"id"`
	Title  string    `json:"title,omitempty"`
	Area   string    `json:"area,omitempty"`
	Agent  string    `json:"agent,omitempty"`
	Branch string    `json:"branch,omitempty"`
	State  State     `json:"state,omitempty"`  // Paused, Parked or LetGo; "" = derived
	Next   string    `json:"next,omitempty"`   // the pause note, or a resurface's next step
	Reason string    `json:"reason,omitempty"` // let go: why; else fleet's "auto: …" note
	At     time.Time `json:"at"`
	UUID   string    `json:"uuid,omitempty"`
	Ctx    string    `json:"ctx,omitempty"` // the task's ctx UDA (ADR-164)
}

// stored is everything a store holds.
type stored struct {
	Threads map[string]*record `json:"threads"`
	Ideas   []Idea             `json:"ideas"`
	Focus   string             `json:"focus,omitempty"`
	ScanAt  time.Time          `json:"scan_at,omitzero"` // the phrase backstop's last run
	// Imported is when the task CLI took over the file's threads and ideas.
	Imported time.Time `json:"imported,omitzero"`
	// Tasks are the pending admiral tasks and queue items that name a
	// thread (fleet_for) or an agent (fleet_queue); the task CLI only.
	Tasks []Task `json:"-"`
}

// store keeps park, let go, ideas, the focus and the backstop's clock:
// the task CLI when it is installed (store_taskw.go), else a JSON file
// (store_file.go).
type store interface {
	kind() string
	load(ctx context.Context) (*stored, error)
	// putThread writes r: State Paused pauses it, Parked parks it, LetGo
	// releases it, "" reopens it (with Next or Reason: resurfaces it).
	putThread(ctx context.Context, r record) error
	// putIdea adds i, or with again counts one more sighting of it.
	putIdea(ctx context.Context, i Idea, again bool, cfg Config) error
	// focus starts (or stops) r as the thread in focus; with timew its
	// the task CLI task too.
	focus(ctx context.Context, r record, start, timew bool) error
	scanned(ctx context.Context, at time.Time) error
}

// taskStore is a store that also holds admiral tasks and queue items:
// the task CLI.
type taskStore interface {
	// link sets the task's fleet_for to thread id; "" clears it.
	link(ctx context.Context, uuid, id string) error
	// closeTask completes the task, or deletes it.
	closeTask(ctx context.Context, uuid string, del bool) error
}

// openTaskw is taskcli.Open; tests swap it.
var openTaskw = taskcli.Open

// openStore is the task CLI when companion.Find finds it, else the file.
func openStore(home string) store {
	f := &fileStore{home: home}
	c, err := openTaskw()
	if err != nil {
		return f
	}
	return &taskwStore{c: c, file: f}
}

var errNoThread = errors.New("no such thread")

// errTasksUnread: the store's threads loaded but its linked tasks did not.
var errTasksUnread = errors.New("tasks could not be read")
