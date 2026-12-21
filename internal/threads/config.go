package threads

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/prefs"
)

// defaults are the [ext.threads] values a zero Config field takes.
var defaults = Config{
	QuietAfter: 48 * time.Hour,
	PauseAfter: 24 * time.Hour,
	ParkAfter:  7 * 24 * time.Hour,
	Cards:      3,
	Compost:    720 * time.Hour,
	Promote:    3,
	Days:       14,
	Header:     true,
}

func (c Config) withDefaults() Config {
	if c.PauseAfter <= 0 {
		c.PauseAfter = defaults.PauseAfter
	}
	if c.ParkAfter <= 0 {
		c.ParkAfter = defaults.ParkAfter
	}
	if c.QuietAfter <= 0 {
		c.QuietAfter = defaults.QuietAfter
	}
	if c.Cards <= 0 {
		c.Cards = defaults.Cards
	}
	if c.Compost <= 0 {
		c.Compost = defaults.Compost
	}
	if c.Promote <= 0 {
		c.Promote = defaults.Promote
	}
	if c.Days <= 0 {
		c.Days = defaults.Days
	}
	return c
}

// load reads [ext.threads] from the user's config.
func load() Config {
	p, _ := prefs.Load()
	c := parseConfig(p.Ext("threads").Values)
	c.CtxDefault = p.Integration("task").Value("context")
	for name, dirs := range p.Integration("task.contexts").Values {
		for d := range strings.SplitSeq(dirs, ",") {
			if d = expand(strings.TrimSpace(d)); d != "" {
				if c.Contexts == nil {
					c.Contexts = map[string][]string{}
				}
				c.Contexts[name] = append(c.Contexts[name], filepath.Clean(d))
			}
		}
	}
	return c
}

func expand(d string) string {
	if rest, ok := strings.CutPrefix(d, "~/"); ok {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, rest)
		}
	}
	return d
}

// CtxFor is the context of dir: the one with the longest dir that holds
// it, else CtxDefault. A worktree <repo>.wt/<name> counts as in <repo>.
func (c Config) CtxFor(dir string) string {
	if dir == "" {
		return c.CtxDefault
	}
	dir = filepath.Clean(expand(dir))
	repo := dir
	if i := strings.Index(dir, ".wt"+string(filepath.Separator)); i > 0 {
		repo = dir[:i]
	}
	best, n := c.CtxDefault, -1
	for name, dirs := range c.Contexts {
		for _, d := range dirs {
			in := func(p string) bool { return p == d || strings.HasPrefix(p, d+string(filepath.Separator)) }
			if (in(dir) || in(repo)) && (len(d) > n || len(d) == n && name < best) {
				best, n = name, len(d)
			}
		}
	}
	return best
}

// parseConfig reads [ext.threads] keys; a value that does not parse keeps
// the default. idle_return and hyperfocus take "0" for off. Unknown keys,
// such as the retired wip, are ignored.
func parseConfig(v map[string]string) Config {
	c := defaults
	num := func(k string, dst *int) {
		if n, err := strconv.Atoi(strings.TrimSpace(v[k])); err == nil && n > 0 {
			*dst = n
		}
	}
	dur := func(k string, dst *time.Duration, zeroOK bool) {
		s := strings.TrimSpace(v[k])
		if s == "" {
			return
		}
		if s == "0" && zeroOK {
			*dst = 0
			return
		}
		if d, err := time.ParseDuration(s); err == nil && (d > 0 || zeroOK && d == 0) {
			*dst = d
		}
	}
	flag := func(k string, dst *bool) {
		if b, err := strconv.ParseBool(strings.TrimSpace(v[k])); err == nil {
			*dst = b
		}
	}
	num("cards", &c.Cards)
	num("promote", &c.Promote)
	num("days", &c.Days)
	dur("quiet_after", &c.QuietAfter, false)
	dur("compost", &c.Compost, false)
	dur("pause_after", &c.PauseAfter, false)
	dur("park_after", &c.ParkAfter, false)
	dur("idle_return", &c.IdleReturn, true)
	dur("hyperfocus", &c.Hyperfocus, true)
	flag("timew", &c.Timew)
	flag("header", &c.Header)
	flag("page", &c.Page)
	return c
}
