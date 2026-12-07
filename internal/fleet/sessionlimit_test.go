package fleet

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/status"
)

// The tail Copilot leaves when its session limit stops it, as an ACP
// transcript records it (ADR-314).
var (
	limitNotice = acphost.Entry{Kind: acphost.KindAgent, Text: "Is that intended?Info: " + sessionLimitNotice}
	limitWarn   = acphost.Entry{Kind: acphost.KindAgent, Text: "Warning: Autopilot stopped after repeated turns without successful tool progress."}
	limitIdle   = acphost.Entry{Kind: acphost.KindStatus, Text: "acp:end_turn", Status: "idle"}
)

func TestReadTranscriptSessionLimit(t *testing.T) {
	cases := []struct {
		name string
		es   []acphost.Entry
		want bool
	}{
		{"notice, warning, idle", []acphost.Entry{limitNotice, limitWarn, limitIdle}, true},
		{"prompt after it", []acphost.Entry{limitNotice, {Kind: acphost.KindUser, Text: "go on"}}, true},
		{"tool call after it", []acphost.Entry{limitNotice, {Kind: acphost.KindTool, Title: "go test"}}, false},
		{"text after it", []acphost.Entry{limitNotice, limitWarn, {Kind: acphost.KindAgent, Text: "Done."}}, false},
		{"notice quoted mid-message", []acphost.Entry{{Kind: acphost.KindAgent, Text: "It printed \"" + sessionLimitNotice + "\" twice."}}, false},
		{"warning alone", []acphost.Entry{limitWarn, limitIdle}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			os.MkdirAll(acphost.Dir(home), 0o700)
			writeTranscript(t, home, "a1", c.es...)
			if got := readTranscript(acphost.TranscriptPath(home, "a1"), false).SessionLimit; got != c.want {
				t.Errorf("SessionLimit = %v, want %v", got, c.want)
			}
		})
	}
}

// A session-limited ACP agent shows limited, files one blocked report and
// takes no prompts, until it works without the notice again.
func TestSessionLimitedAgent(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(acphost.Dir(home), 0o700)
	f := &Fleet{Home: home, Store: board.NewStore(home)}
	writeTranscript(t, home, "a1", limitNotice, limitWarn, limitIdle)
	now := time.Now()
	a := &board.Agent{Name: "a1", Driver: board.DriverACP, Status: string(status.Idle)}

	next := sessionLimitStatus(a, f.classifyACP(a, false, "%1", now))
	if next != string(status.Limited) || a.LastLine != SessionLimitLine {
		t.Fatalf("status %q line %q", next, a.LastLine)
	}
	if !sessionLimitTell(a, now) || a.Report == nil || a.Report.State != "blocked" || a.NoReport(now) {
		t.Fatalf("not told: report %+v", a.Report)
	}
	if sessionLimitTell(a, now.Add(time.Second)) {
		t.Error("told twice")
	}

	if err := f.Store.Update(func(b *board.Board) error { b.Agents["a1"] = a; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{acphost.OpPrompt, acphost.OpSteer, acphost.OpSendNow} {
		if _, err := f.acpCall("a1", acphost.Request{Op: op, Text: "x"}); !errors.Is(err, ErrSessionLimit) {
			t.Errorf("%s: err %v, want ErrSessionLimit", op, err)
		}
	}
	if _, err := f.acpCall("a1", acphost.Request{Op: acphost.OpState}); !errors.Is(err, acphost.ErrNoHost) {
		t.Errorf("state: err %v, want it to reach the (missing) host", err)
	}

	writeTranscript(t, home, "a1", acphost.Entry{Kind: acphost.KindTool, Title: "go test"})
	f.classifyACP(a, false, "%1", now.Add(time.Minute))
	if !a.SessionLimit.IsZero() || !a.SessionLimitTold.IsZero() {
		t.Errorf("not cleared by work: %v %v", a.SessionLimit, a.SessionLimitTold)
	}
}
