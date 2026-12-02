package main

import (
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/tooluse"
)

// playbookCmds are the commands the worker playbook tells agents to run.
var playbookCmds = map[string]bool{"touching": true, "merge": true, "design": true, "adr": true, "report": true}

// noteAgentUse puts a fleet command an agent ran from its shell into the
// tool-use ledger (ADR-260) as tool "cli", action the command, when it is a
// tip feature (trix, deck, recall, ...) or a playbook command. MCP calls are
// in the ledger already, and the tips count only the user's own commands,
// so without this nobody can tell whether agents run `fleet trix`.
func noteAgentUse(home string, args []string, now time.Time) {
	owner := os.Getenv(sysx.OwnerEnv)
	if owner == "" || len(args) == 0 {
		return
	}
	cmd := commandName(args[0])
	if !playbookCmds[cmd] && !tipFeature(cmd) {
		return
	}
	name, _, _ := strings.Cut(owner, "@")
	if err := tooluse.Record(home, tooluse.Call{Time: now, Tool: "cli", Action: cmd, Agent: name}); err != nil {
		logx.For("tooluse").Warn("record cli use", "cmd", cmd, "err", err)
	}
}

func tipFeature(cmd string) bool {
	for _, t := range tips.Catalogue {
		if t.Feature == cmd {
			return true
		}
	}
	return false
}
