// Package panels stores the side pane panels agents publish through the
// fleet MCP server (ADR-281): a named text, list, key-value or progress
// panel per agent, one JSON file each under <home>/sidepanes/panels, drawn
// by the built-in `panels` side pane view. Agent text is untrusted: every
// string is stripped of escape sequences and control characters on the way
// in and again on the way out.
package panels

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/fsx"
)

// Kinds of panel.
const (
	KindText     = "text"     // Text is a markdown subset
	KindList     = "list"     // Items are bullets
	KindKV       = "kv"       // Items are "key: value" rows
	KindProgress = "progress" // Done of Total, Text is the label
)

// Limits (ADR-281). PROPOSED by us: enough for a status card, too small to
// turn the side column into a log.
const (
	MaxText     = 4000 // bytes of Text
	MaxItems    = 40
	MaxItem     = 200 // runes per item
	MaxTitle    = 60  // runes
	PerOwner    = 4
	MaxPanels   = 16
	MinInterval = 2 * time.Second // between two puts of one panel
)

// Panel is one published panel.
type Panel struct {
	Owner   string    `json:"owner"` // agent name, or "admiral.<name>"
	Name    string    `json:"name"`
	Title   string    `json:"title,omitempty"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text,omitempty"`
	Items   []string  `json:"items,omitempty"`
	Done    float64   `json:"done,omitempty"`
	Total   float64   `json:"total,omitempty"`
	Pin     bool      `json:"pin,omitempty"`     // kept after the owner closes
	Target  string    `json:"target,omitempty"`  // the heading's action target (ADR-287)
	Targets []string  `json:"targets,omitempty"` // Targets[i] is Items[i]'s, "" for none
	Updated time.Time `json:"updated"`
}

// AdmiralOwner is the owner name of an admiral's panels.
func AdmiralOwner(admiral string) string { return "admiral." + admiral }

// IsAdmiral reports whether owner is an admiral; its panels stay until removed.
func IsAdmiral(owner string) bool { return strings.HasPrefix(owner, "admiral.") }

var (
	nameRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	ownerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// Dir is where the panels live.
func Dir(home string) string { return filepath.Join(home, "sidepanes", "panels") }

func path(home, owner, name string) string {
	return filepath.Join(Dir(home), owner+"~"+name+".json")
}

// List returns every panel, by owner then name. A file that does not parse
// is skipped.
func List(home string) ([]Panel, error) {
	fs, err := filepath.Glob(filepath.Join(Dir(home), "*~*.json"))
	if err != nil {
		return nil, fmt.Errorf("list panels: %w", err)
	}
	ps := make([]Panel, 0, len(fs))
	for _, f := range fs {
		b, err := os.ReadFile(f)
		if err != nil {
			continue // removed since the glob
		}
		var p Panel
		if json.Unmarshal(b, &p) != nil || valid(p) != nil {
			continue // not one Put wrote
		}
		ps = append(ps, Sanitize(p))
	}
	slices.SortFunc(ps, func(a, b Panel) int { return cmp.Or(cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.Name, b.Name)) })
	return ps, nil
}

// Put checks, cleans and stores p for its owner, replacing its earlier
// version. It refuses a bad name or kind, content over the limits, more
// panels than PerOwner or MaxPanels, and a second put within MinInterval.
func Put(home string, p Panel, now time.Time) (Panel, error) {
	p.Kind = cmp.Or(p.Kind, KindText)
	if err := valid(p); err != nil {
		return p, err
	}
	all, err := List(home)
	if err != nil {
		return p, err
	}
	if err := room(all, p, now); err != nil {
		return p, err
	}
	p = Sanitize(p)
	p.Updated = now
	b, err := json.Marshal(p)
	if err != nil {
		return p, fmt.Errorf("encode panel: %w", err)
	}
	if err := os.MkdirAll(Dir(home), 0o700); err != nil {
		return p, fmt.Errorf("panels dir: %w", err)
	}
	if err := fsx.WriteFile(path(home, p.Owner, p.Name), b, 0o600); err != nil {
		return p, fmt.Errorf("write panel: %w", err)
	}
	return p, nil
}

// room refuses p when its owner or the column is full, or p was put too
// recently. The counts are soft: two owners racing may pass one over.
func room(all []Panel, p Panel, now time.Time) error {
	mine, exists := 0, false
	for _, o := range all {
		if o.Owner != p.Owner {
			continue
		}
		mine++
		if o.Name == p.Name {
			exists = true
			if d := now.Sub(o.Updated); d >= 0 && d < MinInterval {
				return fmt.Errorf("panel %s was updated %s ago; update it at most every %s", p.Name, d.Round(100*time.Millisecond), MinInterval)
			}
		}
	}
	switch {
	case exists:
		return nil
	case mine >= PerOwner:
		return fmt.Errorf("%s has %d panels, the most one owner may have: remove one first", p.Owner, mine)
	case len(all) >= MaxPanels:
		return fmt.Errorf("the side column has %d panels, the most it takes", len(all))
	}
	return nil
}

// valid checks p against the limits, on put and on read, so a file
// written by hand gets no further than a put would.
func valid(p Panel) error {
	if !ownerRE.MatchString(p.Owner) {
		return fmt.Errorf("bad owner %q", p.Owner)
	}
	if !nameRE.MatchString(p.Name) {
		return errors.New("name must be 1-32 of a-z 0-9 _ -, starting with a letter or digit")
	}
	if !slices.Contains([]string{KindText, KindList, KindKV, KindProgress}, p.Kind) {
		return errors.New("kind must be text, list, kv or progress")
	}
	if len(p.Text) > MaxText {
		return fmt.Errorf("text is %d bytes, over %d", len(p.Text), MaxText)
	}
	if utf8.RuneCountInString(p.Title) > MaxTitle {
		return fmt.Errorf("title is over %d characters", MaxTitle)
	}
	if len(p.Items) > MaxItems {
		return fmt.Errorf("%d items, over %d", len(p.Items), MaxItems)
	}
	for _, it := range p.Items {
		if utf8.RuneCountInString(it) > MaxItem {
			return fmt.Errorf("an item is over %d characters", MaxItem)
		}
	}
	if p.Kind == KindProgress && !(p.Total > 0 && p.Done >= 0) {
		return errors.New("progress needs max > 0 and value >= 0")
	}
	return validTargets(p)
}

// Remove deletes owner's panel name.
func Remove(home, owner, name string) error {
	if !ownerRE.MatchString(owner) || !nameRE.MatchString(name) {
		return fmt.Errorf("no panel %s of %s", name, owner)
	}
	if err := os.Remove(path(home, owner, name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("no panel %s of %s", name, owner)
		}
		return fmt.Errorf("remove panel: %w", err)
	}
	return nil
}

// DropOwner removes owner's panels that are not pinned, when it closes.
func DropOwner(home, owner string) (int, error) {
	ps, err := List(home)
	n := 0
	for _, p := range ps {
		if p.Owner != owner || p.Pin {
			continue
		}
		if e := Remove(home, owner, p.Name); e != nil {
			err = errors.Join(err, e)
			continue
		}
		n++
	}
	return n, err
}

// Sanitize cleans every string of p (Clean); a title, item or target keeps
// no newline.
func Sanitize(p Panel) Panel {
	p.Title = oneLine(p.Title)
	p.Text = Clean(p.Text)
	p.Items = oneLines(p.Items)
	p.Target = oneLine(p.Target)
	p.Targets = oneLines(p.Targets)
	return p
}

func oneLine(s string) string { return strings.ReplaceAll(Clean(s), "\n", " ") }

// oneLines is oneLine of each of ss, in a new slice.
func oneLines(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = oneLine(s)
	}
	return out
}

// Clean drops terminal escape sequences, control characters other than a
// newline (a tab becomes spaces) and bidi overrides from untrusted text.
func Clean(s string) string {
	s = ansi.Strip(strings.ReplaceAll(s, "\t", "    "))
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case unicode.IsControl(r), r == utf8.RuneError,
			r >= 0x200e && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
}
