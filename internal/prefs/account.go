package prefs

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/conf"
)

// Account is one [account.<name>] section: the capacity fleet may use on
// one tool account, so the rest stays free for the user's own sessions
// (ADR-218).
type Account struct {
	// MaxAgents caps the fleet agents open at once on the account
	// (queued and parked ones don't count); 0 = no cap.
	MaxAgents int
	// Reserve is the percent of the 5-hour window kept free; checked
	// against the UsageBar reading. 0 = none.
	Reserve float64
	// UsageBar is the ai-usagebar entry that measures the account, e.g.
	// "anthropic@work". Empty = no reading, Reserve can't apply.
	UsageBar string
	// Profiles names the tool profiles on this account when their config
	// dir doesn't say it.
	Profiles []string
	// Contexts are the task contexts ([integrations.task.contexts]) whose
	// dirs may run on this account; empty = any. A launch in another
	// context's dir is refused (ADR-354).
	Contexts []string
}

// Accounts is the [account.<name>] sections by name; nil when there are none.
func (p *Prefs) Accounts() map[string]Account {
	if p == nil {
		return nil
	}
	return p.accounts
}

func applyAccount(sec map[string]conf.Value, path, name string) (Account, error) {
	a := Account{UsageBar: strings.TrimSpace(conf.Str(sec, "usagebar")), Profiles: conf.List(sec, "profiles"), Contexts: conf.List(sec, "contexts")}
	if v := strings.TrimSpace(conf.Str(sec, "max_agents")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return a, fmt.Errorf("%s: [account.%s] max_agents %q: want a whole number >= 0", path, name, v)
		}
		a.MaxAgents = n
	}
	if v := strings.TrimSpace(strings.TrimSuffix(conf.Str(sec, "reserve"), "%")); v != "" {
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || n < 0 || n >= 100 {
			return a, fmt.Errorf("%s: [account.%s] reserve %q: want a percent from 0 to 99", path, name, v)
		}
		a.Reserve = n
	}
	return a, nil
}
