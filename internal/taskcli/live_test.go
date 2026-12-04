package taskcli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
)

func TestLiveExportsOnlyOnChange(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "taskchampion.sqlite3")
	if err := os.WriteFile(db, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	lp, run := companion.LookPath, companion.Runner
	t.Cleanup(func() { companion.LookPath, companion.Runner = lp, run })
	companion.LookPath = func(f string) (string, error) { return "/usr/bin/" + f, nil }
	n := 0
	companion.Runner = func(context.Context, string, []string, companion.Opts) ([]byte, error) {
		n++
		return []byte(`[{"uuid":"u","description":"x","status":"pending"}]`), nil
	}
	l := Live{dir: dir}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	for i, tc := range []struct {
		change func()
		want   int
	}{
		{func() {}, 1},
		{func() {}, 1},
		{func() { _ = os.WriteFile(db+"-shm", []byte("read"), 0o600) }, 1},
		{func() { _ = os.WriteFile(db, []byte("v2 longer"), 0o600) }, 2},
	} {
		tc.change()
		if ts, err := l.Load(t.Context(), now, "status:pending"); err != nil || len(ts) != 1 || n != tc.want {
			t.Fatalf("step %d: %d tasks, err %v, %d exports, want %d", i, len(ts), err, n, tc.want)
		}
	}
}
