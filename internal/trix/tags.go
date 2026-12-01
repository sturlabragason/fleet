package trix

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// tagRules map a tag to the words that earn it. PROPOSED by us: a small,
// fixed vocabulary (KCS "use a simple template") beats free tagging, which
// drifts into synonyms nobody searches for.
var tagRules = []struct {
	tag string
	re  *regexp.Regexp
}{
	{"ci", regexp.MustCompile(`(?i)\b(ci|github actions|workflows?|pipelines?|gh run)\b`)},
	{"mcp", regexp.MustCompile(`(?i)\b(mcp|model context protocol|tool descriptions?)\b`)},
	{"agent prompts", regexp.MustCompile(`(?i)\b(prompts?|playbook|system prompt|instructions|agents\.md|claude\.md)\b`)},
	{"subagents", regexp.MustCompile(`(?i)\b(subagents?|squads?|leaders?|workers?|admiral)\b`)},
	{"skills", regexp.MustCompile(`(?i)\b(skills?|skill\.md)\b`)},
	{"git worktrees", regexp.MustCompile(`(?i)\bworktrees?\b`)},
	{"git", regexp.MustCompile(`(?i)\b(git|branch(es)?|rebase|merges?|commits?|push)\b`)},
	{"tmux", regexp.MustCompile(`(?i)\b(tmux|panes?)\b`)},
	{"testing", regexp.MustCompile(`(?i)\b(tests?|fixtures?|flaky|race|testenv)\b`)},
	{"go", regexp.MustCompile(`(?i)\b(golang|go\.mod|gofmt|go vet|go test|golangci-lint|goroutines?)\b`)},
	{"release", regexp.MustCompile(`(?i)\b(releases?|changelog|semver|tags? a release)\b`)},
	{"security", regexp.MustCompile(`(?i)\b(secrets?|tokens? leak|credentials?|sandbox|guard|fence|permissions?)\b`)},
	{"docs", regexp.MustCompile(`(?i)\b(readme|docs?|documentation|adrs?|design\.md|style guide)\b`)},
	{"tui", regexp.MustCompile(`(?i)\b(tui|overview|tiles?|key bindings?|bubbletea|lipgloss)\b`)},
	{"cost", regexp.MustCompile(`(?i)\b(spend|credits?|quota|token budget|cheap(er)?|costs?)\b`)},
	{"observability", regexp.MustCompile(`(?i)\b(slog|logs?|logging|metrics|alerts?|monitor(ing)?)\b`)},
	{"config", regexp.MustCompile(`(?i)\b(config\.toml|toml|config(uration)?|settings)\b`)},
	{"coordination", regexp.MustCompile(`(?i)\b(mail|locks?|claims?|conflicts?|handoffs?|handover)\b`)},
	{"pages", regexp.MustCompile(`(?i)\b(artifacts?|html|web page|pages?|brief)\b`)},
	{"azure", regexp.MustCompile(`(?i)\b(azure|entra|bicep|ado|az cli)\b`)},
	{"terraform", regexp.MustCompile(`(?i)\b(terraform|tofu|tflint)\b`)},
	{"kubernetes", regexp.MustCompile(`(?i)\b(kubernetes|k8s|helm|kustomize|argo ?cd)\b`)},
	{"python", regexp.MustCompile(`(?i)\b(python|pytest|pyproject)\b`)},
	{"typescript", regexp.MustCompile(`(?i)\b(typescript|node\.?js|npm|react|package\.json)\b`)},
	{"acp", regexp.MustCompile(`(?i)\b(acp|agent client protocol)\b`)},
}

// maxTags keeps an entry's tags a glance, not a word cloud.
const maxTags = 6

// Tags derives an entry's tags: a word in its fields counts twice, in its
// source text once, and a tag needs two.
func Tags(t Trick) []string {
	head := t.Name + " " + t.Problem + " " + t.When + " " + t.WhenNot + " " + t.How
	type hit struct {
		tag string
		n   int
	}
	var hits []hit
	for _, r := range tagRules {
		n := 2*len(r.re.FindAllStringIndex(head, -1)) + len(r.re.FindAllStringIndex(t.Text, -1))
		if n >= 2 {
			hits = append(hits, hit{r.tag, n})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].n > hits[j].n })
	out := []string{t.Kind}
	for _, h := range hits[:min(len(hits), maxTags-1)] {
		out = append(out, h.tag)
	}
	return out
}

// stackFiles map a marker in a repo's top dir to the tags of its stack.
var stackFiles = []struct {
	glob string
	tags []string
}{
	{"go.mod", []string{"go"}},
	{"package.json", []string{"typescript"}},
	{"pyproject.toml", []string{"python"}},
	{"requirements.txt", []string{"python"}},
	{"*.tf", []string{"terraform"}},
	{"*.bicep", []string{"azure"}},
	{"azure-pipelines.yml", []string{"ci", "azure"}},
	{".github/workflows", []string{"ci"}},
	{"Chart.yaml", []string{"kubernetes"}},
	{"kustomization.yaml", []string{"kubernetes"}},
	{".mcp.json", []string{"mcp"}},
	{"AGENTS.md", []string{"agent prompts"}},
	{"CLAUDE.md", []string{"agent prompts"}},
}

// RepoTags are the stack tags of the repo at dir, from the files at its top.
func RepoTags(dir string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range stackFiles {
		if m, _ := filepath.Glob(filepath.Join(dir, s.glob)); len(m) == 0 {
			continue
		}
		for _, t := range s.tags {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// HasTag reports whether t carries tag.
func HasTag(t Trick, tag string) bool {
	for _, x := range t.Tags {
		if strings.EqualFold(x, tag) {
			return true
		}
	}
	return false
}
