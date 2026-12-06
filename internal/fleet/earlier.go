package fleet

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/fence"
	"github.com/sturlabragason/fleet/internal/graph"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/playbook"
	"github.com/sturlabragason/fleet/internal/recall"
)

// The earlier-work pack's budget: a handful of reports, each one line.
const (
	earlierMax   = 5
	earlierBytes = 1500
	earlierLine  = 240
)

// An ADR the prompt names is an explicit link; a path it names counts
// less, and a report naming only the path's folder least.
const (
	weightADR  = 5
	weightPath = 3
	weightDir  = 1
)

var adrRe = regexp.MustCompile(`\bADR-(\d+)\b`)

// earlierWork is the pack of earlier done reports that name the ADRs or
// repo paths the prompt names, best match first, fenced because agents
// wrote them (ADR-299). No model call: the same reports and prompt give
// the same pack. Empty for light work or when nothing links.
func (f *Fleet) earlierWork(dir, prompt string, lvl playbook.Level) string {
	if prompt == "" || lvl == playbook.Light {
		return ""
	}
	adrs := adrRe.FindAllString(prompt, -1)
	paths := graph.PromptPaths(dir, prompt)
	if len(adrs) == 0 && len(paths) == 0 {
		return ""
	}
	pack, n := earlierPack(recall.Reports(f.Home), adrs, paths)
	logx.For("fleet").Info("earlier work", "dir", dir, "reports", n)
	return pack
}

type scored struct {
	m     recall.Msg
	score int
	why   []string
}

// earlierPack scores reports (oldest first, as recall.Reports gives them)
// and renders the best within the budget; n is how many it kept.
func earlierPack(reports []recall.Msg, adrs, paths []string) (string, int) {
	var found []scored
	for _, m := range reports {
		if m.State() != "done" {
			continue
		}
		if s := scoreReport(m, adrs, paths); s.score > 0 {
			found = append(found, s)
		}
	}
	// Newest first among equal scores.
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].score != found[j].score {
			return found[i].score > found[j].score
		}
		return found[i].m.T.After(found[j].m.T)
	})
	var b strings.Builder
	n := 0
	for _, s := range found {
		if n == earlierMax {
			break
		}
		text := strings.Join(strings.Fields(strings.TrimPrefix(s.m.Text, "done:")), " ")
		if r := []rune(text); len(r) > earlierLine {
			text = string(r[:earlierLine]) + "…"
		}
		line := fmt.Sprintf("- %s %s (%s): %s\n", s.m.T.Format("2006-01-02"), s.m.From, strings.Join(s.why, ", "), text)
		if b.Len()+len(line) > earlierBytes {
			break
		}
		b.WriteString(line)
		n++
	}
	if n == 0 {
		return "", 0
	}
	return "Earlier work (done reports that name the ADRs or paths above, best match first; `fleet recall <path>` for more):\n" +
		fence.Wrap("earlier fleet reports", b.String()) + "\n", n
}

func scoreReport(m recall.Msg, adrs, paths []string) scored {
	s := scored{m: m}
	named := map[string]bool{}
	for _, a := range adrRe.FindAllString(m.Text, -1) {
		named[a] = true
	}
	for _, a := range adrs {
		if named[a] {
			s.score += weightADR
			s.why = append(s.why, a)
			named[a] = false // once each
		}
	}
	dirs := map[string]bool{}
	for _, p := range paths {
		switch d := p[:max(strings.LastIndex(p, "/"), 0)] + "/"; {
		case strings.Contains(m.Text, p):
			s.score += weightPath
			s.why = append(s.why, p)
		case d != "/" && !dirs[d] && strings.Contains(m.Text, d):
			dirs[d] = true
			s.score += weightDir
			s.why = append(s.why, d)
		}
	}
	return s
}
