package routes

import (
	"path/filepath"
	"slices"
	"strings"
)

// maxSuggest is how many routes a spawn without one is pointed at.
const maxSuggest = 3

// Suggest names the routes a spawn in dir with prompt could have used
// (ADR-260): a route whose dir is dir, then one with a trigger in the prompt
// whose dir is empty or holds dir. At most maxSuggest, best first.
func Suggest(rs []Route, dir, prompt string) []string {
	dir = clean(dir)
	low := strings.ToLower(prompt)
	var exact, hit []string
	for _, r := range rs {
		rd := clean(ExpandDir(r.Dir))
		switch {
		case dir != "" && rd == dir:
			exact = append(exact, r.Name)
		case triggered(r.Triggers, low) && (rd == "" || dir == "" || within(dir, rd)):
			hit = append(hit, r.Name)
		}
	}
	out := append(exact, hit...)
	return out[:min(len(out), maxSuggest)]
}

func clean(d string) string {
	if d == "" {
		return ""
	}
	return filepath.Clean(d)
}

func within(dir, root string) bool {
	return strings.HasPrefix(dir, root+string(filepath.Separator))
}

func triggered(ts []string, low string) bool {
	return slices.ContainsFunc(ts, func(t string) bool {
		t = strings.ToLower(strings.TrimSpace(t))
		return t != "" && strings.Contains(low, t)
	})
}
