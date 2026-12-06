package burn

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// ExhaustedFile holds the model groups a tool said are out of quota, though
// its quota reader still showed some left (agy's "Third-party quota
// reached"), so burn skips them until the stated reset.
const ExhaustedFile = "burn-exhausted.json"

// QuotaBlockedPrefix starts the blocked report fleet files for a burn agent
// whose tool refused it for quota.
const QuotaBlockedPrefix = "quota reached"

// unknownReset is how long a group is held when the tool names no reset.
const unknownReset = time.Hour

// Hold is one exhausted model group.
type Hold struct {
	Until  time.Time `json:"until"`
	Reason string    `json:"reason"`
	Agent  string    `json:"agent,omitempty"`
}

// Holds maps HoldKey(profile, group) to its Hold.
type Holds map[string]Hold

// HoldKey keys Holds.
func HoldKey(profile, group string) string { return profile + "/" + group }

var (
	quotaReachedRe = regexp.MustCompile(`(?i)(?:[\w-]+\s+)?quota reached\b`)
	resetsInRe     = regexp.MustCompile(`(?i)resets in\s+((?:\d+\s*[dhms]\s*)+)`)
	durPartRe      = regexp.MustCompile(`(\d+)\s*([dhms])`)
)

// ParseQuotaReached finds a tool's "quota reached" notice in screen text and
// returns when it lifts ("Resets in 4h55m54s" after now, else an hour) and
// the notice itself.
func ParseQuotaReached(screen string, now time.Time) (until time.Time, reason string, ok bool) {
	flat := strings.Join(strings.Fields(screen), " ") // a notice may wrap across pane lines
	loc := quotaReachedRe.FindStringIndex(flat)
	if loc == nil {
		return time.Time{}, "", false
	}
	rest := flat[loc[0]:min(len(flat), loc[1]+300)]
	m := resetsInRe.FindStringSubmatchIndex(rest)
	if m == nil {
		return now.Add(unknownReset), flat[loc[0]:loc[1]], true
	}
	return now.Add(parseResetDuration(rest[m[2]:m[3]])), strings.TrimSpace(rest[:m[1]]), true
}

func parseResetDuration(s string) time.Duration {
	units := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}
	var d time.Duration
	for _, p := range durPartRe.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(p[1]) // the regexp matched digits only
		d += time.Duration(n) * units[strings.ToLower(p[2])]
	}
	if d <= 0 {
		return unknownReset
	}
	return d
}

// GroupOf is the burn group an agent running model spends ("" when the
// profile has no groups).
func GroupOf(model string, pcfg prefs.BurnProfile) string {
	for _, g := range pcfg.Groups {
		if inGroup(model, pcfg.GroupModels[g], pcfg.GroupModels) {
			return g
		}
	}
	return ""
}

// QuotaBlocked reports whether r is the blocked report fleet filed for a
// burn agent its tool refused for quota.
func QuotaBlocked(r *board.Report) bool {
	return r != nil && r.State == "blocked" && strings.HasPrefix(r.Summary, QuotaBlockedPrefix)
}

// ReadHolds reads home's ExhaustedFile without the holds that ended by now.
func ReadHolds(home string, now time.Time) Holds {
	h := Holds{}
	b, err := os.ReadFile(filepath.Join(home, ExhaustedFile))
	if err != nil || json.Unmarshal(b, &h) != nil {
		return Holds{} // missing or unreadable: nothing held
	}
	for k, v := range h {
		if !v.Until.After(now) {
			delete(h, k)
		}
	}
	return h
}

// WriteHolds replaces home's ExhaustedFile with h.
func WriteHolds(home string, h Holds) error {
	b, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("encode burn holds: %w", err)
	}
	if err := os.WriteFile(filepath.Join(home, ExhaustedFile), append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write burn holds: %w", err)
	}
	return nil
}
