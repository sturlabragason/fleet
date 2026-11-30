package status

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sturlabragason/fleet/internal/fsx"
	"github.com/sturlabragason/fleet/internal/logx"
)

// StateDir is where a tool's own hooks drop what it is doing: one
// <agent>.json per agent under ~/.fleet/status (DESIGN §4, ADR-49). It is
// the event source that replaces polling for tools that have hooks.
func StateDir(home string) string { return filepath.Join(home, "status") }

// State is one hook report: the status the tool's own event implies, when it
// happened and which event said so.
type State struct {
	Status     Status    `json:"status"`
	WaitingFor string    `json:"waiting_for,omitempty"`
	Event      string    `json:"event,omitempty"`
	At         time.Time `json:"at"`
	// Background lists the background jobs still running when a Stop
	// ended the turn, read from Transcript up to TranscriptOff (ADR-217).
	Background    []string `json:"background,omitempty"`
	Transcript    string   `json:"transcript,omitempty"`
	TranscriptOff int64    `json:"transcript_off,omitempty"`
	// Plan is an ACP agent's plan progress, "3/7", while it has an
	// unfinished plan (ADR-229).
	Plan string `json:"plan,omitempty"`
}

// hookEvents maps a tool hook name to the status it implies. Claude Code's
// names are the canonical set, Copilot's (agentStop, userPromptSubmitted)
// are aliases; names are lower-cased and stripped of - and _ before lookup
// so a profile may spell them either way. The subagent events change no
// status (a background subagent ending says nothing about its parent);
// they keep the subagent list instead (RecordSubs, ADR-99).
var hookEvents = map[string]Status{
	"stop":                Idle, // the turn finished: the agent is back at its prompt
	"agentstop":           Idle,
	"notification":        Waiting, // a prompt: it needs me (idle_prompt is idle, Payload.IdleNotice)
	"pretooluse":          Working,
	"posttooluse":         Working,
	"posttoolusefailure":  Working,
	"userpromptsubmit":    Working,
	"userpromptsubmitted": Working,
	"sessionstart":        Working,
	"precompact":          Working,
	"postcompact":         Idle,  // an auto-compact mid-turn stays working (Payload.Adjust)
	"stopfailure":         Error, // Claude's turn ended on an API error, instead of Stop
	"erroroccurred":       Error, // Copilot; a recoverable one changes nothing (Payload.Adjust)
	"sessionend":          Idle,
	// Pi's events, from fleet's Pi extension (ADR-148). agent_settled, not
	// agent_end: Pi may still retry, compact or run a queued message.
	"agentstart":    Working,
	"agentsettled":  Idle,
	"uipromptstart": Waiting,
	// permissionrequest is left out: Copilot fires it before --allow-all
	// approves the call (seen live, ADR-99), so it would show "waiting"
	// for the length of every command. The screen, the ACP protocol and
	// Claude's Notification catch real prompts.
}

// HookEvents are the event names `fleet hook` knows, for the CLI's usage text.
func HookEvents() []string {
	return []string{"agent_settled", "agent_start", "agentstop", "erroroccurred", "notification", "postcompact", "posttooluse", "posttoolusefailure",
		"precompact", "pretooluse", "sessionend", "sessionstart", "stop", "stopfailure", "subagentstart", "subagentstop", "ui_prompt_start",
		"userpromptsubmit", "userpromptsubmitted"}
}

// PromptEvent reports whether event is a submitted prompt.
func PromptEvent(event string) bool {
	e := normEvent(event)
	return e == "userpromptsubmit" || e == "userpromptsubmitted"
}

// SubagentEvent reports whether event starts or stops a subagent.
func SubagentEvent(event string) bool {
	e := normEvent(event)
	return e == "subagentstart" || e == "subagentstop"
}

// EventState turns a hook event name into the state it implies.
// ok=false for an event fleet does not know, so an unknown hook never
// overrides what the screen says.
func EventState(event, waitingFor string, now time.Time) (State, bool) {
	st, ok := hookEvents[normEvent(event)]
	if !ok {
		return State{}, false
	}
	return State{Status: st, WaitingFor: waitingFor, Event: normEvent(event), At: now}, true
}

// Adjust folds what a hook's payload says into the state its event implies.
// ok=false when the event changes no status: a recoverable Copilot error.
// Claude's idle_prompt notice is idle; an auto-compact runs inside a turn,
// so the turn goes on; an error takes the payload's error as its line (a
// failed tool call's error stays off a working tile), any other state the
// payload's message.
func (p Payload) Adjust(event string, s State) (State, bool) {
	e := normEvent(event)
	switch {
	case e == "erroroccurred" && p.Recoverable:
		return s, false
	case p.IdleNotice():
		s.Status, s.WaitingFor = Idle, ""
	case e == "postcompact" && p.Trigger == "auto":
		s.Status = Working
	case s.WaitingFor != "":
	case s.Status == Error:
		s.WaitingFor = p.Error
	default:
		s.WaitingFor = p.WaitingFor(event)
	}
	return s, true
}

func normEvent(e string) string {
	out := make([]rune, 0, len(e))
	for _, r := range e {
		if r == '-' || r == '_' || r == ' ' {
			continue
		}
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		out = append(out, r)
	}
	return string(out)
}

func statePath(dir, agent string) string { return filepath.Join(dir, agent+".json") }

// WriteState stores one hook report for agent under dir (atomic rename, so a
// reader never sees half a file). Writing also bumps dir's mtime, which is
// what wakes the watcher.
func WriteState(dir, agent string, s State) error {
	if agent == "" {
		return fmt.Errorf("no agent name")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return fsx.WriteFile(statePath(dir, agent), data, 0o644)
}

// ReadState reads the last hook report for agent. ok=false when there is
// none, or the file is unreadable or broken (the screen then decides).
func ReadState(dir, agent string) (State, bool) {
	b, err := os.ReadFile(statePath(dir, agent))
	if err != nil {
		return State{}, false
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		logx.For("status").Warn("broken hook state", "agent", agent, "err", err)
		return State{}, false
	}
	if s.Status == "" || s.At.IsZero() {
		return State{}, false
	}
	return s, true
}

// DropState removes an agent's hook state (on close, so a new agent of the
// same name does not inherit it).
func DropState(dir, agent string) {
	if agent == "" {
		return
	}
	_ = os.Remove(statePath(dir, agent))
}
