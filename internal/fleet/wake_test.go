package fleet

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// fakeAdmiral is an admiral pane with an input box: TypeText appends to the
// box, Enter submits it, BSpace deletes one rune.
type fakeAdmiral struct {
	mu        sync.Mutex
	idle      *bool
	noBox     bool
	box       string
	dropEnter int // Enters ignored before one submits, as copilot drops one right after a paste
	submitted []string
	onSubmit  func(string)
	beforeTyp func(a *fakeAdmiral) // runs inside TypeText, before the paste lands
}

// fakeAdm installs a fake admiral on f; submitted lines also go to pasted
// as "%sup <line>".
func fakeAdm(f *Fleet, pasted *[]string, idle *bool) *fakeAdmiral {
	a := &fakeAdmiral{idle: idle}
	if pasted != nil {
		a.onSubmit = func(l string) { *pasted = append(*pasted, "%sup "+l) }
	}
	f.SupPane = func() AdmiralView {
		a.mu.Lock()
		defer a.mu.Unlock()
		return AdmiralView{Pane: "%sup", Idle: *a.idle, Box: !a.noBox, Input: a.box}
	}
	f.TypeText = func(pane, text string) error {
		if a.beforeTyp != nil {
			a.beforeTyp(a)
		}
		a.mu.Lock()
		a.box += text
		a.mu.Unlock()
		return nil
	}
	f.PressKeys = func(pane string, keys ...string) error {
		a.mu.Lock()
		var sub []string
		if len(keys) == 3 && keys[0] == "-l" && keys[1] == "--" {
			a.box += keys[2]
			keys = nil
		}
		for _, k := range keys {
			switch k {
			case "Enter":
				if a.dropEnter > 0 {
					a.dropEnter--
					continue
				}
				a.submitted = append(a.submitted, a.box)
				sub = append(sub, a.box)
				a.box = ""
			case "BSpace":
				if r := []rune(a.box); len(r) > 0 {
					a.box = string(r[:len(r)-1])
				}
			}
		}
		a.mu.Unlock()
		for _, l := range sub {
			if a.onSubmit != nil {
				a.onSubmit(l)
			}
		}
		return nil
	}
	return a
}

func TestWakeNeverTypesOverUserInput(t *testing.T) {
	f, pasted := mailFleet(t)
	a := fakeAdm(f, pasted, new(true))
	a.box = "can we review the fleet? wha"
	f.Report("a", "blocked", "need creds")
	f.DeliverWake()
	if a.box != "can we review the fleet? wha" || len(a.submitted) != 0 {
		t.Fatalf("touched user input: box %q submitted %q", a.box, a.submitted)
	}
	// No box on screen (unknown layout): never type either.
	a.box, a.noBox = "", true
	f.DeliverWake()
	if len(a.submitted) != 0 {
		t.Fatalf("typed without seeing the box: %q", a.submitted)
	}
	a.noBox = false
	f.DeliverWake()
	if want := ReportLine("a", "blocked", "need creds"); len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("submitted %q, want %q", a.submitted, want)
	}
}

func TestWakeCoalescesQueuedReports(t *testing.T) {
	f, pasted := mailFleet(t)
	a := fakeAdm(f, pasted, new(true))
	a.box = "typing"
	f.Report("a", "done", "x")
	f.Report("b", "blocked", "y")
	f.Report("a", "question", "z")
	a.box = ""
	f.DeliverWake()
	want := "[fleet] 3 new reports: a (question), b (blocked). Full text: call fleet_reports."
	if len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("submitted %q, want %q", a.submitted, want)
	}
}

// The user starts typing between the empty-box check and the paste: Enter
// is not pressed and only the pasted line is removed.
func TestWakeEnterGuard(t *testing.T) {
	f, pasted := mailFleet(t)
	GuardWait = 100 * time.Millisecond
	t.Cleanup(func() { GuardWait = 1500 * time.Millisecond })
	a := fakeAdm(f, pasted, new(false))
	f.Report("a", "done", "x")
	*a.idle = true
	a.beforeTyp = func(a *fakeAdmiral) { a.mu.Lock(); a.box = "on the acme sum"; a.mu.Unlock() }
	f.DeliverWake()
	if a.box != "on the acme sum" || len(a.submitted) != 0 {
		t.Fatalf("box %q submitted %q", a.box, a.submitted)
	}
	// Typed after the paste: fleet's line is removed and the user's
	// characters typed again; still no Enter.
	f.Mail().Inbox(mail.Admiral, false, 0)
	a.box, a.beforeTyp = "", nil
	f.TypeText = func(pane, text string) error { a.mu.Lock(); a.box += text + " -- abc"; a.mu.Unlock(); return nil }
	f.Report("b", "done", "y")
	if a.box != " -- abc" || len(a.submitted) != 0 {
		t.Fatalf("typed after: box %q submitted %q", a.box, a.submitted)
	}
	// The box never shows more than the start of the line: removed.
	f.Mail().Inbox(mail.Admiral, false, 0)
	a.box = ""
	f.TypeText = func(pane, text string) error { a.mu.Lock(); a.box += text; a.mu.Unlock(); return nil }
	f.SupPane = func() AdmiralView {
		a.mu.Lock()
		defer a.mu.Unlock()
		in := a.box
		if r := []rune(in); len(r) > 10 {
			in = string(r[:10])
		}
		return AdmiralView{Pane: "%sup", Idle: true, Box: true, Input: in}
	}
	f.Report("c", "done", "z")
	if a.box != "" || len(a.submitted) != 0 {
		t.Fatalf("partial: box %q submitted %q", a.box, a.submitted)
	}
}

// A paste that fails is retried on the next poll.
func TestWakeRetriesFailedPaste(t *testing.T) {
	f, pasted := mailFleet(t)
	a := fakeAdm(f, pasted, new(true))
	ok := f.TypeText
	f.TypeText = func(pane, text string) error { return os.ErrClosed }
	f.Report("a", "blocked", "x")
	f.TypeText = ok
	f.DeliverWake()
	if len(a.submitted) != 1 {
		t.Fatalf("not retried: %q", a.submitted)
	}
}

// The admiral is busy when the report lands and never reads its inbox: the
// wake must be typed as soon as the pane goes idle, and every later report
// must wake it again instead of being swallowed by the first one's claim.
// This is the poll (the watcher's housekeeping) doing the retry.
func TestWakeRetriedWhileReportsStayUnread(t *testing.T) {
	f, pasted := mailFleet(t)
	busy := new(false)
	a := fakeAdm(f, pasted, busy)
	f.Report("a", "done", "x")
	if len(a.submitted) != 0 {
		t.Fatalf("typed into a busy admiral: %q", a.submitted)
	}
	*busy = true
	f.DeliverWake() // the poll
	want := ReportLine("a", "done", "x")
	if len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("not retried when idle: %q", a.submitted)
	}
	// Nothing was read, so the queue stays claimed for that batch; a poll
	// with no new report types nothing more.
	f.DeliverWake()
	if len(a.submitted) != 1 {
		t.Fatalf("woke twice for one report: %q", a.submitted)
	}
	// A second report, with the first still unread, is its own batch.
	f.Report("b", "blocked", "y")
	want = ReportLine("b", "blocked", "y")
	if len(a.submitted) != 2 || a.submitted[1] != want {
		t.Fatalf("second report not delivered: %q", a.submitted)
	}
	// A third while the admiral is busy again, then idle: still delivered.
	*busy = false
	f.Report("a", "question", "z")
	*busy = true
	f.DeliverWake()
	want = ReportLine("a", "question", "z")
	if len(a.submitted) != 3 || a.submitted[2] != want {
		t.Fatalf("third report not delivered: %q", a.submitted)
	}
}

// A wake that was typed but not submitted (the user typed into the box) is
// queued again, not dropped: the next poll with an empty box delivers it.
func TestWakeUnsubmittedIsRequeued(t *testing.T) {
	f, pasted := mailFleet(t)
	GuardWait = 50 * time.Millisecond
	t.Cleanup(func() { GuardWait = 1500 * time.Millisecond })
	a := fakeAdm(f, pasted, new(true))
	a.beforeTyp = func(a *fakeAdmiral) { a.mu.Lock(); a.box = "mid sentence"; a.mu.Unlock() }
	f.Report("a", "done", "x")
	if len(a.submitted) != 0 {
		t.Fatalf("submitted over user input: %q", a.submitted)
	}
	a.mu.Lock()
	a.box, a.beforeTyp = "", nil
	a.mu.Unlock()
	f.DeliverWake()
	want := ReportLine("a", "done", "x")
	if len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("wake dropped instead of requeued: %q", a.submitted)
	}
}

func TestBadge(t *testing.T) {
	f, pasted := mailFleet(t)
	fakeAdm(f, pasted, new(false))
	f.Report("a", "done", "x")
	f.Report("b", "blocked", "y")
	f.Report("a", "progress", "z")
	f.DeliverWake()
	got, _ := f.T.Run("show-options", "-gqv", BadgeOption)
	if strings.TrimSpace(got) != "3 reports: a, b" {
		t.Fatalf("badge %q", got)
	}
	f.Mail().Inbox(mail.Admiral, false, 0)
	f.DeliverWake()
	if got, _ := f.T.Run("show-options", "-gqv", BadgeOption); strings.TrimSpace(got) != "" {
		t.Fatalf("badge after read %q", got)
	}
}

// End to end on a real tmux pane: text typed into the admiral's box is
// never touched; once the box is empty the wake is typed and submitted.
func TestWakeRealPane(t *testing.T) {
	f, _ := mailFleet(t)
	supervisor.Save(f.Home, supervisor.Session{Profile: "cat"}) // patterns "fake"
	pane, err := f.T.Spawn(Session, "main", f.Home, nil, "sh -c 'stty -icanon; printf \"> \"; cat >/dev/null'")
	if err != nil {
		t.Fatal(err)
	}
	f.T.SetPaneOption(pane, "@role", "sup")
	for i := 0; i < 50 && !f.admiralView(board.Main).Idle; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	f.T.SendKeys(pane, "-l", "half typed")
	for i := 0; i < 50 && f.admiralView(board.Main).Input == ""; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	f.Report("a", "blocked", "need creds")
	f.DeliverWake()
	if v := f.admiralView(board.Main); v.Input != "half typed" {
		t.Fatalf("user input changed to %q", v.Input)
	}
	// A fresh admiral with an empty box gets the wake, submitted.
	// Its prompt comes back after each line, as a real input box empties
	// on submit: that is how fleet sees the Enter took.
	f.T.KillPane(pane)
	if pane, err = f.T.Spawn(Session, "main", f.Home, nil, "sh -c 'while printf \"> \"; read l; do echo sent; done'"); err != nil {
		t.Fatal(err)
	}
	f.T.SetPaneOption(pane, "@role", "sup")
	for i := 0; i < 50 && !f.admiralView(board.Main).Idle; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	f.DeliverWake()
	out, _ := f.T.Capture(pane, 0)
	if !strings.Contains(out, "> "+ReportLine("a", "blocked", "need creds")) || f.admiralView(board.Main).Input != "" {
		t.Fatalf("wake not typed and submitted:\n%s", out)
	}
}

// A box fleet types into but can never read back is not typed into for
// ever: after WakeMaxTries it gives up and leaves the report to the badge.
func TestWakeGivesUpAfterMaxTries(t *testing.T) {
	f, pasted := mailFleet(t)
	GuardWait = 20 * time.Millisecond
	t.Cleanup(func() { GuardWait = 1500 * time.Millisecond })
	a := fakeAdm(f, pasted, new(true))
	typed := 0
	f.TypeText = func(pane, text string) error {
		typed++
		a.mu.Lock()
		a.box = "something else entirely"
		a.mu.Unlock()
		return nil
	}
	f.Report("a", "done", "x") // first try
	for range 5 {
		a.mu.Lock()
		a.box = ""
		a.mu.Unlock()
		f.DeliverWake()
	}
	if typed != WakeMaxTries {
		t.Fatalf("typed %d times, want %d", typed, WakeMaxTries)
	}
	if len(a.submitted) != 0 {
		t.Fatalf("submitted %q", a.submitted)
	}
	// The report is still unread and still on the badge.
	if f.UnreadReports() != 1 {
		t.Fatalf("unread %d, want 1", f.UnreadReports())
	}
}

// Only one process types into the admiral pane at a time.
func TestWakeOneTyperAtATime(t *testing.T) {
	f, pasted := mailFleet(t)
	a := fakeAdm(f, pasted, new(true))
	release, ok := f.lockWake(mail.Admiral)
	if !ok {
		t.Fatal("lock not taken")
	}
	if _, held := f.lockWake(mail.Admiral); held {
		release()
		t.Fatal("lock taken twice")
	}
	f.Report("a", "done", "x")
	if len(a.submitted) != 0 {
		t.Fatalf("typed while another process held the pane: %q", a.submitted)
	}
	release()
	f.DeliverWake()
	if len(a.submitted) != 1 {
		t.Fatalf("not delivered after the lock went: %q", a.submitted)
	}
}

// The queue line is the format every build understands: four fields, no
// try counter (that lives in a file of its own), so a fleet from before
// ADR-51 reading this queue during a rollout still types the right line.
func TestParseWakeFormats(t *testing.T) {
	t.Parallel()
	unread := []mail.Msg{{ID: "001"}, {ID: "002"}}
	raw := strings.Join([]string{
		"001\ta\tdone\t[fleet] report from a",
		"002\tb\tblocked\t[fleet] report from b",
		"003\tc\tdone\tread already", // report is no longer unread
		"nonsense",
		"",
	}, "\n")
	got := parseWake([]byte(raw), unread)
	want := []wakeEntry{
		{id: "001", from: "a", state: "done", line: "[fleet] report from a"},
		{id: "002", from: "b", state: "blocked", line: "[fleet] report from b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseWake = %+v, want %+v", got, want)
	}
	e := wakeEntry{id: "002", from: "b", state: "blocked", tries: 2, line: "[fleet] report from b"}
	if l := e.raw(); l != "002\tb\tblocked\t[fleet] report from b" {
		t.Fatalf("raw() = %q", l)
	}
}

// The try counter survives in its own file, so a report typed by one
// process and left unsubmitted is not retried for ever by the next.
func TestWakeTriesPersistAcrossProcesses(t *testing.T) {
	f, _ := mailFleet(t)
	es := []wakeEntry{{id: "001", from: "a", state: "done", tries: 2, line: "x"}}
	f.writeTries(mail.Admiral, es)
	if got := f.readTries(mail.Admiral)["001"]; got != 2 {
		t.Fatalf("tries = %d, want 2", got)
	}
	f.writeTries(mail.Admiral, nil)
	if _, err := os.Stat(f.triesPath(mail.Admiral)); !os.IsNotExist(err) {
		t.Fatalf("counter file outlived the queue: %v", err)
	}
}

// Enter fails after the line is typed (tmux 3.8 refuses send-keys while a
// read-only client is attached): the line must be taken back, or the box
// never reads empty again and every retry waits on it forever.
func TestWakeEnterFailureClearsBox(t *testing.T) {
	f, pasted := mailFleet(t)
	a := fakeAdm(f, pasted, new(true))
	ok := f.PressKeys
	f.PressKeys = func(pane string, keys ...string) error {
		if len(keys) == 1 && keys[0] == "Enter" {
			return os.ErrPermission
		}
		return ok(pane, keys...)
	}
	f.Report("a", "done", "x")
	if a.box != "" || len(a.submitted) != 0 {
		t.Fatalf("after failed Enter: box %q submitted %q", a.box, a.submitted)
	}
	f.PressKeys = ok
	f.DeliverWake()
	if want := ReportLine("a", "done", "x"); len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("not retried: submitted %q, want %q", a.submitted, want)
	}
}

// settleWake sets the coalescing window and a clock offset for one test.
func settleWake(t *testing.T, settle, maxHold time.Duration) *time.Duration {
	t.Helper()
	off := new(time.Duration)
	s, m, n := WakeSettle, WakeMaxHold, wakeNow
	WakeSettle, WakeMaxHold = settle, maxHold
	wakeNow = func() time.Time { return time.Now().Add(*off) }
	t.Cleanup(func() { WakeSettle, WakeMaxHold, wakeNow = s, m, n })
	return off
}

// Reports that land close together wake the admiral once (ADR-93): a fresh
// wake waits until no report has come for WakeSettle, and the poll then
// types one line for all of them.
func TestWakeSettlesBeforeTyping(t *testing.T) {
	f, pasted := mailFleet(t)
	off := settleWake(t, 30*time.Second, time.Hour)
	a := fakeAdm(f, pasted, new(true))
	f.Report("a", "done", "x")
	f.DeliverWake()
	if len(a.submitted) != 0 {
		t.Fatalf("typed before the settle window: %q", a.submitted)
	}
	f.Report("b", "done", "y")
	*off = 29 * time.Second
	f.DeliverWake()
	if len(a.submitted) != 0 {
		t.Fatalf("typed inside the settle window: %q", a.submitted)
	}
	*off = 31 * time.Second
	f.DeliverWake()
	want := "[fleet] 2 new reports: a (done), b (done). Full text: call fleet_reports."
	if len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("submitted %q, want %q", a.submitted, want)
	}
}

// With the shipped settle window a done report reaches an idle admiral
// within seconds; it used to wait 30 s (live, 2026-11-29: the user asked
// about a done report before its wake was typed).
func TestDoneWakeReachesIdleAdmiralInSeconds(t *testing.T) {
	f, pasted := mailFleet(t)
	off := settleWake(t, wakeSettleDefault, wakeMaxHoldDefault)
	a := fakeAdm(f, pasted, new(true))
	f.Report("a", "done", "x")
	*off = 3 * time.Second
	f.DeliverWake()
	if want := ReportLine("a", "done", "x"); len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("submitted %q after 3 s, want %q", a.submitted, want)
	}
}

// Only keys typed into the pane the wake goes to hold it back.
func TestQuietIn(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	cases := []struct {
		name, out, pane string
		want            bool
	}{
		{"no clients", "", "%1", true},
		{"typing in another pane", "1000 %2\n", "%1", true},
		{"typing in the wake's pane", "1000 %2\n999 %1\n", "%1", false},
		{"typed there long ago", "990 %1\n", "%1", true},
		{"any pane counts without one", "1000 %2\n", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := quietIn(c.out, c.pane, now); got != c.want {
				t.Fatalf("quietIn(%q, %q) = %v, want %v", c.out, c.pane, got, c.want)
			}
		})
	}
}

// A steady trickle of reports can't hold the wake back for longer than
// WakeMaxHold, counted from the oldest unannounced one.
func TestWakeMaxHold(t *testing.T) {
	f, pasted := mailFleet(t)
	off := settleWake(t, time.Hour, 2*time.Minute)
	a := fakeAdm(f, pasted, new(true))
	f.Report("a", "done", "x")
	*off = time.Minute
	f.DeliverWake()
	if len(a.submitted) != 0 {
		t.Fatalf("typed before the max hold: %q", a.submitted)
	}
	*off = 2*time.Minute + time.Second
	f.DeliverWake()
	if want := ReportLine("a", "done", "x"); len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("submitted %q, want %q", a.submitted, want)
	}
}

// Copilot can drop an Enter that comes right after the paste, leaving the
// wake in the box; the waker then waits for ever for an empty box (live,
// 2026-11-10). Fleet checks that Enter took and presses it again.
func TestWakeEnterDroppedIsPressedAgain(t *testing.T) {
	f, pasted := mailFleet(t)
	GuardWait = 50 * time.Millisecond
	t.Cleanup(func() { GuardWait = 1500 * time.Millisecond })
	a := fakeAdm(f, pasted, new(true))
	a.dropEnter = 1
	f.Report("a", "done", "x")
	if want := ReportLine("a", "done", "x"); a.box != "" || len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("box %q submitted %q, want %q", a.box, a.submitted, want)
	}
	// Enter never takes: the line is taken back so the box reads empty,
	// and the report stays queued for the next poll.
	f.Mail().Inbox(mail.Admiral, false, 0)
	a.dropEnter = 100
	f.Report("b", "done", "y")
	if a.box != "" || len(a.submitted) != 1 {
		t.Fatalf("Enter never took: box %q submitted %q", a.box, a.submitted)
	}
	a.dropEnter = 0
	f.DeliverWake()
	if want := ReportLine("b", "done", "y"); len(a.submitted) != 2 || a.submitted[1] != want {
		t.Fatalf("not retried: submitted %q", a.submitted)
	}
}

// A wake left in the box by a process that died before pressing Enter is
// fleet's own text: the next poll submits it instead of waiting for an
// empty box that never comes.
func TestWakeLeftInBoxIsResubmitted(t *testing.T) {
	f, pasted := mailFleet(t)
	a := fakeAdm(f, pasted, new(true))
	stale := "[fleet] 3 new reports: a (question), b (done), c (done). Full text: call fleet_reports."
	a.box = stale
	os.MkdirAll(filepath.Dir(f.typedPath(mail.Admiral)), 0o755)
	f.recordTyped(mail.Admiral, stale, "", nil)
	f.DeliverWake()
	if len(a.submitted) != 1 || a.submitted[0] != stale || a.box != "" {
		t.Fatalf("stale wake: box %q submitted %q", a.box, a.submitted)
	}
	// The user's own text that only resembles a wake is never submitted.
	a.box = "[fleet] something the user wrote"
	f.DeliverWake()
	if len(a.submitted) != 1 || a.box != "[fleet] something the user wrote" {
		t.Fatalf("user text: box %q submitted %q", a.box, a.submitted)
	}
}

// A process that died after its paste leaves the line, and its reports off
// the queue and claimed. When Enter will not take, the line goes and the
// reports are queued again, so the next poll still wakes for them.
func TestWakeLeftInBoxRequeuedWhenEnterFails(t *testing.T) {
	f, pasted := mailFleet(t)
	GuardWait = 20 * time.Millisecond
	t.Cleanup(func() { GuardWait = 1500 * time.Millisecond })
	busy := new(false)
	a := fakeAdm(f, pasted, busy)
	f.Report("a", "done", "x") // queued: the admiral is busy
	es := f.takeWake(mail.Admiral)
	prev, ok, err := f.Mail().ClaimWakeUpTo(mail.Admiral, newestID(es))
	if err != nil || !ok || len(es) != 1 {
		t.Fatalf("setup: es %d ok %v err %v", len(es), ok, err)
	}
	line := wakeLineTo(mail.Admiral, es)
	f.recordTyped(mail.Admiral, line, prev, es)
	// The dead process got only part way through taking it back.
	a.box, a.dropEnter, *busy = string([]rune(line)[:20]), 100, true
	f.DeliverWake()
	if len(a.submitted) != 0 {
		t.Fatalf("partial line submitted: %q", a.submitted)
	}
	a.dropEnter = 0
	f.DeliverWake()
	if len(a.submitted) != 1 || a.submitted[0] != line || a.box != "" {
		t.Fatalf("report not woken again: box %q submitted %q", a.box, a.submitted)
	}
}

// A capture that fails right after Enter is no proof the line was
// submitted: fleet keeps looking and presses Enter again.
func TestWakeUnreadableBoxIsNotASubmit(t *testing.T) {
	f, pasted := mailFleet(t)
	GuardWait = 50 * time.Millisecond
	t.Cleanup(func() { GuardWait = 1500 * time.Millisecond })
	a := fakeAdm(f, pasted, new(true))
	a.dropEnter = 1
	view, blank := f.SupPane, false
	f.SupPane = func() AdmiralView {
		if blank {
			blank = false
			return AdmiralView{Pane: "%sup"} // capture failed
		}
		return view()
	}
	press := f.PressKeys
	f.PressKeys = func(pane string, keys ...string) error {
		if len(keys) == 1 && keys[0] == "Enter" {
			blank = true
		}
		return press(pane, keys...)
	}
	f.Report("a", "done", "x")
	if want := ReportLine("a", "done", "x"); a.box != "" || len(a.submitted) != 1 || a.submitted[0] != want {
		t.Fatalf("box %q submitted %q", a.box, a.submitted)
	}
}

// A question or a blocked report has someone waiting on the answer: it is
// not held for the settle window (live, 2026-11-12: a question reached the
// admiral 50 s late, 30 s of it settling).
func TestWakeUrgentSkipsSettle(t *testing.T) {
	for _, state := range []string{"question", "blocked"} {
		f, pasted := mailFleet(t)
		settleWake(t, 30*time.Second, time.Hour)
		a := fakeAdm(f, pasted, new(true))
		f.Report("a", state, "x")
		if want := ReportLine("a", state, "x"); len(a.submitted) != 1 || a.submitted[0] != want {
			t.Fatalf("%s: submitted %q, want %q at once", state, a.submitted, want)
		}
	}
}

// A Copilot CLI admiral (such as gemini-copilot) only wakes when session.json
// names a copilot-pattern profile: if a swap from agy leaves session.json on
// agy, admiralView runs agy's patterns against Copilot's box and never wakes.
func TestAdmiralWakeGeminiCopilotAfterSwap(t *testing.T) {
	f, _ := mailFleet(t)
	settleWake(t, 0, 0)
	toolsTOML := `[cat]
command = "sh"
args = ["-c", "cat"]
patterns = "fake"
[agy]
command = "sh"
patterns = "agy"
[gemini-copilot]
command = "sh"
patterns = "copilot"
`
	if err := os.WriteFile(filepath.Join(f.Home, "tools.toml"), []byte(toolsTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	f2, err := New(f.T, f.Home, f.Exe)
	if err != nil {
		t.Fatal(err)
	}
	f = f2
	// Real Copilot CLI (gemini-copilot) idle screen with an empty input box.
	screen := "╻▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄\n┃\n╹▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀\n Interactive · Manual Approval · @ files/sessions · # issues  Gemini 4 Neon\nctx ██████░░ 79% (157k/200k)\n"
	sup, err := f.T.Run("new-window", "-d", "-t", Session, "-n", "main", "-P", "-F", "#{pane_id}", "sh", "-c", "printf '%b' "+strconv.Quote(screen)+"; sleep 300")
	if err != nil {
		t.Fatalf("new-window main: %v", err)
	}
	f.T.SetPaneOption(sup, "@role", "sup")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if out, _ := f.T.Capture(sup, 0); strings.Contains(out, "Gemini 4 Neon") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Stale session.json stamped as agy: agy patterns never match Copilot's box.
	if err := supervisor.Save(f.Home, supervisor.Session{Profile: "agy", PaneID: sup, Generation: 1}); err != nil {
		t.Fatal(err)
	}
	if v := f.admiralView("main"); v.Box {
		t.Fatalf("stale agy profile unexpectedly matched Copilot box: %+v", v)
	}

	// Once session.json records gemini-copilot (patterns = "copilot"), the pane
	// reads idle with an empty input box and DeliverWake types the report.
	if err := supervisor.Save(f.Home, supervisor.Session{Profile: "gemini-copilot", PaneID: sup, Generation: 2}); err != nil {
		t.Fatal(err)
	}
	v := f.admiralView("main")
	if !v.Idle || !v.Box || v.Input != "" {
		t.Fatalf("gemini-copilot view = %+v, want Idle=true Box=true Input=\"\"", v)
	}
	var typed string
	f.TypeText = func(pane, text string) error {
		typed = text
		return nil
	}
	f.PressKeys = func(pane string, keys ...string) error { return nil }
	f.Report("a", "done", "ready")
	if want := ReportLine("a", "done", "ready"); typed != want {
		t.Fatalf("typed = %q, want %q", typed, want)
	}
}
