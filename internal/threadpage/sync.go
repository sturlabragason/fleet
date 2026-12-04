package threadpage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/threads"
)

// Every is the shortest gap between two publishes of a changed view.
const Every = 5 * time.Minute

// Seams to the threads engine; tests replace them.
var (
	snapshot = threads.Snapshot
	park     = threads.Park
	release  = threads.Release
	reopen   = threads.Reopen
	now      = time.Now
)

const (
	letGoReason = "let go from the threads page"
	pauseNext   = "paused from the threads page"
)

// Result is what one Sync did.
type Result struct {
	Applied   int      // changes from a Send
	Dropped   []string // ids a Send named that are not open threads, or failed
	Published bool
	URL       string // the page, once it was published
}

// state is <home>/threads/page.json: the last publish.
type state struct {
	Hash string    `json:"hash"`
	At   time.Time `json:"at"`
	URL  string    `json:"url"`
}

var mu sync.Mutex // one Sync at a time per process

// Sync takes a Send's answer and applies it, then republishes the page
// when the view changed and the last publish is Every old, after a Send,
// or when force is set. v is the current view of home.
func Sync(ctx context.Context, home string, v threads.View, force bool) (Result, error) {
	mu.Lock()
	defer mu.Unlock()
	var r Result
	path := filepath.Join(home, "threads", "page.json")
	var st state
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &st) // a broken file is a first publish
	}
	r.URL = st.URL
	var raw []byte
	ok := false
	if st.URL != "" { // nothing published yet, so nothing to take
		var err error
		if raw, ok, err = take(ctx); err != nil {
			// A page deleted on the host fails the take too; publishing brings it back.
			logx.For("threadpage").Warn("threads page answer", "err", err)
		}
	}
	if ok {
		r.Applied, r.Dropped = apply(ctx, home, v, raw)
		logx.For("threadpage").Info("threads page send", "applied", r.Applied, "dropped", r.Dropped)
		if r.Applied > 0 {
			var err error
			if v, err = snapshot(ctx, home, now()); err != nil {
				return r, fmt.Errorf("threads after send: %w", err)
			}
		}
		force = true
	}
	if !force && now().Sub(st.At) < Every {
		return r, nil
	}
	extra := pages(ctx, openIDs(v))
	h := hash(v, extra)
	if !force && h == st.Hash {
		return r, nil
	}
	url, err := put(ctx, v, extra)
	if err != nil {
		return r, err
	}
	r.Published, r.URL = true, url
	st = state{Hash: h, At: now(), URL: url}
	b, _ := json.Marshal(st)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return r, fmt.Errorf("threads page state: %w", err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return r, fmt.Errorf("threads page state: %w", err)
	}
	return r, nil
}

// Write renders the page and its answer.json into dir.
func Write(ctx context.Context, dir string, v threads.View) error {
	return write(dir, v, pages(ctx, openIDs(v)))
}

func openIDs(v threads.View) []string {
	var ids []string
	for _, t := range v.Threads {
		if t.State.Open() {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// write renders v with extra, the published pages per thread id.
func write(dir string, v threads.View, extra map[string][]string) error {
	f, err := os.Create(filepath.Join(dir, "index.html"))
	if err != nil {
		return fmt.Errorf("threads page: %w", err)
	}
	if err := Render(f, v, extra); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("threads page: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "answer.json"), Schema(), 0o600); err != nil {
		return fmt.Errorf("threads page schema: %w", err)
	}
	return nil
}

func put(ctx context.Context, v threads.View, extra map[string][]string) (string, error) {
	dir, err := os.MkdirTemp("", "fleet-threads-page-")
	if err != nil {
		return "", fmt.Errorf("threads page: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := write(dir, v, extra); err != nil {
		return "", err
	}
	return publish(ctx, dir)
}

// hash is what decides a republish: each open thread's section, title,
// next step, where it stopped, its links and its published pages. Ages
// alone do not count.
func hash(v threads.View, extra map[string][]string) string {
	s := sha256.New()
	for _, p := range threads.Sections(v) {
		fmt.Fprintf(s, "%s\x00%d\x00%t\x00%s\x00%s\x00%s\x00%s\x00%s\n", p.ID, p.Section, p.AskedYou, p.Title, p.Next, p.Stopped, strings.Join(p.Links, " "), strings.Join(extra[p.ID], " "))
	}
	return hex.EncodeToString(s.Sum(nil))
}

// apply carries out a Send: only ids of open threads in v, and only the
// change their section offers. The answer is data: text is only a reason.
func apply(ctx context.Context, home string, v threads.View, raw []byte) (n int, dropped []string) {
	var a struct {
		Decision string            `json:"decision"`
		Text     map[string]string `json:"text"`
	}
	if err := json.Unmarshal(raw, &a); err != nil || a.Decision != decision {
		logx.For("threadpage").Warn("threads page: answer dropped", "decision", a.Decision, "err", err)
		return 0, nil
	}
	open := map[string]threads.Thread{}
	for _, t := range v.Threads {
		if t.State.Open() {
			open[t.ID] = t
		}
	}
	why := strings.TrimSpace(a.Text["why"])
	if why == "" {
		why = letGoReason
	}
	done := map[string]bool{}
	for _, f := range idFields {
		for id := range strings.FieldsSeq(a.Text[f]) {
			t, ok := open[id]
			if !ok || done[id] {
				dropped = append(dropped, id)
				continue
			}
			done[id] = true
			if err := act(ctx, home, f, t, why); err != nil {
				logx.For("threadpage").Warn("threads page: change failed", "id", id, "field", f, "err", err)
				dropped = append(dropped, id)
				continue
			}
			n++
		}
	}
	return n, dropped
}

func act(ctx context.Context, home, field string, t threads.Thread, why string) error {
	if t.Working {
		return fmt.Errorf("%s is running; steer it in the overview", t.ID)
	}
	switch field {
	case "pause":
		if t.State.Resting() {
			return fmt.Errorf("%s is %s already", t.ID, t.State)
		}
		next := t.Next
		if next == "" {
			next = pauseNext
		}
		return park(ctx, home, t.ID, next)
	case "resume":
		if !t.State.Resting() {
			return fmt.Errorf("%s is not paused", t.ID)
		}
		return reopen(ctx, home, t.ID)
	}
	return release(ctx, home, t.ID, why)
}
