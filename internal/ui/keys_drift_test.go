package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/keys"
)

// teaKeys maps a help display token to the bubbletea key names it stands
// for; a token missing here is a single key named as shown. Mouse tokens map
// to nothing.
var teaKeys = map[string][]string{
	"↑↓": {"up", "down"}, "jk": {"j", "k"}, "←": {"left"}, "→": {"right"},
	"←↑↓→": {"left", "up", "down", "right"}, "hjkl": {"h", "j", "k", "l"},
	"PgUp": {"pgup"}, "PgDn": {"pgdown"}, "Home": {"home"}, "End": {"end"},
	"⏎": {"enter"}, "Shift-⏎": {"shift+enter"}, "Space": {"space"}, "Esc": {"esc"},
	"Tab": {"tab"}, "Shift-Tab": {"shift+tab"}, "click": nil, "right-click": nil,
}

// helpKeys is the bubbletea keys the help lists for group g, plus the
// overview aliases of other groups' rows when g is Overview.
func helpKeys(g keys.Group) []string {
	var out []string
	add := func(k string) {
		for alt := range strings.SplitSeq(k, " / ") {
			items := strings.Split(alt, "/")
			if alt == "/" {
				items = []string{"/"}
			}
			for _, it := range items {
				if tk, ok := teaKeys[it]; ok {
					out = append(out, tk...)
				} else {
					out = append(out, it)
				}
			}
		}
	}
	for _, b := range keys.Bindings {
		switch {
		case b.Ext:
		case b.Group == g:
			add(b.Key)
		case g == keys.Overview && b.Alias != "":
			add(b.Alias)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// overviewCaseKeys is every string literal in a case of Model.key in
// model.go: the overview's own keys.
func overviewCaseKeys(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "model.go", nil, 0)
	if err != nil {
		t.Fatalf("parse model.go: %v", err)
	}
	var out []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "key" || fn.Recv == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if cc, ok := n.(*ast.CaseClause); ok {
				for _, e := range cc.List {
					if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						s, _ := strconv.Unquote(lit.Value)
						out = append(out, s)
					}
				}
			}
			return true
		})
	}
	if len(out) == 0 {
		t.Fatal("no case keys found in Model.key")
	}
	return out
}

// TestHelpMatchesHandlers fails when the help lists a key the overview or
// the w list does not handle, or a handled key is missing from the help.
func TestHelpMatchesHandlers(t *testing.T) {
	notListed := map[string]bool{"ctrl+c": true}
	for _, tc := range []struct {
		group   keys.Group
		handled []string
	}{
		{keys.Waits, slices.Collect(maps.Keys(waitsKeys))},
		{keys.Overview, append(overviewCaseKeys(t), slices.Collect(maps.Keys(extKeys))...)},
	} {
		t.Run(string(tc.group), func(t *testing.T) {
			listed := helpKeys(tc.group)
			for _, k := range tc.handled {
				if !notListed[k] && !slices.Contains(listed, k) {
					t.Errorf("key %q is handled but not in the help", k)
				}
			}
			for _, k := range listed {
				if !slices.Contains(tc.handled, k) {
					t.Errorf("help lists %q but nothing handles it", k)
				}
			}
		})
	}
}
