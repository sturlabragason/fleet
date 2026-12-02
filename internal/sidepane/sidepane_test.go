package sidepane

import (
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func TestBoardBody(t *testing.T) {
	got := boardBody([]*board.Agent{
		{Name: "b", Status: "working", StatusSince: now.Add(-5 * time.Minute), LastLine: "building"},
		{Name: "a", Status: "working", StatusSince: now.Add(-time.Minute)},
		{Name: "c", Status: "idle", StatusSince: now.Add(-2 * time.Hour), LastLine: "done"},
	}, now, 60)
	order := []string{"3 agents", "idle", "c", "2h", "done", "working", "a", "1m", "b", "5m", "building"}
	at := 0
	for _, w := range order {
		i := strings.Index(got[at:], w)
		if i < 0 {
			t.Fatalf("%q not after offset %d in\n%s", w, at, got)
		}
		at += i
	}
	if got := boardBody(nil, now, 60); !strings.Contains(got, "no agents") {
		t.Errorf("empty board = %q", got)
	}
}

func TestCheckFilter(t *testing.T) {
	no := View{Name: "plain"}
	if err := no.checkFilter(nil); err != nil {
		t.Errorf("no filter: %v", err)
	}
	if err := no.checkFilter([]string{"x"}); err == nil {
		t.Error("a view without CheckFilter took a filter")
	}
	calls := 0
	yes := View{Name: "f", CheckFilter: func([]string) error { calls++; return nil }}
	if err := yes.checkFilter([]string{"x"}); err != nil || calls != 1 {
		t.Errorf("CheckFilter = %v after %d calls", err, calls)
	}
}

func TestFit(t *testing.T) {
	got := fit("a\nb\nc\nd\n", 10, 3)
	if got != "a\nb\n… 2 more lines" {
		t.Errorf("fit = %q", got)
	}
	if got := fit("abcdefghij", 5, 0); got != "abcd…" {
		t.Errorf("clip = %q", got)
	}
}

func TestLookup(t *testing.T) {
	if _, err := Lookup("board"); err != nil {
		t.Error(err)
	}
	if _, err := Lookup("sh -c x"); err == nil || !strings.Contains(err.Error(), "views: board") {
		t.Errorf("Lookup unknown = %v", err)
	}
}

func TestRegisterTwice(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a second board view registered")
		}
	}()
	Register(View{Name: "board"})
}
