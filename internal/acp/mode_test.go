package acp

import (
	"fmt"
	"testing"
)

// ADR-228: a mode the agent's "mode" config option lists is set with
// session/set_config_option ("#x" matching the value's suffix, as Copilot
// names its modes by URI); a plain id it doesn't list goes to set_mode; a
// "#x" it doesn't offer is skipped.
func TestUseMode(t *testing.T) {
	const uri = "https://agentclientprotocol.com/protocol/session-modes#"
	copilot := `{"sessionId":"s1","configOptions":[{"id":"mode","category":"mode","type":"select","currentValue":"` + uri + `agent","options":[{"value":"` + uri + `agent"},{"value":"` + uri + `plan"},{"value":"` + uri + `autopilot"}]}]}`
	claude := `{"sessionId":"s1","configOptions":[{"id":"mode","category":"mode","type":"select","currentValue":"default","options":[{"value":"default"},{"value":"bypassPermissions"}]}]}`
	cases := []struct {
		name, result, mode, wantMethod, wantParams string
		refuse                                     bool
	}{
		{"copilot autopilot", copilot, "#autopilot", MethodSessionSetConfig, `{"sessionId":"s1","configId":"mode","value":"` + uri + `autopilot"}`, false},
		{"already current", copilot, "#agent", "", "", false},
		{"refused", copilot, "#plan", MethodSessionSetConfig, `{"sessionId":"s1","configId":"mode","value":"` + uri + `plan"}`, true},
		{"suffix not offered", `{"sessionId":"s1"}`, "#autopilot", "", "", false},
		{"suffix needs the #", copilot, "autopilot", MethodSessionSetMode, `{"sessionId":"s1","modeId":"autopilot"}`, false},
		{"claude by option", claude, "bypassPermissions", MethodSessionSetConfig, `{"sessionId":"s1","configId":"mode","value":"bypassPermissions"}`, false},
		{"plain id not listed", `{"sessionId":"s1"}`, "auto-approve", MethodSessionSetMode, `{"sessionId":"s1","modeId":"auto-approve"}`, false},
		{"none", copilot, "", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cl, p := newPair(t, &recHandler{})
			idc := make(chan error, 1)
			go func() { _, err := cl.NewSession(t.Context(), "/", nil); idc <- err }()
			m := p.recv()
			p.reply(m.ID, c.result)
			if err := <-idc; err != nil {
				t.Fatalf("session/new: %v", err)
			}
			errc := make(chan error, 1)
			go func() { errc <- cl.UseMode(t.Context(), "s1", c.mode) }()
			if c.wantMethod != "" {
				m := p.recv()
				if m.Method != c.wantMethod || string(m.Params) != c.wantParams {
					t.Fatalf("got %s %s", m.Method, m.Params)
				}
				if c.refuse {
					p.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"no"}}`+"\n", m.ID))
				} else {
					p.reply(m.ID, `{}`)
				}
			}
			if err := <-errc; (err != nil) != c.refuse {
				t.Fatalf("UseMode = %v, refuse %v", err, c.refuse)
			}
		})
	}
}
