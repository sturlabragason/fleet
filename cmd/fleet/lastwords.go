package main

import (
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todolist"
)

// said is one user message in the old admiral's transcript and whether it
// came after the admiral's last handoff call (ADR-319).
type said struct {
	Text  string
	After bool
}

// Before the handoff a restart keeps the user's last maxSaid messages, all
// of them after it, each cut at maxSaidRunes, the section within
// lastWordsBudget bytes, newest first.
const (
	maxSaid         = 12
	maxSaidRunes    = 800
	lastWordsBudget = 3 << 10
)

// userSaid is the user's messages in steps, oldest first: every one after
// the last handoff call and the last maxSaid before it.
func userSaid(steps []sessions.Step) []said {
	h := -1
	for i, s := range steps {
		if isHandoff(s) {
			h = i
		}
	}
	var before, after []said
	for i, s := range steps {
		switch {
		case s.User == "":
		case i > h && h >= 0:
			after = append(after, said{Text: s.User, After: true})
		default:
			before = append(before, said{Text: s.User})
		}
	}
	return append(before[max(len(before)-maxSaid, 0):], after...)
}

// lastWords is the brief section that quotes the user's own words from the
// old admiral's session log at log ("" = none): a handoff note is the old
// admiral's paraphrase, written a few seconds before the restart, and drops
// what the user said after it or what it did not think to pass on.
func lastWords(ss []said, log string) string {
	if len(ss) == 0 {
		return ""
	}
	var lines []string
	room := lastWordsBudget
	for _, m := range slices.Backward(ss) {
		l := "> " + strings.ReplaceAll(cutRunes(m.Text, maxSaidRunes), "\n", "\n> ")
		if m.After {
			l += "\n(after the handoff note: not in it)"
		}
		if len(l) > room && len(lines) > 0 {
			break
		}
		room -= len(l)
		lines = append(lines, l)
	}
	slices.Reverse(lines)
	head := "## The user's last messages before the restart (word for word, from the old admiral's session log)\n" +
		"Oldest first. Check each against the handoff: act on or pass on anything it missed, above all a message marked after the handoff note."
	if log != "" {
		head += " Full log: " + log
	}
	return head + "\n\n" + strings.Join(lines, "\n\n")
}

// cutRunes is s cut to n runes.
func cutRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…[cut]"
	}
	return s
}

// saveLastWords keeps what a restart of session prev must not lose from d for the fresh
// admiral (ADR-319): the user's last messages for its brief, and every
// message the old admiral never answered or got after its handoff as an open
// box on the admiral's todo list.
func saveLastWords(f *fleet.Fleet, adm, prev string, d draft) {
	log := logx.For("admiral")
	if err := supervisor.WriteLastWordsOf(f.Home, adm, prev, lastWords(d.Said, d.Log)); err != nil {
		log.Warn("save last words", "err", err)
	}
	var owed []todolist.Entry
	for _, s := range d.Said {
		if s.After {
			owed = append(owed, todolist.Entry{Text: "pass on or act on the user's message sent after the handoff: " + clip(s.Text)})
		}
	}
	for _, m := range d.Unanswered {
		owed = append(owed, todolist.Entry{Text: "answer the user's message the old admiral never answered: " + clip(m)})
	}
	if err := todolist.Add(todolist.AdmiralPath(f.Home, adm), "admiral "+adm, owed); err != nil {
		log.Warn("carry todo list", "err", err)
	}
}
