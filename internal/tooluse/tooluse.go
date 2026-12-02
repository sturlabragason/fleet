// Package tooluse is the ledger of fleet's own MCP tool calls (ADR-260),
// plus the fleet commands agents run from a shell (tool "cli"):
// one line per call with the tool, its action and the names of the
// arguments set, never their values. `fleet stats --tools` counts it, so a
// weekly review can see whether the admiral and the agents use fleet's
// features, and fleet.log's rotation no longer loses the record.
package tooluse

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// File is the ledger's name in the fleet home; File+".1" is the one before.
const File = "tooluse.jsonl"

// maxSize is when the ledger rotates: weeks of a busy fleet.
const maxSize = 8 << 20

// Call is one tool call. Agent is "" for an admiral's call.
type Call struct {
	Time   time.Time `json:"t"`
	Tool   string    `json:"tool"`
	Action string    `json:"action,omitempty"`
	Args   []string  `json:"args,omitempty"`
	Agent  string    `json:"agent,omitempty"`
	Err    bool      `json:"err,omitempty"`
}

// Name is the tool, with its action when it has one: fleet_thread.pause.
func (c Call) Name() string {
	if c.Action == "" {
		return c.Tool
	}
	return c.Tool + "." + c.Action
}

// New is the call of tool with raw JSON arguments: its action and the
// sorted names of the arguments set (not null, "", false or 0).
func New(now time.Time, tool string, raw json.RawMessage, agent string, failed bool) Call {
	c := Call{Time: now, Tool: tool, Agent: agent, Err: failed}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return c
	}
	for k, v := range m {
		if v == nil || v == "" || v == false || v == 0.0 {
			continue
		}
		if s, ok := v.(string); ok && k == "action" {
			c.Action = s
		}
		c.Args = append(c.Args, k)
	}
	slices.Sort(c.Args)
	return c
}

// Record appends c to the ledger in home: one short O_APPEND write, so the
// lines of concurrent fleet mcp processes do not interleave.
func Record(home string, c Call) error {
	p := filepath.Join(home, File)
	if st, err := os.Stat(p); err == nil && st.Size() > maxSize {
		_ = os.Rename(p, p+".1") // losing this race to another process only rotates once
	}
	b, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("tool use line: %w", err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", File, err)
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

// Read is the calls in home since from, oldest first.
func Read(home string, from time.Time) ([]Call, error) {
	var out []Call
	for _, name := range []string{File + ".1", File} {
		f, err := os.Open(filepath.Join(home, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", name, err)
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var c Call
			if json.Unmarshal(sc.Bytes(), &c) == nil && !c.Time.Before(from) {
				out = append(out, c)
			}
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
	}
	return out, nil
}

// Keys group calls for `fleet stats --tools --by`.
var Keys = map[string]func(Call) string{
	"tool": Call.Name,
	"who": func(c Call) string {
		if c.Agent == "" {
			return "admiral " + c.Name()
		}
		return "agent " + c.Name()
	},
	"week": func(c Call) string {
		y, w := c.Time.ISOWeek()
		return fmt.Sprintf("%d-W%02d %s", y, w, c.Name())
	},
}
