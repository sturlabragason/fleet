package burn

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PublishedFile is what burn last published: the end of the last window a
// report covered, so each window is published once (ADR-235), its figures
// and link, and the morning review page, for fleet_brief.
const PublishedFile = "burn-report.json"

// Published is the content of PublishedFile.
type Published struct {
	Through time.Time `json:"through"`
	Period  string    `json:"period,omitempty"`
	URL     string    `json:"url,omitempty"`
	Tally

	ReviewAt       time.Time `json:"review_at,omitzero"`
	ReviewURL      string    `json:"review_url,omitempty"`
	ReviewBranches int       `json:"review_branches,omitempty"`
}

// ReadPublished reads home's PublishedFile; ok is false when it is missing
// or unreadable.
func ReadPublished(home string) (p Published, ok bool) {
	b, err := os.ReadFile(filepath.Join(home, PublishedFile))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return Published{}, false
	}
	return p, true
}

// WritePublished replaces home's PublishedFile with p.
func WritePublished(home string, p Published) error {
	b, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode burn state: %w", err)
	}
	if err := os.WriteFile(filepath.Join(home, PublishedFile), append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write burn state: %w", err)
	}
	return nil
}

// ReviewDue: the morning review is published once a day, on the first tick
// from ReviewHour on.
func (p Published) ReviewDue(now time.Time) bool {
	if now.Hour() < ReviewHour {
		return false
	}
	y, m, d := now.Date()
	ry, rm, rd := p.ReviewAt.In(now.Location()).Date()
	return y != ry || m != rm || d != rd
}

// ReviewHour is the local hour from which a tick publishes the day's
// morning review page.
const ReviewHour = 6

// BriefLines is the burn section of fleet_brief: the last published window
// and the morning review; "" before burn published anything.
func (p Published) BriefLines() string {
	var b strings.Builder
	if p.Period != "" {
		fmt.Fprintf(&b, "- last window %s: %d ran, %d landed, %d failed to start, %d wait on the user", p.Period, p.Ran, p.Merged, p.Failed, p.Waiting)
		if p.Working > 0 {
			fmt.Fprintf(&b, ", %d still working", p.Working)
		}
		fmt.Fprintf(&b, ": %s\n", p.URL)
	}
	if !p.ReviewAt.IsZero() {
		day := p.ReviewAt.Format("2 Jan")
		if p.ReviewURL == "" {
			fmt.Fprintf(&b, "- morning review %s: no burn branches wait for review\n", day)
		} else {
			fmt.Fprintf(&b, "- morning review %s: %d burn branch(es) wait for review: %s\n", day, p.ReviewBranches, p.ReviewURL)
		}
	}
	return b.String()
}
