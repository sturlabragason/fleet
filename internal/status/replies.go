package status

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
)

// LastMessageTail is how much of a session log Replies and ClaudeReplies read.
var LastMessageTail int64 = 1 << 20

// Reply is one main-agent reply in a tool's session log. Prompt is the
// user message that started its turn (a fleet wake starts "[fleet]"), and
// PromptT when it came, so replies of one turn share it; both are empty
// when the tail read starts mid-turn.
type Reply struct {
	Text    string
	T       time.Time
	Prompt  string
	PromptT time.Time
}

// promptMax is how much of a turn's prompt a Reply keeps.
const promptMax = 300

func clipPrompt(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > promptMax {
		s = strings.ToValidUTF8(s[:promptMax], "")
	}
	return s
}

// Replies returns the main-agent assistant.message contents in a Copilot
// events.jsonl, oldest first, reading only the last LastMessageTail bytes.
// Subagent messages (data.agentId or data.parentToolCallId set) and empty
// ones are skipped.
func Replies(path string) ([]Reply, error) {
	var out []Reply
	var prompt string
	var promptT time.Time
	err := scanTail(path, func(line []byte) {
		if bytes.Contains(line, []byte(`"user.message"`)) {
			var u struct {
				Type      string    `json:"type"`
				Timestamp time.Time `json:"timestamp"`
				Data      struct {
					Content string `json:"content"`
				} `json:"data"`
			}
			if json.Unmarshal(line, &u) == nil && u.Type == "user.message" {
				prompt, promptT = clipPrompt(u.Data.Content), u.Timestamp
			}
			return
		}
		if !bytes.Contains(line, []byte(`"assistant.message"`)) {
			return
		}
		var e struct {
			Type      string    `json:"type"`
			Timestamp time.Time `json:"timestamp"`
			Data      struct {
				Content          string `json:"content"`
				AgentID          string `json:"agentId"`
				ParentToolCallID string `json:"parentToolCallId"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "assistant.message" &&
			e.Data.AgentID == "" && e.Data.ParentToolCallID == "" && strings.TrimSpace(e.Data.Content) != "" {
			out = append(out, Reply{e.Data.Content, e.Timestamp, prompt, promptT})
		}
	})
	return out, err
}

// ClaudeReplies returns the main-agent assistant replies in a Claude Code
// session .jsonl, oldest first, reading only the last LastMessageTail bytes.
// Claude writes one line per content block, so the text blocks of one
// message are joined. Sidechain (subagent) lines, thinking and tool_use
// blocks are skipped.
func ClaudeReplies(path string) ([]Reply, error) {
	var out []Reply
	lastID, prompt := "", ""
	var promptT time.Time
	err := scanTail(path, func(line []byte) {
		if p, t, ok := claudePrompt(line); ok {
			prompt, promptT = p, t
			return
		}
		if !bytes.Contains(line, []byte(`"assistant"`)) || !bytes.Contains(line, []byte(`"text"`)) {
			return
		}
		var e struct {
			Type        string    `json:"type"`
			Timestamp   time.Time `json:"timestamp"`
			IsSidechain bool      `json:"isSidechain"`
			Message     struct {
				ID      string `json:"id"`
				Role    string `json:"role"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "assistant" || e.IsSidechain || e.Message.Role != "assistant" {
			return
		}
		var text []string
		for _, c := range e.Message.Content {
			if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
				text = append(text, c.Text)
			}
		}
		if len(text) == 0 {
			return
		}
		if e.Message.ID != "" && e.Message.ID == lastID && len(out) > 0 {
			out[len(out)-1].Text += "\n\n" + strings.Join(text, "\n\n")
			return
		}
		out, lastID = append(out, Reply{strings.Join(text, "\n\n"), e.Timestamp, prompt, promptT}), e.Message.ID
	})
	return out, err
}

// claudePrompt reads a Claude user line that a person or a wake typed: its
// content a string or text blocks. Tool results are user lines too; they
// are no prompt.
func claudePrompt(line []byte) (string, time.Time, bool) {
	if !bytes.Contains(line, []byte(`"type":"user"`)) {
		return "", time.Time{}, false
	}
	var e struct {
		Type        string    `json:"type"`
		Timestamp   time.Time `json:"timestamp"`
		IsSidechain bool      `json:"isSidechain"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "user" || e.IsSidechain {
		return "", time.Time{}, false
	}
	var s string
	if json.Unmarshal(e.Message.Content, &s) == nil {
		return clipPrompt(s), e.Timestamp, true
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return "", time.Time{}, false
	}
	var text []string
	for _, b := range blocks {
		if b.Type != "text" {
			return "", time.Time{}, false
		}
		text = append(text, b.Text)
	}
	return clipPrompt(strings.Join(text, "\n")), e.Timestamp, len(text) > 0
}
