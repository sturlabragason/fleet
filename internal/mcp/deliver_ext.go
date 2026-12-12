package mcp

// fleet deliver needs no admiral tool: the admiral, like any agent, runs it
// in its own shell, and it acts on the user's desktop (docs/design/threads-peer-deliver.md "Deliver").
func init() {
	Register(Extension{
		Name: "deliver",
		Parity: map[string]string{"deliver": "agent: any agent or the admiral runs it in a shell; it acts on the user's clipboard and browser",
			"copy": "user: Alt-y or the user's shell; it puts an agent's last command on the user's clipboard"},
	})
}
