package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tools"
)

func TestDraftSurvivesAdmiralRestart(t *testing.T) {
	defer func(w, p, s, r time.Duration) { draftWait, draftPoll, draftSettle, draftRestoreWait = w, p, s, r }(draftWait, draftPoll, draftSettle, draftRestoreWait)
	draftWait, draftPoll, draftSettle, draftRestoreWait = 50*time.Millisecond, time.Millisecond, 20*time.Millisecond, 50*time.Millisecond
	tests := []struct {
		name        string
		boxes       []string // what the old admiral's box shows on each look; the last repeats
		busy        bool     // the old admiral turns busy once its box is empty (the user pressed Enter)
		wantDraft   string
		wantPending bool
		wantSent    bool
		wantTyped   string
	}{
		{"empty box: no wait, nothing kept", []string{""}, false, "", false, false, ""},
		{"fleet's own wake line is not the user's", []string{"[fleet] report from a1"}, false, "", false, false, ""},
		{"user clears while held: saved, not retyped, not sent on", []string{"deploy it", "deploy it now", ""}, false, "deploy it now", false, false, ""},
		{"user submits while held: handed to the new admiral", []string{"deploy it", "deploy it now", ""}, true, "deploy it now", false, true, ""},
		{"still typed at the deadline: moved to the new admiral", []string{"half a thought"}, false, "half a thought", true, false, "half a thought"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := testFleet(t)
			i := 0
			f.SupPane = func() fleet.AdmiralView {
				in := tt.boxes[min(i, len(tt.boxes)-1)]
				i++
				return fleet.AdmiralView{Pane: "%sup", Box: true, Input: in, Idle: in != "" || !tt.busy}
			}
			d := holdForDraft(f, supervisor.Main)
			if d.Text != tt.wantDraft || d.Pending != tt.wantPending || d.Sent != tt.wantSent {
				t.Fatalf("hold = %+v; want %q, pending %v, sent %v", d, tt.wantDraft, tt.wantPending, tt.wantSent)
			}
			boot := bootPrompt(d)
			if carried := boot != supervisor.BootPrompt; carried != tt.wantSent || !strings.HasPrefix(boot, supervisor.BootPrompt) || (carried && !strings.Contains(boot, "> "+tt.wantDraft+"\n(copied off the screen")) {
				t.Errorf("boot prompt %q: carries the text = %v, want %v", boot, carried, tt.wantSent)
			}
			// The new admiral's box starts empty.
			f.SupPane = func() fleet.AdmiralView { return fleet.AdmiralView{Pane: "%sup", Box: true} }
			typed := ""
			f.TypeText = func(_, text string) error { typed = text; return nil }
			restoreDraft(f, supervisor.Main, d)
			if typed != tt.wantTyped {
				t.Errorf("typed %q, want %q", typed, tt.wantTyped)
			}
			saved, _ := filepath.Glob(filepath.Join(f.Home, "drafts", supervisor.Main+"-*.txt"))
			if tt.wantDraft == "" {
				if len(saved) != 0 {
					t.Errorf("saved %v for an empty box", saved)
				}
				return
			}
			if len(saved) != 1 {
				t.Fatalf("saved %v", saved)
			}
			if b, _ := os.ReadFile(saved[0]); string(b) != tt.wantDraft+"\n" {
				t.Errorf("saved %q", b)
			}
		})
	}
}

func TestBootPromptCarriesUnanswered(t *testing.T) {
	tests := []struct {
		name  string
		d     draft
		want  []string
		count string // text that must appear exactly once
	}{
		{"nothing to carry", draft{}, nil, ""},
		{"queued message the old admiral never answered", draft{Unanswered: []string{"still waiting for the amounts\nall at 1150"}},
			[]string{"## Last user messages", "> still waiting for the amounts\n> all at 1150"}, "still waiting"},
		{"sent during the hold and also in the session: once", draft{Unanswered: []string{"deploy it now"}},
			[]string{"> deploy it now"}, "deploy it no"},
		{"sent during the hold, not in the session yet", draft{Copies: []screenCopy{{Text: "deploy it"}}, Unanswered: []string{"earlier"}},
			[]string{"> earlier", "> deploy it\n(copied off the screen"}, "deploy it"},
		{"sent during the hold, an older message shares its start", draft{Copies: []screenCopy{{Text: "ok"}}, Unanswered: []string{"ok but check first", "later"}},
			[]string{"> ok\n(copied off the screen"}, ""},
		{"too long for the launch command: named file", draft{Unanswered: []string{"long"}, UnansweredFile: "/x/main-unanswered.md"},
			[]string{"## Last user messages", "Read it with fleet_brief file=/x/main-unanswered.md"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			boot := bootPrompt(tt.d)
			if !strings.HasPrefix(boot, supervisor.BootPrompt) {
				t.Fatalf("boot prompt %q lost the boot text", boot)
			}
			if tt.want == nil && boot != supervisor.BootPrompt {
				t.Errorf("boot prompt %q carries something", boot)
			}
			for _, w := range tt.want {
				if !strings.Contains(boot, w) {
					t.Errorf("boot prompt %q lacks %q", boot, w)
				}
			}
			if tt.count != "" && strings.Count(boot, tt.count) != 1 {
				t.Errorf("boot prompt %q has %q %d times", boot, tt.count, strings.Count(boot, tt.count))
			}
		})
	}
}

func TestWithUnanswered(t *testing.T) {
	long := strings.Repeat("it's ", 100)
	tests := []struct {
		name     string
		msgs     []string
		wantN    int
		wantFile bool
	}{
		{"short: inline", []string{"still waiting for the amounts"}, 1, false},
		{"fleet's own lines are not carried", []string{"[fleet] report from a1", supervisor.BootPrompt}, 0, false},
		{"too long for tmux: in a file", []string{long}, 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := []string{`{"type":"assistant.message","data":{"content":"ok"}}`}
			for _, m := range tt.msgs {
				b, _ := json.Marshal(map[string]any{"type": "user.message", "data": map[string]string{"content": m}})
				events = append(events, string(b))
			}
			f := sessionFleet(t, "0123456789abcdef", events...)
			d := withUnanswered(f, supervisor.Main, "0123456789abcdef", draft{})
			if len(d.Unanswered) != tt.wantN || (d.UnansweredFile != "") != tt.wantFile {
				t.Fatalf("got %d messages, file %q; want %d, file %v", len(d.Unanswered), d.UnansweredFile, tt.wantN, tt.wantFile)
			}
			boot := bootPrompt(d)
			if len(boot)+16*strings.Count(boot, "'") > len(supervisor.BootPrompt)+maxInline+2 {
				t.Errorf("boot prompt is %d bytes, too long for the launch command", len(boot))
			}
			if tt.wantFile {
				if b, _ := os.ReadFile(d.UnansweredFile); !strings.Contains(string(b), "it's") {
					t.Errorf("file %s lacks the message", d.UnansweredFile)
				}
			}
		})
	}
}

// sessionFleet is a test fleet whose main admiral runs session id, with
// events as its Copilot transcript.
func sessionFleet(t *testing.T, id string, events ...string) *fleet.Fleet {
	t.Helper()
	f := testFleet(t)
	store := t.TempDir()
	f.Profiles = map[string]tools.Profile{"copilot": {Name: "copilot", SessionPath: store + "/{id}"}}
	if err := os.MkdirAll(filepath.Join(store, id), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, id, "events.jsonl"), []byte(strings.Join(events, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := supervisor.SaveOf(f.Home, supervisor.Main, supervisor.Session{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestHoldWaitsForTurn(t *testing.T) {
	defer func(w, p, s time.Duration) { draftWait, draftPoll, draftSettle = w, p, s }(draftWait, draftPoll, draftSettle)
	draftWait, draftPoll, draftSettle = 200*time.Millisecond, time.Millisecond, 5*time.Millisecond
	waitCall := `{"type":"tool.execution_start","data":{"toolCallId":"w","toolName":"fleet-fleet_wait","arguments":{}}}`
	tests := []struct {
		name      string
		busyLooks int // the admiral shows busy for this many looks; -1 = always
		events    []string
		wantBusy  bool
		wantLooks func(int) bool
	}{
		{"idle: no wait", 0, nil, false, func(n int) bool { return n <= 2 }},
		{"mid-turn, then done: waits for the turn", 10, nil, false, func(n int) bool { return n > 10 }},
		{"mid-turn past the deadline: marked busy", -1, nil, true, func(int) bool { return true }},
		{"blocked in fleet_wait: no wait", -1, []string{waitCall}, false, func(n int) bool { return n <= 3 }},
		{"a dialog, neither idle nor working: no wait", -2, nil, false, func(n int) bool { return n <= 2 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := sessionFleet(t, "0123456789abcdef", tt.events...)
			looks := 0
			f.SupPane = func() fleet.AdmiralView {
				looks++
				idle := tt.busyLooks >= 0 && looks > tt.busyLooks
				return fleet.AdmiralView{Pane: "%sup", Box: true, Idle: idle, Working: !idle && tt.busyLooks != -2}
			}
			d := holdForDraft(f, supervisor.Main)
			if d.Busy != tt.wantBusy || d.Text != "" || !tt.wantLooks(looks) {
				t.Errorf("hold = %+v after %d looks; want busy %v", d, looks, tt.wantBusy)
			}
		})
	}
}

// TestCarryOverAfterHandoff replays a restart where the old admiral kept
// working after its handoff and was cut off mid-call with a message queued.
func TestCarryOverAfterHandoff(t *testing.T) {
	user := func(m string) string { return `{"type":"user.message","data":{"content":"` + m + `"}}` }
	step := `{"type":"assistant.message","data":{"content":""}}`
	call := func(id, tool, args string) string {
		return `{"type":"tool.execution_start","data":{"toolCallId":"` + id + `","toolName":"` + tool + `","arguments":` + args + `}}`
	}
	done := func(id string) string {
		return `{"type":"tool.execution_complete","data":{"toolCallId":"` + id + `","success":true}}`
	}
	f := sessionFleet(t, "0123456789abcdef",
		step, call("h", "fleet-fleet_handoff", `{"summary":"all quiet"}`), done("h"),
		user("give me a plan first"), step, call("s", "fleet-fleet_send", `{"name":"db-agent","text":"urgent: STOP building"}`), done("s"),
		step, call("p", "fleet-fleet_spawn", `{"name":"web","task":"build the page"}`),
		user("but test before the plan"),
	)
	d := withUnanswered(f, supervisor.Main, "0123456789abcdef", draft{Text: "but test before", Sent: true, Users: 1,
		Copies: []screenCopy{{Text: "and read the code"}, {Text: "but test before", Unsure: true}}})
	if d.Sent {
		t.Error("a sent message the transcript has is still marked sent by the restart")
	}
	boot := bootPrompt(d)
	if d.UnansweredFile != "" {
		b, _ := os.ReadFile(d.UnansweredFile)
		boot = string(b)
	}
	for _, w := range []string{
		"> but test before the plan\n(sent while the previous admiral was last working on: fleet_spawn web)",
		"> and read the code\n(copied off the screen",
		`- fleet_handoff (done) <- handoff note written here`,
		`- fleet_send db-agent: "urgent: STOP building" (done)`,
		`- fleet_spawn web: "build the page" (NOT FINISHED)`,
		`- user: "give me a plan first" (seen)`,
	} {
		if !strings.Contains(boot, w) {
			t.Errorf("carry-over lacks %q:\n%s", w, boot)
		}
	}
	if strings.Contains(boot, "> but test before\n") {
		t.Errorf("screen copy carried though the transcript has the message in full:\n%s", boot)
	}
	if m := resumeNote(d); !strings.Contains(m, "fleet_spawn web") || !strings.Contains(m, "last 1 user message") || strings.Contains(m, "but test before the plan") {
		t.Errorf("resume note %q: want the cut-off call and not what the session already has", m)
	}
}

func TestUnlogged(t *testing.T) {
	t.Parallel()
	steps := []sessions.Step{{User: "yes, but skip the tests"}, {Tool: "fleet-fleet_send"}, {User: "and check  the\nlogs please"}}
	tests := []struct {
		name   string
		users  int
		copies []screenCopy
		busy   bool
		want   []string
	}{
		{"an older message sharing the start is not the original", 2, []screenCopy{{Text: "yes"}}, false, []string{"yes"}},
		{"a newer message is, rewrapped and cut short", 1, []screenCopy{{Text: "and check the logs pl"}}, false, nil},
		{"each original is used once", 1, []screenCopy{{Text: "and"}, {Text: "and"}}, false, []string{"and"}},
		{"unsure and not written once the turn ended: cleared", 2, []screenCopy{{Text: "maybe", Unsure: true}}, false, nil},
		{"unsure and the admiral still mid-turn: kept", 2, []screenCopy{{Text: "maybe", Unsure: true}}, true, []string{"maybe"}},
		{"no baseline: kept", -1, []screenCopy{{Text: "maybe", Unsure: true}}, false, []string{"maybe"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, c := range unlogged(steps, tt.users, tt.copies, tt.busy) {
				got = append(got, c.Text)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("unlogged = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHoldSendWhileWorking(t *testing.T) {
	defer func(w, p, s time.Duration) { draftWait, draftPoll, draftSettle = w, p, s }(draftWait, draftPoll, draftSettle)
	draftWait, draftPoll, draftSettle = 200*time.Millisecond, time.Millisecond, 5*time.Millisecond
	f := testFleet(t)
	looks := 0
	f.SupPane = func() fleet.AdmiralView {
		looks++
		in := ""
		if looks <= 3 {
			in = "and test it"
		}
		return fleet.AdmiralView{Pane: "%sup", Box: true, Input: in, Working: looks <= 10, Idle: looks > 10}
	}
	d := holdForDraft(f, supervisor.Main)
	if !d.Sent || d.Busy || len(d.Copies) != 1 || d.Copies[0] != (screenCopy{Text: "and test it", Unsure: true}) {
		t.Errorf("hold = %+v; want one unsure copy, the turn waited out", d)
	}
}

// The handoff is found by its old name and through fleet_admiral (ADR-242).
func TestIsHandoff(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s    sessions.Step
		want bool
	}{
		{sessions.Step{Tool: "mcp__fleet__fleet_handoff"}, true},
		{sessions.Step{Tool: "fleet-fleet_admiral", Action: "handoff"}, true},
		{sessions.Step{Tool: "fleet-fleet_admiral", Action: "list"}, false},
		{sessions.Step{Tool: "fleet-fleet_send"}, false},
	} {
		if got := isHandoff(c.s); got != c.want {
			t.Errorf("%+v: %v, want %v", c.s, got, c.want)
		}
	}
}
