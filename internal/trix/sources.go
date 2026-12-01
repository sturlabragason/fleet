package trix

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/adr"
)

// schema changes the fingerprint when the extractors change, so a new
// binary rebuilds the catalog once.
const schema = "trix-1"

// Sources are where the catalog is mined (prefs.Trix, expanded).
type Sources struct {
	ADRRepos   []string
	IngestDirs []string
	SkillDirs  []string
	Playbooks  []string
}

// Fingerprint is a cheap digest of the sources' state: main's commit of
// each ADR repo and the name, size and mtime of every source file. A new
// ADR on main, ingest record, skill or playbook edit changes it.
func (s Sources) Fingerprint(ctx context.Context) string {
	h := sha256.New()
	h.Write([]byte(schema))
	for _, r := range s.ADRRepos {
		fmt.Fprintf(h, "\nadr %s %s", r, mainHead(ctx, r))
	}
	for _, d := range s.IngestDirs {
		files, _ := filepath.Glob(filepath.Join(d, "result-ingest-*.md"))
		stamp(h, files)
	}
	for _, d := range s.SkillDirs {
		files, _ := filepath.Glob(filepath.Join(d, "*", "SKILL.md"))
		stamp(h, files)
	}
	stamp(h, s.Playbooks)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func stamp(w io.Writer, files []string) {
	sort.Strings(files)
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			fmt.Fprintf(w, "\n%s %d %d", f, st.Size(), st.ModTime().UnixNano())
		}
	}
}

func mainHead(ctx context.Context, repo string) string {
	for _, ref := range []string{"main", "origin/main"} {
		if out, err := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", ref).Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}

var (
	adrHead  = regexp.MustCompile(`^\*\*ADR-(\d+):?\s*(.*?)\*\*`)
	adrRef   = regexp.MustCompile(`\bADR-(\d+)\b`)
	pathLike = regexp.MustCompile(`[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+`)
	// section opens a labelled part of an entry: "**Context.**" in newer
	// ADRs, "Why:" or "Decision:" at a line start in older ones.
	section  = regexp.MustCompile(`^(?:\*\*)?(Context|Why|Decision|Rejected|Trade-offs|Consequences)[.:](?:\*\*)?\s*`)
	listLead = regexp.MustCompile(`^(?:[-*]\s+|\([a-z]\)\s+)`)
)

// fromADRs reads the ADR file on main of repo, one trick per entry.
func fromADRs(ctx context.Context, repo string) ([]Trick, error) {
	text, c, err := adr.MainText(ctx, repo)
	if err != nil {
		return nil, err
	}
	commits := adrCommits(ctx, repo, c.ADRFile, c.ADREntry)
	base := filepath.Base(repo)
	idx := c.ADREntry.FindAllStringIndex(text, -1)
	out := make([]Trick, 0, len(idx))
	for i, m := range idx {
		end := len(text)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		seg := text[m[0]:end]
		sub := c.ADREntry.FindStringSubmatch(seg)
		if len(sub) < 2 {
			continue
		}
		n := sub[1]
		t := parseADR(n, seg)
		t.ID = "adr-" + base + "-" + n
		t.Proven = []Ref{{Label: "ADR-" + n, Path: filepath.Join(repo, c.ADRFile), Commit: commits[n], Files: codePaths(repo, t.Text)}}
		out = append(out, t)
	}
	if len(out) == 0 && len(idx) > 0 {
		return nil, fmt.Errorf("%s: %d ADR entries, none read: the entry pattern needs the number as its first group", repo, len(idx))
	}
	return out, nil
}

// parseADR reads entry n (a bare number, from the repo's entry pattern);
// the title is fleet's **ADR-N: title** or else the heading line with its
// marks and number stripped. Its Context (or Why), Decision and Rejected
// parts map onto problem, how and when-not; an entry without them uses
// its first two paragraphs.
func parseADR(n, seg string) Trick {
	blocks := adrBlocks(seg)
	title, _, _ := strings.Cut(blocks[0], "\n")
	if m := adrHead.FindStringSubmatch(blocks[0]); m != nil {
		title = m[2]
	} else {
		title = strings.TrimPrefix(strings.TrimSpace(strings.Trim(title, "#* ")), "ADR-")
		title = strings.TrimLeft(strings.TrimPrefix(title, n), ".: ")
	}
	secs := map[string]string{}
	var free []string
	for _, p := range blocks[1:] {
		if s := section.FindStringSubmatch(p); s != nil {
			k := strings.ToLower(s[1])
			if k == "why" {
				k = "context"
			}
			secs[k] = strings.TrimSpace(secs[k] + " " + p[len(s[0]):])
			continue
		}
		if !strings.HasPrefix(p, "#") && !strings.HasPrefix(p, "---") {
			free = append(free, p)
		}
	}
	problem, how := secs["context"], secs["decision"]
	if problem == "" && len(free) > 0 {
		problem, free = free[0], free[1:]
	}
	if how == "" && len(free) > 0 {
		how = free[0]
	}
	t := Trick{
		ID: n, Kind: KindADR, Name: plain(title),
		Problem: clip(sentences(plain(problem), 2), 320),
		How:     clip(lead(how, 2), 420),
		When:    clip(whenSentence(plain(problem)), 220),
		Text:    clip(plain(seg), 4000),
	}
	if r := secs["rejected"]; r != "" {
		t.WhenNot = clip("Rejected: "+sentences(plain(r), 1), 260)
	}
	return t
}

// adrBlocks splits an entry into paragraphs, and a paragraph again before
// each line that opens a labelled part.
func adrBlocks(seg string) []string {
	var out []string
	var cur []string
	flush := func() {
		if p := strings.TrimSpace(strings.Join(cur, "\n")); p != "" {
			out = append(out, p)
		}
		cur = nil
	}
	for line := range strings.SplitSeq(strings.TrimSpace(seg), "\n") {
		if strings.TrimSpace(line) == "" || section.MatchString(line) {
			flush()
		}
		cur = append(cur, line)
	}
	flush()
	return out
}

// adrCommits maps an ADR number to the commit that brought it: the oldest
// commit on main whose subject names it, else the one that added its entry
// to file. Two git calls for the whole history.
func adrCommits(ctx context.Context, repo, file string, entry *regexp.Regexp) map[string]string {
	out := map[string]string{}
	if b, err := exec.CommandContext(ctx, "git", "-C", repo, "log", "--reverse", "--format=%h\t%s", "main").Output(); err == nil {
		for line := range strings.SplitSeq(string(b), "\n") {
			h, subj, _ := strings.Cut(line, "\t")
			for _, m := range adrRef.FindAllStringSubmatch(subj, -1) {
				if _, ok := out[m[1]]; !ok {
					out[m[1]] = h
				}
			}
		}
	}
	b, err := exec.CommandContext(ctx, "git", "-C", repo, "log", "--reverse", "--format=\x01%h", "-U0", "main", "--", file).Output()
	if err != nil {
		return out
	}
	var h string
	for line := range strings.SplitSeq(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "\x01"); ok {
			h = rest
			continue
		}
		added, ok := strings.CutPrefix(line, "+")
		if !ok {
			continue
		}
		if m := entry.FindStringSubmatch(added); m != nil {
			if _, ok := out[m[1]]; !ok {
				out[m[1]] = h
			}
		}
	}
	return out
}

// codePaths are the paths text names that exist in repo, at most five.
func codePaths(repo, text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range pathLike.FindAllString(text, -1) {
		p = strings.TrimRight(p, ".")
		if seen[p] || strings.HasPrefix(p, "~") || strings.HasPrefix(p, ".") || strings.Contains(p, "..") {
			continue
		}
		seen[p] = true
		if _, err := os.Stat(filepath.Join(repo, p)); err == nil {
			out = append(out, p)
			if len(out) == 5 {
				break
			}
		}
	}
	return out
}

// lastCommits maps each file under dir that matches pathspec to the short
// hash of the last commit touching it, in one git call.
func lastCommits(ctx context.Context, dir, pathspec string) map[string]string {
	out := map[string]string{}
	top, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return out
	}
	root := strings.TrimSpace(string(top))
	b, err := exec.CommandContext(ctx, "git", "-C", dir, "log", "--format=\x01%h", "--name-only", "--", pathspec).Output()
	if err != nil {
		return out
	}
	var h string
	for line := range strings.SplitSeq(string(b), "\n") {
		switch {
		case strings.HasPrefix(line, "\x01"):
			h = line[1:]
		case line != "":
			p := filepath.Join(root, line)
			if _, ok := out[p]; !ok {
				out[p] = h
			}
		}
	}
	return out
}
