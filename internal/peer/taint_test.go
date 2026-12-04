package peer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaintMarkMergeClear(t *testing.T) {
	home := filepath.Dir(newStore(t).Dir)
	if _, on := TaintOf(home, "main"); on {
		t.Fatal("tainted before any read")
	}
	if err := MarkTainted(home, "main", []string{"bob"}, []string{"m1"}); err != nil {
		t.Fatal(err)
	}
	first, _ := TaintOf(home, "main")
	if err := MarkTainted(home, "main", []string{"carol", "bob"}, []string{"m2"}); err != nil {
		t.Fatal(err)
	}
	tt, on := TaintOf(home, "main")
	if !on || !tt.Since.Equal(first.Since) || strings.Join(tt.Peers, ",") != "bob,carol" || strings.Join(tt.Messages, ",") != "m1,m2" {
		t.Fatalf("merged taint: %+v", tt)
	}
	if fi, err := os.Stat(filepath.Join(home, "peer", "taint", "main.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("taint file: %v %v", fi, err)
	}
	if _, on := TaintOf(home, "print"); on {
		t.Fatal("another admiral tainted")
	}
	if ts := Taints(home); len(ts) != 1 || ts["main"].Admiral != "main" {
		t.Fatalf("Taints: %+v", ts)
	}
	if l := TaintLine(tt); !strings.Contains(l, "from bob, carol since") || (!strings.Contains(l, "fleet peer clear main") || !strings.Contains(l, "confirmed=true")) {
		t.Fatalf("line: %q", l)
	}
	if err := ClearTaint(home, "main"); err != nil {
		t.Fatal(err)
	}
	if _, on := TaintOf(home, "main"); on || len(Taints(home)) != 0 {
		t.Fatal("still tainted after clear")
	}
}

func TestTaintFailsClosed(t *testing.T) {
	home := filepath.Dir(newStore(t).Dir)
	os.MkdirAll(filepath.Join(home, "peer", "taint"), 0o700)
	os.WriteFile(filepath.Join(home, "peer", "taint", "main.json"), []byte("{not json"), 0o600)
	if tt, on := TaintOf(home, "main"); !on || tt.Err == "" {
		t.Fatalf("unreadable record not tainted: %+v", tt)
	}
	for _, bad := range []string{"../x", "", "a/b", ".hidden"} {
		if _, on := TaintOf(home, bad); !on {
			t.Errorf("bad name %q not tainted", bad)
		}
		if err := MarkTainted(home, bad, nil, nil); err == nil {
			t.Errorf("bad name %q marked", bad)
		}
	}
	if err := MarkTainted(home, "main", []string{"bob"}, []string{"m1"}); err != nil {
		t.Fatal(err)
	}
	if tt, on := TaintOf(home, "main"); !on || tt.Err != "" || tt.Since.IsZero() {
		t.Fatalf("re-marked record: %+v", tt)
	}
}

func TestTaintGateCLI(t *testing.T) {
	home := filepath.Dir(newStore(t).Dir)
	boom := func() (pane, error) { panic("no taint must mean no tmux calls") }
	if _, err := taintCaller(home, "fleet spawn", boom, noEnv); err != nil {
		t.Fatal(err)
	}
	MarkTainted(home, "print", []string{"bob"}, []string{"m1"})
	for _, c := range []struct {
		p      pane
		err    error
		refuse bool
	}{
		{pane{who: "an admiral", admiral: "print"}, nil, true},
		{pane{who: "an admiral", admiral: "main"}, nil, false},
		{pane{who: `agent "a1"`}, nil, false},
		{pane{}, nil, false},
		{pane{}, errors.New("ps failed"), true},
	} {
		_, err := taintCaller(home, "fleet spawn", func() (pane, error) { return c.p, c.err }, noEnv)
		if (err != nil) != c.refuse {
			t.Errorf("%+v %v: %v", c.p, c.err, err)
		}
	}
}

func noEnv(string) string { return "" }

func TestTaintGateUnplacedAndMCP(t *testing.T) {
	home := filepath.Dir(newStore(t).Dir)
	MarkTainted(home, "main", []string{"bob"}, []string{"m1"})
	none := func() (pane, error) { return pane{}, nil }
	agentEnv := func(k string) string {
		if k == "COPILOT_CLI" {
			return "1"
		}
		return ""
	}
	fleetTmux := func(k string) string {
		if k == "TMUX" {
			return "/tmp/tmux-1/fleet,1,0"
		}
		return ""
	}
	userTmux := func(k string) string {
		if k == "TMUX" {
			return "/tmp/tmux-1/default,1,0"
		}
		return ""
	}
	for i, env := range []func(string) string{agentEnv, fleetTmux} {
		if _, err := taintCaller(home, "fleet send", none, env); err == nil {
			t.Errorf("unplaced caller %d not refused", i)
		}
	}
	if _, err := taintCaller(home, "fleet send", none, userTmux); err != nil {
		t.Errorf("user's own tmux refused: %v", err)
	}
	adm := func() (pane, error) { return pane{who: "an admiral", admiral: "main"}, nil }
	if err := taintMCP(home, "", "", adm, noEnv); err != nil {
		t.Errorf("own server refused: %v", err)
	}
	if err := taintMCP(home, "print", "", adm, noEnv); err == nil {
		t.Error("server as another admiral allowed")
	}
	if err := taintMCP(home, "", "lead", adm, noEnv); err == nil {
		t.Error("server as an agent allowed")
	}
	if err := taintMCP(home, "", "a1", func() (pane, error) { return pane{who: `agent "a1"`}, nil }, agentEnv); err != nil {
		t.Errorf("agent's own server refused: %v", err)
	}
}
