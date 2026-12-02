package main

import (
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/tooluse"
)

func TestNoteAgentUse(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	t.Setenv(sysx.OwnerEnv, "")
	noteAgentUse(home, []string{"trix", "retry"}, now) // the user's own: tips count it, not the ledger
	t.Setenv(sysx.OwnerEnv, "w1@"+home)
	for _, args := range [][]string{{"trix", "retry"}, {"ls"}, {"touching", "a.go"}, {}} {
		noteAgentUse(home, args, now)
	}
	calls, err := tooluse.Read(home, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range calls {
		got = append(got, c.Agent+" "+c.Name())
	}
	if len(got) != 2 || got[0] != "w1 cli.trix" || got[1] != "w1 cli.touching" {
		t.Errorf("ledger = %q", got)
	}
}
