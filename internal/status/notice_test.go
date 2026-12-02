package status

import (
	"os"
	"slices"
	"testing"
)

// The fixture is a Copilot start-up screen rebuilt from the warning texts in
// Copilot 1.0.118 (its timeline entries of type "warning"); a line that only
// quotes a warning is not one.
func TestNoticesCopilotStartup(t *testing.T) {
	text, err := os.ReadFile("testdata/copilot/idle-startup-notices.txt")
	if err != nil {
		t.Fatal(err)
	}
	sets := Load(t.TempDir())
	tests := []struct {
		set  string
		text string
		want []string
	}{
		// Re-wrapped at another width: same key, so told once.
		{"copilot", "● Run /login again to use Connectors. Your saved\n● Run /login again to use Connectors. Your saved GitHub", []string{
			"1:Run /login again to use Connectors.",
		}},
		{"copilot", string(text), []string{
			"1:Run /login again to use Connectors.",
			"0:Failed to load 4 skills.",
		}},
		{"copilot", "● Failed to load skills. Run /skills for more details.\n● Failed to load skills. Run /skills for more details.", []string{
			"0:Failed to load skills.",
		}},
		{"copilot", "❯ idle", nil},
		{"fake", string(text), nil},
	}
	for _, tt := range tests {
		var got []string
		for _, n := range sets[tt.set].Notices(tt.text) {
			got = append(got, n.Key)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: Notices = %q, want %q", tt.set, got, tt.want)
		}
	}
}
