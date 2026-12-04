package deliver

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMarkdownToTeamsHTML(t *testing.T) {
	status := fixture(t, "status.md")
	cases := []struct {
		name, md string
		as       Format
		want     []string
		not      []string
	}{
		{"status message", status, Teams,
			[]string{`<meta charset="utf-8">`, "<h2>Status: billing export</h2>", "<strong>Done:</strong>",
				`<a href="https://dev.example.com/repo/pull/42?tab=files&amp;view=1">PR 42</a>`, "<em>green</em>",
				"<ul>", "<li>run the backfill for <code", ">2026-11</code></li>", "<ol>", "<li>merge after review</li>",
				`<pre style="font-family: monospace`, "&lt;done&gt;", "<table", "<th>Job</th>", "<td>backfill</td>",
				"retries on timeouts. Review is in"},
			[]string{"**", "](", "```", "|---", "<done>"}},
		{"line breaks inside a paragraph stay", "first line\nsecond line", Teams,
			[]string{"<p>first line<br>second line</p>"}, nil},
		{"raw html is escaped", `<script>alert(1)</script> & "q"`, Teams,
			[]string{"&lt;script&gt;alert(1)&lt;/script&gt; &amp; &#34;q&#34;"}, []string{"<script>"}},
		{"unsafe link scheme is dropped", "[click](javascript:alert(1))", Outlook,
			[]string{"click"}, []string{"href", "javascript"}},
		{"quote in a url is escaped", `[x](https://e.example/?a="b")`, HTML,
			[]string{`href="https://e.example/?a=&#34;b&#34;"`}, nil},
		{"underscores inside words are not italics", "run snake_case_name now", Teams,
			[]string{"snake_case_name"}, []string{"<em>"}},
		{"emphasis inside code is literal", "`a **b** c`", Teams,
			[]string{">a **b** c</code>"}, []string{"<strong>"}},
		{"outlook tables have borders", status, Outlook,
			[]string{`<table style="border-collapse: collapse`, `border: 1px solid`}, nil},
		{"quote and rule", "> quoted\n\n---", Teams,
			[]string{"<blockquote>quoted</blockquote>", "<hr>"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ToHTML(c.md, c.as)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("lacks %q:\n%s", w, got)
				}
			}
			for _, n := range c.not {
				if strings.Contains(got, n) {
					t.Errorf("has %q:\n%s", n, got)
				}
			}
		})
	}
}

// teams and outlook come from one converter: only inline styles differ.
func TestTeamsAndOutlookDifferOnlyInStyles(t *testing.T) {
	strip := regexp.MustCompile(` style="[^"]*"`)
	md := fixture(t, "status.md")
	a, b := strip.ReplaceAllString(ToHTML(md, Teams), ""), strip.ReplaceAllString(ToHTML(md, Outlook), "")
	if a != b {
		t.Errorf("teams and outlook differ beyond styles:\n%s\n---\n%s", a, b)
	}
}

func TestMarkdownToPlain(t *testing.T) {
	cases := []struct{ md, want string }{
		{"**bold** [link](https://example.com)", "bold link (https://example.com)"},
		{"## Title\n\n- one `two`\n1. three", "Title\n\n- one two\n1. three"},
		{"```go\nx := 1\n```", "x := 1"},
		{"keep snake_case and 2*3*4", "keep snake_case and 2*3*4"},
		{"[https://e.example](https://e.example)", "https://e.example"},
	}
	for _, c := range cases {
		if got := ToPlain(c.md); got != c.want {
			t.Errorf("ToPlain(%q) = %q, want %q", c.md, got, c.want)
		}
	}
}

func TestParseFormat(t *testing.T) {
	for _, s := range []string{"teams", "outlook", "html", "plain", "md"} {
		if _, err := ParseFormat(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	if _, err := ParseFormat("docx"); err == nil {
		t.Error("docx accepted")
	}
}
