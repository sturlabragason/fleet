package status

import "encoding/json"

// ContextMax caps the text a PostToolUse hook adds: Copilot joins all hooks'
// additionalContext and caps it at 10 KB, Claude at 10,000 characters
// (ADR-350).
const ContextMax = 9000

// PostToolEvent reports whether event is a tool call that just succeeded.
func PostToolEvent(event string) bool { return normEvent(event) == "posttooluse" }

// ContextJSON is the PostToolUse hook output that appends text to the tool
// result the model reads on the same turn (ADR-350). Claude reads it under
// hookSpecificOutput, Copilot at the top level.
func ContextJSON(text string, claude bool) []byte {
	var v any = map[string]string{"additionalContext": text}
	if claude {
		v = map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PostToolUse", "additionalContext": text}}
	}
	b, _ := json.Marshal(v)
	return append(b, '\n')
}
