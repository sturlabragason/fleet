package fleet

import (
	"os"
	"strings"

	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/rules"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// RuleCeiling is the word ceiling for a new rule in path (ADR-325): [rules]
// pin_word_ceiling, with the global pins and, for a repo's layer, the
// user's layer as the words loaded besides path. Off when the key is 0 or
// missing.
func RuleCeiling(home, path string) (rules.Ceiling, error) {
	limit, err := prefs.LoadPinWordCeiling()
	if err != nil || limit == 0 {
		return rules.Ceiling{}, err
	}
	c := rules.Ceiling{Max: limit}
	for _, p := range supervisor.Pins(home) {
		if p.Topic == "" {
			c.Other += len(strings.Fields(p.Line))
		}
	}
	if user := rules.UserFile(home); path != user {
		b, _ := os.ReadFile(user) // no user layer: nothing loaded from it
		c.Other += len(strings.Fields(string(b)))
	}
	return c, nil
}
