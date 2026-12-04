package page

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func valid() Brief {
	return Brief{
		Page: "decide-x", Kind: "decision", Title: "Use B", Date: "2026-11-22",
		Summary:    Summary{Answer: "Use B: it is cheaper [1].", Points: []string{"one"}, Ask: "Pick one."},
		Confidence: &Confidence{Level: "medium", Basis: "two sources"},
		Thread:     []Step{{Label: "Evidence", Text: "a"}, {Label: "Answer", Text: "b"}},
		Decisions: []Decision{
			{ID: "arch", Question: "Which?", Options: []Option{{ID: "A", Label: "A", Consequence: "a"}, {ID: "B", Label: "B <b>", Consequence: "b"}}, Recommend: "B"},
			{ID: "open", Question: "Open?", Options: []Option{{ID: "y", Label: "yes", Consequence: "y"}, {ID: "n", Label: "no", Consequence: "n"}}, Why: "your call"},
		},
		Defaults: []Default{{Text: "keep names", Means: "links to the old names keep working"}},
		Sources:  []Source{{ID: 1, Title: "Src", URL: "https://example.com", Quote: "cheaper \"wins\""}},
	}
}

func TestCheck(t *testing.T) {
	long := strings.Repeat("word ", 50)
	cases := []struct {
		name string
		edit func(*Brief)
		want string // substring of a problem; "" = none
	}{
		{"valid", func(*Brief) {}, ""},
		{"wall of text", func(b *Brief) { b.Summary.Answer = long }, "summary.answer: 50 words"},
		{"no confidence", func(b *Brief) { b.Confidence = nil }, "confidence:"},
		{"no sources", func(b *Brief) { b.Sources = nil }, "sources: a decision page"},
		{"dangling cite", func(b *Brief) { b.Summary.Points = []string{"see [7]"} }, "cite [7]"},
		{"bad recommend", func(b *Brief) { b.Decisions[0].Recommend = "Z" }, "recommend"},
		{"no rec, no why", func(b *Brief) { b.Decisions[1].Why = "" }, "no recommendation"},
		{"one option", func(b *Brief) { b.Decisions[0].Options = b.Decisions[0].Options[:1] }, "1 options"},
		{"reserved later", func(b *Brief) { b.Decisions[0].Options[0].ID = Later }, "not \"later\""},
		{"reserved key", func(b *Brief) { b.Decisions[0].ID = "note" }, "decisions[0].id"},
		{"reserved dismiss", func(b *Brief) { b.Decisions[0].ID = Dismiss }, "decisions[0].id"},
		{"wrong prefix", func(b *Brief) { b.Page = "my-page" }, "decide-"},
		{"too many cards", func(b *Brief) {
			for len(b.Decisions) < 15 {
				d := b.Decisions[0]
				d.ID = "d" + string(rune('a'+len(b.Decisions)))
				b.Decisions = append(b.Decisions, d)
			}
		}, "at most 14"},
		{"code is not a cite", func(b *Brief) { b.Summary.Points = []string{"use `x[0]`"} }, ""},
		{"cite in a table", func(b *Brief) {
			b.Sections = []Section{{Heading: "h", Table: &Table{Columns: []string{"a"}, Rows: [][]string{{"see [7]"}}}}}
		}, "cite [7]"},
		{"script url", func(b *Brief) { b.Sources[0].URL = "javascript:alert(1)" }, "http(s) link"},
		{"huge round", func(b *Brief) { b.Round = 100000 }, "round:"},
		{"bad kind", func(b *Brief) { b.Kind = "memo" }, "kind:"},
		{"default without means", func(b *Brief) { b.Defaults[0].Means = "" }, "defaults[0]: say in means"},
		{"option without consequence", func(b *Brief) { b.Decisions[0].Options[1].Consequence = "" }, "options[1]: say in consequence"},
		{"table shape", func(b *Brief) {
			b.Sections = []Section{{Heading: "h", Table: &Table{Columns: []string{"a", "b"}, Rows: [][]string{{"1"}}}}}
		}, "1 cells for 2 columns"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := valid()
			c.edit(&b)
			got := strings.Join(Check(b), "\n")
			if c.want == "" && got != "" {
				t.Fatalf("want no problems, got:\n%s", got)
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("want %q among:\n%s", c.want, got)
			}
		})
	}
}

func TestDefaultReadsBareString(t *testing.T) {
	var b Brief
	if err := json.Unmarshal([]byte(`{"defaults":["old",{"text":"new","means":"why"}]}`), &b); err != nil {
		t.Fatal(err)
	}
	if want := []Default{{Text: "old"}, {Text: "new", Means: "why"}}; !slices.Equal(b.Defaults, want) {
		t.Fatalf("defaults = %+v, want %+v", b.Defaults, want)
	}
	if err := json.Unmarshal([]byte(`{"defaults":[{"text":"x","mean":"typo"}]}`), &b); err == nil {
		t.Fatal("an unknown default field loaded")
	}
}

func TestWrite(t *testing.T) {
	dir := t.TempDir()
	if err := Write(valid(), dir); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, want := range []string{
		`data-decision="decide-x-1"`,
		`B &lt;b&gt;`, // escaped
		`class="cite" href="#src-1" data-q="Src: “cheaper &#34;wins&#34;”">[1]`, // cite carries its quote
		`value="later" checked`, // no recommendation: decide later
		`value="B" checked`,     // recommendation preselected
		`<span class="badge ok">recommended</span>`,
		`value="reject"`, // every card can be rejected
		`id="dismiss"`,   // close without action
	} {
		if !strings.Contains(s, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	if n := strings.Count(s, SendToken); n != 1 {
		t.Errorf("send token %d times, the host wants exactly 1", n)
	}
	if n := strings.Count(s, "<textarea rows=\"1\""); n != 2 {
		t.Errorf("%d free-text boxes, want one per card (2)", n)
	}
	var sc Schema
	data, err := os.ReadFile(filepath.Join(dir, "answer.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &sc); err != nil {
		t.Fatal(err)
	}
	// Dismiss comes first and is text only; every card can be rejected.
	if len(sc.Items) != 4 || sc.Items[0].Key != Dismiss || sc.Items[0].Choices != nil || sc.Items[0].Text != freeText ||
		sc.Items[1].Choices[len(sc.Items[1].Choices)-1] != Reject || sc.Items[2].Choices[3] != Later ||
		sc.Items[1].Text != freeText || sc.Items[3].Defaults != 1 {
		t.Errorf("schema = %+v", sc)
	}
	// The page polls version.json and compares it with its own stamp (ADR-199).
	var v Version
	data, err = os.ReadFile(filepath.Join(dir, "version.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if v.Version == "" || v.Decision != "decide-x-1" || !strings.Contains(s, `data-version="`+v.Version+`"`) {
		t.Errorf("version.json = %+v, page stamp missing", v)
	}
}

// A card from an older page with its own "reject" option keeps it and gets
// no second one, so the host's choices stay distinct (ADR-278).
func TestOwnRejectOption(t *testing.T) {
	b := valid()
	b.Decisions[0].Options[0].ID = Reject
	b.Decisions[0].Recommend = Reject
	if p := Check(b); len(p) > 0 {
		t.Fatalf("Check = %v", p)
	}
	choices := AnswerSchema(b).Items[1].Choices
	if n := slices.Index(choices, Reject); n != 0 || slices.Contains(choices[1:], Reject) {
		t.Errorf("choices = %v, want its own reject once", choices)
	}
	out, err := Render(b, "v")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(out), `value="reject"`); n != 2 {
		t.Errorf("%d reject radios, want 2 (own on card 1, built-in on card 2)", n)
	}
}

func TestWriteNoAsks(t *testing.T) {
	b := valid()
	b.Page, b.Kind, b.Decisions, b.Defaults = "status-x", "status", nil, nil
	b.Status = []StatusRow{{Item: "ci", State: "ok"}}
	if p := Check(b); len(p) != 0 {
		t.Fatalf("problems: %v", p)
	}
	dir := t.TempDir()
	if err := Write(b, dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"answer.json", "version.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Errorf("a page without asks has %s: %v", f, err)
		}
	}
	page, _ := os.ReadFile(filepath.Join(dir, "index.html"))
	if strings.Contains(string(page), SendToken) {
		t.Error("a page without asks carries a send token")
	}
}

// The example the docs point at must stay a valid brief.
func TestExample(t *testing.T) {
	b, err := Load("../../examples/page-brief.json")
	if err != nil {
		t.Fatal(err)
	}
	if p := Check(b); len(p) > 0 {
		t.Fatalf("examples/page-brief.json: %v", p)
	}
}

func TestRich(t *testing.T) {
	q := map[int]string{1: "S"}
	cases := []struct{ in, want string }{
		{"a [1] `x[1]`", `<p>a <a class="cite" href="#src-1" data-q="S">[1]</a> <code>x[1]</code></p>`},
		{"`a\n\nb`", "<p>`a</p><p>b`</p>"},
		{"<b>&", "<p>&lt;b&gt;&amp;</p>"},
	}
	for _, c := range cases {
		if got := string(rich(c.in, q, true)); got != c.want {
			t.Errorf("rich(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}
