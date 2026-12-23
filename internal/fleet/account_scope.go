package fleet

import (
	"fmt"
	"slices"
	"strings"

	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/threads"
)

// checkAccountScope refuses a launch of profile in dir when the profile's
// account lists [account.<name>] contexts and dir's task context is not one
// of them (ADR-354). It reads only config, so no prompt, route or handoff
// can lift it.
func (f *Fleet) checkAccountScope(profile, dir string) error {
	cfg := f.livePrefs().Accounts()
	acct := capacity.Of(profile, f.Profiles[profile], cfg)
	allowed := cfg[acct].Contexts
	if len(allowed) == 0 {
		return nil
	}
	ctx := threads.Load().CtxFor(dir)
	if slices.Contains(allowed, ctx) {
		return nil
	}
	hint := ""
	if p := f.livePrefs().ContextProfile(ctx); p != "" && p != profile {
		hint = fmt.Sprintf("; use profile %s ([defaults] context_profiles)", p)
	}
	return fmt.Errorf("profile %s: account %s takes only %s; %s is in context %s%s",
		profile, acct, strings.Join(allowed, ", "), dir, ctx, hint)
}
