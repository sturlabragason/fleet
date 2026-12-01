package trix

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// metaLine is a record's process note (what was changed, what is left),
// not what the ingest found.
var metaLine = regexp.MustCompile(`(?i)^(#|\||read-only|no repo|changed|left|open|branch|commit|clone)`)

var verdictWord = regexp.MustCompile(`(?i)^\W*(adopt|adapt|trial|hold|reject)\b[.:,]?\s*`)

// fromIngests reads the result-ingest-*.md records in dir: the decision on
// one tool, repo or article, and the ideas borrowed from it.
func fromIngests(ctx context.Context, dir string) ([]Trick, error) {
	files, err := filepath.Glob(filepath.Join(dir, "result-ingest-*.md"))
	if err != nil {
		return nil, err
	}
	commits := lastCommits(ctx, dir, "result-ingest-*.md")
	out := make([]Trick, 0, len(files))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		slug := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "result-ingest-"), ".md")
		t := parseIngest(slug, string(b))
		abs, _ := filepath.Abs(f)
		t.Proven[0].Path, t.Proven[0].Commit = abs, commits[abs]
		out = append(out, t)
	}
	return out, nil
}

// parseIngest maps a record's Verdict line onto when (adopt, adapt, trial)
// or when-not (hold, reject), and its first plain line onto the problem.
func parseIngest(slug, text string) Trick {
	ref := Ref{Label: "ingest " + slug}
	var title, verdict, first string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		k, v, _ := strings.Cut(line, ":")
		switch {
		case line == "":
		case strings.HasPrefix(line, "# "):
			if title == "" {
				title = strings.TrimSpace(line[2:])
			}
		case strings.EqualFold(k, "Artifact"):
			ref.URL = strings.TrimSpace(v)
		case strings.EqualFold(k, "Verdict"):
			verdict = strings.TrimSpace(v)
		case first == "" && !metaLine.MatchString(line):
			first = line
		}
	}
	word := "noted"
	rest := verdict
	if m := verdictWord.FindStringSubmatch(verdict); m != nil {
		word, rest = strings.ToLower(m[1]), verdict[len(m[0]):]
	}
	rest = plain(rest)
	ss := splitSentences(rest)
	problem, how := plain(first), rest
	if len(ss) > 1 {
		problem, how = ss[0], strings.Join(ss[1:], " ")
	}
	if verdict != "" {
		problem = word + ": " + problem
	}
	t := Trick{
		ID: "ingest-" + slug, Kind: KindIngest,
		Name:    "ingest " + slug + ": " + word,
		Problem: clip(problem, 320),
		How:     clip(how, 420),
		Proven:  []Ref{ref},
		Text:    clip(plain(title+" "+text), 4000),
	}
	if word == "hold" || word == "reject" {
		t.WhenNot = clip(word+": "+sentences(rest, 1), 260)
	}
	return t
}

// fromSkills reads <dir>/<name>/SKILL.md in each dir; the first dir that
// has a name wins, so a skill linked into several CLIs is one entry.
func fromSkills(ctx context.Context, dirs []string) []Trick {
	seen := map[string]bool{}
	commits := map[string]map[string]string{}
	var out []Trick
	for _, d := range dirs {
		files, _ := filepath.Glob(filepath.Join(d, "*", "SKILL.md"))
		for _, f := range files {
			name := filepath.Base(filepath.Dir(f))
			if seen[name] {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			seen[name] = true
			resolved, err := filepath.EvalSymlinks(f)
			if err != nil {
				resolved = f
			}
			parent := filepath.Dir(filepath.Dir(resolved))
			if commits[parent] == nil {
				commits[parent] = lastCommits(ctx, parent, ".")
			}
			t := parseSkill(name, string(b))
			t.Proven[0].Path, t.Proven[0].Commit = resolved, commits[parent][resolved]
			out = append(out, t)
		}
	}
	return out
}

// parseSkill maps the front matter's description: its first sentence is
// the problem, "Use when …" the when, "Not for …" the when-not.
func parseSkill(name, text string) Trick {
	desc, body := frontMatter(text, "description")
	ss := splitSentences(plain(desc))
	t := Trick{
		ID: "skill-" + name, Kind: KindSkill, Name: "skill " + name,
		How:    "Load the `" + name + "` skill.",
		Proven: []Ref{{Label: "skill " + name}},
		Text:   clip(plain(desc+" "+headings(body)), 4000),
	}
	for i, s := range ss {
		l := strings.ToLower(s)
		switch {
		case i == 0:
			t.Problem = clip(s, 320)
		case t.When == "" && (strings.HasPrefix(l, "use ") || strings.HasPrefix(l, "triggers") || strings.HasPrefix(l, "invoke")):
			t.When = clip(s, 220)
		case t.WhenNot == "" && (strings.HasPrefix(l, "not for") || strings.HasPrefix(l, "don't") || strings.HasPrefix(l, "do not")):
			t.WhenNot = clip(s, 260)
		}
	}
	return t
}

// frontMatter returns key's value from a leading --- block (folded lines
// joined) and the text after the block.
func frontMatter(text, key string) (string, string) {
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return "", text
	}
	fm, body, _ := strings.Cut(rest, "\n---")
	var val []string
	in := false
	for line := range strings.SplitSeq(fm, "\n") {
		k, v, ok := strings.Cut(line, ":")
		switch {
		case ok && !strings.HasPrefix(line, " ") && k == key:
			in = true
			v = strings.TrimSpace(v)
			if v != "|" && v != ">" && v != ">-" && v != "|-" {
				val = append(val, strings.Trim(v, `"'`))
			}
		case in && strings.HasPrefix(line, " "):
			val = append(val, strings.TrimSpace(line))
		default:
			in = false
		}
	}
	return strings.Join(val, " "), body
}

func headings(body string) string {
	var hs []string
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, "#") {
			hs = append(hs, strings.TrimLeft(line, "# "))
		}
	}
	return strings.Join(hs, ". ")
}

// fromPlaybook reads a markdown file as one entry per ## section.
func fromPlaybook(_ context.Context, file string) ([]Trick, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	abs, _ := filepath.Abs(file)
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(file)), ".md")
	var out []Trick
	for i, sec := range strings.Split("\n"+string(b), "\n## ") {
		if i == 0 {
			continue
		}
		head, body, _ := strings.Cut(sec, "\n")
		head = strings.TrimSpace(head)
		var paras []string
		for p := range strings.SplitSeq(body, "\n\n") {
			if p = strings.TrimSpace(p); p != "" && !strings.HasPrefix(p, "|") && !strings.HasPrefix(p, "#") {
				paras = append(paras, mdQuote.ReplaceAllString(p, ""))
			}
		}
		paras = joinLeads(paras)
		if len(paras) == 0 {
			continue
		}
		t := Trick{
			ID: "playbook-" + base + "-" + slug(head), Kind: KindPlaybook, Name: plain(head),
			Problem: clip(lead(paras[0], 2), 320),
			Proven:  []Ref{{Label: filepath.Base(file) + " § " + plain(head), Path: abs}},
			Text:    clip(plain(head+" "+body), 4000),
		}
		if len(paras) > 1 {
			t.How = clip(lead(paras[1], 2), 420)
		}
		out = append(out, t)
	}
	return out, nil
}

// joinLeads joins a paragraph that ends in a colon to the one it leads in.
func joinLeads(paras []string) []string {
	var out []string
	for _, p := range paras {
		if n := len(out); n > 0 && strings.HasSuffix(out[n-1], ":") {
			out[n-1] += " " + p
			continue
		}
		out = append(out, p)
	}
	return out
}
