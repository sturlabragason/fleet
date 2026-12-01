package keys

import (
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestHintExact(t *testing.T) {
	cases := map[Scope]string{
		ScopeTmux:     "Alt-←↑↓→ switch pane · Alt-n next waiting · Alt-z zoom · Alt-x hide · Alt-s admiral · Alt-g what's new · Alt-? all keys",
		ScopeOverview: "⏎ replace ▶ · a add · Space preview · Tab next waiting · x take off wall · ←↑↓→ select · g what's new" + ExtOverviewHint + " · ? all keys",
		ScopeTarget:   "a add · Space preview · Tab next waiting · Esc clear · ? all keys",
		ScopeNoTarget: "⏎ add/evict · Space preview · ? all keys",
	}
	for sc, want := range cases {
		if got := Hint(sc, 200); got != want {
			t.Errorf("scope %d:\n got %q\nwant %q", sc, got, want)
		}
		if strings.Contains(Hint(sc, 200), "M-") {
			t.Errorf("scope %d hint uses tmux M- notation", sc)
		}
	}
}

func TestHintFitsAndKeepsAllKeys(t *testing.T) {
	for _, sc := range []Scope{ScopeTmux, ScopeOverview} {
		for w := 20; w <= 100; w += 7 {
			h := Hint(sc, w)
			if ansi.StringWidth(h) > w {
				t.Errorf("scope %d width %d: %q is %d wide", sc, w, h, ansi.StringWidth(h))
			}
			if !strings.HasSuffix(h, "all keys") {
				t.Errorf("scope %d width %d: dropped the all-keys item: %q", sc, w, h)
			}
		}
		if h := Hint(sc, 1); !strings.HasSuffix(h, "all keys") {
			t.Errorf("tiny width must still return the all-keys item: %q", h)
		}
	}
	// drops from the end of the middle, keeps the start
	if h := Hint(ScopeTmux, 40); h != "Alt-←↑↓→ switch pane · Alt-? all keys" {
		t.Errorf("got %q", h)
	}
}

// HintWith keeps its prefix and "? all keys" and drops the scope's items
// from the right (designer decision: Esc clear, then Tab, then Space, then a add).
func TestHintWithKeepsPrefix(t *testing.T) {
	pre := []string{"▶ orch-auth", "click card replace"}
	full := "▶ orch-auth · click card replace · a add · Space preview · Tab next waiting · Esc clear · ? all keys"
	if got := HintWith(pre, ScopeTarget, 200); got != full {
		t.Errorf("got %q", got)
	}
	want := []string{
		"▶ orch-auth · click card replace · a add · Space preview · Tab next waiting · ? all keys",
		"▶ orch-auth · click card replace · a add · Space preview · ? all keys",
		"▶ orch-auth · click card replace · a add · ? all keys",
		"▶ orch-auth · click card replace · ? all keys",
	}
	for _, w := range want {
		if got := HintWith(pre, ScopeTarget, ansi.StringWidth(w)); got != w {
			t.Errorf("width %d: got %q, want %q", ansi.StringWidth(w), got, w)
		}
	}
	if got := HintWith(pre, ScopeTarget, 5); got != want[len(want)-1] {
		t.Errorf("tiny width must keep prefix and all keys: %q", got)
	}
}

// A row with no tmux key (an overview key or a mouse gesture) claims no
// tmux binding.
func TestRowWithoutTmuxKey(t *testing.T) {
	found := false
	for _, b := range Bindings {
		if b.Key == "click a pane" {
			found = true
			if len(b.Tmux) != 0 || b.Group != Panes {
				t.Errorf("click a pane row %+v", b)
			}
		}
	}
	if !found {
		t.Error("Panes row \"click a pane\" missing")
	}
}

func TestTmuxKeys(t *testing.T) {
	k := TmuxKeys()
	for _, want := range []string{"M-?", "M-n", "M-Left", "M-z", "M-x", "M-X", "M-o", "M-1", "M-9", "M-m", "M-s", "M-S", "M-c", "M-w", "M-g"} {
		if !k[want] {
			t.Errorf("missing %s", want)
		}
	}
	if k["M-h"] {
		t.Error("M-h must not be claimed")
	}
}

func TestChordKeys(t *testing.T) {
	c := ChordKeys()
	for _, k := range []string{"1", "2", "4", "6", "9", "m"} {
		if !c[k] {
			t.Errorf("chord key %s missing", k)
		}
	}
}

// TestDesignTableInSync fails when the DESIGN.md keys block drifts from the
// registry. Regenerate with `fleet keys --markdown`.
func TestDesignTableInSync(t *testing.T) {
	if got := markedBlock(t, "../../DESIGN.md"); got != markdown(true) {
		t.Errorf("DESIGN.md keys block is stale; replace it with `fleet keys --markdown` output.\n got:\n%s\nwant:\n%s", got, Markdown())
	}
}

// TestKeysDocInSync fails when the docs/keys.md table drifts from the
// registry. Regenerate with `fleet keys --markdown`.
func TestKeysDocInSync(t *testing.T) {
	if got := markedBlock(t, "../../docs/keys.md"); got != markdown(true) {
		t.Errorf("docs/keys.md keys block is stale; replace it with `fleet keys --markdown` output.\n got:\n%s\nwant:\n%s", got, Markdown())
	}
}

// TestEveryBindingDocumented fails when a registry entry has no line in
// docs/keys.md, so a new key can't be added without documenting it. It names
// the missing key, which the whole-block comparison above does not.
func TestEveryBindingDocumented(t *testing.T) {
	b, err := os.ReadFile("../../docs/keys.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, bind := range Bindings {
		if bind.Ext {
			continue
		}
		row := mdRow(bind)
		if !strings.Contains(doc, row+"\n") {
			t.Errorf("docs/keys.md has no line for %s %q; expected row:\n%s", bind.Group, bind.Key, row)
		}
	}
}

// markedBlock returns the text between the keys:begin and keys:end markers
// in the file at path.
func markedBlock(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	const begin, end = "<!-- keys:begin -->\n", "<!-- keys:end -->"
	i, j := strings.Index(s, begin), strings.Index(s, end)
	if i < 0 || j < i {
		t.Fatalf("%s keys markers missing", path)
	}
	return s[i+len(begin) : j]
}
