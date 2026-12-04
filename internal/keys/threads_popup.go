package keys

// The threads idea popup (docs/design/threads-peer-deliver.md "Threads"); cmd/fleet's
// threads extension binds it through its Tmux hook.
func init() {
	Register(Extension{Name: "threads-popup", Bindings: []Binding{{Group: Supervisor, Key: "Alt-I", Tmux: []string{"M-I"},
		Desc: "capture an idea without leaving the pane"}}})
}
