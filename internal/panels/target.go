package panels

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Target kinds a panel row may carry (ADR-287): what activating the row does.
const (
	TargetAgent   = "agent"   // show and focus the agent's pane, waking it when parked
	TargetSession = "session" // adopt the session
	TargetURL     = "url"     // open the URL in the browser, unless presenting
	TargetPage    = "page"    // open the artifact page
)

// MaxTarget is the most bytes one target takes.
const MaxTarget = 500

// Target is a parsed action target, "kind:value".
type Target struct{ Kind, Value string }

func (t Target) String() string { return t.Kind + ":" + t.Value }

var (
	sessionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	pageRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

// ParseTarget parses s, one of agent:<name>, session:<id>, url:<http(s) URL>
// or page:<artifact name>.
func ParseTarget(s string) (Target, error) {
	if len(s) > MaxTarget {
		return Target{}, fmt.Errorf("target is %d bytes, over %d", len(s), MaxTarget)
	}
	kind, v, ok := strings.Cut(s, ":")
	if !ok || v == "" {
		return Target{}, fmt.Errorf("target %q is not kind:value (agent:, session:, url: or page:)", s)
	}
	t := Target{Kind: kind, Value: v}
	switch kind {
	case TargetAgent:
		if !ownerRE.MatchString(v) {
			return t, fmt.Errorf("target %q: bad agent name", s)
		}
	case TargetSession:
		if !sessionRE.MatchString(v) {
			return t, fmt.Errorf("target %q: bad session id", s)
		}
	case TargetPage:
		if !pageRE.MatchString(v) {
			return t, fmt.Errorf("target %q: bad page name", s)
		}
	case TargetURL:
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return t, fmt.Errorf("target %q: not an http(s) URL", s)
		}
	default:
		return t, fmt.Errorf("target %q: kind must be agent, session, url or page", s)
	}
	return t, nil
}

// validTargets checks the targets of p: Targets no longer than Items, each
// one empty or parsing.
func validTargets(p Panel) error {
	if len(p.Targets) > len(p.Items) {
		return errors.New("more targets than items")
	}
	for _, s := range append([]string{p.Target}, p.Targets...) {
		if s == "" {
			continue
		}
		if _, err := ParseTarget(s); err != nil {
			return err
		}
	}
	return nil
}
