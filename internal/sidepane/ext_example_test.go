//go:build extexample

package sidepane

import (
	"strings"
	"testing"
)

func TestExampleView(t *testing.T) {
	v, err := Lookup("example")
	if err != nil {
		t.Fatal(err)
	}
	if err := v.checkFilter([]string{"+a", "b"}); err == nil {
		t.Error("example took a bad filter")
	}
	got, err := v.Render(t.Context(), Req{Config: Config{Filter: []string{"+a"}}})
	if err != nil || got != "filter: +a" {
		t.Errorf("Render = %q, %v", got, err)
	}
	if names := Views(); names[0].Name != "board" || !strings.Contains(names[len(names)-1].Name, "example") {
		t.Errorf("Views order = %+v", names)
	}
}
