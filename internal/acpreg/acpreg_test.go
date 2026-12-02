package acpreg

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/conf"
)

func serve(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile("testdata/registry.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/registry.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestFetchAndProfile(t *testing.T) {
	url := serve(t)
	r, err := Fetch(t.Context(), url+"/registry.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Agents) != 6 {
		t.Fatalf("agents = %d, want 6", len(r.Agents))
	}
	tests := []struct {
		id, platform string
		ok           bool
		argv, cmd    string
		env          string
	}{
		{"cursor", "linux-x86_64", true, "cursor-agent acp", "cursor-agent", ""},
		{"kiro", "darwin-aarch64", true, "kiro-cli acp", "kiro-cli", ""},
		{"cursor", "windows-x86_64", false, "", "", ""},
		{"codex-acp", "windows-x86_64", true, "npx -y @agentclientprotocol/codex-acp@2.12.1", "npx", ""},
		{"claude-acp", "linux-x86_64", true, "npx -y @agentclientprotocol/claude-agent-acp@0.114.0", "npx", ""},
		{"fast-agent", "linux-x86_64", true, "uvx fast-agent-acp==0.10.66 -x", "uvx", "codexplan"},
	}
	for _, tc := range tests {
		t.Run(tc.id+"/"+tc.platform, func(t *testing.T) {
			a := r.Find(tc.id)
			if a == nil {
				t.Fatalf("no agent %s", tc.id)
			}
			l, ok := a.Launch(tc.platform)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				return
			}
			doc, err := conf.Parse(a.Profile("x", l))
			if err != nil {
				t.Fatalf("profile does not parse: %v", err)
			}
			sec := doc["x"]
			if got := strings.Join(sec["acp_command"].([]string), " "); got != tc.argv {
				t.Errorf("acp_command = %q, want %q", got, tc.argv)
			}
			if conf.Str(sec, "command") != tc.cmd || conf.Str(sec, "driver") != "acp" || conf.Str(sec, "install") == "" {
				t.Errorf("section = %v", sec)
			}
			if got := conf.Map(sec, "acp_env")["FAST_AGENT_MODEL"]; got != tc.env {
				t.Errorf("acp_env FAST_AGENT_MODEL = %q, want %q", got, tc.env)
			}
		})
	}
}

func TestFetchErrors(t *testing.T) {
	url := serve(t)
	if _, err := Fetch(t.Context(), url+"/missing.json"); err == nil {
		t.Error("404: no error")
	}
}

func TestPlatform(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"linux", "amd64"}: "linux-x86_64", {"darwin", "arm64"}: "darwin-aarch64", {"linux", "riscv64"}: "linux-riscv64",
	} {
		if got := Platform(in[0], in[1]); got != want {
			t.Errorf("Platform(%v) = %q, want %q", in, got, want)
		}
	}
}
