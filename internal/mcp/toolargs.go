package mcp

// The arguments every admiral tool call decodes into.

import (
	"encoding/json"
	"strings"
)

type args struct {
	Name, Text, Answer, Profile, Dir, Prompt, Action, Preset, Agent, Query string
	// Arg and Op are fleet_wall's errand ops (ADR-263).
	Arg, Op string
	// Summary is text for fleet_handoff and fleet_report, true/false for
	// fleet_peek: one JSON name, two kinds of argument.
	Summary                                 summaryArg
	Expect                                  string
	To, From, Reason, Decision, A, B, State string
	// Note is fleet_handover's word to the receiver (ADR-185).
	Note string
	// Close is fleet_note's close condition for an open item (ADR-308).
	Close string
	// Label picks a menu option by its text, for menus whose options are
	// not numbered on screen (fleet_answer).
	Label                string
	SessionID            string `json:"session_id"`
	Lines, Limit, Option int
	Number               int
	// File and Offset are fleet_brief's reader of a saved tool reply.
	File                       string
	Offset                     int
	Confirmed, All, Raw, Force bool
	// Leader makes a fleet_spawn a squad leader; Squad closes a leader's
	// squad with it (ADR-53).
	Leader, Squad bool
	Pin           bool
	// Topic and Until scope a pinned fleet_note to a route and an end date (ADR-241).
	Topic, Until string
	// Rule makes a fleet_note a standing rule in every spawn (ADR-131).
	Rule bool
	// Resume brings a closed agent back for a fleet_send (ADR-95).
	Resume bool
	// Now makes a fleet_send to an ACP agent cancel its turn and send the
	// held prompts at once (ADR-152).
	Now bool
	// Queue makes a fleet_send hold text for the end of the running turn
	// instead of steering it (ADR-158).
	Queue bool
	// Position is fleet_spawn's place in the spawn queue: a queued agent
	// named name moves there, a new spawn queues there (ADR-269). First is
	// position "top".
	Position string
	First    bool
	// Interactive marks a fleet_spawn the user talks to directly (ADR-61).
	Interactive         bool
	LastMessage         bool `json:"last_message"`
	Team, Color         string
	Agents, Names, Keys []string
	// Worktree is fleet_spawn's opt-out; nil means "whatever config says".
	Worktree *bool
	// Effort is fleet_spawn's worker playbook level (ADR-57); "" is the
	// default for the spawn.
	Effort string
	// Model is fleet_spawn's and fleet_squad_spawn's model (ADR-100); ""
	// lets the effort pick.
	Model string
	// Mode is fleet_spawn's starting mode ("autopilot"); "" is the
	// config's, else the profile's default_mode.
	Mode string
	// Driver is fleet_spawn's and fleet_squad_spawn's driver, tmux or acp
	// (ADR-74); "" is the config's.
	Driver string
	// Task card arguments of fleet_spawn (ADR-43).
	Goal, Check, Result string
	CheckExit           *int `json:"check_exit"`
	May                 []string
	// TimeoutS is fleet_wait's timeout in seconds (ADR-72).
	TimeoutS int `json:"timeout_s"`
	// CLI-backed tools (ADR-86): fleet_takeover's acp, fleet_touching's
	// files and graph, fleet_worktrees' and fleet_branches' prune.
	ACP bool `json:"acp"`
	// Client is fleet_admiral_add's MCP client for an external admiral
	// (ADR-159).
	Client string
	Files  []string
	// Graph is fleet_touching's graph; nil lets fleet pick (ADR-165).
	Graph *bool
	Prune bool
	// Days is fleet_recall's window (ADR-119).
	Days int
	// Route is fleet_spawn's request route; Fields are fleet_route set's
	// changes (ADR-120); a list of columns (fleet_query) leaves it nil.
	Route  string
	Fields routeFieldsArg
	// Plan is fleet_spawn's plan text and fleet_status's plan name (ADR-203).
	Plan string
	// interactiveSet: the call passed interactive, so a route's doesn't apply.
	interactiveSet bool
	// NeedsAction is agent fleet_msg_send's wake switch; nil is the default,
	// fleet.NeedsAction (ADR-92).
	NeedsAction *bool `json:"needs_action"`
	// Fields of extra tools (ext.go).
	Peer, Thread, Kind string
	// Open, Done and Ctx make a fleet_note an admiral task in the todo store,
	// Restore opens an archived one again (ADR-241); OpenItems are
	// fleet_handoff's (ADR-164).
	Open, Done, Ctx, Restore string
	// Retire moves a pin to pinned.archive.log; with pin=true the new pin
	// replaces it (ADR-344).
	Retire    string
	OpenItems []string `json:"open_items"`
	// shape is the reply shaping of a shapeable tool (shape.go, ADR-239).
	shape shapeArgs
}

// summaryArg is the `summary` argument. fleet_handoff, fleet_admiral_profile
// and fleet_report pass text; fleet_peek passes true. One JSON name, two
// kinds of value, so neither tool makes the other's call fail to parse.
type summaryArg struct {
	Text string
	Flag bool
}

func (s *summaryArg) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "null":
		return nil
	case "true", "false":
		s.Flag = b[0] == 't'
		return nil
	}
	if err := json.Unmarshal(b, &s.Text); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(s.Text)) {
	case "true", "yes", "1":
		s.Flag = true
	}
	return nil
}
