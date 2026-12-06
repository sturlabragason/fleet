package todo

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Close condition kinds (ADR-308): the checkable fact that closes an item.
const (
	CloseTimer = "timer" // timer:stopped, no open timewarrior interval
	ClosePush  = "push"  // push:<repo>, the repo's main is in its upstream
	CloseAgent = "agent" // agent:<name>, the agent reported done or closed
	ClosePage  = "page"  // page:<id>, the page has an answer
	CloseTask  = "task"  // task:<uuid>, that task is completed
)

var closeKinds = []string{CloseTimer, ClosePush, CloseAgent, ClosePage, CloseTask}

// closeArg is what an argument may hold: the task CLI's attribute word,
// so a stored condition never reads as a filter or an rc override.
var closeArg = regexp.MustCompile(`^[A-Za-z0-9._/@+~-]+$`)

var hexRef = regexp.MustCompile(`^[0-9a-f-]{8,36}$`)

// ParseClose checks a close condition, "<kind>:<arg>" as fleet_note takes
// it or "<kind>@<arg>" as the store keeps it (the task CLI allows no second
// colon in an attribute).
func ParseClose(c string) (kind, arg string, err error) {
	c = strings.TrimSpace(c)
	i := strings.IndexAny(c, ":@")
	if i > 0 {
		kind, arg = c[:i], c[i+1:]
	}
	ok := slices.Contains(closeKinds, kind) && closeArg.MatchString(arg)
	if ok && kind == CloseTask {
		ok = hexRef.MatchString(arg)
	}
	if !ok {
		return "", "", fmt.Errorf("close %q: want timer:stopped, push:<repo dir>, agent:<name>, page:<id> or task:<uuid>", c)
	}
	return kind, arg, nil
}

// CloseValue is the stored form of a condition.
func CloseValue(kind, arg string) string { return kind + "@" + arg }

// Cond is it's close condition: its Close, else one InferClose reads
// from the text of an admiral item; ok false when it has none.
func Cond(it Item) (kind, arg string, ok bool) {
	c := it.Close
	if c == "" && slices.Contains(AdmiralKinds, it.Kind) {
		c = InferClose(it.Description)
	}
	if c == "" {
		return "", "", false
	}
	kind, arg, err := ParseClose(c)
	return kind, arg, err == nil
}

// InferClose reads a close condition from text, only for facts a word
// names exactly: a decide-<id> page, or a timer to stop. "" for none; a
// loosely phrased ask still needs an explicit done.
func InferClose(text string) string {
	ws := Words(strings.ToLower(text))
	for _, w := range ws {
		if strings.HasPrefix(w, "decide-") && len(w) > len("decide-") {
			return ClosePage + ":" + w
		}
	}
	if slices.Contains(ws, "timer") && slices.ContainsFunc(ws, func(w string) bool { return strings.HasPrefix(w, "stop") }) {
		return CloseTimer + ":stopped"
	}
	return ""
}
