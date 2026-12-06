package worktree

import (
	"fmt"
	"maps"
	"os"
	"path"
	"strings"
)

// resolveFile rewrites one conflicted file in place, keeping both sides.
func resolveFile(dir, file string, theirsFirst bool) error {
	p := path.Join(dir, file)
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	out, ok := KeepBoth(string(b), theirsFirst)
	if !ok {
		return fmt.Errorf("%s: no conflict markers to resolve", file)
	}
	return os.WriteFile(p, []byte(out), 0o644)
}

// KeepBoth replaces every conflict region in content with both sides' lines,
// the newer side first and no markers left. With theirsFirst the incoming
// (replayed) side goes above. With diff3 markers a base line one side removed
// stays removed, and one both kept or both added appears once (#43: a renumbered ADR or
// CHANGELOG line replaces the old one). It reports whether any marker was found.
func KeepBoth(content string, theirsFirst bool) (string, bool) {
	lines := strings.Split(content, "\n")
	var out []string
	var ours, base, theirs []string
	const (
		plain = iota
		inOurs
		inBase
		inTheirs
	)
	state, found := plain, false
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "<<<<<<<") && state == plain:
			state, found = inOurs, true
			ours, base, theirs = nil, nil, nil
		case strings.HasPrefix(l, "|||||||") && state == inOurs:
			state = inBase
		case strings.HasPrefix(l, "=======") && (state == inOurs || state == inBase):
			state = inTheirs
		case strings.HasPrefix(l, ">>>>>>>") && state == inTheirs:
			state = plain
			out = append(out, resolveRegion(ours, base, theirs, theirsFirst)...)
		default:
			switch state {
			case inOurs:
				ours = append(ours, l)
			case inTheirs:
				theirs = append(theirs, l)
			case inBase:
				base = append(base, l)
			default:
				out = append(out, l)
			}
		}
	}
	if state != plain {
		return content, false
	}
	return strings.Join(out, "\n"), found
}

// resolveRegion turns one conflict region into the lines kept: the lines
// both sides start and end with once (diff3 does not trim them as the default
// style does), then the rest of each side in order, without the base lines
// the other side deleted and without theirs' copies of base lines. Lines are
// counted, so a repeated line is removed only as often as it was in base.
func resolveRegion(ours, base, theirs []string, theirsFirst bool) []string {
	pre := 0
	for pre < len(ours) && pre < len(theirs) && ours[pre] == theirs[pre] {
		pre++
	}
	suf := 0
	for suf < len(ours)-pre && suf < len(theirs)-pre && ours[len(ours)-1-suf] == theirs[len(theirs)-1-suf] {
		suf++
	}
	inBase := map[string]int{}
	for _, l := range base {
		inBase[l]++
	}
	for _, l := range ours[:pre] {
		inBase[l]--
	}
	for _, l := range ours[len(ours)-suf:] {
		inBase[l]--
	}
	o, t := ours[pre:len(ours)-suf], theirs[pre:len(theirs)-suf]
	deleted := map[string]int{}
	maps.Copy(deleted, inBase)
	for _, l := range t {
		deleted[l]--
	}
	drop := func(lines []string, gone map[string]int) []string {
		var out []string
		for _, l := range lines {
			if gone[l] > 0 {
				gone[l]--
				continue
			}
			out = append(out, l)
		}
		return out
	}
	o, t = drop(o, deleted), drop(t, inBase)
	out := append([]string(nil), ours[:pre]...)
	if theirsFirst {
		out = append(append(out, t...), o...)
	} else {
		out = append(append(out, o...), t...)
	}
	return append(out, ours[len(ours)-suf:]...)
}
