package threads

import (
	"context"
	"hash/fnv"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/recall"
)

// maxIdeas bounds View.Ideas; the store keeps them all.
const maxIdeas = 50

// ideaKey is text's significant words, sorted and unique: the same words
// in any order are the same idea.
func ideaKey(text string) string {
	seen := map[string]bool{}
	var ws []string
	for _, w := range words(text) {
		if !seen[w] {
			seen[w] = true
			ws = append(ws, w)
		}
	}
	sort.Strings(ws)
	return strings.Join(ws, " ")
}

// ideaID is a stable one-word id for an idea's key.
func ideaID(key string) string {
	h := fnv.New32a()
	h.Write([]byte(key))
	return "idea-" + strconv.FormatUint(uint64(h.Sum32()), 36)
}

// ideas merges the stored ideas with the follow-ups of finished threads
// (their last done report's next: line), counts recurrences by words,
// promotes and composts. Archived ideas are left out.
func ideas(stored []Idea, finished []report, cfg Config, now time.Time) []Idea {
	by := map[string]*Idea{}
	var order []string
	for _, i := range stored {
		k := ideaKey(i.Text)
		if k == "" {
			continue
		}
		if cur := by[k]; cur != nil {
			merge(cur, i)
			continue
		}
		if i.Seen < 1 {
			i.Seen = 1
		}
		by[k] = &i
		order = append(order, k)
	}
	inStore := map[string]bool{}
	for k := range by {
		inStore[k] = true
	}
	seenRef := map[string]bool{}
	for _, r := range finished {
		k := ideaKey(r.Next)
		if k == "" || seenRef[k+"\x00"+r.ID] {
			continue
		}
		seenRef[k+"\x00"+r.ID] = true
		i := Idea{ID: ideaID(k), Text: r.Next, From: r.From, Area: r.Area, First: r.At, Last: r.At, Seen: 1}
		if cur := by[k]; cur != nil {
			// Release stores a let-go thread's next: so it outlives the
			// window; the same report does not count it again.
			if !inStore[k] {
				merge(cur, i)
			}
			continue
		}
		by[k] = &i
		order = append(order, k)
	}
	var out []Idea
	for _, k := range order {
		i := by[k]
		if i.Seen >= cfg.Promote {
			i.Promoted = true
		}
		if now.Sub(i.Last) > cfg.Compost {
			i.Archived = true
		}
		if !i.Archived {
			out = append(out, *i)
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Promoted != out[b].Promoted {
			return out[a].Promoted
		}
		return out[a].Last.After(out[b].Last)
	})
	if len(out) > maxIdeas {
		out = out[:maxIdeas]
	}
	return out
}

func merge(cur *Idea, i Idea) {
	n := max(i.Seen, 1)
	cur.Seen += n
	if i.Last.After(cur.Last) {
		cur.Last = i.Last
	}
	if !i.First.IsZero() && (cur.First.IsZero() || i.First.Before(cur.First)) {
		cur.First = i.First
	}
	cur.Promoted = cur.Promoted || i.Promoted
	cur.Archived = cur.Archived && i.Archived
	if cur.UUID == "" {
		cur.UUID = i.UUID
	}
}

// phraseEvery is how often the phrase backstop runs at most.
var phraseEvery = time.Hour

// phrases are the commitments the backstop pulls out of sessions (after
// claude-adhd): the cass query and the pattern a sentence must match.
var phrases = []struct {
	q  string
	re *regexp.Regexp
}{
	{"we should", regexp.MustCompile(`(?i)\bwe should\b`)},
	{"remind me", regexp.MustCompile(`(?i)\bremind me\b`)},
	{"TODO", regexp.MustCompile(`\bTODO\b`)},
	{"next time", regexp.MustCompile(`(?i)\bnext time\b`)},
	{"later", regexp.MustCompile(`(?i)\b(i'll|i will|we'll|we will|let's|do|look at|revisit|come back to)\b[^.!?\n]{0,60}\blater\b`)},
}

// searchFn is recall.Search; tests swap it.
var searchFn = recall.Search

// phraseIdeas runs the backstop over sessions (cass, through recall) newer
// than after: local, no model, at most 5 hits per phrase. Sessions of
// fleet worker agents are left out; the admiral's and the user's own are
// read.
func phraseIdeas(ctx context.Context, home string, after, now time.Time) []Idea {
	days := int(now.Sub(after).Hours()/24) + 1
	if after.IsZero() || days > 2 {
		days = 2
	}
	seen := map[string]bool{}
	var out []Idea
	for _, p := range phrases {
		if ctx.Err() != nil {
			break
		}
		r := searchFn(ctx, p.q, recall.Opts{Home: home, Days: days, Limit: 5, Now: now})
		for _, h := range r.Sessions {
			if h.At.Before(after) || h.Who != "" && h.Who != "admiral" {
				continue
			}
			s := sentence(h.Text, p.re)
			k := ideaKey(s)
			if s == "" || k == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, Idea{ID: ideaID(k), Text: s, From: "session", Area: recall.Area(h.Dir), First: h.At, Last: h.At, Seen: 1})
		}
	}
	return out
}

var sentenceEnd = regexp.MustCompile(`[.!?\n]+`)

// sentence is the sentence of text the pattern matches, one line.
func sentence(text string, re *regexp.Regexp) string {
	loc := re.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	start := 0
	for _, m := range sentenceEnd.FindAllStringIndex(text[:loc[0]], -1) {
		start = m[1]
	}
	end := len(text)
	if m := sentenceEnd.FindStringIndex(text[loc[1]:]); m != nil {
		end = loc[1] + m[0]
	}
	return oneLine(strings.Trim(text[start:end], " \t*-#>`"), 160)
}
