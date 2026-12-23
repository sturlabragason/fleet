package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An account with `contexts` takes no agent whose dir is in another task
// context, whatever named the profile: an explicit spawn, a route, the
// queue drain, wake or resume (ADR-354).
func TestAccountScopeRefusesOtherContexts(t *testing.T) {
	f := accountFleet(t)
	work, own := t.TempDir(), t.TempDir()
	cfg := "[defaults]\nmax_working = 0\n\n[account.acct-a]\ncontexts = [\"personal\"]\n\n" +
		"[integrations.task.contexts]\nwork = \"" + work + "\"\npersonal = \"" + own + "\"\n"
	if err := os.WriteFile(os.Getenv("FLEET_CONFIG"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(work+".wt", "a1")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, profile, dir, refuse string
	}{
		{"w1", "cat1", work, "account acct-a takes only personal; " + work + " is in context work"},
		{"w2", "cat1", wt, "context work"},
		{"p1", "cat1", own, ""},
		{"b1", "cat2", work, ""}, // acct-b has no contexts: unscoped
	} {
		_, err := f.SpawnWith(SpawnOpts{Worktree: new(bool)}, tc.name, tc.profile, tc.dir, "")
		if tc.refuse == "" && err != nil {
			t.Errorf("%s: refused: %v", tc.name, err)
		}
		if tc.refuse != "" && (err == nil || !strings.Contains(err.Error(), tc.refuse)) {
			t.Errorf("%s: err %v, want it to contain %q", tc.name, err, tc.refuse)
		}
	}
	// The launch every path shares refuses too, so a queued, parked or
	// closed agent recorded before the scope can't start on the account.
	if _, err := f.start("q1", "cat1", f.Profiles["cat1"], work, "", "", "", []string{"cat"}, false, startExtra{}); err == nil || !strings.Contains(err.Error(), "context work") {
		t.Errorf("start: err %v, want a scope refusal", err)
	}
}
