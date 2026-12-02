package trix

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseADR(t *testing.T) {
	for _, tc := range []struct {
		name, seg                         string
		id, title, problem, how, when, no string
	}{
		{
			name: "labelled parts",
			seg: "**ADR-12: Retry flaky jobs once.** \n\n**Context.** CI fails on timing. When a job flakes the merge waits.\n\n" +
				"**Decision.** - Rerun the failed job once. Log the rerun.\n\n**Rejected.** Retrying forever. It hides bugs.\n",
			id: "12", title: "Retry flaky jobs once.",
			problem: "CI fails on timing. When a job flakes the merge waits.",
			how:     "Rerun the failed job once. Log the rerun.",
			when:    "When a job flakes the merge waits.",
			no:      "Rejected: Retrying forever.",
		},
		{
			name: "old Why/Decision lines",
			seg:  "**ADR-3 Pane geometry in one package**\nWhy: layouts drifted.\nDecision: internal/layout owns it.\n",
			id:   "3", title: "Pane geometry in one package",
			problem: "layouts drifted.", how: "internal/layout owns it.",
		},
		{
			name: "plain paragraphs",
			seg:  "**ADR-7: Short ids**\n\nNames were long.\n\nUse four letters.\n",
			id:   "7", title: "Short ids", problem: "Names were long.", how: "Use four letters.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := parseADR(tc.id, tc.seg)
			if got.ID != tc.id || got.Name != tc.title || got.Problem != tc.problem || got.How != tc.how || got.When != tc.when || got.WhenNot != tc.no {
				t.Errorf("got %+v", got)
			}
		})
	}
	if got := parseADR("7", "## 7. Short ids\n\nNames were long.\n"); got.Name != "Short ids" || got.Problem != "Names were long." {
		t.Errorf("own entry pattern: %+v", got)
	}
}

func TestParseIngest(t *testing.T) {
	for _, tc := range []struct {
		name, text, problem, how, whenNot string
	}{
		{
			name:    "adapt",
			text:    "# Tool X\nChanged: nothing\nVerdict: ADAPT. Borrow its cache. Key on the input hash.\nArtifact: https://example.org/x\n",
			problem: "adapt: Borrow its cache.", how: "Key on the input hash.",
		},
		{
			name:    "hold",
			text:    "# Tool Y\nVerdict: hold: too young. Revisit later.\n",
			problem: "hold: too young.", how: "Revisit later.", whenNot: "hold: too young.",
		},
		{
			name: "no verdict",
			text: "# Tool Z\nIt parses logs fast.\n", problem: "It parses logs fast.", how: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := parseIngest("x", tc.text)
			if got.Problem != tc.problem || got.How != tc.how || got.WhenNot != tc.whenNot {
				t.Errorf("got problem %q how %q when_not %q", got.Problem, got.How, got.WhenNot)
			}
		})
	}
	if got := parseIngest("x", "Verdict: adopt. a. b.\nArtifact: https://example.org/x\n"); got.Proven[0].URL != "https://example.org/x" || got.Name != "ingest x: adopt" {
		t.Errorf("ref %+v name %q", got.Proven[0], got.Name)
	}
}

func TestParseSkill(t *testing.T) {
	text := "---\nname: deploy\ndescription: >-\n  Ships a build to staging. Use when a branch is green.\n  Not for production.\nother: x\n---\n# Deploy\n## Steps\n"
	got := parseSkill("deploy", text)
	if got.Problem != "Ships a build to staging." || got.When != "Use when a branch is green." || got.WhenNot != "Not for production." {
		t.Errorf("got %+v", got)
	}
	if !strings.Contains(got.Text, "Steps") {
		t.Errorf("headings missing from search text: %q", got.Text)
	}
	if d, body := frontMatter("no front matter", "description"); d != "" || body != "no front matter" {
		t.Errorf("frontMatter without block: %q %q", d, body)
	}
}

func TestFromPlaybook(t *testing.T) {
	f := filepath.Join(t.TempDir(), "PLAY.md")
	md := "# Title\nintro\n\n## Small diffs\n\n- Big diffs hide bugs.\n\nDo this:\n\nsplit by file.\n\n## Empty\n\n| a | b |\n"
	if err := os.WriteFile(f, []byte(md), 0o600); err != nil {
		t.Fatal(err)
	}
	ts, err := fromPlaybook(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 1 || ts[0].ID != "playbook-play-small-diffs" || ts[0].How != "Do this: split by file." || ts[0].Problem != "Big diffs hide bugs." {
		t.Errorf("got %+v", ts)
	}
}

func TestQuery(t *testing.T) {
	c := Catalog{Tricks: []Trick{
		{ID: "a", Name: "retry flaky tests", Problem: "CI flakes", Tags: []string{"ci"}},
		{ID: "b", Name: "cache builds", Problem: "slow CI builds", Tags: []string{"go"}},
		{ID: "c", Name: "cache builds too", Problem: "slow CI builds", Tags: []string{"terraform"}},
		{ID: "h", Name: "flaky retry secret", Hidden: true},
	}}
	ids := func(hs []Hit) []string {
		var out []string
		for _, h := range hs {
			out = append(out, h.ID)
		}
		return out
	}
	if got := ids(c.Query("retrying flaky test", nil, 0)); !slices.Equal(got, []string{"a"}) {
		t.Errorf("flaky: %v", got)
	}
	if got := ids(c.Query("slow builds", []string{"terraform"}, 0)); len(got) != 2 || got[0] != "c" {
		t.Errorf("stack tag should break the tie: %v", got)
	}
	if got := c.Query("ci", nil, 1); len(got) != 1 {
		t.Errorf("n=1 gave %d", len(got))
	}
	if got := c.Query("nothing matches zzz", nil, 0); len(got) != 0 {
		t.Errorf("no match gave %v", ids(got))
	}
	if !strings.Contains(Brief(nil), "no matching tricks") || !strings.Contains(Brief(c.Query("flaky", nil, 0)), "1. retry flaky tests  [a]") {
		t.Error("Brief text")
	}
}

func TestCuratedSurvivesRebuild(t *testing.T) {
	home := t.TempDir()
	pb := filepath.Join(t.TempDir(), "P.md")
	if err := os.WriteFile(pb, []byte("## One\n\nFirst problem.\n\nFirst how.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := Sources{Playbooks: []string{pb}}
	if err := Set(home, "playbook-p-one", "how", "Curated how."); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, "playbook-p-one", "tags", "CI, ci, go"); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, "x", "bogus", "v"); err == nil {
		t.Error("unknown field accepted")
	}
	c, err := Open(t.Context(), home, src, false)
	if err != nil {
		t.Fatal(err)
	}
	tr, _ := c.Find("playbook-p-one")
	if tr.How != "Curated how." || !slices.Equal(tr.Tags, []string{"ci", "go"}) || tr.Problem != "First problem." {
		t.Errorf("after build: %+v", tr)
	}
	// A source edit rebuilds; the curated field stays, the generated one updates.
	if err := os.WriteFile(pb, []byte("## One\n\nNew problem.\n\nNew how.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = Open(t.Context(), home, src, false)
	if err != nil {
		t.Fatal(err)
	}
	tr, _ = c.Find("playbook-p-one")
	if tr.How != "Curated how." || tr.Problem != "New problem." {
		t.Errorf("after rebuild: %+v", tr)
	}
	// Clearing the last field drops the entry from curated.json.
	for _, f := range []string{"how", "tags"} {
		if err := Set(home, "playbook-p-one", f, ""); err != nil {
			t.Fatal(err)
		}
	}
	if cur, _ := LoadCurated(home); len(cur) != 0 {
		t.Errorf("curated left: %v", cur)
	}
}

func TestAddRecordsATrick(t *testing.T) {
	home := t.TempDir()
	pb := filepath.Join(t.TempDir(), "P.md")
	if err := os.WriteFile(pb, []byte("## One\n\nFirst problem.\n\nFirst how.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := Sources{Playbooks: []string{pb}}
	f := Fields{Name: "Kill the process group", How: "Setpgid and kill -pgid on timeout.", Proven: "report fleet-summariser 2026-11-05"}
	if _, err := Add(home, Fields{Name: "x", How: "y"}, ""); err == nil {
		t.Error("a trick without proof was accepted")
	}
	id, err := Add(home, f, "Go, go")
	if err != nil || id != "report-kill-the-process-group" {
		t.Fatalf("Add = %q, %v", id, err)
	}
	if _, err := Add(home, f, ""); err == nil {
		t.Error("a second add with the same name was accepted")
	}
	for i := range 2 { // a curated change alone rebuilds, and the rebuild keeps it
		if i == 1 {
			if err := Set(home, id, "how", "Kill -pgid."); err != nil {
				t.Fatal(err)
			}
		}
		c, err := Open(t.Context(), home, src, false)
		if err != nil {
			t.Fatal(err)
		}
		tr, ok := c.Find(id)
		if !ok || tr.Kind != KindReport || tr.Proven[0].Label != f.Proven || !slices.Equal(tr.Tags, []string{"go"}) {
			t.Fatalf("recorded trick: %+v", tr)
		}
		if i == 1 && tr.How != "Kill -pgid." {
			t.Errorf("set on a recorded trick not rebuilt in: %q", tr.How)
		}
		if hits := c.Query("timeout kill process group", nil, 1); len(hits) != 1 || hits[0].ID != id {
			t.Errorf("query: %+v", hits)
		}
	}
}

func TestText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{clip("short", 10), "short"},
		{clip("one two three four", 12), "one two…"},
		{slug("Small diffs, please!"), "small-diffs-please"},
		{slug("--a--b--"), "a-b"},
		{plain("**bold** `code` [link](http://x)"), "bold code link"},
		{sentences("A b. C d! E f?", 2), "A b. C d!"},
		{strings.Join(joinLeads([]string{"Do this:", "x", "y"}), "|"), "Do this: x|y"},
	} {
		if tc.in != tc.want {
			t.Errorf("got %q, want %q", tc.in, tc.want)
		}
	}
}

// A rebuild where one source failed is returned with its error but not
// saved, so the next call retries instead of serving the cut-down catalog.
func TestPartialBuildNotSaved(t *testing.T) {
	home := t.TempDir()
	pb := filepath.Join(t.TempDir(), "P.md")
	if err := os.WriteFile(pb, []byte("## One\n\nA problem.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Open(t.Context(), home, Sources{Playbooks: []string{pb, filepath.Join(home, "gone.md")}}, false)
	if err == nil || len(c.Tricks) != 1 {
		t.Fatalf("got %d tricks, err %v", len(c.Tricks), err)
	}
	if _, err := os.Stat(catalogPath(home)); !os.IsNotExist(err) {
		t.Errorf("partial catalog saved: %v", err)
	}
}
