package spend

// RefillPct is how far, in percent of the size at which the tool last
// compacted the context, the context must grow back before that compaction
// counts for the recycle hint (ADR-284).
const RefillPct = 80

// Refilled reports whether the agent's context is back near the size at
// which its tool last compacted it, true when either size is unknown. Right
// after a compaction an agent re-reads little more than a fresh one would,
// so handing it over then saves nothing (ADR-284).
func (s Spend) Refilled() bool {
	return s.CompactedAt <= 0 || s.Prompt <= 0 || s.Prompt*100 >= s.CompactedAt*RefillPct
}

// keepLatest sets the latest-value fields after an Add of o: each is o's
// when o has one, else prev's.
func (s *Spend) keepLatest(prev, o Spend) {
	s.Model = pick(o.Model, prev.Model)
	s.Context = pick(o.Context, prev.Context)
	s.Prompt = pick(o.Prompt, prev.Prompt)
	s.CompactedAt = pick(o.CompactedAt, prev.CompactedAt)
	s.Quota = pick(o.Quota, prev.Quota)
}

func pick[T comparable](v, fallback T) T {
	var zero T
	if v != zero {
		return v
	}
	return fallback
}
