// Package trix is bag-o-trix (ADR-240): a catalog of reusable tricks mined
// from ADRs, ingest results, skills and playbook sections, plus the ones
// agents record from their own work (Add), so an agent in
// any repo can ask "what have we already solved like this?". Entries are
// generated from the sources and rebuilt when a source changes; fields a
// person or agent curated survive every rebuild.
package trix

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// Kinds of source an entry comes from.
const (
	KindADR      = "adr"
	KindIngest   = "ingest"
	KindSkill    = "skill"
	KindPlaybook = "playbook"
	// KindReport is a trick an agent recorded from its own work (fleet trix add).
	KindReport = "report"
)

// Ref is one place a trick is proven: an ADR, an ingest record, a skill
// file, the commit that brought it and the code paths it names.
type Ref struct {
	Label  string   `json:"label"`            // "ADR-120", "ingest code-exec-mcp", "skill ingest"
	Path   string   `json:"path,omitempty"`   // file the trick is decided or written in
	Commit string   `json:"commit,omitempty"` // short hash that introduced it
	URL    string   `json:"url,omitempty"`    // artifact or page
	Files  []string `json:"files,omitempty"`  // code paths the decision names
}

// Trick is one catalog entry in pattern form (name, problem, when, when
// not, how), plus where it is proven and its tags.
type Trick struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Problem string   `json:"problem"`
	When    string   `json:"when,omitempty"`
	WhenNot string   `json:"when_not,omitempty"`
	How     string   `json:"how"`
	Proven  []Ref    `json:"proven"`
	Tags    []string `json:"tags"`
	// Curated names the fields a person set; a rebuild keeps them.
	Curated []string `json:"curated,omitempty"`
	Hidden  bool     `json:"hidden,omitempty"`
	// Text is the source text a query searches; never printed.
	Text string `json:"text,omitempty"`
}

// Catalog is the generated file, with the fingerprint of the sources it
// was built from.
type Catalog struct {
	Built       time.Time `json:"built"`
	Fingerprint string    `json:"fingerprint"`
	Tricks      []Trick   `json:"tricks"`
}

// Dir is where the catalog and the curated fields live.
func Dir(home string) string { return filepath.Join(home, "trix") }

func catalogPath(home string) string { return filepath.Join(Dir(home), "catalog.json") }

// Open returns the catalog, rebuilding it first when a source changed since
// it was built, or when force is set. A rebuild in which any source failed
// is never saved, so the next call tries again: Open returns the catalog on
// disk if there is one, else the partial one, with the error.
func Open(ctx context.Context, home string, src Sources, force bool) (Catalog, error) {
	var old Catalog
	readErr := readJSON(catalogPath(home), "catalog", &old)
	fp := withCurated(src.Fingerprint(ctx), home)
	if readErr == nil && !force && old.Fingerprint == fp {
		return old, nil
	}
	c, err := Build(ctx, src)
	cur, cerr := LoadCurated(home)
	if cerr != nil {
		err = errors.Join(err, cerr)
	}
	c.Tricks = cur.Apply(c.Tricks)
	if err != nil {
		if readErr == nil {
			return old, fmt.Errorf("rebuild catalog (kept the old one): %w", err)
		}
		return c, err
	}
	c.Fingerprint = fp
	return c, writeJSON(catalogPath(home), "catalog", c)
}

// withCurated folds curated.json's size and mtime into fp: an added trick
// lives only there, so a rebuild that raced an add is redone.
func withCurated(fp, home string) string {
	h := sha256.New()
	h.Write([]byte(fp))
	stamp(h, []string{curatedPath(home)})
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// OpenConfigured is Open on the [trix] sources of the config file. When a
// rebuild fails but an older catalog exists, it returns that catalog and
// the error, so a caller can warn and go on.
func OpenConfigured(ctx context.Context, home string, force bool) (Catalog, error) {
	p, err := prefs.LoadTrix()
	if err != nil {
		return Catalog{}, err
	}
	return Open(ctx, home, Sources{ADRRepos: p.ADR, IngestDirs: p.Ingest, SkillDirs: p.Skills, Playbooks: p.Playbooks}, force)
}

// Build reads every source into a fresh, uncurated catalog. A source that
// fails is skipped and its error returned with what the others gave.
func Build(ctx context.Context, src Sources) (Catalog, error) {
	var all []Trick
	var errs []error
	add := func(ts []Trick, err error) {
		all = append(all, ts...)
		errs = append(errs, err)
	}
	for _, r := range src.ADRRepos {
		add(fromADRs(ctx, r))
	}
	for _, d := range src.IngestDirs {
		add(fromIngests(ctx, d))
	}
	add(fromSkills(ctx, src.SkillDirs), nil)
	for _, f := range src.Playbooks {
		add(fromPlaybook(ctx, f))
	}
	errs = append(errs, ctx.Err())
	if len(all) == 0 {
		errs = append(errs, errors.New("no tricks found: set the [trix] sources in config.toml"))
	}
	for i := range all {
		all[i].Tags = Tags(all[i])
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return Catalog{Built: time.Now().UTC(), Tricks: all}, errors.Join(errs...)
}

// readJSON decodes the file at path into v; what names it in errors.
func readJSON(path, what string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", what, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

// writeJSON stores v at path, making its private dir first.
func writeJSON(path, what string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", what, err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	if err := fsx.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", what, err)
	}
	return nil
}

// Find returns the trick with id.
func (c Catalog) Find(id string) (Trick, bool) {
	for _, t := range c.Tricks {
		if t.ID == id {
			return t, true
		}
	}
	return Trick{}, false
}
