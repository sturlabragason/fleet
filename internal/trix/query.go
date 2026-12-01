package trix

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// Hit is one query result.
type Hit struct {
	Trick
	Score float64 `json:"score"`
}

// DefaultN is how many tricks a query returns: enough to choose from, short
// enough to read at the plan stage (ADR-240).
const DefaultN = 3

// MaxN caps a query; the whole catalog is the page, not a reply.
const MaxN = 10

var stop = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq("a an and are as at be by can do for from has have how i in into is it its me my of on or our so that the their them then there this to us was we what when where which who why will with you your add make use using want need new one") {
		stop[w] = true
	}
}

// words are the lowercased, crudely stemmed search terms in s.
func words(s string) []string {
	var out []string
	for f := range strings.FieldsFuncSeq(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
	}) {
		f = strings.Trim(f, "-_")
		if len(f) < 2 || stop[f] {
			continue
		}
		out = append(out, stem(f))
	}
	return out
}

func stem(w string) string {
	for _, suf := range []string{"ing", "ies", "es", "ed", "s"} {
		if len(w) > len(suf)+3 && strings.HasSuffix(w, suf) {
			if suf == "ies" {
				return w[:len(w)-3] + "y"
			}
			return w[:len(w)-len(suf)]
		}
	}
	return w
}

// bag is an entry's weighted term counts: name and tags three times,
// problem, when and how twice, the rest once.
func bag(t Trick) (map[string]float64, float64) {
	b := map[string]float64{}
	n := 0.0
	add := func(s string, w float64) {
		for _, x := range words(s) {
			b[x] += w
			n += w
		}
	}
	add(t.Name+" "+strings.Join(t.Tags, " "), 3)
	add(t.Problem+" "+t.When+" "+t.How, 2)
	add(t.WhenNot+" "+t.Text, 1)
	return b, n
}

// Query ranks the visible tricks against the words of task (BM25 over the
// weighted fields); each stack tag of the repo the agent works in adds a
// little, so ties go to tricks proven on the same stack. It returns at most
// n hits with a positive score.
func (c Catalog) Query(task string, repoTags []string, n int) []Hit {
	q := words(task)
	if n <= 0 {
		n = DefaultN
	}
	n = min(n, MaxN)
	var docs []Trick
	var bags []map[string]float64
	var lens []float64
	total := 0.0
	df := map[string]int{}
	for _, t := range c.Tricks {
		if t.Hidden {
			continue
		}
		b, l := bag(t)
		docs, bags, lens = append(docs, t), append(bags, b), append(lens, l)
		total += l
		for w := range b {
			df[w]++
		}
	}
	if len(docs) == 0 {
		return nil
	}
	avg := total / float64(len(docs))
	const k1, bb = 1.2, 0.75
	var hits []Hit
	for i, t := range docs {
		s := 0.0
		for _, w := range q {
			tf := bags[i][w]
			if tf == 0 {
				continue
			}
			idf := math.Log(1 + (float64(len(docs)-df[w])+0.5)/(float64(df[w])+0.5))
			s += idf * tf * (k1 + 1) / (tf + k1*(1-bb+bb*lens[i]/avg))
		}
		if s == 0 && len(q) > 0 {
			continue
		}
		for _, tag := range repoTags {
			if HasTag(t, tag) {
				s += 0.5
			}
		}
		if s > 0 {
			hits = append(hits, Hit{Trick: t, Score: math.Round(s*100) / 100})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	return hits[:min(n, len(hits))]
}

// Brief is the short text reply: per hit its name, the problem, how to
// apply it and where it is proven, in about five lines.
func Brief(hits []Hit) string {
	if len(hits) == 0 {
		return "no matching tricks; try other words or `fleet trix ls`\n"
	}
	var b strings.Builder
	for i, h := range hits {
		fmt.Fprintf(&b, "%d. %s  [%s]\n", i+1, h.Name, h.ID)
		fmt.Fprintf(&b, "   problem: %s\n", clip(h.Problem, 200))
		if h.How != "" {
			fmt.Fprintf(&b, "   apply: %s\n", clip(h.How, 240))
		}
		if h.WhenNot != "" {
			fmt.Fprintf(&b, "   not when: %s\n", clip(h.WhenNot, 160))
		}
		fmt.Fprintf(&b, "   proof: %s  tags: %s\n", proof(h.Proven), strings.Join(h.Tags, ", "))
	}
	b.WriteString("full entry: fleet trix show <id>\n")
	return b.String()
}

func proof(rs []Ref) string {
	var parts []string
	for _, r := range rs {
		p := r.Label
		if r.Commit != "" {
			p += " " + r.Commit
		}
		if len(r.Files) > 0 {
			p += " " + strings.Join(r.Files[:min(2, len(r.Files))], " ")
		}
		if r.URL != "" {
			p += " " + r.URL
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

// Show is one entry in full, without its source text.
func Show(t Trick) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  [%s]\n", t.Name, t.ID)
	for _, f := range [][2]string{{"problem", t.Problem}, {"when", t.When}, {"not when", t.WhenNot}, {"apply", t.How}} {
		if f[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", f[0], f[1])
		}
	}
	for _, r := range t.Proven {
		fmt.Fprintf(&b, "proven: %s", r.Label)
		for _, x := range []string{r.Commit, r.Path, r.URL} {
			if x != "" {
				fmt.Fprintf(&b, "  %s", x)
			}
		}
		if len(r.Files) > 0 {
			fmt.Fprintf(&b, "  files: %s", strings.Join(r.Files, " "))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "tags: %s\n", strings.Join(t.Tags, ", "))
	if len(t.Curated) > 0 {
		fmt.Fprintf(&b, "curated: %s\n", strings.Join(t.Curated, ", "))
	}
	return b.String()
}
