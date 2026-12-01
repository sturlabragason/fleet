package tools

// The tool families: which tool-private code a profile gets (ADR-126). A
// profile's family is its `family` key, else its patterns value, so a profile
// for a new tool that behaves like Claude sets family = "claude" and keeps
// its own status patterns. Yes-or-no behaviour is a capability (caps.go,
// ADR-254); behaviour with more to it (the admiral launch, the spend parser)
// switches on Family() at its one call site.
const (
	FamilyCopilot = "copilot"
	FamilyClaude  = "claude"
	FamilyAgy     = "agy"
	FamilyVibe    = "vibe"
	FamilyPi      = "pi"
	FamilyFake    = "fake"
)

// Family is the profile's tool family: its family key, else its patterns.
func (p Profile) Family() string {
	if p.FamilyKey != "" {
		return p.FamilyKey
	}
	return p.Patterns
}
