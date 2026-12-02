package status

import (
	"strconv"
	"strings"
)

// Notice is one tool warning on screen (ADR-274). Key stays the same when
// the tool re-wraps the text at another width: the pattern's index and the
// text up to its first sentence end.
type Notice struct {
	Key, Text string
}

// Notices returns the tool warnings on screen that match the set's notice
// patterns, in screen order, one per Key: group 1 of the pattern, else the
// line, without Copilot's sidebar border.
func (s Set) Notices(text string) []Notice {
	if len(s.Notice) == 0 {
		return nil
	}
	var out []Notice
	seen := map[string]bool{}
	for l := range strings.SplitSeq(text, "\n") {
		l = strings.TrimRight(l, " ┃\u00a0")
		for i, r := range s.Notice {
			m := r.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			n := strings.TrimSpace(m[0])
			if len(m) > 1 && m[1] != "" {
				n = strings.TrimSpace(m[1])
			}
			k := n
			if j := strings.Index(n, ". "); j >= 0 {
				k = n[:j+1]
			}
			k = strconv.Itoa(i) + ":" + k
			if !seen[k] {
				seen[k] = true
				out = append(out, Notice{Key: k, Text: n})
			}
			break
		}
	}
	return out
}
