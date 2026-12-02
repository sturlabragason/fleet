package todo

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Todo hygiene (ADR-241 b): an admiral item older than its kind's age limit,
// or one a newer item supersedes, leaves the open list. It is archived, never
// deleted: the store completes it and the archive log keeps it, so it can be
// listed and restored.

// MaxAge is how long an admiral item of each kind stays open: three days
// for every kind, asks too (ADR-266). An ask nobody acted on in three days
// is no longer live, and the archive keeps it for a restore.
var MaxAge = map[string]time.Duration{
	Followup: 3 * 24 * time.Hour,
	Ask:      3 * 24 * time.Hour,
	Promise:  3 * 24 * time.Hour,
	Request:  3 * 24 * time.Hour,
}

// Archive is one item leaving the open list and why.
type Archive struct {
	Item   Item
	Reason string
}

var (
	citeRe   = regexp.MustCompile(`\[([0-9a-f]{8})\]`)
	tagRe    = regexp.MustCompile(`^(\[[^\]]*\]\s*)+`)
	stampRe  = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[ t]?)?\(?\d{1,2}:\d{2}\)?\s*:?\s*`)
	authorRe = regexp.MustCompile(`^([\w.-]+\s+){0,2}[\w.-]+,?\s+\(?\d{1,2}[:.]\d{2}\)?\s*:\s+`)
)

// Norm is an item's text for the near-duplicate check: without leading
// [tags], a leading time and a leading "who (HH:MM):" prefix (a "name:"
// with no time is text: it often names the branch or agent), then
// lower case, punctuation as spaces, spaces squeezed.
func Norm(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = tagRe.ReplaceAllString(s, "")
	s = stampRe.ReplaceAllString(s, "")
	s = authorRe.ReplaceAllString(s, "")
	s = stampRe.ReplaceAllString(s, "")
	s = citeRe.ReplaceAllString(s, " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// tidyKind is whether hygiene looks at an item of kind k: only the
// admiral's kinds and followups, never a session or queue item.
func tidyKind(k string) bool { return k == Followup || slices.Contains(AdmiralKinds, k) }

// Tidy plans which of an admiral's open items to archive at now: an item
// a newer one cites by its [id], or one a newer item of its kind says again
// (Norm), is superseded by it; any other item older than MaxAge of its kind
// is stale. It changes nothing, and the same items give the same plan.
func Tidy(open []Item, now time.Time) []Archive {
	its := slices.Clone(open)
	slices.SortStableFunc(its, func(a, b Item) int { return a.Entry.Compare(b.Entry) })
	gone := map[string]bool{}
	var out []Archive
	drop := func(it Item, reason string) {
		if !gone[it.UUID] {
			gone[it.UUID] = true
			out = append(out, Archive{it, reason})
		}
	}
	byID := map[string]int{}
	latest := map[string]int{} // kind + Norm -> index of the newest item
	for i, it := range its {
		if !tidyKind(it.Kind) {
			continue
		}
		byID[it.ID()] = i
		key := it.Kind + "\x00" + Norm(it.Description)
		if j, ok := latest[key]; ok {
			drop(its[j], "superseded by "+it.ID())
		}
		latest[key] = i
	}
	for i, it := range slices.Backward(its) {
		if !tidyKind(it.Kind) {
			continue
		}
		for _, m := range citeRe.FindAllStringSubmatch(it.Description, -1) {
			if j, ok := byID[m[1]]; ok && j < i {
				drop(its[j], "superseded by "+it.ID())
			}
		}
	}
	for _, it := range its {
		if d, ok := MaxAge[it.Kind]; ok && now.Sub(it.Entry) > d {
			drop(it, fmt.Sprintf("stale: open over %d days", int(d.Hours()/24)))
		}
	}
	return out
}

// Archived states in the archive log.
const (
	StateArchived = "archived"
	StateRestored = "restored"
)

// Record is one line of the archive log: an item archived, or restored as
// a new item (As).
type Record struct {
	State  string    `json:"state"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason,omitempty"`
	As     string    `json:"as,omitempty"`
	Item   Item      `json:"item"`
}

func appendLog(path string, r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("archive record: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open archive log: %w", err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write archive log: %w", err)
	}
	return f.Close()
}

// ArchivedItems is the archive log at path folded to what is archived now
// (not restored since), newest first. No log is none.
func ArchivedItems(path string) ([]Record, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open archive log: %w", err)
	}
	defer f.Close()
	var out []Record
	at := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue // a torn last line from a crash; the rest still reads
		}
		i, seen := at[r.Item.UUID]
		switch {
		case r.State == StateArchived && !seen:
			at[r.Item.UUID] = len(out)
			out = append(out, r)
		case r.State == StateArchived:
			out[i] = r
		case r.State == StateRestored && seen:
			out[i].State = StateRestored
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read archive log: %w", err)
	}
	out = slices.DeleteFunc(out, func(r Record) bool { return r.State != StateArchived })
	slices.Reverse(out)
	return out, nil
}

// Sweep archives what Tidy plans for open at now (Retire) and returns open
// without the archived items.
func Sweep(ctx context.Context, st Store, path string, open []Item, now time.Time, budget time.Duration) ([]Item, error) {
	return Retire(ctx, st, path, open, Tidy(open, now), now, budget)
}

// About plans the archive of the open items that name agent as a word and
// were filed before its done report at done (ADR-266): the report answers
// them, and what it leaves for the user the admiral files after reading it.
func About(open []Item, agent string, done time.Time) []Archive {
	var out []Archive
	for _, it := range open {
		if tidyKind(it.Kind) && it.Entry.Before(done) && slices.Contains(Words(it.Description), agent) {
			out = append(out, Archive{it, "agent closed: " + agent + " reported done"})
		}
	}
	return out
}

// Retire archives plan into the archive log at path until budget is spent
// (each one is a store write; the rest go on the next sweep). It returns
// open without the archived items. The store completes an item before the
// log has it; a store keeps what it completed, so a failed log write loses
// nothing.
func Retire(ctx context.Context, st Store, path string, open []Item, plan []Archive, now time.Time, budget time.Duration) ([]Item, error) {
	start := time.Now()
	gone := map[string]bool{}
	for _, a := range plan {
		if time.Since(start) > budget {
			break
		}
		if _, err := st.Done(ctx, a.Item.UUID); err != nil {
			return dropGone(open, gone), fmt.Errorf("archive %s: %w", a.Item.ID(), err)
		}
		gone[a.Item.UUID] = true
		r := Record{State: StateArchived, At: now, Reason: a.Reason, Item: a.Item}
		if err := appendLog(path, r); err != nil {
			return dropGone(open, gone), err
		}
	}
	return dropGone(open, gone), nil
}

func dropGone(open []Item, gone map[string]bool) []Item {
	return slices.DeleteFunc(slices.Clone(open), func(it Item) bool { return gone[it.UUID] })
}

// Restore files the archived item whose id starts with ref again, as a new
// open item, and logs that it was restored.
func Restore(ctx context.Context, st Store, path, ref string) (Item, error) {
	recs, err := ArchivedItems(path)
	if err != nil {
		return Item{}, err
	}
	ref = strings.Trim(strings.TrimSpace(ref), "[]")
	var hit []Record
	for _, r := range recs {
		if ref != "" && strings.HasPrefix(r.Item.UUID, ref) {
			hit = append(hit, r)
		}
	}
	switch len(hit) {
	case 0:
		return Item{}, fmt.Errorf("no archived item %q", ref)
	case 1:
	default:
		return Item{}, fmt.Errorf("%d archived items start with %q", len(hit), ref)
	}
	old := hit[0].Item
	it, err := st.Add(ctx, Item{Description: old.Description, Ctx: old.Ctx, Admiral: old.Admiral, Kind: old.Kind, Sessions: old.Sessions})
	if err != nil {
		return Item{}, fmt.Errorf("restore %s: %w", old.ID(), err)
	}
	return it, appendLog(path, Record{State: StateRestored, At: time.Now(), As: it.UUID, Item: old})
}

// Line is "[id] kind: text (archived <date>: reason)".
func (r Record) Line() string {
	it := r.Item
	it.Sessions = nil
	return fmt.Sprintf("%s (archived %s: %s)", it.Line(), r.At.Format("2006-01-02"), r.Reason)
}
