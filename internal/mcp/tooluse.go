package mcp

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/tooluse"
)

// recordUse puts one tool call in the tool-use ledger (ADR-260). A call to
// a tool that does not exist is left out; a failed write is only logged.
func (s *Server) recordUse(tool string, raw json.RawMessage, err error) {
	if s.F == nil || errors.Is(err, errUnknownTool) {
		return
	}
	c := tooluse.New(time.Now(), tool, raw, s.Agent, err != nil)
	if werr := tooluse.Record(s.F.Home, c); werr != nil {
		logx.For("mcp").Warn("tool use ledger", "err", werr)
	}
}
