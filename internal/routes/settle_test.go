package routes

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestSettle(t *testing.T) {
	t.Setenv("FLEET_CONFIG", "/nonexistent/fleet-config.toml")
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	tests := []struct {
		name, card  string
		settled     []Settled
		want, avoid []string
	}{
		{
			name:    "due default settles, plain question stays",
			card:    "updated = \"2026-11-24\"\nunresolved = [\"Which dir? Drafted default: keep conf L.\", \"Who owns it?\"]\n",
			settled: []Settled{{"r", "Which dir?", "keep conf L."}},
			want:    []string{`unresolved = ["Who owns it?"]`, `updated = "2026-11-24"`},
			avoid:   []string{"Drafted"},
		},
		{
			name:    "last entry settled drops the key",
			card:    "updated = \"2026-11-10\"\nunresolved = [\"Q? Drafted default: D\"]\n",
			settled: []Settled{{"r", "Q?", "D"}},
			avoid:   []string{"unresolved"},
		},
		{
			name: "under seven days stays",
			card: "updated = \"2026-11-25\"\nunresolved = [\"Q? Drafted default: D\"]\n",
			want: []string{"Drafted default: D"},
		},
		{
			name: "no date stays",
			card: "unresolved = [\"Q? Drafted default: D\"]\n",
			want: []string{"Drafted default: D"},
		},
		{
			name: "empty default stays",
			card: "updated = \"2026-11-01\"\nunresolved = [\"Q? Drafted default:  \"]\n",
			want: []string{"Drafted default:"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(Path(home), []byte("[route.r]\ndir = \"/a\"\n"+tc.card), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := Settle(home, now)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.settled) {
				t.Fatalf("settled %+v, want %+v", got, tc.settled)
			}
			for i := range got {
				if got[i] != tc.settled[i] {
					t.Fatalf("settled %+v, want %+v", got[i], tc.settled[i])
				}
			}
			b, _ := os.ReadFile(Path(home))
			for _, w := range tc.want {
				if !strings.Contains(string(b), w) {
					t.Errorf("file lacks %q:\n%s", w, b)
				}
			}
			for _, a := range tc.avoid {
				if strings.Contains(string(b), a) {
					t.Errorf("file still has %q:\n%s", a, b)
				}
			}
			if again, err := Settle(home, now); err != nil || len(again) != 0 {
				t.Fatalf("second run settled %+v %v, want nothing", again, err)
			}
		})
	}
}
