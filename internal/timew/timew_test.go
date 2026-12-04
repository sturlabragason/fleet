package timew

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
)

func TestExportFixtureAndSpent(t *testing.T) {
	fx, err := os.ReadFile("testdata/1.9/export.json")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	orig := companion.Runner
	companion.Runner = func(_ context.Context, _ string, args []string, o companion.Opts) ([]byte, error) {
		got = append(args, o.Env...)
		return fx, nil
	}
	t.Cleanup(func() { companion.Runner = orig })
	c := &Client{tool: companion.Tool{Spec: Spec, Path: "/bin/timew"}, data: "/tmp/tw"}
	from := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 11, 14, 11, 30, 0, 0, time.UTC)
	ivs, err := c.Export(context.Background(), from, now)
	if err != nil || len(ivs) != 4 {
		t.Fatalf("export: %v %v", ivs, err)
	}
	if got[0] != "export" || got[2] != "-" || got[len(got)-1] != "TIMEWARRIORDB=/tmp/tw" {
		t.Errorf("args: %v", got)
	}
	// 23:00-00:30 clipped to 30 min, 09:00-10:30 in full (1.5 h), the open
	// one 11:00-now 30 min; "other" not counted.
	if d := Spent(ivs, from.Add(-time.Hour), now, "ext-lead"); d != 150*time.Minute {
		t.Errorf("spent: %v", d)
	}
	if d := Spent(ivs, from, now, "Write the adapter"); d != 90*time.Minute {
		t.Errorf("spent by description: %v", d)
	}
	if d := Spent(ivs, from, now, ""); d != 0 {
		t.Errorf("no tag: %v", d)
	}
}

func TestParseBad(t *testing.T) {
	if _, err := Parse([]byte("not json")); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Errorf("err: %v", err)
	}
}

func TestOff(t *testing.T) {
	t.Setenv("FLEET_TIMEW", "off")
	_, err := Open()
	var ce *companion.Error
	if !errors.As(err, &ce) || !errors.Is(err, companion.ErrOff) {
		t.Errorf("off: %v", err)
	}
}
