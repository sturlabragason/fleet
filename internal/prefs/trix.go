package prefs

import (
	"fmt"

	"github.com/sturlabragason/fleet/internal/conf"
)

// Trix is the [trix] section: where bag-o-trix mines its catalog (ADR-240).
// Each key is a list of paths; a leading ~/ is expanded.
type Trix struct {
	ADR       []string // [trix] adr: repos whose ADR file (DESIGN.md or .fleet/repo.toml's) on main is read
	Ingest    []string // [trix] ingest: dirs holding result-ingest-*.md records
	Skills    []string // [trix] skills: dirs of <name>/SKILL.md, first wins on a name
	Playbooks []string // [trix] playbooks: markdown files read one entry per ## section
}

// DefaultTrix reads the skills every agent CLI on the machine loads.
func DefaultTrix() Trix {
	return Trix{Skills: []string{"~/.claude/skills", "~/.copilot/skills", "~/.agents/skills"}}
}

// LoadTrix reads [trix] from the config file; a key left out keeps its
// default, and a missing file or section is the default.
func LoadTrix() (Trix, error) {
	t := DefaultTrix()
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return expandTrix(t), fmt.Errorf("%s: %w", path, err)
	}
	sec := d["trix"]
	for key, dst := range map[string]*[]string{"adr": &t.ADR, "ingest": &t.Ingest, "skills": &t.Skills, "playbooks": &t.Playbooks} {
		if _, ok := sec[key]; ok {
			*dst = conf.List(sec, key)
		}
	}
	return expandTrix(t), nil
}

func expandTrix(t Trix) Trix {
	for _, l := range []*[]string{&t.ADR, &t.Ingest, &t.Skills, &t.Playbooks} {
		out := make([]string, 0, len(*l))
		for _, p := range *l {
			out = append(out, ExpandHome(p))
		}
		*l = out
	}
	return t
}
