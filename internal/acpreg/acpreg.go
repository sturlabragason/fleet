// Package acpreg reads the public ACP agent registry and turns one of its
// agents into a tools.toml profile block (ADR-255). Fleet never installs
// the agent: a profile whose command is missing carries an install hint
// that fleet doctor shows (ADR-126).
package acpreg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
)

// URL is the registry's latest index.
const URL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"

// fetchTimeout bounds one registry fetch.
const fetchTimeout = 20 * time.Second

// maxBody caps the registry body; the index is under 100 KB.
const maxBody = 4 << 20

// Registry is the index: its agents, in registry order.
type Registry struct {
	Version string  `json:"version"`
	Agents  []Agent `json:"agents"`
}

// Agent is one registry entry; fleet reads only what a profile needs.
type Agent struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Description  string       `json:"description"`
	Distribution Distribution `json:"distribution"`
}

// Distribution is how the agent is run: a package runner or a binary per
// platform ("linux-x86_64", "darwin-aarch64", ...).
type Distribution struct {
	NPX    *Package          `json:"npx"`
	UVX    *Package          `json:"uvx"`
	Binary map[string]Binary `json:"binary"`
}

// Package is an npm or PyPI package run by npx or uvx.
type Package struct {
	Package string            `json:"package"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// Binary is one platform's archive and the command inside it.
type Binary struct {
	Archive string            `json:"archive"`
	Cmd     string            `json:"cmd"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// Fetch reads the registry at url.
func Fetch(ctx context.Context, url string) (*Registry, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("acp registry: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("acp registry: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("acp registry %s: %s", url, resp.Status)
	}
	var r Registry
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&r); err != nil {
		return nil, fmt.Errorf("acp registry %s: %w", url, err)
	}
	return &r, nil
}

// Find is the agent with id, or nil.
func (r *Registry) Find(id string) *Agent {
	for i := range r.Agents {
		if r.Agents[i].ID == id {
			return &r.Agents[i]
		}
	}
	return nil
}

// Platform is the registry's key for goos/goarch ("linux-x86_64").
func Platform(goos, goarch string) string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	if arch == "" {
		arch = goarch
	}
	return goos + "-" + arch
}

// Launch is how fleet starts the agent's ACP server.
type Launch struct {
	Argv    []string          // acp_command
	Env     map[string]string // acp_env
	Command string            // the program that must be on PATH
	Install string            // how to get Command when it is missing
	Via     string            // npx, uvx or binary
}

// Launch picks how to run the agent on platform: npx, then uvx, which
// fetch the package themselves, then the platform's binary, which the user
// installs. ok is false when the agent has nothing for this platform.
func (a *Agent) Launch(platform string) (Launch, bool) {
	d := a.Distribution
	switch {
	case d.NPX != nil && d.NPX.Package != "":
		return Launch{
			Argv: append([]string{"npx", "-y", d.NPX.Package}, d.NPX.Args...), Env: d.NPX.Env,
			Command: "npx", Install: "install Node.js, which provides npx; npx fetches " + d.NPX.Package + " itself", Via: "npx",
		}, true
	case d.UVX != nil && d.UVX.Package != "":
		return Launch{
			Argv: append([]string{"uvx", d.UVX.Package}, d.UVX.Args...), Env: d.UVX.Env,
			Command: "uvx", Install: "install uv, which provides uvx; uvx fetches " + d.UVX.Package + " itself", Via: "uvx",
		}, true
	}
	b, ok := d.Binary[platform]
	if !ok || b.Cmd == "" {
		return Launch{}, false
	}
	cmd := path.Base(strings.ReplaceAll(b.Cmd, `\`, "/"))
	return Launch{
		Argv: append([]string{cmd}, b.Args...), Env: b.Env, Command: cmd,
		Install: "unpack " + b.Archive + " and put " + cmd + " on PATH", Via: "binary",
	}, true
}

// Profile is the tools.toml block for the agent under name: the ACP
// server as acp_command, run under the acp driver, with fleet's MCP tools
// in the session (every ACP agent takes stdio MCP servers) and no listed
// capabilities beyond what those keys carry (ADR-254).
func (a *Agent) Profile(name string, l Launch) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s from the ACP registry (fleet profiles registry add %s)\n", oneLine(a.Name+" "+a.Version), oneLine(a.ID))
	fmt.Fprintf(&b, "[%s]\n", name)
	fmt.Fprintf(&b, "command = %s\n", quote(l.Command))
	fmt.Fprintf(&b, "acp_command = %s\n", list(l.Argv))
	if len(l.Env) > 0 {
		fmt.Fprintf(&b, "acp_env = %s\n", table(l.Env))
	}
	b.WriteString("acp_mcp = \"session\"\n")
	b.WriteString("driver = \"acp\"\n")
	b.WriteString("capabilities = []\n")
	fmt.Fprintf(&b, "install = %s\n", quote(l.Install))
	return b.String()
}

// oneLine keeps registry text on its comment line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// quote is a basic TOML string as internal/conf reads it.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(s) + `"`
}

func list(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = quote(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func table(m map[string]string) string {
	var kv []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		kv = append(kv, k+" = "+quote(m[k]))
	}
	return "{ " + strings.Join(kv, ", ") + " }"
}
