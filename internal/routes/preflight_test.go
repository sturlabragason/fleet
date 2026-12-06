package routes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckPreflight(t *testing.T) {
	tests := []struct {
		name, cmd string
		want      []string // substrings of the error; nil means no error
	}{
		{"none", "", nil},
		{"passes", "true", nil},
		{"refuses", "false", []string{`preflight "false" failed (exit 1)`, "no agent was started", "(no output)"}},
		{"shows output", "echo 'az: run az login' >&2; exit 3", []string{"exit 3", "az: run az login"}},
		{"runs in dir", "test -f marker", nil},
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Route{Name: "r", Preflight: tt.cmd}.CheckPreflight(t.Context(), dir)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("CheckPreflight = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("CheckPreflight = nil, want an error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}
