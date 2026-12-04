// Package threadpage renders the threads review page (docs/design/threads-peer-deliver.md
// "Threads page", public ADR-153): the open threads in the sections of
// threads.Sections, with pause, let go and resume as pending changes that
// one Send hands to fleet through the artifact host's decision-page Send.
package threadpage

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/threads"
)

// Name is the artifact the page is published as; it is never shared.
const Name = "threads"

// decision is the Send's decision id; fleet takes only answers with it.
const decision = "threads"

// idFields hold space-separated thread ids, letgo spread over four fields
// so a bulk let go fits the host's 500-character text limit.
var idFields = []string{"pause", "resume", "letgo", "letgo2", "letgo3", "letgo4"}

const (
	fieldMax = 500
	whyMax   = 200
	reports  = 4 // reports in an entry's folded block
)

//go:embed page.html
var pageHTML string

var tmpl = template.Must(template.New("page").Parse(pageHTML))

type link struct{ URL, Label string }

type report struct{ Age, State, Head string }

type entry struct {
	ID, Title, Age, Ask, Stopped, Meta, Area, Resume, Text string
	Flags                                                  []string
	Links                                                  []link
	Reports                                                []report
	Acts                                                   []string
	Full, Mark                                             bool
}

type group struct {
	Area    string
	Entries []entry
}

type section struct {
	N         int
	Key, Name string
	Fold      bool
	Empty     string
	Count     int
	Groups    []group
}

type chip struct {
	Area string
	N    int
}

type page struct {
	Lede, Week, Snapshot, Stamp, Decision string
	Chips                                 []chip
	Sections                              []section
	FieldMax, WhyMax                      int
}

// Render writes the page for v. extra maps a thread id to more artifact
// URLs (published pages named after it).
func Render(w io.Writer, v threads.View, extra map[string][]string) error {
	if err := tmpl.Execute(w, build(v, extra)); err != nil {
		return fmt.Errorf("render threads page: %w", err)
	}
	return nil
}

// Schema is the page's answer.json: the fields the host accepts on Send.
func Schema() []byte {
	type item struct {
		Key  string `json:"key"`
		Text int    `json:"text"`
	}
	items := make([]item, 0, len(idFields)+1)
	for _, f := range idFields {
		items = append(items, item{f, fieldMax})
	}
	items = append(items, item{"why", whyMax})
	b, _ := json.Marshal(struct {
		Decision string `json:"decision"`
		Items    []item `json:"items"`
		Note     int    `json:"note"`
	}{decision, items, 0})
	return append(b, '\n')
}

// sectionDefs: the sections in page order, their anchor and whether they
// start folded.
var sectionDefs = []struct {
	sec  threads.Section
	key  string
	fold bool
}{
	{threads.SecWaiting, "waiting", false},
	{threads.SecRunning, "running", false},
	{threads.SecOpen, "open", false},
	{threads.SecQuiet, "quiet", false},
	{threads.SecPaused, "paused", true},
	{threads.SecHelper, "helper", true},
}

func build(v threads.View, extra map[string][]string) page {
	now := v.Now
	by := map[threads.Section][]threads.Placed{}
	areas := map[string]int{}
	for _, p := range threads.Sections(v) {
		by[p.Section] = append(by[p.Section], p)
		areas[areaOf(p.Thread)]++
	}
	pg := page{
		Snapshot: now.Format("Mon 2 Jan 15:04"),
		Stamp:    fmt.Sprint(now.Unix()),
		Decision: decision,
		FieldMax: fieldMax,
		WhyMax:   whyMax,
		Lede: fmt.Sprintf("%d wait on you. %d are running, %d are open with nobody on them, and %d have gone quiet.",
			len(by[threads.SecWaiting]), len(by[threads.SecRunning]), len(by[threads.SecOpen]), len(by[threads.SecQuiet])),
	}
	done, letGo := threads.ClosedSince(v, now.Add(-7*24*time.Hour))
	pg.Week = fmt.Sprintf("This week: %d done, %d let go.", done, letGo)
	for a, n := range areas {
		pg.Chips = append(pg.Chips, chip{a, n})
	}
	sort.Slice(pg.Chips, func(i, j int) bool {
		if pg.Chips[i].N != pg.Chips[j].N {
			return pg.Chips[i].N > pg.Chips[j].N
		}
		return pg.Chips[i].Area < pg.Chips[j].Area
	})
	for i, d := range sectionDefs {
		ps := by[d.sec]
		s := section{N: i + 1, Key: d.key, Name: d.sec.String(), Fold: d.fold, Count: len(ps)}
		for _, p := range ps {
			e := entryOf(p, now, extra[p.ID])
			if n := len(s.Groups); n > 0 && (d.sec != threads.SecQuiet || s.Groups[n-1].Area == e.Area) {
				s.Groups[n-1].Entries = append(s.Groups[n-1].Entries, e)
				continue
			}
			g := group{Entries: []entry{e}}
			if d.sec == threads.SecQuiet {
				g.Area = e.Area
			}
			s.Groups = append(s.Groups, g)
		}
		s.Empty = notes(d.sec, by)
		pg.Sections = append(pg.Sections, s)
	}
	return pg
}

// notes is a section's empty state.
func notes(sec threads.Section, by map[threads.Section][]threads.Placed) string {
	switch sec {
	case threads.SecWaiting:
		empty := "Nothing waits on you."
		if o := by[threads.SecOpen]; len(o) > 0 {
			empty += " The freshest open thread with nobody on it is " + o[0].Title + "."
		}
		return empty
	case threads.SecRunning:
		return "No agent is working on a thread."
	}
	return "None."
}

func areaOf(t threads.Thread) string {
	if t.Area == "" {
		return "other"
	}
	return t.Area
}

func entryOf(p threads.Placed, now time.Time, extra []string) entry {
	t := p.Thread
	e := entry{
		ID: t.ID, Title: t.Title, Area: areaOf(t), Resume: t.Resume,
		Age:  threads.Ago(now.Sub(t.Touched)),
		Full: p.Section == threads.SecWaiting,
		Mark: p.Section == threads.SecQuiet,
	}
	e.Ask = t.Next
	if e.Ask == "" {
		e.Ask = t.Stopped
	} else if t.Stopped != "" && t.Stopped != t.Next {
		e.Stopped = t.Stopped
	}
	meta := []string{e.Area, agentState(t)}
	if t.Branch != "" {
		meta = append(meta, t.Branch)
	}
	if !t.Started.IsZero() {
		meta = append(meta, "started "+t.Started.Format("2 Jan"))
	}
	e.Meta = strings.Join(meta, " · ")
	if p.AskedYou {
		e.Flags = append(e.Flags, "asked you")
	}
	if t.LastState == "blocked" {
		e.Flags = append(e.Flags, "blocked")
	}
	e.Links = links(append(append([]string(nil), t.Links...), extra...))
	e.Reports = lastReports(t, now)
	switch p.Section {
	case threads.SecWaiting, threads.SecOpen, threads.SecQuiet:
		e.Acts = []string{"pause", "letgo"}
	case threads.SecPaused:
		e.Acts = []string{"resume", "letgo"}
	case threads.SecHelper:
		e.Acts = []string{"letgo"}
	}
	e.Text = strings.ToLower(strings.Join([]string{t.ID, t.Title, e.Area, t.Next, t.Stopped}, " "))
	return e
}

func agentState(t threads.Thread) string {
	switch {
	case t.Live != "" && t.Working:
		return t.Live + " working"
	case t.Live != "" && t.Parked:
		return t.Live + " parked"
	case t.Live != "":
		return t.Live + " idle"
	case len(t.Agents) > 0:
		return t.Agents[0] + " closed"
	case t.Session != "":
		return "session outside fleet"
	}
	return "no agent"
}

// links dedupes urls (order kept) and labels each by its last path word.
func links(urls []string) []link {
	var out []link
	seen := map[string]bool{}
	for _, u := range urls {
		if seen[u] {
			continue
		}
		seen[u] = true
		p, err := url.Parse(u)
		if err != nil || p.Scheme != "https" && p.Scheme != "http" {
			continue
		}
		label := p.Host
		if segs := strings.FieldsFunc(p.Path, func(r rune) bool { return r == '/' }); len(segs) > 0 {
			label = segs[len(segs)-1]
		}
		out = append(out, link{u, label})
	}
	return out
}

func lastReports(t threads.Thread, now time.Time) []report {
	var ev []threads.Evidence
	for _, e := range t.Evidence {
		if e.Kind == "report" {
			ev = append(ev, e)
		}
	}
	sort.SliceStable(ev, func(i, j int) bool { return ev[i].At.After(ev[j].At) })
	var out []report
	for _, e := range ev[:min(len(ev), reports)] {
		state, head, ok := strings.Cut(e.Text, ": ")
		if !ok {
			state, head = "", e.Text
		}
		out = append(out, report{threads.Ago(now.Sub(e.At)), state, head})
	}
	return out
}
