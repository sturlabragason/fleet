package prefs

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
)

// LoadPinWordCeiling reads [rules] pin_word_ceiling (ADR-325): the most
// words the user's playbook layer plus the global pins may hold before
// `fleet rule add` refuses another rule. 0, or no line, is off.
func LoadPinWordCeiling() (int, error) {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	s := strings.TrimSpace(conf.Str(d["rules"], "pin_word_ceiling"))
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s [rules]: pin_word_ceiling %q: want a whole number of words, 0 for off", path, s)
	}
	return n, nil
}

// LoadHandoffTiers reads [handoff] tiers (ADR-327): true keeps decided and
// ruled-out turns until last in a handoff and adds fleet's footer. A
// missing file or line is false, today's handoff.
func LoadHandoffTiers() bool {
	d, err := conf.ParseFile(Path())
	if err != nil {
		return false // no or broken config: the default handoff
	}
	v, _ := conf.Bool(d["handoff"], "tiers")
	return v
}

// LoadSpawnPreflight reads [spawn] preflight: a shell command fleet runs in
// an agent's dir before every spawn, wake and resume, refusing it on a
// non-zero exit. "" (or no line) is off. A config fleet cannot read is an
// error, so a broken file never silently turns the gate off.
func LoadSpawnPreflight() (string, error) {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return strings.TrimSpace(conf.Str(d["spawn"], "preflight")), nil
}

// LoadSpawnWrap reads [spawn] wrap and wrap_when (ADR-341): wrap is a shell
// command fleet puts in front of an agent's command, wrap_when a check run in
// the agent's dir that decides whether it does ("" = always). wrap "" is off.
// A config fleet cannot read is an error, as for the preflight.
func LoadSpawnWrap() (wrap, when string, err error) {
	path := Path()
	d, err := conf.ParseFile(path)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", path, err)
	}
	return strings.TrimSpace(conf.Str(d["spawn"], "wrap")), strings.TrimSpace(conf.Str(d["spawn"], "wrap_when")), nil
}
