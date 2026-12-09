package tools

import (
	"maps"
	"strings"
)

// ModelArg is the model a launch argv selects: the value of the last
// --model (or --model=X) across the arg lists, in launch order, so a later
// list (the user's extra_args) wins. "" = none set, the tool's own default.
func ModelArg(lists ...[]string) string {
	m := ""
	for _, args := range lists {
		for i, a := range args {
			if v, ok := strings.CutPrefix(a, "--model="); ok {
				m = v
			} else if a == "--model" && i+1 < len(args) {
				m = args[i+1]
			}
		}
	}
	return m
}

// HasModelFlag reports whether the profile's tool takes a model on its
// command line (model_args), so fleet can pin one (ADR-100) or a spawn can
// name one (ADR-112).
func (p Profile) HasModelFlag() bool { return p.Can(CapModelSelect) }

// modelFlag is the flag model_args selects a model with ("--model").
func (p Profile) modelFlag() string {
	if len(p.ModelArgs) == 0 {
		return ""
	}
	return p.ModelArgs[0]
}

// StripModel returns args without the profile's model flag and its value
// (both "--model X" and "--model=X"), so a model fleet picks is the only one.
func (p Profile) StripModel(args []string) []string { return stripFlag(args, p.modelFlag()) }

// stripFlag returns args without flag and its value ("--f X" and "--f=X").
func stripFlag(args []string, flag string) []string {
	if flag == "" || !strings.HasPrefix(flag, "-") {
		return args
	}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == flag:
			i++ // and its value
		case strings.HasPrefix(args[i], flag+"="):
		default:
			out = append(out, args[i])
		}
	}
	return out
}

// CanonicalModel is m under the id the tool's ACP session offers: its
// model_aliases entry, else m (ADR-318).
func (p Profile) CanonicalModel(m string) string {
	if c, ok := p.ModelAliases[m]; ok {
		return c
	}
	return m
}

// WithModel returns the profile set to launch model m (ADR-100): its own
// model flag dropped from args and model_args appended with {model} = m,
// the flags model_drop_args lists for m dropped from args and context_args
// (ADR-318), and under an ACP adapter the acp_model_env variable set to m.
// "" or a profile with no model flag returns p unchanged.
func (p Profile) WithModel(m string) Profile {
	if m == "" || !p.HasModelFlag() {
		return p
	}
	p = p.dropArgs(p.ModelDropArgs[m])
	args := p.StripModel(p.Args)
	for _, a := range p.ModelArgs {
		args = append(args, strings.ReplaceAll(a, "{model}", m))
	}
	p.Args = args
	if p.ACPModelEnv != "" {
		env := make(map[string]string, len(p.ACPEnvVars)+1)
		maps.Copy(env, p.ACPEnvVars)
		env[p.ACPModelEnv] = m
		p.ACPEnvVars = env
	}
	return p
}

// dropArgs returns p without each flag, and its value, in args and every
// context_args entry. The map is copied: profiles share it.
func (p Profile) dropArgs(flags []string) Profile {
	if len(flags) == 0 {
		return p
	}
	ctx := make(map[string][]string, len(p.ContextArgs))
	for k, as := range p.ContextArgs {
		for _, f := range flags {
			as = stripFlag(as, f)
		}
		ctx[k] = as
	}
	for _, f := range flags {
		p.Args = stripFlag(p.Args, f)
	}
	p.ContextArgs = ctx
	return p
}
