package trix

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// Apply lays the curated fields over generated tricks.
func (c Curated) Apply(ts []Trick) []Trick {
	for i := range ts {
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
	return ts
}

// Set stores one curated field for id; an empty value clears it.
func Set(home, id, field, value string) error {
	c, err := LoadCurated(home)
	if err != nil {
		return err
	}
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
	return writeJSON(curatedPath(home), "curated", c)
}

func (f Fields) empty() bool {
	return f.Name == "" && f.Problem == "" && f.When == "" && f.WhenNot == "" && f.How == "" && len(f.Tags) == 0 && !f.Hidden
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
