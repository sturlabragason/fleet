package recall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// argCass installs a cass that logs each call's args to calls.log and
// answers search with one hit; old makes it reject --mode as cass < 0.12 would.
func argCass(t *testing.T, old bool) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	reject := ""
	if old {
		reject = "case \"$*\" in *--mode*) echo \"error: unexpected argument '--mode' found\" >&2; exit 2;; esac\n"
	}
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n" + reject +
		"case \"$1\" in\nsearch) echo '{\"hits\":[{\"title\":\"t\",\"snippet\":\"s\",\"source_path\":\"/x/a.jsonl\",\"agent\":\"claude\"}]}';;\nstatus) echo '{\"index\":{\"age_seconds\":60}}';;\nesac\n"
	os.WriteFile(filepath.Join(dir, "cass"), []byte(script), 0o755)
	t.Setenv("FLEET_CASS", filepath.Join(dir, "cass"))
	return log
}

func searches(t *testing.T, log string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	var out []string
	for l := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(l, "search ") {
			out = append(out, l)
		}
	}
	return out
}

func TestSessionsCachedLexicalAndReused(t *testing.T) {
	for _, old := range []bool{false, true} {
		log := argCass(t, old)
		home, now := t.TempDir(), time.Now()
		for _, at := range []time.Time{now, now.Add(time.Minute)} {
			hits, age, err := sessionsCached(t.Context(), home, "fan", 0, 5, at)
			if err != nil || len(hits) != 1 || age != time.Minute+at.Sub(now) {
				t.Fatalf("old=%v: hits %v age %v err %v", old, hits, age, err)
			}
		}
		s := searches(t, log)
		want := 1
		if old {
			want = 2 // the --mode try, then the retry without it
		}
		if len(s) != want || !strings.Contains(s[0], "--mode lexical") || old && strings.Contains(s[1], "--mode") {
			t.Fatalf("old=%v: second call within the TTL must come from the cache; searches: %q", old, s)
		}
		if _, _, err := sessionsCached(t.Context(), home, "fan", 0, 5, now.Add(cacheTTL+time.Second)); err != nil || len(searches(t, log)) <= want {
			t.Fatalf("old=%v: an expired entry must search again: %q", old, searches(t, log))
		}
		n := len(searches(t, log))
		DropCache(home)
		if _, _, _ = sessionsCached(t.Context(), home, "fan", 0, 5, now.Add(cacheTTL+2*time.Second)); len(searches(t, log)) <= n {
			t.Fatalf("old=%v: a dropped cache must search again", old)
		}
	}
}

func TestHealth(t *testing.T) {
	for _, tc := range []struct{ status, want string }{
		{`{"health_level":"healthy","index":{"status":"ready"}}`, ""},
		{`{"health_level":"unhealthy","index":{"status":"unverified","reason":"lexical source epoch changed"}}`, "cass health unhealthy, index unverified (lexical source epoch changed)"},
		{`not json`, ""},
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "cass"), []byte("#!/bin/sh\necho '"+tc.status+"'\n"), 0o755)
		t.Setenv("FLEET_CASS", filepath.Join(dir, "cass"))
		if got := Health(t.Context()); got != tc.want {
			t.Errorf("Health(%s) = %q, want %q", tc.status, got, tc.want)
		}
	}
}
