package fleet

import (
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/todo"
)

// memoryLogs bounds the session logs one read of the user's messages opens.
const memoryLogs = 4

// userSaid is what the user typed to admiral (ADR-339), oldest first: the
// prompts in its chat log and the user messages in the session logs of its
// current and previous session and of its sessions named on open. Fleet's
// own messages (reports, wakes, the boot prompt) are left out. The session
// logs are the source cass indexes, read directly: they hold the user's
// words with their times even when no hook logged the prompt.
func (f *Fleet) userSaid(admiral string, open []todo.Item) []todo.Said {
	var out []todo.Said
	for _, l := range f.ChatSince(admiral, time.Time{}) {
		out = append(out, todo.Said{At: l.At, Text: l.Text})
	}
	for _, id := range admiralSessions(f.Home, admiral, open) {
		for _, s := range sessions.Steps(f.Transcript(id)) {
			if s.User != "" && !s.At.IsZero() && !injected(s.User) {
				out = append(out, todo.Said{At: s.At, Text: s.User})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b todo.Said) int { return a.At.Compare(b.At) })
	return out
}

// admiralSessions is admiral's session ids, newest known first, at most
// memoryLogs: its current and previous one, then those its open items name.
func admiralSessions(home, admiral string, open []todo.Item) []string {
	var ids []string
	add := func(id string) {
		if id != "" && !slices.Contains(ids, id) && len(ids) < memoryLogs {
			ids = append(ids, id)
		}
	}
	if s, ok := supervisor.LoadOf(home, admiral); ok {
		add(s.SessionID)
		add(s.Previous)
	}
	for _, it := range slices.Backward(open) {
		for _, c := range slices.Backward(it.Sessions) {
			if c.Name == admiral {
				add(c.Session)
			}
		}
	}
	return ids
}

// injectedHeads start a prompt fleet or the tool typed into the admiral,
// not the user: reports and wakes, the boot prompt, an item picked in the
// overview (which quotes the item), and Claude's compaction summary.
var injectedHeads = []string{"[fleet", "You are taking over as fleet admiral", "The user picked this waiting item", "This session is being continued from a previous conversation"}

// injected is a prompt the user did not type.
func injected(text string) bool {
	return slices.ContainsFunc(injectedHeads, func(h string) bool { return strings.HasPrefix(text, h) }) || sessions.WorkerPrompt(text)
}
