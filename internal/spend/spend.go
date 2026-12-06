// Package spend reads what an agent has already cost from the session files
// its tool writes anyway: Copilot `session.usage_record` events and Claude
// transcript usage. Nothing here calls a model (§7b, ADR-46).
package spend

import (
	"fmt"
	"time"
)

// Spend is one agent's accumulated usage. A cached token is counted once, in
// its own field, so Total is the sum of all four.
type Spend struct {
	Calls      int     `json:"calls"`
	Input      int64   `json:"input_tokens"`
	Output     int64   `json:"output_tokens"`
	CacheRead  int64   `json:"cache_read_tokens"`
	CacheWrite int64   `json:"cache_write_tokens"`
	AIC        float64 `json:"aic,omitempty"`     // Copilot AI credits
	HasAIC     bool    `json:"has_aic,omitempty"` // the tool reports credits
	// Uncredited is the part of Total that came from a tool reporting no
	// credits. It keeps a mixed fleet's total honest: credits and tokens are
	// different units and cannot be added together.
	Uncredited int64  `json:"uncredited_tokens,omitempty"`
	Model      string `json:"model,omitempty"` // the model of the last call
	// Compactions is how often the tool summarised a full context to go on
	// (Copilot's session.compaction_complete, Claude's compact_boundary). Each
	// one means the turns before it re-read a nearly full context, which is
	// where most spend goes (ADR-71). Claude's idle compaction, run on an
	// agent left waiting before its prompt cache expires, does not count
	// (ADR-79).
	Compactions int `json:"compactions,omitempty"`
	// Context is how full the context window was at the last main-agent
	// call or compaction, in percent (0 = unknown). Like Model it is the
	// latest value, not a sum. Only `fleet spend --json` carries it; fleet
	// info has its own context figure.
	Context int `json:"context_pct,omitempty"`
	// Prompt is how many tokens the last main-agent call read, its context
	// size, and CompactedAt how large the context was when the tool last
	// compacted it (0 = unknown). Latest values like Context; see Refilled
	// (ADR-284).
	Prompt      int64 `json:"prompt_tokens,omitempty"`
	CompactedAt int64 `json:"compacted_at_tokens,omitempty"`
	// Quota is the Copilot account's premium allowance at the last call
	// that reported it (nil: never reported). Like Model it is the latest
	// value, not a sum.
	Quota *Quota `json:"quota,omitempty"`
	// Limit is set while the tool's last word is a usage-limit stop
	// (Claude's synthetic usage_limit_reached line); a later billed call
	// clears it (ADR-218). Like Model it is the latest value, not a sum.
	Limit *Limit `json:"limit,omitempty"`
}

// Limit is an account usage limit the tool hit: no calls until Until.
type Limit struct {
	Until time.Time `json:"until"`
	Kind  string    `json:"kind,omitempty"` // e.g. "five_hour"
}

// Quota is a Copilot premium-request allowance: unlimited, or the percent
// left until it resets (monthly).
type Quota struct {
	Unlimited bool      `json:"unlimited,omitempty"`
	LeftPct   float64   `json:"left_pct"`
	Resets    time.Time `json:"resets,omitzero"`
}

// Total is every token the agent was billed for.
func (s Spend) Total() int64 { return s.Input + s.Output + s.CacheRead + s.CacheWrite }

// Any reports whether anything was spent at all.
func (s Spend) Any() bool { return s.Calls > 0 || s.Total() > 0 }

// Add accumulates another spend (used for the fleet-wide total).
func (s *Spend) Add(o Spend) {
	s.Calls += o.Calls
	s.Input += o.Input
	s.Output += o.Output
	s.CacheRead += o.CacheRead
	s.CacheWrite += o.CacheWrite
	s.AIC += o.AIC
	s.Uncredited += o.Uncredited
	s.HasAIC = s.HasAIC || o.HasAIC
	s.Compactions += o.Compactions
}

// Short is the one-column form: credits where the tool reports them, tokens
// where it does not, and both when a total covers tools of each kind, then
// "⟲N" for N compactions ("" when nothing has been spent yet).
func (s Spend) Short() string {
	var out string
	switch {
	case s.HasAIC:
		out = Credits(s.AIC) + " AIC"
		if s.Uncredited > 0 {
			out += " + " + Tokens(s.Uncredited) + " tok"
		}
	case s.Any():
		out = Tokens(s.Total()) + " tok"
	default:
		return ""
	}
	if s.Compactions > 0 {
		out += fmt.Sprintf(" ⟲%d", s.Compactions)
	}
	return out
}

// Long is the `fleet info` form: the column plus what is behind it.
func (s Spend) Long() string {
	if !s.Any() {
		return ""
	}
	out := s.Short() + " ("
	if s.Calls > 0 { // a tool that keeps only a running total has no call count
		call := "calls"
		if s.Calls == 1 {
			call = "call"
		}
		out += fmt.Sprintf("%d %s, ", s.Calls, call)
	}
	out += Tokens(s.Total()) + " tokens"
	if s.CacheRead > 0 {
		out += fmt.Sprintf(", %s cached", Tokens(s.CacheRead))
	}
	if s.Compactions > 0 {
		out += fmt.Sprintf(", compacted %d×", s.Compactions)
	}
	return out + ")"
}

// Credits formats AI credits with one decimal below 100 and none above, so
// the column stays narrow.
func Credits(c float64) string {
	if c >= 100 {
		return fmt.Sprintf("%.0f", c)
	}
	return fmt.Sprintf("%.1f", c)
}

// Tokens formats a token count as 913, 2.3k, 41k or 1.2M.
func Tokens(n int64) string {
	switch {
	case n >= 10_000_000:
		return fmt.Sprintf("%dM", n/1_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprintf("%d", n)
}
