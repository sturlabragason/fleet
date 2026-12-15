package todo

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// The admiral's memory (ADR-339) treats an open ask or promise as a fact
// with a validity window, as Graphiti's temporal graph does: it holds from
// its filing until later evidence invalidates it. The evidence is what the
// user typed to the admiral since, read from its session logs.

// Said is one message the user typed to an admiral, and when.
type Said struct {
	At   time.Time
	Text string
}

// A time-bound item holds only until an event the user is in ends: "after
// the call", "while Sturla presents", "when he is back".
var timeBoundRe = regexp.MustCompile(`(?i)\b(?:after|once|when)\s+(?:the\s+|your\s+|his\s+|sturla'?s\s+|the user'?s\s+)?(call|meeting|demo|presentation|standup|stand-up|lunch)\b` +
	`|\bwhile\s+(?:sturla|the user|you|he)\s+(?:is\s+|are\s+)?(?:presents|presenting|on a call|in a meeting)\b` +
	`|\bwhen\s+(?:sturla|the user|you|he)\s+(?:is|are|'s|'re)\s+back\b`)

// TimeBound is the phrase that ties text to an event the user is in.
func TimeBound(text string) (string, bool) {
	m := timeBoundRe.FindString(text)
	return strings.ToLower(m), m != ""
}

const (
	// BoundGrace is how long after filing a message from the user still
	// fits the event (he typed while on the call); a later one shows he
	// is back.
	BoundGrace = 15 * time.Minute
	// BoundMax is how long a time-bound item holds with no message at all.
	BoundMax = 4 * time.Hour
)

// Expired is the evidence that a time-bound ask or promise no longer holds:
// the user wrote to the admiral more than BoundGrace after it was filed, or
// BoundMax passed. Its wording ("after your call") is then wrong, so it is
// not shown as pending; the agent that needs it reports again if it still
// does.
func Expired(it Item, said []Said, now time.Time) (string, bool) {
	ev, ok := TimeBound(it.Description)
	if !ok || it.Kind != Ask && it.Kind != Promise {
		return "", false
	}
	for _, s := range said {
		if s.At.After(it.Entry.Add(BoundGrace)) {
			return fmt.Sprintf("expired: %q filed %s; the user wrote to the admiral at %s: %q", ev, hhmm(it.Entry), hhmm(s.At), clip(s.Text, 80)), true
		}
	}
	if now.Sub(it.Entry) >= BoundMax {
		return fmt.Sprintf("expired: %q filed %s, over %s ago", ev, hhmm(it.Entry), BoundMax), true
	}
	return "", false
}

// doneRe is a message saying something is finished or not needed.
var doneRe = regexp.MustCompile(`(?i)\b(?:already|long)\s+(?:been\s+)?(?:done|finished|fixed|sorted|signed in|merged|sent)\b` +
	`|\b(?:is|are|was|were|it'?s|i'?m|i am|all)\s+(?:already\s+|now\s+)?(?:done|fixed|finished|sorted|signed in|merged|resolved)\b` +
	`|\bno longer (?:needed|relevant|blocked)\b|\bnot needed\b|\bnever ?mind\b|\bforget (?:it|that)\b`)

// SaidDone is the user's message after it was filed that says it is done:
// a done phrase and two words of four letters or more shared with the
// item, not counting words every item has. A hyphenated name such as
// wave1-lead3 is one word, so a sibling agent's name does not match.
func SaidDone(it Item, said []Said) (string, bool) {
	if it.Kind != Ask && it.Kind != Promise {
		return "", false
	}
	words := keyWords(it.Description)
	for _, s := range said {
		if !s.At.After(it.Entry) || !doneRe.MatchString(s.Text) {
			continue
		}
		n := 0
		for w := range keyWords(s.Text) {
			if words[w] {
				n++
			}
		}
		if n >= 2 {
			return fmt.Sprintf("said done: the user wrote at %s: %q", hhmm(s.At), clip(s.Text, 80)), true
		}
	}
	return "", false
}

// OutdatedReason is whether an archive reason is one Outdated gave.
func OutdatedReason(r string) bool {
	return strings.HasPrefix(r, "expired:") || strings.HasPrefix(r, "said done:")
}

// RestoredOutdated is the items in the archive log at path that were
// restored from an Outdated archive, by their new UUID: the user or
// admiral overruled the evidence, so it must not archive them again.
func RestoredOutdated(path string) (map[string]bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open archive log: %w", err)
	}
	defer f.Close()
	reason := map[string]string{}
	out := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue // a torn line; the rest still reads
		}
		switch r.State {
		case StateArchived:
			reason[r.Item.UUID] = r.Reason
		case StateRestored:
			if OutdatedReason(reason[r.Item.UUID]) && r.As != "" {
				out[r.As] = true
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read archive log: %w", err)
	}
	return out, nil
}

// Outdated is the evidence that open item it no longer holds: Expired,
// then SaidDone. The caller leaves out RestoredOutdated items.
func Outdated(it Item, said []Said, now time.Time) (string, bool) {
	if ev, ok := Expired(it, said, now); ok {
		return ev, true
	}
	return SaidDone(it, said)
}

var wordRe = regexp.MustCompile(`[a-z0-9][a-z0-9-]*[a-z0-9]`)

var commonWords = map[string]bool{
	"after": true, "before": true, "when": true, "then": true, "with": true, "that": true, "this": true,
	"from": true, "into": true, "sturla": true, "user": true, "agent": true, "admiral": true, "fleet": true,
	"done": true, "still": true, "please": true, "just": true, "have": true, "your": true, "will": true,
	"what": true, "about": true, "them": true, "they": true, "also": true, "need": true, "needs": true,
	"waiting": true, "already": true, "long": true, "fixed": true, "finished": true, "sorted": true,
	"merged": true, "were": true, "been": true, "here": true, "there": true, "dont": true,
}

func keyWords(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
		if len(w) >= 4 && !commonWords[w] {
			out[w] = true
		}
	}
	return out
}

func hhmm(t time.Time) string { return t.Local().Format("15:04") }

func clip(s string, n int) string {
	s = OneLine(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
