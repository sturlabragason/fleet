package keys

// The remote inbox key (ADR-115/116); Register places it before q like the
// other overview keys.
func init() {
	Register(Extension{Name: "peer", Bindings: []Binding{{Group: Overview, Key: "i",
		Desc:  "paired-fleet inbox: y/n decide, c clears taint",
		Hints: map[Scope]string{ScopeOverview: "i remote"}}}})
}
