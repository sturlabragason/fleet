package keys

// The threads view on the overview (docs/design/threads-peer-deliver.md "Threads").
// No header hint: the overview header has no room left at 180 columns.
func init() {
	Register(Extension{Name: "threads-overview", Bindings: []Binding{{Group: Overview, Key: "t",
		Desc: "threads as cards: ⏎ resume, p park, l let go"}}})
}
