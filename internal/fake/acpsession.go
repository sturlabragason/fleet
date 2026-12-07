package fake

// Sessions of the fake ACP server: what a session holds, how it persists
// as <id>.json under the state dir, session/load and resume, and the models
// it offers (ADR-112).

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sturlabragason/fleet/internal/acp"
)

type histEntry struct {
	Role string `json:"role"` // user or agent
	Text string `json:"text"`
}

type sessionFile struct {
	ID      string      `json:"id"`
	Cwd     string      `json:"cwd"`
	History []histEntry `json:"history"`
	// What the last host gave it (ADR-76): the mode it set, the MCP servers
	// and the env named in FAKE_ACP_ENV, for tests to check.
	Mode string `json:"mode,omitempty"`
	// Model is the session's model: the launch's, or set_model's (ADR-112).
	Model string            `json:"model,omitempty"`
	MCP   []acp.MCPServer   `json:"mcp,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
}

// recordEnv is the env named in FAKE_ACP_ENV (comma-separated) that is set.
func recordEnv() map[string]string {
	out := map[string]string{}
	for k := range strings.SplitSeq(os.Getenv("FAKE_ACP_ENV"), ",") {
		if v, ok := os.LookupEnv(k); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

type session struct {
	sessionFile
	turn *turn
}

// open serves session/load (replay true) and session/resume.
func (s *server) open(m acp.Message, replay bool) {
	var p acp.SessionRefParams
	_ = json.Unmarshal(m.Params, &p)
	f, err := s.load(p.SessionID)
	if err != nil {
		s.fail(m.ID, acp.CodeInvalidParams, "unknown session "+p.SessionID)
		return
	}
	if p.Cwd != "" {
		f.Cwd = p.Cwd
	}
	f.MCP, f.Env, f.Model = p.MCPServers, recordEnv(), s.launchModel()
	s.save(f)
	s.mu.Lock()
	s.sess[f.ID] = &session{sessionFile: f}
	s.mu.Unlock()
	if replay {
		for _, h := range f.History {
			kind := acp.UpdateAgentMessage
			if h.Role == "user" {
				kind = acp.UpdateUserMessage
			}
			s.update(f.ID, acp.SessionUpdate{Kind: kind, Content: raw(acp.TextBlock(h.Text))})
		}
	}
	s.reply(m.ID, s.withModels(map[string]any{}, f.Model))
	s.commands(f.ID)
}

// launchModel is the model a new process starts on: --model when offered,
// else the first offered, as copilot falls back without a word. With
// FAKE_ACP_IGNORE_MODEL set it is always the first, as `agy acp` ignores
// --model and only session/set_model switches.
func (s *server) launchModel() string {
	for _, m := range s.opt.Models {
		if m == s.opt.Model && os.Getenv("FAKE_ACP_IGNORE_MODEL") == "" {
			return m
		}
	}
	if len(s.opt.Models) > 0 {
		return s.opt.Models[0]
	}
	return ""
}

// withModels adds the "models" object to a session result when the fake
// offers models.
func (s *server) withModels(res map[string]any, current string) map[string]any {
	if len(s.opt.Models) == 0 {
		return res
	}
	var av []acp.ModelInfo
	for _, m := range s.opt.Models {
		av = append(av, acp.ModelInfo{ModelID: m, Name: m})
	}
	res["models"] = acp.ModelState{CurrentModelID: current, AvailableModels: av}
	return res
}

// setModel is session/set_model: an offered model or an error, as copilot.
func (s *server) setModel(m acp.Message) {
	var p acp.SetModelParams
	_ = json.Unmarshal(m.Params, &p)
	ok := false
	for _, x := range s.opt.Models {
		ok = ok || x == p.ModelID
	}
	s.mu.Lock()
	ss := s.sess[p.SessionID]
	var f sessionFile
	if ss != nil && ok {
		ss.Model = p.ModelID
		f = ss.sessionFile
		f.History = append([]histEntry(nil), ss.History...)
	}
	s.mu.Unlock()
	if ss == nil || !ok {
		s.fail(m.ID, acp.CodeInvalidParams, fmt.Sprintf("Invalid modelId '%s': not one of this session's models.", p.ModelID))
		return
	}
	s.save(f)
	s.reply(m.ID, struct{}{})
}

func (s *server) path(id string) string {
	return filepath.Join(s.opt.StateDir, filepath.Base(id)+".json")
}

func (s *server) load(id string) (sessionFile, error) {
	var f sessionFile
	if id == "" || strings.ContainsAny(id, `/\`) {
		return f, errors.New("bad id")
	}
	b, err := os.ReadFile(s.path(id))
	if err != nil {
		return f, err
	}
	err = json.Unmarshal(b, &f)
	return f, err
}

func (s *server) save(f sessionFile) {
	if err := os.MkdirAll(s.opt.StateDir, 0o700); err != nil {
		return
	}
	_ = os.WriteFile(s.path(f.ID), raw(f), 0o600)
}

// commands sends the session's slash commands after it opens, as copilot,
// agy and claude-agent-acp do (ADR-230).
func (s *server) commands(id string) {
	s.update(id, acp.SessionUpdate{Kind: acp.UpdateCommands, AvailableCommands: []acp.Command{
		{Name: "compact", Description: "Summarize the conversation"},
		{Name: "context", Description: "Show context usage"},
		{Name: "add-dir", Description: "Add a directory", Input: &acp.CommandInput{Hint: "<path>"}},
	}})
}
