package mcp

// Dispatch of admiral tool calls: the identity gate, extensions, then the
// handler table.

import (
	"encoding/json"
	"fmt"
)

// identityBound are the admiral tools that change something or read the
// caller's own mail, reports or notes: refused when the admiral is unknown.
var identityBound = map[string]bool{
	"fleet_send": true, "fleet_answer": true, "fleet_spawn": true, "fleet_adopt": true,
	"fleet_close": true, "fleet_park": true, "fleet_team": true, "fleet_wall": true,
	"fleet_adr": true, "fleet_note": true, "fleet_reports": true, "fleet_handoff": true,
	"fleet_admiral_profile": true, "fleet_access_decide": true, "fleet_handover": true, "fleet_handover_request": true,
	"fleet_admirals": true, "fleet_msg_send": true, "fleet_inbox": true,
	"fleet_access_request": true, "fleet_access_respond": true, "fleet_access_revoke": true,
	"fleet_takeover": true, "fleet_recall": true, "fleet_route": true, "fleet_worktrees": true, "fleet_branches": true, "fleet_admiral_add": true,
	"fleet_admiral_close": true, "fleet_checkpoints": true, "fleet_rollback": true, "fleet_theme": true,
}

// call runs one admiral tool and shapes its reply (shape.go), so every
// caller of call gets the shaping.
func (s *Server) call(name string, raw json.RawMessage) (string, error) {
	var a args
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", fmt.Errorf("bad arguments: %w", err)
		}
	}
	sh, err := shapeFor(name, a, raw)
	if err != nil {
		return "", err
	}
	if sh != nil {
		a.shape = sh.args
	}
	out, err := s.callHandler(name, a, raw)
	if err != nil {
		return out, err
	}
	return sh.apply(out), nil
}

func (s *Server) callHandler(name string, a args, raw json.RawMessage) (string, error) {
	if s.Admiral == Unknown && identityBound[name] {
		return "", fmt.Errorf("admiral identity unknown: this MCP server could not tell which admiral it serves, so it refuses changes. Restart the admiral with fleet admiral restart --name <name>.") //nolint:revive,staticcheck // moved verbatim from tools.go; the sentence is the tool reply the admiral reads
	}
	if err := extGate(s, name, a); err != nil {
		return "", err
	}
	if out, ok, err := extCall(s, name, a); ok {
		return out, err
	}
	if h := toolHandlers[name]; h != nil {
		return h(s, name, a, raw)
	}
	return "", fmt.Errorf("%w %q", errUnknownTool, name)
}

// toolHandler answers one tool call; name and raw are there for the few
// handlers that need them.
type toolHandler func(s *Server, name string, a args, raw json.RawMessage) (string, error)

// on adapts a handler that needs only the arguments.
func on(h func(*Server, args) (string, error)) toolHandler {
	return func(s *Server, _ string, a args, _ json.RawMessage) (string, error) { return h(s, a) }
}

var toolHandlers = map[string]toolHandler{
	"fleet_status":          on((*Server).statusCall),
	"fleet_peek":            on((*Server).peek),
	"fleet_send":            on((*Server).send),
	"fleet_answer":          on((*Server).answer),
	"fleet_info":            on((*Server).info),
	"fleet_spawn":           (*Server).spawnCall,
	"fleet_sessions":        on(func(s *Server, a args) (string, error) { return s.sessions(a.Query, a.Limit) }),
	"fleet_adopt":           on((*Server).adoptCall),
	"fleet_profiles":        on(func(s *Server, a args) (string, error) { return s.profiles(a.Profile) }),
	"fleet_close":           on((*Server).close),
	"fleet_park":            on((*Server).parkCall),
	"fleet_wall":            (*Server).wallOrPanel,
	"fleet_team":            on((*Server).team),
	"fleet_adr":             on(func(s *Server, a args) (string, error) { return s.adrCmd(a.Action, a.Agent, a.Dir, a.Number) }),
	"fleet_note":            on((*Server).noteCall),
	"fleet_route":           on((*Server).route),
	"fleet_brief":           on((*Server).briefCall),
	"fleet_admiral_profile": on(func(s *Server, a args) (string, error) { return s.admiralProfile(a.Profile, a.Summary.Text) }),
	"fleet_reports":         on(func(s *Server, a args) (string, error) { return s.reports(a.Name, a.All, a.Limit) }),
	"fleet_wait":            on(func(s *Server, a args) (string, error) { return s.wait(s.box(), waitReadAdmiral, a, nil) }),
	"fleet_access":          on((*Server).accessCall),
	"fleet_access_decide":   on((*Server).accessDecideCall),
	"fleet_handoff":         on((*Server).handoffCall),
	"fleet_query":           (*Server).queryCall,
	"fleet_help":            func(s *Server, _ string, _ args, raw json.RawMessage) (string, error) { return s.helpCall(raw) },
}

func init() {
	for _, name := range []string{"fleet_handover", "fleet_handover_request", "fleet_admirals", "fleet_msg_send", "fleet_inbox", "fleet_access_request", "fleet_access_respond", "fleet_access_revoke"} {
		toolHandlers[name] = func(s *Server, name string, a args, _ json.RawMessage) (string, error) { return s.admiralCall(name, a) }
	}
	for _, name := range []string{"fleet_takeover", "fleet_touching", "fleet_worktrees", "fleet_branches", "fleet_admiral_add", "fleet_admiral_close", "fleet_theme", "fleet_changes", "fleet_recall"} {
		toolHandlers[name] = func(s *Server, name string, a args, _ json.RawMessage) (string, error) { return s.cliCall(name, a) }
	}
}

// need is the "<field> is required" check of the tool handlers.
func need(v, field string) error {
	if v == "" {
		return fmt.Errorf("%s is required", field)
	}
	return nil
}
