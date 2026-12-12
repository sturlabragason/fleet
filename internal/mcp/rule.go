package mcp

import (
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/rules"
)

// checkRule refuses a rule=true note that could not become a rule (too long).
func checkRule(rule bool, text string) error {
	if !rule {
		return nil
	}
	_, err := rules.Normalize(text)
	return err
}

// ruleNote adds a fleet_note rule=true to the user's playbook layer, so every
// later spawn gets it (ADR-131); out is the note's own result.
func ruleNote(out, home, text string) (string, error) {
	r, added, err := addUserRule(home, text)
	if err != nil {
		return out + "; not a rule: " + err.Error(), nil //nolint:nilerr // the note was saved; the rule failure is part of the result text
	}
	if !added {
		return out + "; already a standing rule: " + r, nil
	}
	return out + "; standing rule, now in every new spawn's playbook (fleet rule ls)", nil
}

// addUserRule adds text to the user's layer under the word ceiling (ADR-325).
func addUserRule(home, text string) (string, bool, error) {
	path := rules.UserFile(home)
	c, err := fleet.RuleCeiling(home, path)
	if err != nil {
		return "", false, err
	}
	return rules.Add(path, text, c)
}
