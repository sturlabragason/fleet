package threads

import (
	"regexp"
	"sort"
	"time"
)

// Section is where a thread goes on the review surfaces (the threads page
// and the overview's t list), in the order of the user's attention.
type Section int

const (
	SecWaiting Section = iota // its last real report asks the user, in the last WaitFor
	SecRunning                // a live agent works on it
	SecOpen                   // active, nobody on it
	SecQuiet                  // quiet: nothing for QuietAfter
	SecPaused                 // paused or parked (folded)
	SecHelper                 // an outside session with no report (folded)
)

var sectionNames = [...]string{"Waiting on you", "Running", "Open, nobody on it", "Quiet", "Paused", "Helper sessions"}

func (s Section) String() string { return sectionNames[s] }

// WaitFor is how long an ask stays in Waiting on you; older asks go to Quiet with
// the asked-you flag.
const WaitFor = 72 * time.Hour

// Placed is an open thread with its section.
type Placed struct {
	Thread
	Section  Section
	AskedYou bool // it asked the user more than WaitFor ago
}

// namesUser matches a next: line that waits on the user.
var namesUser = regexp.MustCompile(`(?i)\b(you|your|user|sturla)\b|^(review|merge|decide|sign in|approve)\b`)

// AsksUser: the last real report is a question or blocked, or its next:
// names the user.
func AsksUser(t Thread) bool {
	return t.LastState == "question" || t.LastState == "blocked" || !t.State.Resting() && namesUser.MatchString(t.Next)
}

// Place puts one thread in its section; ok is false for done and let go.
func Place(t Thread, now time.Time) (p Placed, ok bool) {
	p.Thread = t
	asks := AsksUser(t)
	switch {
	case !t.State.Open():
		return p, false
	case t.State.Resting():
		p.Section = SecPaused
	case t.Working:
		p.Section = SecRunning
	case asks && now.Sub(t.Touched) < WaitFor:
		p.Section = SecWaiting
	case t.State == Active:
		p.Section = SecOpen
	case len(t.Agents) == 0 && t.Stopped == "" && !asks:
		p.Section = SecHelper
	default:
		p.Section, p.AskedYou = SecQuiet, asks
	}
	return p, true
}

// Sections places every open thread: by section, Quiet by area, then the
// most recently touched first.
func Sections(v View) []Placed {
	var ps []Placed
	for _, t := range v.Threads {
		if p, ok := Place(t, v.Now); ok {
			ps = append(ps, p)
		}
	}
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		if a.Section != b.Section {
			return a.Section < b.Section
		}
		if a.Section == SecQuiet && a.Area != b.Area {
			return a.Area < b.Area
		}
		return a.Touched.After(b.Touched)
	})
	return ps
}

// ClosedSince counts the threads done and let go since t.
func ClosedSince(v View, t time.Time) (done, letGo int) {
	for _, th := range v.Threads {
		switch {
		case th.Touched.Before(t):
		case th.State == Done:
			done++
		case th.State == LetGo:
			letGo++
		}
	}
	return done, letGo
}

// Ago is a rough idle time: "5 min", "2 h", "3 d".
func Ago(d time.Duration) string { return ago(d) }
