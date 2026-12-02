package sessions

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// tailRead is how much of the end of a transcript Steps reads.
var tailRead int64 = 1 << 20

// Step is one user message or tool call near the end of a session
// transcript. A restart that kills the session needs them: user messages the
// model never saw (ADR-196) and calls cut off mid-way (ADR-231).
type Step struct {
	User   string // the user's message; "" for a tool call
	Seen   bool   // a user message the assistant took a step after
	Tool   string // the tool called, e.g. "fleet-fleet_send"
	Target string // the agent or name the call is about
	Text   string // the call's main argument: the text sent, the task, the command
	Action string // the call's action argument, e.g. handoff for fleet_admiral (ADR-242)
	Done   bool   // the call returned
	Failed bool   // it returned an error

	id string
}

// Steps returns the user messages and tool calls in the last tailRead
// bytes of the session at path (a Copilot session folder or a Claude
// transcript), oldest first.
func Steps(path string) []Step {
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	var b builder
	file, line := path, b.claude
	if st.IsDir() {
		file, line = filepath.Join(path, "events.jsonl"), b.copilot
	}
	for l := range bytes.SplitSeq(tail(file), []byte("\n")) {
		line(l)
	}
	return b.steps
}

// Unanswered is the user messages in steps the assistant never took a
// step after, oldest first.
func Unanswered(steps []Step) []string {
	var out []string
	for _, s := range steps {
		if s.User != "" && !s.Seen {
			out = append(out, s.User)
		}
	}
	return out
}

type builder struct {
	steps  []Step
	unseen int // index of the first user message no assistant step followed
}

func (b *builder) user(text string) {
	if text != "" {
		b.steps = append(b.steps, Step{User: text})
	}
}

func (b *builder) reply() {
	for i := b.unseen; i < len(b.steps); i++ {
		b.steps[i].Seen = b.steps[i].User != ""
	}
	b.unseen = len(b.steps)
}

func (b *builder) start(id, name string, args map[string]any) {
	b.steps = append(b.steps, Step{Tool: name, Target: arg(args, "name", "agent", "to"), Text: arg(args, "text", "task", "prompt", "command", "summary"), Action: arg(args, "action"), id: id})
}

func (b *builder) end(id string, failed bool) {
	for i := len(b.steps) - 1; i >= 0; i-- {
		if s := &b.steps[i]; s.id == id && s.Tool != "" {
			s.Done, s.Failed = true, failed
			return
		}
	}
}

// arg is the first of keys that args holds as a non-empty string.
func arg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func (b *builder) copilot(l []byte) {
	if !bytes.Contains(l, []byte(`.message"`)) && !bytes.Contains(l, []byte(`"tool.execution_`)) {
		return
	}
	var e struct {
		Type string
		Data struct {
			Content    any
			ToolCallID string `json:"toolCallId"`
			ToolName   string `json:"toolName"`
			Arguments  map[string]any
			Success    bool
		}
	}
	if json.Unmarshal(l, &e) != nil {
		return
	}
	switch e.Type {
	case "user.message":
		c, _ := e.Data.Content.(string)
		b.user(strings.TrimSpace(c))
	case "assistant.message":
		b.reply()
	case "tool.execution_start":
		b.start(e.Data.ToolCallID, e.Data.ToolName, e.Data.Arguments)
	case "tool.execution_complete":
		b.end(e.Data.ToolCallID, !e.Data.Success)
	}
}

func (b *builder) claude(l []byte) {
	var e struct {
		Type    string
		IsMeta  bool
		Message struct{ Content json.RawMessage }
	}
	if json.Unmarshal(l, &e) != nil {
		return
	}
	var blocks []struct {
		Type, ID, Name string
		Input          map[string]any
		ToolUseID      string `json:"tool_use_id"`
		IsError        bool   `json:"is_error"`
	}
	_ = json.Unmarshal(e.Message.Content, &blocks) // a plain string content has no blocks
	switch e.Type {
	case "user":
		for _, bl := range blocks {
			if bl.Type == "tool_result" {
				b.end(bl.ToolUseID, bl.IsError)
			}
		}
		if t := UserText(e.Message.Content); !e.IsMeta && !strings.HasPrefix(t, "[Request interrupted") {
			b.user(t)
		}
	case "assistant":
		b.reply()
		for _, bl := range blocks {
			if bl.Type == "tool_use" {
				b.start(bl.ID, bl.Name, bl.Input)
			}
		}
	}
}

// tail is the last tailRead bytes of path without the partial first line.
func tail(path string) []byte {
	fh, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return nil
	}
	off := max(st.Size()-tailRead, 0)
	buf := make([]byte, st.Size()-off)
	if _, err := fh.ReadAt(buf, off); err != nil && err != io.EOF {
		return nil
	}
	if off > 0 {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		}
	}
	return buf
}
