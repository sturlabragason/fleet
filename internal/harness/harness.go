// Package harness finds the agent CLIs fleet's profiles run, how each was
// installed, and updates them the same way (ADR-236).
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Tool is one agent CLI and how to update it. Update is empty when fleet
// cannot tell how the tool was installed.
type Tool struct {
	Name     string   `json:"name"`
	Path     string   `json:"path"`
	Method   string   `json:"method"`
	Update   []string `json:"update,omitempty"`
	Rollback string   `json:"rollback,omitempty"` // {version} is the version before
}

// selfUpdaters are tools with their own updater, used when the tool was not
// installed by npm or uv. claude update keeps the user's release channel.
var selfUpdaters = map[string]Tool{
	"claude":  {Method: "self", Update: []string{"claude", "update"}, Rollback: "claude install {version}"},
	"copilot": {Method: "self", Update: []string{"copilot", "update"}},
	"agy":     {Method: "self", Update: []string{"agy", "update"}},
	"cass":    {Method: "self", Update: []string{"cass", "upgrade", "--yes"}},
}

// Detect reads how name, found at the resolved path, was installed: an npm
// global package, a uv tool, or a tool with its own updater.
func Detect(name, path string) Tool {
	t := Tool{Name: name, Path: path, Method: "unknown"}
	parts := strings.Split(filepath.ToSlash(path), "/")
	for i, p := range parts {
		if p == "node_modules" && i+1 < len(parts) {
			pkg := parts[i+1]
			if strings.HasPrefix(pkg, "@") && i+2 < len(parts) {
				pkg += "/" + parts[i+2]
			}
			t.Method, t.Update, t.Rollback = "npm", []string{"npm", "install", "-g", pkg + "@latest"}, "npm install -g "+pkg+"@{version}"
			return t
		}
		if p == "tools" && i > 0 && parts[i-1] == "uv" && i+1 < len(parts) {
			pkg := parts[i+1]
			t.Method, t.Update, t.Rollback = "uv", []string{"uv", "tool", "upgrade", pkg}, "uv tool install --force "+pkg+"=={version}"
			return t
		}
	}
	if s, ok := selfUpdaters[name]; ok {
		s.Name, s.Path = name, path
		return s
	}
	return t
}

// Find looks name up on PATH and detects its install. ok is false when it
// is not installed.
func Find(name string) (Tool, bool) {
	p, err := exec.LookPath(name)
	if err != nil {
		return Tool{}, false
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return Detect(name, p), true
}

var versionRE = regexp.MustCompile(`\d+(\.\d+)+`)

// ParseVersion is the first dotted number in a --version output.
func ParseVersion(out string) string { return versionRE.FindString(out) }

// Version runs name --version.
func Version(ctx context.Context, name string) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, name, "--version").CombinedOutput()
	return ParseVersion(string(out))
}

// Outcomes of one tool's update.
const (
	Updated = "updated"
	Current = "current"
	Skipped = "skipped"
	Failed  = "failed"
)

// Result is one tool's line in logs/harness.jsonl.
type Result struct {
	At       time.Time `json:"at"`
	Tool     string    `json:"tool"`
	Method   string    `json:"method"`
	Before   string    `json:"before,omitempty"`
	After    string    `json:"after,omitempty"`
	Outcome  string    `json:"outcome"`
	Reason   string    `json:"reason,omitempty"`
	Rollback string    `json:"rollback,omitempty"`
}

// Run updates t unless busy names why it must wait, and reads its version
// before and after.
func Run(ctx context.Context, t Tool, busy string, now time.Time) Result {
	r := Result{At: now, Tool: t.Name, Method: t.Method, Before: Version(ctx, t.Name)}
	switch {
	case busy != "":
		r.Outcome, r.Reason = Skipped, busy
		return r
	case len(t.Update) == 0:
		r.Outcome, r.Reason = Skipped, "install method unknown ("+t.Path+"); update it by hand"
		return r
	}
	uctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(uctx, t.Update[0], t.Update[1:]...)
	cmd.WaitDelay = 10 * time.Second // a child holding the pipe must not outlive the timeout
	out, err := cmd.CombinedOutput()
	r.After = Version(ctx, t.Name)
	if err != nil {
		r.Outcome, r.Reason = Failed, fmt.Sprintf("%s: %v: %s", strings.Join(t.Update, " "), err, lastLine(string(out)))
		return r
	}
	r.Outcome = Current
	if r.After != r.Before {
		r.Outcome = Updated
		if t.Rollback != "" && r.Before != "" {
			r.Rollback = strings.ReplaceAll(t.Rollback, "{version}", r.Before)
		}
	}
	return r
}

func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

// LogName is the update log under the fleet home.
const LogName = "logs/harness.jsonl"

// Append writes rs to the update log, one line each.
func Append(home string, rs []Result) error {
	p := filepath.Join(home, LogName)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("harness log dir: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open harness log: %w", err)
	}
	enc := json.NewEncoder(f)
	for _, r := range rs {
		if err := enc.Encode(r); err != nil {
			_ = f.Close()
			return fmt.Errorf("append harness log: %w", err)
		}
	}
	return f.Close()
}

// Summary is the admiral's note for a run: the tools that changed, with
// their rollback, and the ones that failed. "" when nothing needs saying.
func Summary(rs []Result) string {
	var lines []string
	for _, r := range rs {
		switch r.Outcome {
		case Updated:
			l := fmt.Sprintf("%s %s → %s", r.Tool, r.Before, r.After)
			if r.Rollback != "" {
				l += " (roll back: `" + r.Rollback + "`)"
			}
			lines = append(lines, l)
		case Failed:
			lines = append(lines, fmt.Sprintf("%s update failed: %s", r.Tool, r.Reason))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "Agent CLI updates (fleet harness update, ADR-236): " + strings.Join(lines, "; ") + ". Running agents keep their old version until restarted."
}
