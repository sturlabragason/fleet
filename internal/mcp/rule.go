package mcp

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/rules"
)

// quotePair matches each quoted span, straight or curly, paired left to right.
var quotePair = regexp.MustCompile(`"[^"]*"|“[^”]*”`)

// hasUserWords reports whether text quotes at least one letter.
func hasUserWords(text string) bool {
	return slices.ContainsFunc(quotePair.FindAllString(text, -1), func(q string) bool {
		return strings.ContainsFunc(q, unicode.IsLetter)
	})
}

// checkRule refuses a rule=true note that could not become a rule: too long,
// or without the user's own words in quotes, so a misread cannot reach every
// worker as the user's rule (ADR-331).
func checkRule(rule bool, text string) error {
	if !rule {
		return nil
	}
	if _, err := rules.Normalize(text); err != nil {
		return err
	}
	if !hasUserWords(text) {
		return errors.New(`a rule carries the user's own words in quotes, with when they said them, then your reading, e.g. user 12 Dec 11:06: "never X" (ADR-331)`)
	}
	return nil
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
