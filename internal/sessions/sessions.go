// Package sessions finds sessions in the tools' own stores (Copilot
// session-state folders, Claude project transcripts) via the profiles'
// session_path globs, so `fleet adopt` works with words instead of IDs.
package sessions

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sturlabragason/fleet/internal/tools"
)

// Session is one session found in a tool's store.
type Session struct {
	ID        string    `json:"id"`
	Store     string    `json:"store"`   // the session_path pattern it came from
	Profile   string    `json:"profile"` // suggested profile to resume it with
	Path      string    `json:"path"`    // session folder or transcript file
	Dir       string    `json:"dir,omitempty"`
	Branch    string    `json:"branch,omitempty"`
	Title     string    `json:"title,omitempty"`
	Model     string    `json:"model,omitempty"`
	Updated   time.Time `json:"updated"`
	HasPrompt bool      `json:"has_prompt"`
	InUse     bool      `json:"in_use"`
	PID       int       `json:"pid,omitempty"`
	OnBoard   bool      `json:"on_board"`
	// Worker is true when the first prompt is a fleet worker or leader
	// playbook: a fleet agent's session, never an admiral's.
	Worker bool `json:"-"`
}

// Opts filter List. The zero value lists everything with a user prompt.
type Opts struct {
	Words    []string        // every word must appear in title, dir, branch or ID
	All      bool            // include sessions with no prompt and ones on the board
	Limit    int             // 0 = no limit
	Board    map[string]bool // session IDs already on the board
	SkipBusy bool            // leave out sessions in use (adopt)
	Store    string          // only this session_path pattern ("" = all)
	Since    time.Time       // only sessions updated at or after this time
	Dirs     []string        // only sessions run in one of these dirs (nil = any)
}

// IDRe is what a session ID looks like: 8+ chars so process scans stay specific.
var IDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{7,}$`)

type source struct {
	pattern  string
	profiles []tools.Profile // sorted by name
}

type cand struct {
	src      *source
	id, path string
	mtime    time.Time
}

// List returns sessions newest first. Only as many are parsed as the filters
// and Limit need.
func List(profiles map[string]tools.Profile, o Opts) ([]Session, error) {
	words := make([]string, 0, len(o.Words))
	for _, w := range o.Words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			words = append(words, w)
		}
	}
	var procs []Proc
	scanned := false
	var out []Session
	for _, c := range candidates(profiles, o.Store) {
		if c.mtime.Before(o.Since) {
			break // candidates come newest first
		}
		if !o.inDirs(c) {
			continue
		}
		s := parse(c)
		if len(o.Dirs) > 0 && !slices.Contains(o.Dirs, s.Dir) {
			continue
		}
		s.OnBoard = o.Board[s.ID]
		if !o.All && (!s.HasPrompt || s.OnBoard) {
			continue
		}
		if !s.matches(words) {
			continue
		}
		if !scanned {
			procs, scanned = Procs(), true
		}
		if pid, _ := Holder(s.ID, []string{s.Path}, procs); pid != 0 {
			s.InUse, s.PID = true, pid
		}
		if o.SkipBusy && s.InUse {
			continue
		}
		out = append(out, s)
		if o.Limit > 0 && len(out) >= o.Limit {
			break
		}
	}
	return out, nil
}

// Lookup returns the session with exactly this ID, or else every session whose
// ID starts with it when it is at least 8 characters long.
func Lookup(profiles map[string]tools.Profile, id, store string) []Session {
	if id == "" {
		return nil
	}
	var pre []cand
	for _, c := range candidates(profiles, store) {
		if c.id == id {
			return []Session{parse(c)}
		}
		if len(id) >= 8 && strings.HasPrefix(c.id, id) {
			pre = append(pre, c)
		}
	}
	out := make([]Session, len(pre))
	for i, c := range pre {
		out[i] = parse(c)
	}
	return out
}

// inDirs rules out a Claude transcript from outside o.Dirs before it is
// parsed: Claude names a project folder after its dir, every character
// other than a letter or digit turned into '-'.
func (o Opts) inDirs(c cand) bool {
	if len(o.Dirs) == 0 || !strings.HasSuffix(c.path, ".jsonl") {
		return true
	}
	return slices.ContainsFunc(o.Dirs, func(d string) bool { return filepath.Base(filepath.Dir(c.path)) == claudeProject(d) })
}

func (s Session) matches(words []string) bool {
	if len(words) == 0 {
		return true
	}
	hay := strings.ToLower(s.Title + "\n" + s.Dir + "\n" + s.Branch + "\n" + s.ID)
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// sources groups profiles by session_path; several profiles can share a store.
func sources(profiles map[string]tools.Profile) []*source {
	by := map[string]*source{}
	for _, n := range tools.Names(profiles) {
		p := profiles[n]
		if !strings.Contains(p.SessionPath, "{id}") {
			continue
		}
		if by[p.SessionPath] == nil {
			by[p.SessionPath] = &source{pattern: p.SessionPath}
		}
		by[p.SessionPath].profiles = append(by[p.SessionPath].profiles, p)
	}
	out := make([]*source, 0, len(by))
	for _, s := range by {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pattern < out[j].pattern })
	return out
}

// candidates globs every store and stats each match, newest first; nothing is parsed.
func candidates(profiles map[string]tools.Profile, store string) []cand {
	var out []cand
	for _, src := range sources(profiles) {
		if store != "" && src.pattern != store {
			continue
		}
		pre, suf, _ := strings.Cut(filepath.Base(src.pattern), "{id}")
		matches, _ := filepath.Glob(src.profiles[0].SessionGlob("*"))
		for _, m := range matches {
			b := filepath.Base(m)
			if !strings.HasPrefix(b, pre) || !strings.HasSuffix(b, suf) || len(b) <= len(pre)+len(suf) {
				continue
			}
			id := b[len(pre) : len(b)-len(suf)]
			if strings.HasPrefix(b, ".") || !IDRe.MatchString(id) {
				continue // e.g. Copilot's .session-operation-locks
			}
			if suf == "" { // folder-per-session store (Copilot)
				if st, err := os.Stat(m); err != nil || !st.IsDir() {
					continue
				}
			}
			out = append(out, cand{src: src, id: id, path: m, mtime: mtime(m)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].mtime.After(out[j].mtime) })
	return out
}

// mtime of a transcript, or of a session folder's events/workspace file.
func mtime(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	if st.IsDir() {
		for _, f := range []string{"events.jsonl", "workspace.yaml"} {
			if fs, err := os.Stat(filepath.Join(p, f)); err == nil {
				return fs.ModTime()
			}
		}
	}
	return st.ModTime()
}

// suggest picks the profile whose --model shares the session model's family,
// else the one with no args, else the first.
func suggest(ps []tools.Profile, model string) string {
	if fam := family(model); fam != "" {
		for _, p := range ps {
			if m := modelArg(p.Args); m != "" && family(m) == fam {
				return p.Name
			}
		}
	}
	for _, p := range ps {
		if len(p.Args) == 0 {
			return p.Name
		}
	}
	return ps[0].Name
}

func family(model string) string {
	f, _, _ := strings.Cut(strings.ToLower(model), "-")
	return f
}

func modelArg(args []string) string {
	for i, a := range args {
		if a == "--model" && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, "--model="); ok {
			return v
		}
	}
	return ""
}

// OneLine collapses whitespace and cuts to n runes with an ellipsis.
func OneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// Age is a compact age: 5m, 3h, 2d.
func Age(d time.Duration) string {
	switch {
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d"
}

// Short is the first 8 characters of an ID.
func Short(id string) string { return id[:min(8, len(id))] }

// workerHeads start the first prompt of every agent fleet spawns with a
// playbook (playbook.Compose).
var workerHeads = []string{"# Fleet worker playbook", "# Fleet leader playbook"}

// WorkerPrompt reports whether prompt is a fleet worker's first prompt.
func WorkerPrompt(prompt string) bool {
	prompt = strings.TrimSpace(prompt)
	return slices.ContainsFunc(workerHeads, func(h string) bool { return strings.HasPrefix(prompt, h) })
}

// Newest is the most recently written session in p's store that started in
// dir, has a user prompt and was written after since: the session a tool
// running in dir switched to after /clear (ADR-101). ok is false when none.
// A fleet worker's session (WorkerPrompt) and any id in skip (the board's
// agents) never count: a worker started in the same dir is not a /clear.
// A cheap dir check (Claude's project folder name, Copilot's workspace.yaml
// cwd) runs before any transcript is parsed.
func Newest(p tools.Profile, dir string, since time.Time, skip map[string]bool) (Session, bool) {
	if p.SessionPath == "" || dir == "" {
		return Session{}, false
	}
	dir = filepath.Clean(dir)
	proj := claudeProject(dir)
	for _, c := range candidates(map[string]tools.Profile{p.Name: p}, p.SessionPath) {
		if !c.mtime.After(since) {
			break
		}
		if st, err := os.Stat(c.path); err == nil && st.IsDir() {
			if filepath.Clean(CopilotCwd(c.path)) != dir {
				continue
			}
		} else if filepath.Base(filepath.Dir(c.path)) != proj {
			continue
		}
		if skip[c.id] {
			continue
		}
		if s := parse(c); s.HasPrompt && !s.Worker && s.Dir != "" && filepath.Clean(s.Dir) == dir {
			return s, true
		}
	}
	return Session{}, false
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// claudeProject is the folder Claude keeps a dir's transcripts in.
func claudeProject(dir string) string { return nonAlnum.ReplaceAllString(dir, "-") }
