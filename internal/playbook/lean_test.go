package playbook

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A lean profile's brief (ADR-352) is the lean text, then worker-lean.md in
// place of worker.md, then the repo layer.
func TestResolveLean(t *testing.T) {
	home, _, repo := fixture(t)
	put(t, filepath.Join(home, "worker.md"), "HOME RULE")
	for _, c := range []struct {
		name, lean, repo string
		want             []string
	}{
		{"built-in only", "", "", []string{LeanSource}},
		{"user and repo", "LEAN RULE", "REPO RULE", []string{LeanSource, filepath.Join(home, LeanUserFile), filepath.Join(repo, ".fleet", "worker.md")}},
	} {
		if c.lean != "" {
			put(t, filepath.Join(home, LeanUserFile), c.lean)
			put(t, filepath.Join(repo, ".fleet", "worker.md"), c.repo)
		}
		text, src := ResolveLean(home, repo)
		if !strings.HasPrefix(text, "# Fleet worker brief (lean)") || strings.Contains(text, "HOME RULE") {
			t.Errorf("%s: %.60q ... has the pro playbook or worker.md", c.name, text)
		}
		if c.lean != "" && !strings.HasSuffix(text, "LEAN RULE\n\nREPO RULE") {
			t.Errorf("%s: layers %q", c.name, text[len(text)-40:])
		}
		if !reflect.DeepEqual(src, c.want) {
			t.Errorf("%s: sources %v, want %v", c.name, src, c.want)
		}
	}
}

// The lean brief keeps the safety core and the no-polling rule, and stays
// small: it is resent on every call of a pay-per-token tool (ADR-352).
func TestLeanCarriesTheCoreAndStaysShort(t *testing.T) {
	txt := strings.ToLower(lean)
	for rule, want := range safetyCore {
		if !strings.Contains(txt, want) {
			t.Errorf("lean brief lost the %s rule (%q)", rule, want)
		}
	}
	for _, want := range []string{"no polling loops", "one blocking call", "batch independent tool calls", "act before exploring"} {
		if !strings.Contains(txt, want) {
			t.Errorf("lean brief lost %q", want)
		}
	}
	if n := len(lean); n > 1600 {
		t.Errorf("lean brief grew to %d bytes; ADR-352 budgets 1600 (about 400 tokens)", n)
	}
}
