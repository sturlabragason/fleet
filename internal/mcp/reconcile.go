package mcp

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/todo"
)

// The admiral's open items are reconciled against the live agents each time
// the brief is built (ADR-290): an item whose subject an agent is still
// working on waits on that agent, not on the user, whatever the handoff said
// when it was written.

// idleInFlight is how long an idle agent with no done report for its
// latest turn still counts as working on its task: long enough for a pause
// in a conversation with the user, short enough that an agent that ended
// its turn without reporting does not hold an ask back for good.
const idleInFlight = 30 * time.Minute

// inFlight is whether an agent is still working on its task: running, or
// idle for under idleInFlight with no done report for its latest turn. One
// that asked or is blocked waits on someone else, and a parked, failed or
// gone one is not working on anything.
func inFlight(a *board.Agent, now time.Time) bool {
	if a.OpenAsk() {
		return false
	}
	switch a.Status {
	case "working", "starting", "queued", "busy", "stuck":
		return true
	case "idle":
		if now.Sub(a.StatusSince) >= idleInFlight {
			return false
		}
		r := a.Report
		return r == nil || r.State == "progress" || r.At.Before(a.TurnAt)
	}
	return false
}

// tokenSplit splits text into words: a URL or a path falls apart into its
// slugs.
var tokenSplit = regexp.MustCompile(`[^a-z0-9-]+`)

// keyTokens is text's distinctive words: slugs such as a page name
// ("client-d5-page") or a ticket ("tkt-135"), which name one subject.
// Plain hyphenated words ("decision-brief") and dates are too common to
// tie an item to an agent.
func keyTokens(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range tokenSplit.Split(strings.ToLower(text), -1) {
		w = strings.Trim(w, "-")
		if len(w) < 6 || !strings.Contains(w, "-") {
			continue
		}
		if !strings.ContainsFunc(w, unicode.IsLetter) {
			continue // a date such as 2026-12-05 names no subject
		}
		if strings.Count(w, "-") >= 2 || strings.ContainsAny(w, "0123456789") {
			out[w] = true
		}
	}
	return out
}

// names reports whether text names the agent: its name as a whole word.
// Names shorter than four letters are too likely to be ordinary words.
func names(text, agent string) bool {
	if len(agent) < 4 {
		return false
	}
	return slices.Contains(tokenSplit.Split(strings.ToLower(text), -1), strings.ToLower(agent))
}

// waitsOn is, for each open item, the in-flight agents it waits on, as
// "name (status age)" labels, keyed by the item's UUID. An item waits on an
// agent that it names or that added to it, or that shares a key token
// with the agent's task or with another open item that names the agent:
// an ask about a page waits on the agent a promise says is rebuilding it.
func waitsOn(items []todo.Item, agents map[string]*board.Agent, now time.Time) map[string]string {
	keys := map[string]map[string]bool{}
	for name, a := range agents {
		if !inFlight(a, now) {
			continue
		}
		k := keyTokens(a.Goal)
		if a.Card != nil {
			maps.Copy(k, keyTokens(a.Card.Goal))
		}
		keys[name] = k
	}
	for _, it := range items {
		for name, k := range keys {
			if touches(it, name) {
				maps.Copy(k, keyTokens(it.Description))
			}
		}
	}
	out := map[string]string{}
	for _, it := range items {
		mine := keyTokens(it.Description)
		var on []string
		for _, name := range slices.Sorted(maps.Keys(keys)) {
			if touches(it, name) || overlaps(mine, keys[name]) {
				a := agents[name]
				on = append(on, name+" ("+a.Status+" "+board.Age(now.Sub(a.StatusSince))+")")
			}
		}
		if len(on) > 0 {
			out[it.UUID] = strings.Join(on, ", ")
		}
	}
	return out
}

func overlaps(a, b map[string]bool) bool {
	for w := range a {
		if b[w] {
			return true
		}
	}
	return false
}

// touches is whether an item names the agent or the agent added to it.
func touches(it todo.Item, name string) bool {
	return names(it.Description, name) || slices.ContainsFunc(it.Sessions, func(c todo.Contributor) bool { return c.Name == name })
}

// liveOn is the open items tied to a live agent (ADR-322), keyed by UUID:
// the ones waiting on an in-flight agent (waits), and the ones that name an
// agent on the board, or that one added to, unless it is parked. Such an
// ask is what holds an agent up now, unlike one days old from a closed
// session.
func liveOn(items []todo.Item, agents map[string]*board.Agent, waits map[string]string) map[string]bool {
	out := map[string]bool{}
	for u := range waits {
		out[u] = true
	}
	for _, it := range items {
		for name, a := range agents {
			if a.Status != "parked" && touches(it, name) {
				out[it.UUID] = true
				break
			}
		}
	}
	return out
}

// handoffItemRe is an open-items line of a handoff, as handoffTasks writes it.
var handoffItemRe = regexp.MustCompile(`^- \[([0-9a-f]{4,})\]`)

// freshHandoff is the handoff text with each "- [id] …" line checked
// against the open items now: one closed since says so, and one waiting on
// an agent names it, so a fresh admiral does not tell the user they owe
// something they cannot do yet.
func freshHandoff(text string, open []todo.Item, waits map[string]string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		m := handoffItemRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		j := slices.IndexFunc(open, func(it todo.Item) bool { return strings.HasPrefix(it.UUID, m[1]) })
		switch {
		case j < 0:
			lines[i] += " (now: closed since the handoff)"
		case waits[open[j].UUID] != "":
			lines[i] += " (now: waiting on " + waits[open[j].UUID] + ", not on the user)"
		}
	}
	return strings.Join(lines, "\n")
}

// markTimeBound flags each handoff line that ties something to an event
// the user is in ("while Sturla presents on a call", "after the call"):
// written at at, it is a claim about then, not now (ADR-339).
func markTimeBound(text string, at time.Time) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if ev, ok := todo.TimeBound(l); ok {
			lines[i] = l + fmt.Sprintf(" (%q was true at %s: check the user's messages since before you relay it)", ev, at.Format("15:04"))
		}
	}
	return strings.Join(lines, "\n")
}
