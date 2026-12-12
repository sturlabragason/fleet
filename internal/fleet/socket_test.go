package fleet

import "testing"

// FLEET_SOCKET moves fleet to another tmux server only for a fleet-* name;
// anything else stays on "fleet", so a typo can't reach another server.
func TestSocketName(t *testing.T) {
	for _, tc := range []struct{ env, want string }{
		{"", "fleet"},
		{"fleet-test-demo", "fleet-test-demo"},
		{"fleet-dev", "fleet-dev"},
		{"default", "fleet"},
		{"fleet", "fleet"},
		{"fleet-../x", "fleet"},
		{"fleet-a b", "fleet"},
		{"fleet-a\tb", "fleet"},
	} {
		if got := socketName(tc.env); got != tc.want {
			t.Errorf("socketName(%q) = %q, want %q", tc.env, got, tc.want)
		}
	}
}
