package web

import (
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/status"
)

//go:embed phone.html
var phoneHTML string

var phonePage = template.Must(template.New("phone").Parse(phoneHTML))

// phone is /phone (ADR-253): only the agents waiting on the user, each with
// its prompt and big approve, deny, option and answer buttons.
func (s *Server) phone(w http.ResponseWriter) { s.render(w, phonePage) }

// Ask is one agent waiting on the user, as fleet.Pending reads it; Expect is
// what /api/reply must get back so an answer to a changed prompt is refused.
// Target is the command the prompt approves; Cut says it is not all on
// screen, so the page offers deny and the pane, never approve (ADR-357).
type Ask struct {
	Name     string    `json:"name"`
	Profile  string    `json:"profile"`
	Since    time.Time `json:"since"`
	Question string    `json:"question"`
	Target   string    `json:"target,omitempty"`
	Cut      bool      `json:"cut,omitempty"`
	Options  []string  `json:"options,omitempty"`
	Report   string    `json:"report,omitempty"`
	Expect   string    `json:"expect"`
}

// pending lists the agents on a prompt or with an open question or blocked
// report (the same agents the w view lists as prompt, question or blocked).
func (s *Server) pending() []Ask {
	out := []Ask{}
	for _, a := range s.F.Store.Load().Sorted() {
		if a.Status != string(status.Waiting) && !a.OpenAsk() {
			continue
		}
		p, err := s.F.Pending(a.Name)
		if err != nil {
			continue // answered or gone since the board was written
		}
		out = append(out, Ask{Name: a.Name, Profile: a.Profile, Since: a.StatusSince,
			Question: p.Question, Target: p.Target, Cut: p.Cut, Options: p.Options, Report: p.Report, Expect: p.Expect()})
	}
	return out
}

// reply answers through fleet.Reply, the overview's answer path (ADR-167):
// it re-reads the prompt, refuses one that is not expect, and refuses while
// the user is typing in the pane.
func (s *Server) reply(a Action) (string, error) {
	if a.YN != "" && a.YN != "y" && a.YN != "n" {
		return "", fmt.Errorf(`yn must be "y" or "n"`)
	}
	return s.F.Reply(a.Name, fleet.Reply{Option: a.Option, YN: a.YN, Text: a.Text}, a.Expect)
}
