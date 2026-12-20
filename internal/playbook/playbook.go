// Package playbook holds the fleet worker playbook: the standard process rules
// prepended to an agent's first prompt at spawn (DESIGN §4, ADR-22). It comes
// in three effort levels (ADR-57), and the built-in text can be extended or
// replaced per user (~/.fleet/worker.md) and per repo (.fleet/worker.md).
package playbook

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/sturlabragason/fleet/internal/logx"
)

// Level is how much process a spawn gets (ADR-57). The playbook is paid for
// on every spawn and over-steers a small job, so a timer or a lookup gets a
// few lines and only professional code work gets the whole checklist.
type Level string

const (
	// Light: stay in your dir, no secrets, report. For errands and quick
	// read-only questions.
	Light Level = "light"
	// Standard: plan, build and test what you changed, commit on your
	// branch. No ADR, no subagent review, no merge unless asked.
	Standard Level = "standard"
	// Pro: the full worker process, including the pre-merge checklist.
	Pro Level = "pro"
)

// Levels are the valid effort levels, lightest first.
var Levels = []Level{Light, Standard, Pro}

// ParseLevel reads an effort level from a CLI flag or an MCP argument. An
// empty string means "not given" and is not a level: callers use DefaultLevel.
func ParseLevel(s string) (Level, error) {
	for _, l := range Levels {
		if strings.EqualFold(strings.TrimSpace(s), string(l)) {
			return l, nil
		}
	}
	return "", fmt.Errorf("unknown effort %q (have %s, %s, %s)", s, Light, Standard, Pro)
}

// DefaultLevel is the level a spawn that did not ask for one gets: pro when
// the agent got its own git worktree, which is the professional code task the
// full playbook was written for, and light otherwise (worktree=false, or a dir
// outside any repo).
func DefaultLevel(worktree bool) Level {
	if worktree {
		return Pro
	}
	return Light
}

// ReplaceMarker as the first line of a layer replaces everything before it
// instead of appending. A layer with nothing after the marker turns the
// playbook off.
const ReplaceMarker = "<!-- fleet:replace -->"

// BuiltIn is the source name of the embedded default; Resolve appends the
// level to it.
const BuiltIn = "built-in"

//go:embed ask.md
var askPolicy string

// AskMarker in a playbook or the admiral rules is where AskPolicy goes, so
// the one "when to ask the user" list lives in ask.md alone (ADR-234).
const AskMarker = "{{ask-policy}}"

// AskPolicy is the act-don't-ask rule and the short list of what still goes
// to the user (ADR-234).
func AskPolicy() string { return strings.TrimSpace(askPolicy) }

// WithAskPolicy replaces AskMarker in text with AskPolicy.
func WithAskPolicy(text string) string { return strings.Replace(text, AskMarker, AskPolicy(), 1) }

var (
	//go:embed worker.md
	workerSrc string
	//go:embed light.md
	lightSrc string
	//go:embed standard.md
	standardSrc string

	worker, light, standard = WithAskPolicy(workerSrc), WithAskPolicy(lightSrc), WithAskPolicy(standardSrc)

	// lean is the short brief for a profile with brief = "lean" (ADR-352):
	// the essentials and the no-polling rule, for tools that resend the
	// whole history on every call.
	//go:embed lean.md
	lean string
)

// LeanSource is the source name of the lean brief.
const LeanSource = BuiltIn + " (lean)"

// LeanUserFile is the user's layer for lean agents, read instead of
// worker.md so their standing rules can be kept short too.
const LeanUserFile = "worker-lean.md"

//go:embed leader.md
var leader string

// Leader is the orientation a squad leader gets in its first prompt: which
// squad tools it has, that its agents report to it, and that the fleet CLI
// is not how it spawns them (ADR-58). The MCP server also sends it as
// instructions, but only a prompt is guaranteed to be read on turn one.
func Leader() string { return leader }

//go:embed interactive.md
var interactive string

// Interactive is what an agent the user talks to directly is told in its
// first prompt: it reports progress, not done, until the user ends the
// session, because done may close it under them (ADR-61).
func Interactive() string { return interactive }

//go:embed layers/*.md
var layers embed.FS

// Family returns the built-in layer for a tool family ("agy", "claude", ...):
// which models to run, how to delegate to subagents and how to prompt them on
// that tool. "" for a family with none (ADR-194).
func Family(family string) string {
	b, err := layers.ReadFile("layers/" + family + ".md")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Text returns the built-in playbook for a level. An unknown level reads as
// pro: more process is the safe way to be wrong.
func Text(l Level) string {
	switch l {
	case Light:
		return light
	case Standard:
		return standard
	}
	return worker
}

// Resolve returns the effective playbook for an agent working in dir at
// effort level l: the built-in text for that level, then <home>/worker.md,
// then the nearest .fleet/worker.md at or above dir within the repo. The
// user's and the repo's layers apply at every level. sources lists what was
// used, in order.
func Resolve(l Level, home, dir string) (text string, sources []string) {
	return ResolveTrial(l, home, dir, "")
}

// TrialSource is the source name of a playbook trial's variant layer.
const TrialSource = "trial"

// ResolveTrial is Resolve with a trial's variant layer (ADR-204) applied
// right after the user layer, where `fleet retro promote` would put it, and
// before the repo layer. An empty trial is no layer.
func ResolveTrial(l Level, home, dir, trial string) (text string, sources []string) {
	return layered(Text(l), BuiltIn+" ("+string(l)+")", filepath.Join(home, "worker.md"), dir, trial)
}

// ResolveLean is the brief for a lean profile (ADR-352): Lean, then
// <home>/worker-lean.md, then the repo layer. It takes no effort level and
// no trial, and the user's worker.md is not read.
func ResolveLean(home, dir string) (text string, sources []string) {
	return layered(lean, LeanSource, filepath.Join(home, LeanUserFile), dir, "")
}

// layered applies the user layer at user, a trial's variant and dir's repo
// layer onto the built-in text base.
func layered(base, baseSrc, user, dir, trial string) (text string, sources []string) {
	text, sources = base, []string{baseSrc}
	if layer, ok := read(user); ok {
		text = apply(text, layer)
		sources = append(sources, user)
	}
	if t := strings.TrimSpace(trial); t != "" {
		text = apply(text, t)
		sources = append(sources, TrialSource)
	}
	if p := repoFile(dir); p != "" {
		if layer, ok := read(p); ok {
			text = apply(text, layer)
			sources = append(sources, p)
		}
	}
	return text, sources
}

// RepoReplaces is whether dir's repo layer starts with the replace marker,
// which drops every layer before it, a trial's variant included.
func RepoReplaces(dir string) bool {
	p := repoFile(dir)
	if p == "" {
		return false
	}
	layer, ok := read(p)
	first, _, _ := strings.Cut(layer, "\n")
	return ok && strings.TrimSpace(first) == ReplaceMarker
}

// apply layers one file's text onto the playbook so far.
func apply(text, layer string) string {
	first, rest, _ := strings.Cut(layer, "\n")
	if strings.TrimSpace(first) == ReplaceMarker {
		return strings.TrimSpace(rest)
	}
	if strings.TrimSpace(text) == "" {
		return layer
	}
	return strings.TrimRight(text, "\n") + "\n\n" + layer
}

// read returns a layer file's text; ok is false when it is missing, empty or
// unreadable.
func read(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			logx.For("playbook").Warn("unreadable; skipped", "path", path, "err", err)
		}
		return "", false
	}
	s := strings.TrimSpace(string(b))
	return s, s != ""
}

// Ceiling is a directory the repo-layer walk never reaches, like the home
// directory. Tests set it to os.TempDir() so the suite reads no layer from
// outside its own temp dirs (ADR-62): with TMPDIR under $HOME and HOME
// overridden or reached through a symlink, the walk otherwise found the
// user's real ~/.fleet/worker.md. "" means none.
var Ceiling string

// repoFile walks up from dir to the first directory holding a .git entry (a
// worktree has a .git file), the user's home directory or the filesystem
// root, and returns the first .fleet/worker.md it finds on the way, or "".
// The walk stops below the home directory so that ~/.fleet/worker.md stays
// the user layer and is not also applied as a repo layer (ADR-58).
func repoFile(dir string) string {
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	userHome, _ := os.UserHomeDir()
	for {
		if (userHome != "" && dir == userHome) || (Ceiling != "" && dir == filepath.Clean(Ceiling)) {
			return ""
		}
		p := filepath.Join(dir, ".fleet", "worker.md")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// Compose prepends the playbook to a first prompt. An empty prompt or an
// empty playbook leaves the prompt unchanged.
func Compose(playbook, prompt string) string {
	if prompt == "" || playbook == "" {
		return prompt
	}
	return strings.TrimSpace(playbook) + "\n\n## Your task\n\n" + prompt
}
