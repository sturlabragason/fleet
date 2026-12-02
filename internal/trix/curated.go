package trix

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/sysx"
)

// Fields are the parts of an entry a person may set by hand. A set field
// replaces the generated one on every rebuild.
type Fields struct {
	Name    string   `json:"name,omitempty"`
	Problem string   `json:"problem,omitempty"`
	When    string   `json:"when,omitempty"`
	WhenNot string   `json:"when_not,omitempty"`
	How     string   `json:"how,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Hidden  bool     `json:"hidden,omitempty"`
	// Proven and Added belong to a trick recorded with Add: where it worked
	// (a report, commit or PR), and that no source generates it.
	Proven string `json:"proven,omitempty"`
	Added  bool   `json:"added,omitempty"`
}

// Curated maps an entry id to its hand-set fields
// (~/.fleet/trix/curated.json).
type Curated map[string]Fields

// FieldNames are the names `fleet trix set` takes.
var FieldNames = []string{"name", "problem", "when", "when_not", "how", "tags", "hidden"}

func curatedPath(home string) string { return filepath.Join(Dir(home), "curated.json") }

// LoadCurated reads the curated fields; a missing file is none.
func LoadCurated(home string) (Curated, error) {
	c := Curated{}
	err := readJSON(curatedPath(home), "curated", &c)
	if errors.Is(err, os.ErrNotExist) {
		return Curated{}, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Apply lays the curated fields over generated tricks and appends the
// tricks recorded with Add.
func (c Curated) Apply(ts []Trick) []Trick {
	seen := map[string]bool{}
	for i := range ts {
		seen[ts[i].ID] = true
		f, ok := c[ts[i].ID]
		if !ok {
			continue
		}
		t := &ts[i]
		set := func(name string, dst *string, v string) {
			if v != "" {
				*dst = v
				t.Curated = append(t.Curated, name)
			}
		}
		set("name", &t.Name, f.Name)
		set("problem", &t.Problem, f.Problem)
		set("when", &t.When, f.When)
		set("when_not", &t.WhenNot, f.WhenNot)
		set("how", &t.How, f.How)
		if len(f.Tags) > 0 {
			t.Tags = f.Tags
			t.Curated = append(t.Curated, "tags")
		}
		if f.Hidden {
			t.Hidden = true
			t.Curated = append(t.Curated, "hidden")
		}
	}
	for _, id := range slices.Sorted(maps.Keys(c)) {
		if f := c[id]; f.Added && !seen[id] {
			ts = append(ts, f.recorded(id))
		}
	}
	return ts
}

func (f Fields) recorded(id string) Trick {
	t := Trick{
		ID: id, Kind: KindReport, Name: f.Name, Problem: f.Problem, When: f.When, WhenNot: f.WhenNot,
		How: f.How, Proven: []Ref{{Label: f.Proven}}, Tags: f.Tags, Hidden: f.Hidden,
	}
	if len(t.Tags) == 0 {
		t.Tags = Tags(t)
	}
	return t
}

// Add records a trick no source holds as report-<name's slug>: a technique
// an agent proved in its own work, with where it was proven, and tags as a
// comma list ("" derives them). A taken id is refused; fleet trix set
// changes an entry. No generated id starts with "report-".
func Add(home string, f Fields, tags string) (string, error) {
	if f.Name == "" || f.How == "" || f.Proven == "" {
		return "", errors.New("a trick needs a name, a how and where it was proven")
	}
	id := KindReport + "-" + slug(f.Name)
	f.Added, f.Tags = true, splitTags(tags)
	return id, updateCurated(home, func(c Curated) error {
		if _, ok := c[id]; ok {
			return fmt.Errorf("trick %q exists: fleet trix set changes it", id)
		}
		c[id] = f
		return nil
	})
}

// Set stores one curated field for id; an empty value clears it.
func Set(home, id, field, value string) error {
	return updateCurated(home, func(c Curated) error { return c.set(id, field, value) })
}

func (c Curated) set(id, field, value string) error {
	f := c[id]
	switch field {
	case "name":
		f.Name = value
	case "problem":
		f.Problem = value
	case "when":
		f.When = value
	case "when_not":
		f.WhenNot = value
	case "how":
		f.How = value
	case "tags":
		f.Tags = splitTags(value)
	case "hidden":
		f.Hidden = value == "true" || value == "yes" || value == "1"
	default:
		return fmt.Errorf("unknown field %q: want one of %s", field, strings.Join(FieldNames, ", "))
	}
	if f.empty() {
		delete(c, id)
	} else {
		c[id] = f
	}
	return nil
}

// updateCurated runs fn on curated.json under a lock and writes it back
// when fn succeeds, so agents adding at the same time keep each other's.
func updateCurated(home string, fn func(Curated) error) error {
	if err := os.MkdirAll(Dir(home), 0o700); err != nil {
		return fmt.Errorf("trix dir: %w", err)
	}
	lf, err := os.OpenFile(curatedPath(home)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("curated lock: %w", err)
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return fmt.Errorf("curated lock: %w", err)
	}
	defer sysx.Unlock(lf)
	c, err := LoadCurated(home)
	if err != nil {
		return err
	}
	if err := fn(c); err != nil {
		return err
	}
	return writeJSON(curatedPath(home), "curated", c)
}

func (f Fields) empty() bool {
	return !f.Added && f.Name == "" && f.Problem == "" && f.When == "" && f.WhenNot == "" && f.How == "" && len(f.Tags) == 0 && !f.Hidden
}

func splitTags(s string) []string {
	var out []string
	for t := range strings.SplitSeq(s, ",") {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}
