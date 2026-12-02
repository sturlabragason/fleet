package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sysx"
)

// SubsDir is where the tools' own SubagentStart/SubagentStop hooks keep each
// agent's subagents: one <agent>.json (ADR-99). It is apart from the status
// file because an ACP agent's host owns that one and rewrites it whole.
func SubsDir(home string) string { return filepath.Join(StateDir(home), "subs") }

// Payload is what fleet reads from a hook's JSON on stdin. Claude Code sends
// snake_case fields, Copilot camelCase, and a Claude-format plugin under
// Copilot snake_case again, so both spellings are read.
type Payload struct {
	Message          string
	NotificationType string
	ToolName         string
	// AgentID is set when the hook fired inside a subagent (Copilot's
	// agentId, Claude's agent_id), or names the subagent of a
	// SubagentStart/SubagentStop.
	AgentID string
	// AgentType names the subagent (Claude's agent_type, Copilot's
	// agentType or agentName).
	AgentType string
	// StopHookActive is set on a Stop that follows a blocked one (Claude's
	// stop_hook_active, Copilot's stopHookActive).
	StopHookActive bool
	// Prompt is the text of a UserPromptSubmit/userPromptSubmitted (both
	// tools call it prompt).
	Prompt string
	// TranscriptPath is Claude's session transcript (transcript_path).
	TranscriptPath string
	// Error is why a turn failed: Claude's StopFailure error type and
	// error_details, or Copilot's ErrorOccurred error.message.
	Error string
	// Recoverable is Copilot's ErrorOccurred flag: the agent goes on.
	Recoverable bool
	// Trigger is what started a compaction: "manual" or "auto".
	Trigger string
	// Command is a shell tool call's command line (tool_input.command, or
	// Copilot's toolArgs.command), Cwd the dir it runs in, and
	// PermissionMode Claude's current mode; "" when the tool sends none
	// (ADR-257).
	Command, Cwd, PermissionMode string
}

// ParsePayload reads a hook's JSON; anything it can't read is empty.
func ParsePayload(b []byte) Payload {
	var r struct {
		Message   string `json:"message"`
		NotifS    string `json:"notification_type"`
		NotifC    string `json:"notificationType"`
		ToolS     string `json:"tool_name"`
		ToolC     string `json:"toolName"`
		AgentIDS  string `json:"agent_id"`
		AgentIDC  string `json:"agentId"`
		AgentTyS  string `json:"agent_type"`
		AgentTyC  string `json:"agentType"`
		AgentName string `json:"agentName"`
		ActiveS   bool   `json:"stop_hook_active"`
		ActiveC   bool   `json:"stopHookActive"`
		Prompt    string `json:"prompt"`
		TxPath    string `json:"transcript_path"`
		// error is a string in Claude's StopFailure, an object in
		// Copilot's ErrorOccurred.
		Error       json.RawMessage `json:"error"`
		Details     string          `json:"error_details"`
		Recoverable bool            `json:"recoverable"`
		Trigger     string          `json:"trigger"`
		Cwd         string          `json:"cwd"`
		PermMode    string          `json:"permission_mode"`
		ToolInput   json.RawMessage `json:"tool_input"`
		ToolArgs    json.RawMessage `json:"toolArgs"`
	}
	if json.Unmarshal(b, &r) != nil {
		return Payload{}
	}
	or := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	return Payload{
		Message:          strings.TrimSpace(r.Message),
		NotificationType: or(r.NotifS, r.NotifC),
		ToolName:         or(r.ToolS, r.ToolC),
		AgentID:          or(r.AgentIDS, r.AgentIDC),
		AgentType:        or(r.AgentTyS, or(r.AgentTyC, r.AgentName)),
		StopHookActive:   r.ActiveS || r.ActiveC,
		Prompt:           strings.TrimSpace(r.Prompt),
		TranscriptPath:   r.TxPath,
		Error:            errorText(r.Error, r.Details),
		Recoverable:      r.Recoverable,
		Trigger:          r.Trigger,
		Command:          commandOf(r.ToolInput, r.ToolArgs),
		Cwd:              r.Cwd,
		PermissionMode:   r.PermMode,
	}
}

// commandOf reads "command" from the first tool input that has one; Copilot
// may send its toolArgs as a JSON string holding the object.
func commandOf(inputs ...json.RawMessage) string {
	for _, raw := range inputs {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			raw = json.RawMessage(s)
		}
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(raw, &in) == nil && in.Command != "" {
			return in.Command
		}
	}
	return ""
}

// errorText is a hook's error as one line: Claude's "rate_limit" with its
// details, or the message of Copilot's {message, name}.
func errorText(raw json.RawMessage, details string) string {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		var obj struct{ Message, Name string }
		_ = json.Unmarshal(raw, &obj) // not an object either: no error text
		text = obj.Message
		if text == "" {
			text = obj.Name
		}
	}
	text = strings.TrimSpace(text)
	if d := strings.TrimSpace(details); d != "" && text != "" {
		return text + ": " + d
	}
	return text
}

// WaitingFor is the line a waiting event shows: the hook's message, else
// the notification's kind.
func (p Payload) WaitingFor(event string) string {
	switch {
	case p.Message != "":
		return p.Message
	case normEvent(event) == "notification":
		return strings.ReplaceAll(p.NotificationType, "_", " ")
	}
	return ""
}

// IdleNotice reports whether a hook only says the agent sits at its empty
// prompt: Claude's idle_prompt Notification ("Claude is waiting for your
// input"), sent after a minute at rest. That is idle, not a question; read
// as waiting it was 267 of 281 recorded status disagreements (ADR-205).
func (p Payload) IdleNotice() bool { return p.NotificationType == "idle_prompt" }

// hookSubs is the subagents file: the list, and a counter that names a
// subagent whose start carried no id.
type hookSubs struct {
	List []Subagent `json:"list"`
	Seq  int        `json:"seq"`
}

// applySub folds one hook event into h. A start adds a running subagent; a
// stop ends the running one with its id, else the oldest running one of
// that type, else the oldest running one (Copilot's subagentStart carries
// no id); a session end fails whatever still runs.
func applySub(h hookSubs, event string, p Payload, now time.Time) hookSubs {
	h.List = clone(h.List)
	switch normEvent(event) {
	case "subagentstart":
		for _, s := range h.List {
			if p.AgentID != "" && s.ID == p.AgentID && s.State == SubRunning {
				return h
			}
		}
		h.Seq++
		id := p.AgentID
		if id == "" {
			id = "hook-" + strconv.Itoa(h.Seq)
		}
		name := p.AgentType
		if name == "" {
			name = "subagent"
		}
		h.List = append(h.List, Subagent{ID: id, AgentID: p.AgentID, Name: name, State: SubRunning, Started: now})
	case "subagentstop":
		i := -1
		for _, match := range []func(Subagent) bool{
			func(s Subagent) bool { return p.AgentID != "" && s.ID == p.AgentID },
			func(s Subagent) bool { return p.AgentType != "" && s.Name == p.AgentType },
			func(Subagent) bool { return true },
		} {
			for j, s := range h.List {
				if s.State == SubRunning && match(s) {
					i = j
					break
				}
			}
			if i >= 0 {
				break
			}
		}
		if i >= 0 {
			h.List[i].State, h.List[i].Ended = SubDone, now
		}
	case "sessionend":
		h.List = endRunning(h.List, now)
	default:
		return h
	}
	h.List = PruneSubagents(h.List, now)
	return h
}

func subsPath(home, agent string) string { return filepath.Join(SubsDir(home), agent+".json") }

// RecordSubs folds one hook event into agent's subagents file. Parallel
// subagents end at the same moment, so the read and write hold a lock.
// Events other than subagent start/stop and session end change nothing.
func RecordSubs(home, agent, event string, p Payload, now time.Time) error {
	switch e := normEvent(event); {
	case e == "sessionend":
		if _, err := os.Stat(subsPath(home, agent)); err != nil {
			return nil // no subagent ever started: nothing to end
		}
	case !SubagentEvent(e):
		return nil
	}
	dir := SubsDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(dir, agent+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := sysx.Flock(lf, sysx.LockEx); err != nil {
		return err
	}
	defer sysx.Unlock(lf)
	h, _ := readSubs(home, agent)
	data, err := json.Marshal(applySub(h, event, p, now))
	if err != nil {
		return err
	}
	return fsx.WriteFile(subsPath(home, agent), data, 0o644)
}

func readSubs(home, agent string) (hookSubs, bool) {
	b, err := os.ReadFile(subsPath(home, agent))
	if err != nil {
		return hookSubs{}, false
	}
	var h hookSubs
	if err := json.Unmarshal(b, &h); err != nil {
		logx.For("status").Warn("broken subagents file", "agent", agent, "err", err)
		return hookSubs{}, false
	}
	return h, true
}

// ReadHookSubs returns the subagents agent's hooks recorded, pruned at now.
// ok=false when its hooks never reported a subagent: they are not live for
// it, and another source decides.
func ReadHookSubs(home, agent string, now time.Time) ([]Subagent, bool) {
	h, ok := readSubs(home, agent)
	if !ok {
		return nil, false
	}
	return PruneSubagents(clone(h.List), now), true
}

// DropHookSubs removes agent's subagents file, so a new agent of the same
// name starts with none.
func DropHookSubs(home, agent string) {
	if agent == "" {
		return
	}
	for _, p := range []string{subsPath(home, agent), filepath.Join(SubsDir(home), agent+".lock")} {
		_ = os.Remove(p)
	}
}
