package status

import "strings"

// permRequest is the part of Copilot's permission.requested event fleet
// shows: the kind of approval and what it is about.
type permRequest struct {
	Kind       string `json:"kind"`
	ToolCallID string `json:"toolCallId"`
	Command    string `json:"fullCommandText"`
	URL        string `json:"url"`
	FileName   string `json:"fileName"`
	Path       string `json:"path"`
	ToolTitle  string `json:"toolTitle"`
	Intention  string `json:"intention"`
}

// text is "<kind>: <what>", e.g. "shell: go test ./...".
func (p permRequest) text() string {
	what := ""
	for _, s := range []string{p.Command, p.URL, p.FileName, p.Path, p.ToolTitle, p.Intention} {
		if s = strings.Join(strings.Fields(s), " "); s != "" {
			what = s
			break
		}
	}
	switch {
	case p.Kind == "":
		return what
	case what == "":
		return p.Kind
	}
	return p.Kind + ": " + what
}

// ask applies a permission.requested or permission.completed event to the
// subagent it belongs to (ADR-258). Copilot logs one only when it asks a
// person, never under --allow-all; the main agent's own (no agentId) are
// left to the screen or the ACP host.
func ask(list []Subagent, e subEvent) []Subagent {
	for i := range list {
		s := &list[i]
		switch {
		case e.Type == "permission.requested" && e.Data.Permission != nil && e.AgentID != "" && s.AgentID == e.AgentID && s.State == SubRunning:
			s.Asks, s.AskCall = Cut(e.Data.Permission.text(), 200), e.Data.Permission.ToolCallID
		case e.Type == "permission.completed" && s.AskCall != "" && s.AskCall == e.Data.ToolCallID:
			s.Asks, s.AskCall = "", ""
		}
	}
	return list
}

// Asking returns the running subagent waiting on an approval, nil when none.
func Asking(list []Subagent) *Subagent {
	for i := range list {
		if list[i].State == SubRunning && list[i].Asks != "" {
			return &list[i]
		}
	}
	return nil
}
