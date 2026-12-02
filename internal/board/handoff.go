package board

import (
	"time"

	"github.com/sturlabragason/fleet/internal/jsonx"
)

// Handoff is a done agent's branch, pushed as it is, that fleet merges into
// local main once CI on Head is green (ADR-267). Polled is the last CI poll's
// claim, so the overview and the watcher poll it once between them. Publish
// is what the card let fleet do with main once the repo's batch is in:
// "release", "push-main" or "" (ADR-276).
type Handoff struct {
	Branch  string    `json:"branch"`
	Head    string    `json:"head"`
	Dir     string    `json:"dir"`
	Since   time.Time `json:"since"`
	Polled  time.Time `json:"polled,omitzero"`
	Publish string    `json:"publish,omitempty"`
	extra   jsonx.Extra
}

type handoffJSON Handoff

func (x *Handoff) UnmarshalJSON(b []byte) error {
	var v handoffJSON
	e, err := jsonx.Unmarshal(b, &v)
	*x, x.extra = Handoff(v), e
	return err
}

func (x Handoff) MarshalJSON() ([]byte, error) { return jsonx.Marshal(handoffJSON(x), x.extra) }
