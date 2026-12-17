// Package feed is the admiral's notification cards in the panels side pane
// (ADR-324): one card per admiral turn that a fleet wake started or that
// asks something of the user, newest first, kept until the user swipes it
// away. A swipe only hides the card; it never closes an open item.
package feed

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/status"
)

// ActionMark starts a line the admiral writes for something the user must
// do (internal/mcp/instructions.md).
const ActionMark = "▶"

// Link is a URL a card's reply named, with its markdown label.
type Link struct{ Label, URL string }

// Card is one admiral turn as a notification.
type Card struct {
	ID        string    `json:"id"`
	T         time.Time `json:"t"`              // the turn's last reply
	Wake      bool      `json:"wake,omitempty"` // a fleet wake started the turn
	Title     string    `json:"title"`
	Actions   []string  `json:"actions,omitempty"` // what the user must do, one line each
	Body      string    `json:"body"`
	Links     []Link    `json:"links,omitempty"`
	Agents    []string  `json:"agents,omitempty"`   // the agents a wake reported on, each resolvable at ingest
	Session   string    `json:"session,omitempty"`  // the admiral session that wrote the reply
	Files     []string  `json:"files,omitempty"`    // the result files of Agents and the files the reply names
	Mentions  []string  `json:"mentions,omitempty"` // other agents the reply names, on the board at ingest
	From      string    `json:"from,omitempty"`     // the agent whose own turn made the card (AgentCard), "" for the admiral
	Seen      time.Time `json:"seen,omitzero"`
	Dismissed time.Time `json:"dismissed,omitzero"`
	Answered  time.Time `json:"answered,omitzero"` // the user answered the card from the pane (ADR-345)
	Answer    string    `json:"answer,omitempty"`
}

// WakePrefix starts every prompt fleet types into the admiral.
const WakePrefix = "[fleet]"

// FromReplies makes a card of each turn in rs (replies sharing PromptT)
// that a fleet wake started or that holds an action for the user; other
// turns answered the user while they watched. Turns before since are left
// out.
func FromReplies(rs []status.Reply, since time.Time) []Card {
	var out []Card
	for i := 0; i < len(rs); {
		j := i + 1
		for j < len(rs) && rs[j].PromptT.Equal(rs[i].PromptT) && rs[j].Prompt == rs[i].Prompt {
			j++
		}
		if c, ok := fromTurn(rs[i:j]); ok && !c.T.Before(since) {
			out = append(out, c)
		}
		i = j
	}
	return out
}

func fromTurn(rs []status.Reply) (Card, bool) {
	texts := make([]string, 0, len(rs))
	for _, r := range rs {
		texts = append(texts, strings.TrimSpace(r.Text))
	}
	body := strings.TrimSpace(strings.Join(texts, "\n\n"))
	key := rs[0].PromptT
	if key.IsZero() {
		key = rs[0].T
	}
	c := Card{
		ID:   turnID(key, rs[0].Prompt),
		T:    rs[len(rs)-1].T,
		Wake: strings.HasPrefix(rs[0].Prompt, WakePrefix),
		Body: body, Actions: Actions(body), Links: Links(body),
	}
	if c.Wake {
		c.Agents = WakeAgents(rs[0].Prompt)
	}
	c.Title = title(body)
	return c, body != "" && (c.Wake || len(c.Actions) > 0)
}

func turnID(t time.Time, prompt string) string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d\x00%s", t.UnixNano(), prompt)
	return fmt.Sprintf("%012x", h.Sum64())[:12]
}

// asks are the phrasings of an ask in replies written before the ▶ rule,
// and in replies that forget it.
var asks = regexp.MustCompile(`(?i)\bwait(s|ing)? (on|for) (you|your)\b|\bneeds? (you|your)\b|\byour (yes|ok|okay|go|call|answer|click|fingerprint|sign-in|login)\b|(^|[,:;] )(run|touch|sign in|log in|approve|click|press|pick|answer) `)

// Actions are the lines of body that ask the user to do something: those
// marked ▶, else the sentences that read as an ask.
func Actions(body string) []string {
	var marked, asked []string
	for l := range strings.Lines(body) {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-*• "))
		if rest, ok := strings.CutPrefix(t, ActionMark); ok {
			marked = append(marked, plain(rest))
			continue
		}
		for _, s := range sentences(t) {
			if heading(plain(s)) {
				continue
			}
			if asks.MatchString(plain(s)) {
				asked = append(asked, plain(s))
			}
		}
	}
	if len(marked) > 0 {
		return marked
	}
	return asked
}

// heading is a short line that opens a list ("What needs you:"), not an
// ask itself.
func heading(s string) bool { return strings.HasSuffix(s, ":") && len(s) < 30 }

func sentences(l string) []string {
	var out []string
	for l != "" {
		i := strings.Index(l, ". ")
		if i < 0 {
			return append(out, l)
		}
		out, l = append(out, l[:i+1]), strings.TrimSpace(l[i+2:])
	}
	return out
}

var (
	mdLink   = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
	rawURL   = regexp.MustCompile(`https?://[^\s)>\]` + "`" + `"']+`)
	emphasis = strings.NewReplacer("**", "", "__", "", "`", "")
)

// plain is s with markdown links reduced to their labels and emphasis gone.
func plain(s string) string {
	return strings.TrimSpace(emphasis.Replace(mdLink.ReplaceAllString(s, "$1")))
}

// Links are the URLs in body, in order, each once: a markdown link keeps
// its label, a bare URL is labelled by its last path part.
func Links(body string) []Link {
	var out []Link
	seen := map[string]bool{}
	add := func(label, u string) {
		u = strings.TrimRight(u, ".,;:")
		if !seen[u] {
			seen[u] = true
			out = append(out, Link{Label: plain(label), URL: u})
		}
	}
	for _, m := range mdLink.FindAllStringSubmatch(body, -1) {
		label := m[1]
		if generic[strings.ToLower(plain(label))] {
			label = lastPart(m[2])
		}
		add(label, m[2])
	}
	for _, u := range rawURL.FindAllString(mdLink.ReplaceAllString(body, ""), -1) {
		add(lastPart(strings.TrimRight(u, ".,;:")), u)
	}
	return out
}

// AddLinks appends the links in ls that c does not have yet.
func (c *Card) AddLinks(ls []Link) {
	for _, l := range ls {
		if !slices.ContainsFunc(c.Links, func(h Link) bool { return h.URL == l.URL }) {
			c.Links = append(c.Links, l)
		}
	}
}

var (
	reportFrom = regexp.MustCompile(`report from ([A-Za-z0-9][A-Za-z0-9._-]*): `)
	batchFrom  = regexp.MustCompile(`\d+ new (?:reports|items): (.+?)\. `)
	batchName  = regexp.MustCompile(`([A-Za-z0-9][A-Za-z0-9._-]*) \([a-z]+\)`)
	handedYou  = regexp.MustCompile(`handed you ([A-Za-z0-9][A-Za-z0-9._-]*)\.`)
)

// WakeAgents are the agents a fleet wake prompt reports on, in order, each
// once: "report from a: …", "2 new reports: a (done), b (blocked). …" and
// "x handed you a." (internal/fleet ReportLineTo, wakeLineTo, handover).
func WakeAgents(prompt string) []string {
	var out []string
	add := func(n string) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if m := reportFrom.FindStringSubmatch(prompt); m != nil {
		add(m[1])
	}
	if m := batchFrom.FindStringSubmatch(prompt); m != nil {
		for _, n := range batchName.FindAllStringSubmatch(m[1], -1) {
			add(n[1])
		}
	}
	if m := handedYou.FindStringSubmatch(prompt); m != nil {
		add(m[1])
	}
	return out
}

// generic are link labels that say nothing once out of their sentence.
var generic = map[string]bool{"page": true, "here": true, "link": true, "this": true, "report": true, "artifact": true}

func lastPart(u string) string {
	p := strings.TrimRight(strings.SplitN(strings.SplitN(u, "?", 2)[0], "://", 2)[1], "/")
	return p[strings.LastIndex(p, "/")+1:]
}

// title is the body's first line of text, without markdown.
func title(body string) string {
	for l := range strings.Lines(body) {
		if t := plain(strings.TrimLeft(strings.TrimSpace(l), "#-*• ")); t != "" {
			return strings.TrimSpace(strings.TrimPrefix(t, ActionMark))
		}
	}
	return ""
}

// AgentCard is the card for a turn of an agent the user talks to that left
// something for the user (ADR-324 amendment): body is the turn's last
// reply, links the new URLs in it, files its result file, act what to do.
// The id is the agent and the start of the turn, unique per turn end.
func AgentCard(name string, turnAt, t time.Time, body string, links []Link, files []string, act string) Card {
	c := Card{
		ID: turnID(turnAt, "agent "+name), T: t, Body: strings.TrimSpace(body), Links: links,
		Agents: []string{name}, Files: files, Actions: []string{act}, From: name,
	}
	c.Title = name + ": " + title(c.Body)
	if c.Body == "" {
		c.Title = name + ": " + act
	}
	return c
}

// defaulted is an ask the user can settle with a yes: it names a default,
// waits for a yes or go, or is a question.
var defaulted = regexp.MustCompile(`(?i)\bdefault\b|\byour (yes|ok|okay|go)\b|\?\s*$`)

// Default reports whether c's asks take a quick yes or no (ADR-345).
func (c Card) Default() bool {
	return slices.ContainsFunc(c.Actions, defaulted.MatchString)
}

var (
	mdPath   = regexp.MustCompile(`\]\(((?:~/|/)[^)\s]+)\)`)
	barePath = regexp.MustCompile("(?:^|[\\s(`'\"\\[])((?:~/|/)[A-Za-z0-9._~/+-]+\\.[A-Za-z0-9]+)")
)

// Paths are the local file paths in body, absolute or under ~/, in order,
// each once: markdown link targets and bare paths with an extension. URLs
// are Links, not paths.
func Paths(body string) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimRight(p, ".,;:")
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, m := range mdPath.FindAllStringSubmatch(body, -1) {
		add(m[1])
	}
	for _, m := range barePath.FindAllStringSubmatch(rawURL.ReplaceAllString(mdPath.ReplaceAllString(body, ""), ""), -1) {
		add(m[1])
	}
	return out
}
