package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsePin(t *testing.T) {
	for _, c := range []struct{ line, topic, until string }{
		{"2026-11-30T08:30 plain rule", "", ""},
		{"2026-11-30T08:30 [a1] about an agent", "", ""},
		{"2026-11-30T08:30 [topic:billing until:2026-12-05] scoped", "billing", "2026-12-05"},
		{"2026-11-30T08:30 @print [until:2026-12-05] [a1] dated", "", "2026-12-05"},
		{"2026-11-30T08:30 @print [topic:gear] topic only", "gear", ""},
		{"2026-11-30T08:30 [topic:broken no close", "", ""},
	} {
		p := ParsePin(c.line)
		if p.Topic != c.topic || p.Until != c.until || p.Line != c.line {
			t.Errorf("%q: got %+v", c.line, p)
		}
	}
}

func TestAppendPinnedScoped(t *testing.T) {
	t.Setenv("FLEET_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	now = func() time.Time { return time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local) }
	t.Cleanup(func() { now = time.Now })
	for _, c := range []struct {
		name string
		sc   PinScope
		want string // "" = error
	}{
		{"global", PinScope{}, "2026-12-01T09:00 @print [a1] x"},
		{"scoped", PinScope{"billing", "2026-12-05"}, "2026-12-01T09:00 @print [topic:billing until:2026-12-05] [a1] x"},
		{"bad topic", PinScope{Topic: "Ram Boll"}, ""},
		{"bad date", PinScope{Until: "5 dec"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			err := AppendPinnedScoped(home, "print", "a1", "x", c.sc)
			got := Pinned(home)
			if c.want == "" {
				if err == nil || got != nil {
					t.Fatalf("want error and no pin, got %v %q", err, got)
				}
				return
			}
			if err != nil || len(got) != 1 || got[0] != c.want {
				t.Fatalf("got %v %q", err, got)
			}
		})
	}
}

// A pin past its end date moves to pinned.archive.log verbatim; one ending
// today stays; the rest keep their order.
func TestExpiredPinsArchive(t *testing.T) {
	home := t.TempDir()
	now = func() time.Time { return time.Date(2026, 12, 6, 9, 0, 0, 0, time.Local) }
	t.Cleanup(func() { now = time.Now })
	lines := []string{
		"2026-11-01T08:00 old global",
		"2026-11-30T08:30 [topic:billing until:2026-12-05] gone",
		"2026-11-30T08:31 [until:2026-12-06] ends today",
		"2026-11-30T08:32 @print [until:2026-11-01] [a1] also gone",
	}
	if err := os.WriteFile(filepath.Join(home, "pinned.log"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, "pinned.archive.log"), []byte("2026-10-01T00:00 retired by hand\n"), 0o644)
	if got := Pinned(home); strings.Join(got, "|") != lines[0]+"|"+lines[2] {
		t.Fatalf("live pins %q", got)
	}
	if got := readLines(pinnedPath(home)); len(got) != 2 {
		t.Fatalf("pinned.log not rewritten: %q", got)
	}
	want := []string{"2026-10-01T00:00 retired by hand", lines[1], lines[3]}
	if got := readLines(archivePath(home)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("archive %q", got)
	}
	if got := TopicPins(home, "billing"); got != nil {
		t.Fatalf("expired topic pin still shown: %q", got)
	}
}

func TestRetirePin(t *testing.T) {
	pins := "2026-12-04T16:20 Billing cap lifted\n2026-12-06T11:38 Billing cap raised to 100 h\n2026-12-07T09:00 no work on weekends\n"
	for _, c := range []struct {
		name, match, gone string // gone "" = error, nothing retired
	}{
		{"by timestamp", "2026-12-04T16:20", "2026-12-04T16:20 Billing cap lifted"},
		{"by text, any case", "WEEKENDS", "2026-12-07T09:00 no work on weekends"},
		{"ambiguous", "billing cap", ""},
		{"no match", "nothing", ""},
		{"empty", " ", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "pinned.log"), []byte(pins), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := RetirePin(home, c.match)
			left, _ := os.ReadFile(filepath.Join(home, "pinned.log"))
			arch, _ := os.ReadFile(filepath.Join(home, "pinned.archive.log"))
			if c.gone == "" {
				if err == nil || string(left) != pins || len(arch) != 0 {
					t.Fatalf("want error and nothing moved, got %q, %v, archive %q", got, err, arch)
				}
				return
			}
			if err != nil || got != c.gone {
				t.Fatalf("got %q, %v", got, err)
			}
			if strings.Contains(string(left), c.gone) || string(arch) != c.gone+"\n" {
				t.Fatalf("pinned %q, archive %q", left, arch)
			}
			if strings.Count(string(left), "\n") != 2 {
				t.Fatalf("other pins lost: %q", left)
			}
		})
	}
}

func TestDuplicatePins(t *testing.T) {
	home := t.TempDir()
	pins := "2026-12-01T09:00 rule A\n2026-12-02T09:00 rule B\n2026-12-03T09:00 rule A\n"
	if err := os.WriteFile(filepath.Join(home, "pinned.log"), []byte(pins), 0o644); err != nil {
		t.Fatal(err)
	}
	if dry, _ := DuplicatePins(home, Main, false); len(dry) != 1 || dry[0] != "2026-12-01T09:00 rule A" {
		t.Fatalf("dry run: %q", dry)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "pinned.log")); string(b) != pins {
		t.Fatalf("dry run changed pinned.log: %q", b)
	}
	gone, err := DuplicatePins(home, Main, true)
	left, _ := os.ReadFile(filepath.Join(home, "pinned.log"))
	if err != nil || len(gone) != 1 || string(left) != "2026-12-02T09:00 rule B\n2026-12-03T09:00 rule A\n" {
		t.Fatalf("apply: %q, %v, left %q", gone, err, left)
	}
}
