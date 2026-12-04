package selfexe

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPick(t *testing.T) {
	root := t.TempDir()
	tmp := filepath.Join(root, "tmp")
	installed := filepath.Join(root, "bin", "fleet")
	built := filepath.Join(tmp, "build1", "fleet")
	for _, p := range []string{installed, built} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gone := filepath.Join(root, "old", "fleet") // replaced on disk, as /proc/self/exe reports it
	onPath := func(string) (string, error) { return installed, nil }
	noPath := func(string) (string, error) { return "", errors.New("not found") }
	tests := []struct {
		name, exe, want string
		look            func(string) (string, error)
	}{
		{"installed stays", installed, installed, onPath},
		{"temp build uses PATH", built, installed, onPath},
		{"deleted binary uses PATH", gone, installed, onPath},
		{"temp build, nothing on PATH", built, built, noPath},
		{"temp fleet on PATH is not taken", gone, gone, func(string) (string, error) { return built, nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Helper()
			if got := pick(tt.exe, tmp, tt.look); got != tt.want {
				t.Errorf("pick(%s) = %s, want %s", tt.exe, got, tt.want)
			}
		})
	}
}
