package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sturlabragason/fleet/internal/logx"
)

// UseMode puts the session in mode before its first turn (ADR-76, ADR-228).
// When the agent's session result offered a "mode" config option, a value
// equal to mode, or for a mode starting with "#" the value ending in it
// (Copilot's ".../session-modes#autopilot"), is set with
// session/set_config_option; already current costs no call. A plain mode
// id the option doesn't list goes to session/set_mode as before. A "#"
// mode the agent doesn't offer is skipped: the profile's launch args
// (acp_mode_args) are the fallback, so an older agent still starts.
func (cl *Client) UseMode(ctx context.Context, id, mode string) error {
	if mode == "" {
		return nil
	}
	cl.mu.Lock()
	opts := cl.opts
	cl.mu.Unlock()
	cfgID, value, current, ok := modeChoice(opts, mode)
	switch {
	case ok && value == current:
		return nil
	case ok:
		if err := cl.c.call(ctx, MethodSessionSetConfig, SetConfigParams{SessionID: id, ConfigID: cfgID, Value: value}, nil); err != nil {
			return fmt.Errorf("set %s to %s: %w", cfgID, value, err)
		}
		return nil
	case strings.HasPrefix(mode, "#"):
		logx.For("acp").Info("acp: agent offers no such mode; launch args only", "mode", mode)
		return nil
	}
	return cl.SetMode(ctx, id, mode)
}

// modeChoice finds mode among the values of the "mode" select config option.
func modeChoice(opts []ConfigOption, mode string) (cfgID, value, current string, ok bool) {
	for _, o := range opts {
		if o.Category != "mode" && o.ID != "mode" {
			continue
		}
		var cs []ConfigChoice
		_ = json.Unmarshal(o.Options, &cs) // grouped options: none listed
		cur, _ := o.CurrentValue.(string)
		for _, c := range cs {
			if c.Value == mode || (strings.HasPrefix(mode, "#") && strings.HasSuffix(c.Value, mode)) {
				return o.ID, c.Value, cur, true
			}
		}
	}
	return "", "", "", false
}
