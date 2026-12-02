package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/acpreg"
	"github.com/sturlabragason/fleet/internal/tools"
)

func TestProfilesRegistryAdd(t *testing.T) {
	r := &acpreg.Registry{Agents: []acpreg.Agent{
		{ID: "codex-acp", Name: "Codex", Version: "1", Distribution: acpreg.Distribution{NPX: &acpreg.Package{Package: "codex-acp@1"}}},
		{ID: "claude-acp", Name: "Claude", Version: "1", Distribution: acpreg.Distribution{NPX: &acpreg.Package{Package: "claude-acp@1"}}},
		{ID: "cursor", Name: "Cursor", Version: "1", Distribution: acpreg.Distribution{Binary: map[string]acpreg.Binary{
			"linux-x86_64": {Archive: "https://example.invalid/c.tgz", Cmd: "./dist/cursor-agent", Args: []string{"acp"}},
		}}},
	}}
	tests := []struct {
		args    []string
		name    string // profile written; "" = refused
		wantOut string
	}{
		{[]string{"codex-acp"}, "codex", "via npx"},
		{[]string{"claude-acp"}, "claude-acp", "via npx"}, // claude is built in
		{[]string{"cursor"}, "cursor", "cursor-agent is not on PATH: unpack"},
		{[]string{"cursor"}, "", ""}, // now taken
		{[]string{"--as", "cur2", "cursor"}, "cur2", "via binary"},
		{[]string{"nope"}, "", ""},
		{[]string{"--as", "a#b", "cursor"}, "", ""},
	}
	home := t.TempDir()
	for _, tc := range tests {
		ps, err := tools.Load(home)
		if err != nil {
			t.Fatal(err)
		}
		c := registryCmd{home: home, profiles: ps, platform: "linux-x86_64", look: func(s string) bool { return s == "npx" }}
		var out bytes.Buffer
		err = c.add(&out, r, tc.args)
		if (err == nil) != (tc.name != "") {
			t.Fatalf("%v: err = %v", tc.args, err)
		}
		if tc.name == "" {
			continue
		}
		if !strings.Contains(out.String(), tc.wantOut) {
			t.Errorf("%v: output %q lacks %q", tc.args, out.String(), tc.wantOut)
		}
		ps, err = tools.Load(home)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := ps[tc.name]
		if !ok || !p.HasACP() || p.DefaultDriver() != "acp" || !p.Can(tools.CapMCP) || p.Can(tools.CapSubagents) || p.Install == "" {
			t.Errorf("%v: profile %s = %+v", tc.args, tc.name, p)
		}
	}
	b, _ := os.ReadFile(tools.Path(home))
	if n := strings.Count(string(b), "from the ACP registry"); n != 4 {
		t.Errorf("tools.toml has %d registry blocks, want 4:\n%s", n, b)
	}
}
