package deck

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"

	"github.com/sturlabragason/fleet/internal/page"
)

// BriefSchema is the one-screen decision brief of the agent-hub
// decision-page skill: agents render and publish it themselves (`brief
// render`, `artifact publish decide-<id>`), then `fleet page register` it
// so its cards join the deck and its answer reaches its author (ADR-245 (f)).
const BriefSchema = "decision-brief/1"

// PickKey is the answer key of an options brief: its page sends the chosen
// option under "pick".
const PickKey = "pick"

var briefIDRe = regexp.MustCompile(`^[a-z0-9-]{3,63}$`)

// oneScreen is the part of a decision-brief/1 the deck needs; `brief check`
// owns the rest of the format.
type oneScreen struct {
	Schema         string          `json:"schema"`
	ID             string          `json:"id"`
	Round          int             `json:"round"`
	Title          string          `json:"title"`
	Question       string          `json:"question"`
	Recommendation string          `json:"recommendation"`
	Recommend      string          `json:"recommend"`
	Why            string          `json:"why"`
	Decided        json.RawMessage `json:"decided"`
	Options        []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Line  string `json:"line"`
	} `json:"options"`
	Decisions []struct {
		ID        string `json:"id"`
		Question  string `json:"question"`
		Yes       string `json:"yes"`
		No        string `json:"no"`
		Recommend string `json:"recommend"`
	} `json:"decisions"`
}

// LoadDecisionBrief reads a decision-brief/1 file as the page.Brief the deck
// keeps: one card for an options brief (key "pick"), one yes/no card per
// decision of a yes/no brief, keyed as the published page sends them. It
// also returns the file as read, kept with the page for a fresh agent.
func LoadDecisionBrief(path string) (page.Brief, json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return page.Brief{}, nil, fmt.Errorf("read brief: %w", err)
	}
	b, err := ParseDecisionBrief(data)
	if err != nil {
		return page.Brief{}, nil, fmt.Errorf("%s: %w", path, err)
	}
	return b, json.RawMessage(data), nil
}

// ParseDecisionBrief is LoadDecisionBrief on the file's bytes.
func ParseDecisionBrief(data []byte) (page.Brief, error) {
	var s oneScreen
	if err := json.Unmarshal(data, &s); err != nil {
		return page.Brief{}, fmt.Errorf("not a decision brief: %w", err)
	}
	switch {
	case s.Schema != BriefSchema:
		return page.Brief{}, fmt.Errorf("schema is %q, want %q", s.Schema, BriefSchema)
	case !briefIDRe.MatchString(s.ID):
		return page.Brief{}, fmt.Errorf("id %q is not 3-63 of a-z, 0-9 and -", s.ID)
	case len(s.Decided) > 0 && string(s.Decided) != "null":
		return page.Brief{}, errors.New("the brief is decided: its page takes no answers")
	case (len(s.Options) == 0) == (len(s.Decisions) == 0):
		return page.Brief{}, errors.New("a brief has options or decisions, not both or neither")
	}
	b := page.Brief{
		Page:    "decide-" + s.ID,
		Kind:    "decision",
		Title:   s.Title,
		Round:   s.Round,
		Summary: page.Summary{Answer: s.Recommendation, Ask: s.Question},
	}
	if len(s.Options) > 0 {
		d := page.Decision{ID: PickKey, Question: s.Question, Context: s.Why, Recommend: s.Recommend}
		for _, o := range s.Options {
			d.Options = append(d.Options, page.Option{ID: o.ID, Label: o.Label, Consequence: o.Line})
		}
		b.Decisions = []page.Decision{d}
		return b, nil
	}
	for _, d := range s.Decisions {
		b.Decisions = append(b.Decisions, page.Decision{
			ID:        d.ID,
			Question:  d.Question,
			Recommend: d.Recommend,
			Options: []page.Option{
				{ID: "yes", Label: "Yes", Consequence: d.Yes},
				{ID: "no", Label: "No", Consequence: d.No},
			},
		})
	}
	return b, nil
}
