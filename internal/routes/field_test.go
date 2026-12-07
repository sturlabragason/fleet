package routes

import (
	"os"
	"testing"

	"github.com/sturlabragason/fleet/internal/conf"
)

func TestSetRejects(t *testing.T) {
	home := t.TempDir()
	for _, c := range []struct {
		name string
		f    map[string]conf.Value
	}{
		{"Bad.Name", nil},
		{"a", map[string]conf.Value{"effort": "max"}},
		{"a", map[string]conf.Value{"worktree": "maybe"}},
		{"a", map[string]conf.Value{"colour": "x"}},
		{"a", map[string]conf.Value{"updated": "2020-01-01"}},
	} {
		if _, _, err := Set(home, c.name, c.f, "", day); err == nil {
			t.Errorf("%s %v: no error", c.name, c.f)
		}
	}
	if _, err := os.Stat(Path(home)); err == nil {
		t.Fatal("a rejected set wrote the file")
	}
}
