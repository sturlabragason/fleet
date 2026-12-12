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
