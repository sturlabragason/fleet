//go:build extexample

package keys

import (
	"strings"
	"testing"
)

func TestExampleExtBinding(t *testing.T) {
	at, q := -1, -1
	for i, b := range Bindings {
		if b.Group == Overview && b.Key == "e" {
			at = i
			if !b.Ext {
				t.Error("an extension's binding is not marked Ext")
			}
		}
		if b.Group == Overview && b.Key == "q" {
			q = i
		}
	}
	if at < 0 || at >= q {
		t.Fatalf("e at %d, q at %d: want e before q", at, q)
	}
	for _, b := range Bindings[at:q] {
		if b.Group == Overview && !b.Ext {
			t.Fatalf("built-in %q sits between e and q: extensions go right before q", b.Key)
		}
	}
	if !strings.Contains(ExtOverviewHint, " · e example") || !strings.Contains(Hint(ScopeOverview, 300), " · e example") {
		t.Fatalf("ExtOverviewHint %q, hint %q", ExtOverviewHint, Hint(ScopeOverview, 300))
	}
	if strings.Contains(markdown(true), "extexample") {
		t.Error("the public key docs list an extension's key")
	}
}
