package threads

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sturlabragason/fleet/internal/recall"
)

// foldSubagents drops subagent sessions (Claude Code keeps them at
// <parent>/subagents/agent-*.jsonl): a subagent is part of its parent's
// work, never a thread of its own. Its time still touches the parent.
func foldSubagents(ss []recall.Session) []recall.Session {
	idx := map[string]int{}
	var out []recall.Session
	var subs []recall.Session
	for _, s := range ss {
		if parentSession(s.Path) != "" {
			subs = append(subs, s)
			continue
		}
		idx[s.Path] = len(out)
		out = append(out, s)
	}
	for _, s := range subs {
		if i, ok := idx[parentSession(s.Path)]; ok && s.At.After(out[i].At) {
			out[i].At = s.At
		}
	}
	return out
}

// parentSession is the parent session's path of a subagent session, ""
// for any other.
func parentSession(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(dir) != "subagents" || !strings.HasPrefix(filepath.Base(path), "agent-") {
		return ""
	}
	return filepath.Dir(dir) + ".jsonl"
}

// instruction starts a sentence that tells the agent how to work, not
// what the work is.
var instruction = regexp.MustCompile(`(?i)^(rules\b|use the |also use the |you own adr|you are (a|an|the|one) |read[- ]only|edit nothing|deadline\b|urgent\b|sturla will discuss|do not |don't |never )`)

// label is a "Context: " style prefix before the real sentence.
var label = regexp.MustCompile(`(?i)^(context|topic|problem|bug|task|goal):\s*`)

// listItem is a bullet or numbered line.
var listItem = regexp.MustCompile(`^([-*•]|\d+[.)])\s`)

// taskTitle is the first sentence of a task prompt that says what the
// work is, skipping the rules, skill lines and lists fleet's prompts
// start with; "" when none does.
func taskTitle(prompt string) string {
	for l := range strings.SplitSeq(prompt, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || header(l) || listItem.MatchString(l) || isFleetPrompt(l) {
			continue
		}
		for l != "" && instruction.MatchString(l) {
			l = afterSentence(l)
		}
		l = label.ReplaceAllString(l, "")
		if l == "" {
			continue
		}
		if i := strings.Index(l, ". "); i >= 20 {
			l = l[:i+1]
		}
		return oneLine(l, 100)
	}
	return ""
}

// afterSentence is l after its first sentence, "" when it has one.
func afterSentence(l string) string {
	i := strings.IndexAny(l, ".;")
	for i >= 0 && i+1 < len(l) && l[i+1] != ' ' {
		j := strings.IndexAny(l[i+1:], ".;")
		if j < 0 {
			return ""
		}
		i += 1 + j
	}
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(l[i+1:])
}

// header is a short "Rules:" style line that introduces a list.
func header(l string) bool { return strings.HasSuffix(l, ":") && len(strings.Fields(l)) <= 4 }

// maxLinks caps Thread.Links.
const maxLinks = 5

var urlRe = regexp.MustCompile("https?://[^\\s<>()\"'`]+")

// addLinks puts the URLs text names in front of links, newest first,
// once each, at most maxLinks.
func addLinks(links []string, text string) []string {
	found := urlRe.FindAllString(text, -1)
	out := make([]string, 0, len(found)+len(links))
	seen := map[string]bool{}
	for _, l := range append(found, links...) {
		l = strings.TrimRight(l, ".,;:!?]*")
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	if len(out) > maxLinks {
		out = out[:maxLinks]
	}
	return out
}
