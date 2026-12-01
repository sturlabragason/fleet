package trix

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"sort"
	"strings"

	"github.com/sturlabragason/fleet/internal/page"
)

//go:embed assets/page.tmpl
var pageTmpl string

var kindLabels = map[string]string{KindADR: "ADRs", KindIngest: "ingests", KindSkill: "skills", KindPlaybook: "playbook sections"}

// HTML is the browsable catalog: one self-contained page (styles and the
// search script inline) with every visible trick, filterable by words and
// tags.
func HTML(c Catalog) ([]byte, error) {
	t, err := template.New("trix").Funcs(template.FuncMap{
		"join":  strings.Join,
		"lower": strings.ToLower,
	}).Parse(pageTmpl)
	if err != nil {
		return nil, fmt.Errorf("parse page template: %w", err)
	}
	var vis []Trick
	kinds := map[string]int{}
	tagN := map[string]int{}
	for _, x := range c.Tricks {
		if x.Hidden {
			continue
		}
		vis = append(vis, x)
		kinds[x.Kind]++
		for _, g := range x.Tags {
			tagN[g]++
		}
	}
	type kindN struct {
		Label string
		N     int
	}
	var ks []kindN
	for _, k := range []string{KindADR, KindIngest, KindSkill, KindPlaybook} {
		if kinds[k] > 0 {
			ks = append(ks, kindN{kindLabels[k], kinds[k]})
		}
	}
	tags := make([]string, 0, len(tagN))
	for g := range tagN {
		tags = append(tags, g)
	}
	sort.Slice(tags, func(i, j int) bool {
		return tagN[tags[i]] > tagN[tags[j]] || tagN[tags[i]] == tagN[tags[j]] && tags[i] < tags[j]
	})
	var b bytes.Buffer
	err = t.Execute(&b, map[string]any{
		"CSS":   template.CSS(page.CSS()), // #nosec G203 -- our own embedded stylesheet
		"Built": c.Built.Format("2006-01-02 15:04 MST"), "Total": len(vis),
		"Kinds": ks, "Tags": tags, "Tricks": vis,
	})
	if err != nil {
		return nil, fmt.Errorf("render page: %w", err)
	}
	return b.Bytes(), nil
}
