package fleet

import (
	"testing"

	"github.com/sturlabragason/fleet/internal/tools"
)

func TestWithWorkerEnv(t *testing.T) {
	base := tools.Profile{Env: map[string]string{"A": "1"}, WorkerEnv: map[string]string{"W": "0"}}
	for _, tc := range []struct {
		name  string
		role  Role
		wantW bool
	}{
		{"worker", Role{}, true},
		{"leader", Role{Leader: true}, false},
		{"interactive", Role{Interactive: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := withWorkerEnv(base, tc.role)
			if _, ok := got.Env["W"]; ok != tc.wantW || got.Env["A"] != "1" {
				t.Fatalf("env = %v, want worker_env %v", got.Env, tc.wantW)
			}
			if _, ok := base.Env["W"]; ok {
				t.Fatal("withWorkerEnv changed the profile's shared env")
			}
		})
	}
}
