package acp

// Command is one slash command an agent offers in an
// available_commands_update (ADR-230). The client runs it by sending a
// prompt whose text starts with "/" + Name; there is no other call.
type Command struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Input       *CommandInput `json:"input,omitempty"`
}

// CommandInput says the command takes text after its name; Hint describes
// it (copilot: "<path>", claude: "[instructions]").
type CommandInput struct {
	Hint string `json:"hint,omitempty"`
}
