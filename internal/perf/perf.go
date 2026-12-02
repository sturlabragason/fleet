// Package perf measures the admiral's replies from its tools' own session
// logs (ADR-277): per turn, the shape of the answer the user reads, the
// model that wrote it, the hash of the admiral rules the session started
// with and how long a request took to reach its first spawn. The agents'
// side is the run ledger (internal/runs); perf only adds the admiral.
package perf

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/sessions"
)

// Budget is the reply length the admiral rules allow: "Reply in 1–3
// lines", progress bar lines not counted.
const Budget = 3

// Reply is one admiral turn: the request that opened it and the last text
// the admiral wrote in it, which is what the user reads.
type Reply struct {
	Session string        `json:"session"`
	Admiral string        `json:"admiral,omitempty"`
	T       time.Time     `json:"t"`
	Kind    string        `json:"kind"` // user, or wake for a turn fleet started
	Model   string        `json:"model,omitempty"`
	Instr   string        `json:"instr,omitempty"` // Hash of the admiral rules, "" when the log has none
	Words   int           `json:"words"`
	Lines   int           `json:"lines"` // non-blank
	Bullets int           `json:"bullets"`
	Bars    int           `json:"bars"`               // progress bar lines (▓░)
	ToSpawn time.Duration `json:"to_spawn,omitempty"` // request to its first fleet_spawn call
	Spawned bool          `json:"spawned,omitempty"`
}

// Over reports whether the reply breaks the line budget.
func (r Reply) Over() bool { return r.Lines-r.Bars > Budget }

// Hash is the short hash fleet names an instructions text by (ADR-102).
func Hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])[:12]
}

// Kind is user for a request the user typed, wake for one fleet sent.
func Kind(prompt string) string {
	if strings.HasPrefix(prompt, "[fleet") || strings.HasPrefix(prompt, "You are taking over as fleet admiral") {
		return "wake"
	}
	return "user"
}

var bullet = regexp.MustCompile(`^\s*([-*•]|\d+[.)])\s`)

// shape fills the reply's counts from its text.
func (r *Reply) shape(text string) {
	r.Words, r.Lines, r.Bullets, r.Bars = len(strings.Fields(text)), 0, 0, 0
	for l := range strings.Lines(text) {
		switch {
		case strings.TrimSpace(l) == "":
			continue
		case strings.ContainsAny(l, "▓░"):
			r.Bars++
		case bullet.MatchString(l):
			r.Bullets++
		}
		r.Lines++
	}
}

// rulesHash is the Hash of the admiral rules in a Copilot system prompt:
// from "# Fleet admiral" up to the MCP server's closing tag.
func rulesHash(system string) string {
	i := strings.Index(system, "# Fleet admiral")
	if i < 0 {
		return ""
	}
	block := system[i:]
	if j := strings.Index(block, "\n</fleet"); j >= 0 {
		block = block[:j]
	}
	return Hash(strings.TrimRight(block, "\n") + "\n")
}

// turn collects one reply while its events are read.
type turn struct {
	Reply
	text string
}

// collector turns a stream of events into replies.
type collector struct {
	session, model, instr string
	cur                   *turn
	out                   []Reply
}

func (c *collector) start(t time.Time, prompt string) {
	c.flush()
	c.cur = &turn{Reply: Reply{Session: c.session, T: t, Kind: Kind(prompt), Instr: c.instr}}
}

func (c *collector) assistant(t time.Time, model, text string, tools []string) {
	if c.cur == nil {
		return
	}
	if model != "" && !strings.HasPrefix(model, "<") {
		c.cur.Model = model
	}
	if strings.TrimSpace(text) != "" {
		c.cur.text = text
	}
	for _, n := range tools {
		if strings.HasSuffix(n, "fleet_spawn") && !c.cur.Spawned {
			c.cur.Spawned, c.cur.ToSpawn = true, max(t.Sub(c.cur.T), 0)
		}
	}
}

// flush keeps the open turn when the admiral wrote any text in it.
func (c *collector) flush() {
	if c.cur == nil || c.cur.text == "" {
		c.cur = nil
		return
	}
	r := c.cur.Reply
	if r.Model == "" {
		r.Model = c.model
	}
	r.shape(c.cur.text)
	c.out, c.cur = append(c.out, r), nil
}

// eachLine calls fn for every line of r that contains one of the needles.
// Lines can be megabytes (tool results), so the reader is not a Scanner.
func eachLine(r io.Reader, needles [][]byte, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := br.ReadBytes('\n')
		for _, n := range needles {
			if bytes.Contains(line, n) {
				fn(line)
				break
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read session log: %w", err)
		}
	}
}

var copilotNeedles = [][]byte{[]byte(`"session.start"`), []byte(`"system.message"`), []byte(`"user.message"`), []byte(`"assistant.message"`)}

// ReadCopilot reads the replies of a Copilot events.jsonl.
func ReadCopilot(r io.Reader, session string) ([]Reply, error) {
	c := &collector{session: session}
	err := eachLine(r, copilotNeedles, func(line []byte) {
		var e struct {
			Type      string    `json:"type"`
			Timestamp time.Time `json:"timestamp"`
			Data      struct {
				Content          string `json:"content"`
				SelectedModel    string `json:"selectedModel"`
				Model            string `json:"model"`
				AgentID          string `json:"agentId"`
				ParentToolCallID string `json:"parentToolCallId"`
				ToolRequests     []struct {
					Name string `json:"name"`
				} `json:"toolRequests"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &e) != nil || e.Data.AgentID != "" || e.Data.ParentToolCallID != "" {
			return
		}
		switch e.Type {
		case "session.start":
			c.model = e.Data.SelectedModel
		case "system.message":
			if c.instr == "" {
				c.instr = rulesHash(e.Data.Content)
			}
		case "user.message":
			c.start(e.Timestamp, e.Data.Content)
		case "assistant.message":
			names := make([]string, len(e.Data.ToolRequests))
			for i, t := range e.Data.ToolRequests {
				names[i] = t.Name
			}
			c.assistant(e.Timestamp, e.Data.Model, e.Data.Content, names)
		}
	})
	c.flush()
	return c.out, err
}

var claudeNeedles = [][]byte{[]byte(`"type":"user"`), []byte(`"type":"assistant"`)}

// ReadClaude reads the replies of a Claude Code transcript. Claude writes
// one line per content block, so a turn's last text is its last text
// block. Its system prompt is not in the transcript: Instr stays "".
func ReadClaude(r io.Reader, session string) ([]Reply, error) {
	c := &collector{session: session}
	err := eachLine(r, claudeNeedles, func(line []byte) {
		var e struct {
			Type        string    `json:"type"`
			Timestamp   time.Time `json:"timestamp"`
			IsSidechain bool      `json:"isSidechain"`
			IsMeta      bool      `json:"isMeta"`
			Message     struct {
				Model   string          `json:"model"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.IsSidechain {
			return
		}
		switch e.Type {
		case "user":
			prompt := sessions.UserText(e.Message.Content)
			if e.IsMeta || prompt == "" {
				return // a tool result, or a wrapped command or caveat
			}
			c.start(e.Timestamp, prompt)
		case "assistant":
			var blocks []struct{ Type, Text, Name string }
			if json.Unmarshal(e.Message.Content, &blocks) != nil {
				return
			}
			for _, b := range blocks {
				switch b.Type {
				case "text":
					c.assistant(e.Timestamp, e.Message.Model, b.Text, nil)
				case "tool_use":
					c.assistant(e.Timestamp, e.Message.Model, "", []string{b.Name})
				}
			}
		}
	})
	c.flush()
	return c.out, err
}
