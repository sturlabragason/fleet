package acp

// This file holds session/update: the notification an agent streams during a
// turn, and the readers fleet uses on it.

import "encoding/json"

// SessionNotification is the params of session/update.
type SessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
}

// SessionUpdate kinds fleet draws (the `sessionUpdate` discriminator).
const (
	UpdateUserMessage    = "user_message_chunk"
	UpdateAgentMessage   = "agent_message_chunk"
	UpdateAgentThought   = "agent_thought_chunk"
	UpdateToolCall       = "tool_call"
	UpdateToolCallUpdate = "tool_call_update"
	UpdatePlan           = "plan"
	UpdateModeChange     = "current_mode_update"
	UpdateUsage          = "usage_update" // context fill and cost (ACP unstable)
	UpdateConfigOption   = "config_option_update"
	UpdateCommands       = "available_commands_update" // the agent's slash commands (ADR-230)
)

// SessionUpdate is one update, flattened over its kinds. Content is a single
// block for message chunks and a list for tool calls, so it stays raw; use
// Text to read it.
type SessionUpdate struct {
	Kind       string          `json:"sessionUpdate"`
	Content    json.RawMessage `json:"content,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      string          `json:"title,omitempty"`
	ToolKind   string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"` // pending, in_progress, completed, failed
	Entries    json.RawMessage `json:"entries,omitempty"`
	ModeID     string          `json:"currentModeId,omitempty"`
	// Name and RawInput are a tool call's tool name (an agy extension) and
	// its arguments.
	Name     string          `json:"name,omitempty"`
	RawInput json.RawMessage `json:"rawInput,omitempty"`
	// Used and Size are a usage_update's context tokens and window, Cost
	// its session cost so far; Meta carries claude-agent-acp's
	// "_claude/rateLimit" and "_claude/model".
	Used int64           `json:"used,omitempty"`
	Size int64           `json:"size,omitempty"`
	Cost *Cost           `json:"cost,omitempty"`
	Meta json.RawMessage `json:"_meta,omitempty"`
	// ConfigOptions is a config_option_update's full list of options.
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
	// Plan is a plan_update's plan, PlanID a plan_removed's plan (ADR-229).
	Plan   json.RawMessage `json:"plan,omitempty"`
	PlanID string          `json:"planId,omitempty"`
	// Severity and Description are a notice's; its text is Title.
	Severity    string `json:"severity,omitempty"`
	Description string `json:"description,omitempty"`
	// CompactionID names a compaction_update or compaction_summary_chunk;
	// Error is a failed compaction's reason.
	CompactionID string `json:"compactionId,omitempty"`
	Error        string `json:"error,omitempty"`
	// AvailableCommands is an available_commands_update's full list.
	AvailableCommands []Command `json:"availableCommands,omitempty"`
}

// Cost is a usage_update's cumulative session cost.
type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// RateLimit is one subscription window claude-agent-acp forwards from
// Claude Code's rate_limit_event (SDKRateLimitInfo).
type RateLimit struct {
	Type        string  `json:"rateLimitType"` // five_hour, seven_day, seven_day_opus, ...
	Utilization float64 `json:"utilization"`   // used: 0..1, or percent above 1
	ResetsAt    int64   `json:"resetsAt"`      // unix seconds
}

// UsageMeta reads a usage_update's _meta: the rate-limit window it
// carries (nil when none) and the model the usage belongs to.
func (u SessionUpdate) UsageMeta() (rl *RateLimit, model string) {
	var m struct {
		RL    *RateLimit `json:"_claude/rateLimit"`
		Model string     `json:"_claude/model"`
	}
	_ = json.Unmarshal(u.Meta, &m) // a _meta fleet can't read is no _meta
	return m.RL, m.Model
}

// SubagentTool is the tool agy starts a subagent with.
const SubagentTool = "invoke_subagent"

// Subagent returns the name of the subagent a tool call starts (its role,
// else its type), and false when the call starts none.
func (u SessionUpdate) Subagent() (string, bool) {
	if u.Name != SubagentTool {
		return "", false
	}
	var in struct{ Role, TypeName string }
	_ = json.Unmarshal(u.RawInput, &in)
	switch {
	case in.Role != "":
		return in.Role, true
	case in.TypeName != "":
		return in.TypeName, true
	}
	return "subagent", true
}

// Text returns the text of the update's content: one text block, or every
// text block of a tool call's content list, joined by newlines.
func (u SessionUpdate) Text() string {
	if len(u.Content) == 0 {
		return ""
	}
	var one ContentBlock
	if err := json.Unmarshal(u.Content, &one); err == nil && one.Type != "" {
		if one.Type == "image" {
			return "[image]" // a replayed prompt's attachment
		}
		return one.Text
	}
	var many []struct {
		Type    string       `json:"type"`
		Content ContentBlock `json:"content"`
		Text    string       `json:"text"`
	}
	if err := json.Unmarshal(u.Content, &many); err != nil {
		return ""
	}
	out := ""
	for _, m := range many {
		t := m.Text
		if t == "" {
			t = m.Content.Text
		}
		if t == "" {
			continue
		}
		if out != "" {
			out += "\n"
		}
		out += t
	}
	return out
}
