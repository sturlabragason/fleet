package taskcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// retryErr is how long a failed export is kept before trying again, so a
// missing or broken task CLI is not run on every 1 s redraw.
const retryErr = 30 * time.Second

// pollNoWatch is how often Load exports when the data directory can't be
// read, so there is nothing to watch.
const pollNoWatch = 10 * time.Second

// Live is an export kept until the task data changes: a read is a
// directory stat, and the export runs again only when a file in the data
// directory changed, the args changed, or the last run failed a while ago.
type Live struct {
	mu   sync.Mutex
	dir  string // the data directory, resolved on first use
	sig  string // what the data directory looked like at the last export
	args string
	at   time.Time
	ts   []Task
	err  error
}

// Load returns the exported tasks, from the last run
// when nothing changed since.
func (l *Live) Load(ctx context.Context, now time.Time, args ...string) ([]Task, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dir == "" {
		l.dir = dataDir(ctx)
	}
	sig, key := signature(l.dir), strings.Join(args, "\x00")
	if !l.stale(sig, key, now) {
		return l.ts, l.err
	}
	out, err := Export(ctx, args...)
	if err == nil {
		l.ts, err = Parse(out)
	}
	l.sig, l.args, l.at, l.err = sig, key, now, err
	if err != nil {
		l.ts = nil
	}
	return l.ts, l.err
}

// stale says the last export no longer holds: the data or the args
// changed, the day turned (a filter on "today" moves), a failure is old
// enough to retry, or there is no directory to watch and a poll is due.
func (l *Live) stale(sig, key string, now time.Time) bool {
	y1, m1, d1 := l.at.Date()
	y2, m2, d2 := now.Date()
	age := now.Sub(l.at)
	return l.at.IsZero() || sig != l.sig || key != l.args || y1 != y2 || m1 != m2 || d1 != d2 ||
		(l.err != nil && age >= retryErr) || (sig == "" && age >= pollNoWatch)
}

// dataDir is the task data.location, ~ expanded; the default dir when the CLI
// can't say. An empty dir means no watch: every Load exports.
func dataDir(ctx context.Context) string {
	d, err := Get(ctx, "rc.data.location")
	home, herr := os.UserHomeDir()
	if err != nil || d == "" {
		if herr != nil {
			return ""
		}
		return filepath.Join(home, ".task")
	}
	if rest, ok := strings.CutPrefix(d, "~"); ok && herr == nil {
		d = filepath.Join(home, rest)
	}
	return d
}

// signature is the name, size and mtime of each file in dir: task 3
// writes taskchampion.sqlite3, 2.x the *.data files. SQLite touches -shm
// and the -wal's mtime on a plain read, so -shm is skipped and the -wal
// counts by size only, an empty one not at all. "" when dir can't be read.
func signature(dir string) string {
	if dir == "" {
		return ""
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range es {
		name := e.Name()
		if !e.Type().IsRegular() || strings.HasSuffix(name, "-shm") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		mtime := fi.ModTime().UnixNano()
		if strings.HasSuffix(name, "-wal") {
			if fi.Size() == 0 {
				continue // made empty by a read, gone again after a checkpoint
			}
			mtime = 0
		}
		fmt.Fprintf(&b, "%s %d %d\n", name, fi.Size(), mtime)
	}
	return b.String()
}
