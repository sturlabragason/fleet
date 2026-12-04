package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mcp"
	"github.com/sturlabragason/fleet/internal/recall"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/threads"
	"github.com/sturlabragason/fleet/internal/tools"
	"github.com/sturlabragason/fleet/internal/web"
)

// The threads CLI (docs/design/threads-peer-deliver.md "Threads"): fleet threads, fleet
// idea (also the Alt-I popup), fleet tree, and its section of fleet day.

const threadsUsageLines = `  fleet threads [--json] [--all] [--ctx C]  your open threads of work, derived from fleet's records: where
                                            you left off, quiet ones, ideas worth a look; --all every thread
                                            and idea one line each; --json the whole view; --ctx only the
                                            threads in your context C (the task CLI's ctx)
  fleet threads show|pause|letgo|reopen|start|stop <id-or-words> [text]
                                            one thread: its card and pending tasks; pause it with its next
                                            step; let it go with a one-line reason (--tasks done|delete|keep
                                            settles its linked tasks); undo; mark it in focus
  fleet threads link <task-uuid> <id-or-words> | unlink <task-uuid>
                                            tie an admiral task or queue item to a thread (fleet_for), or not
  fleet threads page [--out DIR]             publish the private threads page now and print its URL, after
                                            applying what its Send handed over; --out writes it to DIR instead
  fleet idea [text]                         capture an idea (no text: read one line; Alt-I in tmux)
  fleet tree [--mermaid] [--all]            open threads by area, children under their parent: state, next
                                            step, live agent, idle time; --mermaid a mermaid graph
`

// Seams to the threads engine; tests replace them.
var (
	cliThrSnapshot           = threads.Snapshot
	cliThrPark               = threads.Park
	cliThrRelease            = threads.ReleaseTasks
	cliThrLink               = threads.Link
	cliThrReopen             = threads.Reopen
	cliThrAddIdea            = threads.AddIdea
	cliThrStart              = threads.Start
	cliThrStop               = threads.Stop
	cliThrLoad               = threads.Load
	cliStdout      io.Writer = os.Stdout
	cliStdin       io.Reader = os.Stdin
)

func cliThrConfig() threads.Config {
	c := cliThrLoad()
	if c.Cards <= 0 {
		c.Cards = 3
	}
	return c
}

func cliThrView(ctx context.Context) (threads.View, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return cliThrSnapshot(ctx, logx.Home(), time.Now())
}

func cmdThreads(args []string) error {
	if len(args) > 0 && args[0] == "page" {
		return cmdThreadsPage(args[1:])
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return cmdThreadVerb(args[0], args[1:])
	}
	fs := flag.NewFlagSet("threads", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "the whole view as JSON")
	all := fs.Bool("all", false, "every thread and idea, one line each")
	inCtx := fs.String("ctx", "", "only the threads in this context")
	if err := fs.Parse(args); err != nil {
		return err
	}
	v, err := cliThrView(context.Background())
	if err != nil {
		return err
	}
	if *inCtx != "" {
		v = v.InCtx(*inCtx)
	}
	if *asJSON {
		enc := json.NewEncoder(cliStdout)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	if *all {
		fmt.Fprint(cliStdout, renderThreadsAll(v))
		return nil
	}
	fmt.Fprint(cliStdout, renderThreads(v, cliThrConfig().Cards))
	return nil
}

// renderThreads is fleet threads: the counts, where you left off (at most
// cards), quiet ones (at most 3) and ideas worth a look.
func renderThreads(v threads.View, cards int) string {
	var b strings.Builder
	b.WriteString(web.ThreadsHead(v) + "\n")
	brief := mcp.ThreadBrief(v, cards)
	if brief == "" {
		b.WriteString("\nNothing open. fleet threads --all lists closed threads too.\n")
	} else {
		b.WriteString("\n" + strings.TrimRight(brief, "\n") + "\n")
	}
	for _, n := range v.Notes {
		b.WriteString("note: " + n + "\n")
	}
	return b.String()
}

func renderThreadsAll(v threads.View) string {
	var b strings.Builder
	b.WriteString(web.ThreadsHead(v) + "\n")
	for _, t := range v.Threads {
		b.WriteString(mcp.ThreadLine(t, v.Now))
		if t.Reason != "" {
			b.WriteString(" · " + t.Reason)
		}
		b.WriteString("\n")
	}
	if len(v.Ideas) > 0 {
		b.WriteString("\nIdeas:\n")
		for _, i := range v.Ideas {
			mark := ""
			if i.Promoted {
				mark = " ★"
			}
			fmt.Fprintf(&b, "- %s (seen %d×, from %s)%s\n", i.Text, i.Seen, i.From, mark)
		}
	}
	for _, n := range v.Notes {
		b.WriteString("note: " + n + "\n")
	}
	return b.String()
}

// cliFindThread resolves q: an exact id first, then the engine's match.
func cliFindThread(v threads.View, q string) (threads.Thread, error) {
	for _, t := range v.Threads {
		if t.ID == q {
			return t, nil
		}
	}
	if t, ok := v.Find(q); ok {
		return t, nil
	}
	return threads.Thread{}, fmt.Errorf("no thread matches %q; fleet threads --all lists them", q)
}

// threadOp is one fleet threads action on a resolved thread.
type threadOp struct {
	ctx         context.Context
	home        string
	v           threads.View
	t           threads.Thread
	text, tasks string
}

// threadVerbs are the actions that take a thread; link, unlink and help
// are handled before the thread is resolved.
var threadVerbs = map[string]func(threadOp) error{
	"show":   threadShow,
	"pause":  threadPause,
	"park":   threadPause, // the old name
	"letgo":  threadLetGo,
	"reopen": threadSimple(func(ctx context.Context, home, id string) error { return cliThrReopen(ctx, home, id) }, "reopened "),
	"start":  threadSimple(func(ctx context.Context, home, id string) error { return cliThrStart(ctx, home, id) }, "in focus: "),
	"stop":   threadSimple(func(ctx context.Context, home, id string) error { return cliThrStop(ctx, home, id) }, "stopped "),
}

func cmdThreadVerb(verb string, args []string) error {
	switch verb {
	case "link", "unlink":
		return cmdThreadLink(verb, args)
	case "help", "-h", "--help":
		fmt.Fprint(cliStdout, threadsUsageLines)
		return nil
	}
	run, ok := threadVerbs[verb]
	if !ok {
		return fmt.Errorf("fleet threads: unknown action %q (show, pause, letgo, reopen, start, stop, link, unlink)", verb)
	}
	op := threadOp{ctx: context.Background(), home: logx.Home()}
	if verb == "letgo" {
		op.tasks, args = cutValueFlag(args, "--tasks")
	}
	if len(args) == 0 {
		return fmt.Errorf("fleet threads %s: which thread? an id or words of its title", verb)
	}
	v, err := cliThrView(op.ctx)
	if err != nil {
		return err
	}
	op.v = v
	if op.t, op.text, err = cliResolveThread(v, args); err != nil {
		return err
	}
	return run(op)
}

// cliResolveThread finds the thread args name and the text after it. The
// first word is the thread; with only one word there is no text. "fleet
// threads pause login-fix try the retry path" pauses login-fix. When the
// first word matches nothing, all the words may name the thread.
func cliResolveThread(v threads.View, args []string) (threads.Thread, string, error) {
	q, text := args[0], strings.TrimSpace(strings.Join(args[1:], " "))
	t, err := cliFindThread(v, q)
	if err != nil && text != "" {
		if t2, err2 := cliFindThread(v, strings.Join(args, " ")); err2 == nil {
			return t2, "", nil
		}
	}
	return t, text, err
}

func threadShow(op threadOp) error {
	t := op.t
	fmt.Fprintln(cliStdout, strings.TrimRight(threads.Card(t, op.v.Now), "\n"))
	if t.Ctx != "" {
		fmt.Fprintln(cliStdout, "ctx: "+t.Ctx)
	}
	if len(t.Tasks) > 0 {
		fmt.Fprintln(cliStdout, "tasks:")
		for _, k := range t.Tasks {
			fmt.Fprintln(cliStdout, "  "+threads.TaskLine(k))
		}
	}
	for _, e := range t.Evidence {
		fmt.Fprintf(cliStdout, "  %s %s %s %s\n", e.At.Format("2006-01-02 15:04"), e.Kind, e.Ref, e.Text)
	}
	return nil
}

func threadPause(op threadOp) error {
	t, text := op.t, op.text
	if text == "" {
		text = t.Next
	}
	if text == "" {
		return fmt.Errorf("fleet threads pause %s: what is the next step? fleet threads pause %s <next step>", t.ID, t.ID)
	}
	if err := cliThrPark(op.ctx, op.home, t.ID, text); err != nil {
		return err
	}
	fmt.Fprintf(cliStdout, "paused %s · next: %s\n", t.ID, text)
	if t.Live != "" && !t.Parked {
		fmt.Fprintf(cliStdout, "%s still runs on it: fleet park %s to park the agent too\n", t.Live, t.Live)
	}
	return nil
}

func threadLetGo(op threadOp) error {
	id := op.t.ID
	if op.text == "" {
		return fmt.Errorf("fleet threads letgo %s: say why in one line", id)
	}
	if err := cliThrRelease(op.ctx, op.home, id, op.text, op.tasks); err != nil {
		if errors.Is(err, threads.ErrLinkedTasks) {
			return fmt.Errorf("fleet threads letgo %s: %w; add --tasks done|delete|keep", id, err)
		}
		return err
	}
	fmt.Fprintf(cliStdout, "let go of %s: %s\n", id, op.text)
	return nil
}

// threadSimple runs a state change that takes only the thread id and
// prints done followed by the id. do wraps the cliThr* var so a test's
// override is seen at call time.
func threadSimple(do func(ctx context.Context, home, id string) error, done string) func(threadOp) error {
	return func(op threadOp) error {
		if err := do(op.ctx, op.home, op.t.ID); err != nil {
			return err
		}
		fmt.Fprintln(cliStdout, done+op.t.ID)
		return nil
	}
}

// cmdThreadLink is fleet threads link <task-uuid> <thread> and unlink
// <task-uuid>.
func cmdThreadLink(verb string, args []string) error {
	if len(args) == 0 || verb == "link" && len(args) < 2 {
		return errors.New("fleet threads: link <task-uuid> <id-or-words>, or unlink <task-uuid>")
	}
	id := ""
	if verb == "link" {
		id = strings.Join(args[1:], " ")
	}
	if err := cliThrLink(context.Background(), logx.Home(), args[0], id); err != nil {
		return err
	}
	if id == "" {
		fmt.Fprintln(cliStdout, "unlinked "+args[0])
	} else {
		fmt.Fprintf(cliStdout, "linked %s to %s\n", args[0], id)
	}
	return nil
}

// cutValueFlag takes "--name value" or "--name=value" out of args.
func cutValueFlag(args []string, name string) (string, []string) {
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, append(append([]string{}, args[:i]...), args[i+1:]...)
		}
		if a == name && i+1 < len(args) {
			return args[i+1], append(append([]string{}, args[:i]...), args[i+2:]...)
		}
	}
	return "", args
}

// cmdIdea captures an idea; with no text it reads one line (the Alt-I
// popup runs it so).
func cmdIdea(args []string) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "-help") {
		fmt.Fprintln(cliStdout, "usage: fleet idea [text]   (no text: prompt for one line)")
		return nil
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	from := "cli"
	if text == "" {
		from = "popup"
		fmt.Fprint(cliStdout, "idea: ")
		line, err := bufio.NewReader(cliStdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		text = strings.TrimSpace(line)
		if text == "" {
			return nil
		}
	}
	area := ""
	if wd, err := os.Getwd(); err == nil {
		area = recall.Area(wd)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	i, err := cliThrAddIdea(ctx, logx.Home(), text, from, area)
	if err != nil {
		return err
	}
	if from == "cli" {
		if i.Seen > 1 {
			fmt.Fprintf(cliStdout, "idea noted again (seen %d×)\n", i.Seen)
		} else {
			fmt.Fprintln(cliStdout, "idea noted")
		}
	}
	return nil
}

func cmdTree(args []string) error {
	fs := flag.NewFlagSet("tree", flag.ContinueOnError)
	mermaid := fs.Bool("mermaid", false, "a mermaid graph")
	all := fs.Bool("all", false, "closed threads too")
	if err := fs.Parse(args); err != nil {
		return err
	}
	v, err := cliThrView(context.Background())
	if err != nil {
		return err
	}
	if *mermaid {
		fmt.Fprint(cliStdout, web.ThreadsMermaid(v, *all))
		return nil
	}
	fmt.Fprint(theme.Writer(cliStdout), renderTree(v, *all))
	return nil
}

// renderTree draws the tree in fleet's theme: neutral, one accent for
// active threads, no red (docs/style.md).
func renderTree(v threads.View, all bool) string {
	area := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(theme.Text))
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Muted))
	stateStyle := func(s threads.State) lipgloss.Style {
		switch s {
		case threads.Active:
			return lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Select))
		case threads.Quiet, threads.Paused, threads.Parked:
			return lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Subtext0))
		}
		return dim
	}
	var b strings.Builder
	b.WriteString(dim.Render(web.ThreadsHead(v)) + "\n")
	areas := web.ThreadTree(v, all)
	if len(areas) == 0 {
		b.WriteString("\nNothing open.\n")
		return b.String()
	}
	var walk func(n *web.ThreadNode, prefix string, last bool)
	walk = func(n *web.ThreadNode, prefix string, last bool) {
		t := n.T
		branch, cont := "├─ ", "│  "
		if last {
			branch, cont = "└─ ", "   "
		}
		line := prefix + dim.Render(branch) + stateStyle(t.State).Render(fmt.Sprintf("%-7s", t.State)) + " " + t.Title
		var meta []string
		if t.Live != "" {
			l := t.Live
			if t.Parked {
				l += " (parked)"
			}
			meta = append(meta, l)
		}
		if i := web.ThreadIdle(t, v.Now); i != "" {
			meta = append(meta, i)
		}
		if t.ID == v.Focus && t.ID != "" {
			meta = append(meta, "in focus")
		}
		if len(meta) > 0 {
			line += dim.Render(" · " + strings.Join(meta, " · "))
		}
		b.WriteString(line + "\n")
		if t.Next != "" {
			b.WriteString(prefix + dim.Render(cont+"        next: "+t.Next) + "\n")
		}
		for i, k := range n.Kids {
			walk(k, prefix+dim.Render(cont), i == len(n.Kids)-1)
		}
	}
	for _, a := range areas {
		b.WriteString("\n" + area.Render(a.Area) + "\n")
		for i, n := range a.Roots {
			walk(n, "", i == len(a.Roots)-1)
		}
	}
	return b.String()
}

// threadsDay is fleet day's "## Threads": how many are active (and time
// today when timewarrior knows it), quiet ones oldest first and
// ideas worth a look.
func threadsDay(ctx context.Context, o recall.DayOpts) string {
	home := o.Home
	if home == "" {
		home = logx.Home()
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	v, err := cliThrSnapshot(ctx, home, now)
	if err != nil {
		return ""
	}
	return renderThreadsDay(v)
}

func renderThreadsDay(v threads.View) string {
	quiet := v.QuietOnes(3)
	ideas := 0
	for _, i := range v.Ideas {
		if i.Promoted && !i.Archived {
			ideas++
		}
	}
	if v.Active == 0 && len(quiet) == 0 && ideas == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Threads\n")
	var today time.Duration
	for _, t := range v.Threads {
		today += t.Today
	}
	fmt.Fprintf(&b, "Active threads: %d", v.Active)
	if today > 0 {
		fmt.Fprintf(&b, " · %s today", today.Round(time.Minute))
	}
	b.WriteString("\n")
	shown := 0
	for _, t := range v.Threads {
		if t.State == threads.Active && shown < 3 {
			b.WriteString("- " + mcp.ThreadLine(t, v.Now) + "\n")
			shown++
		}
	}
	if v.Active > shown {
		fmt.Fprintf(&b, "… %d more: fleet threads\n", v.Active-shown)
	}
	if len(quiet) > 0 {
		b.WriteString("Quiet (resume, pause or let go):\n")
		for _, t := range quiet {
			b.WriteString("- " + mcp.ThreadLine(t, v.Now) + "\n")
		}
	}
	if ideas > 0 {
		b.WriteString("Ideas worth a look:\n")
		n := 0
		for _, i := range v.Ideas {
			if i.Promoted && !i.Archived && n < 3 {
				fmt.Fprintf(&b, "- %s (seen %d×)\n", i.Text, i.Seen)
				n++
			}
		}
	}
	return b.String()
}

// ideaPopupArgs is the Alt-I popup: one line, opened in the pane's dir so
// the idea gets its area.
func ideaPopupArgs(exe string) []string {
	return []string{"display-popup", "-E", "-b", "rounded", "-w", "70", "-h", "3",
		"-d", "#{pane_current_path}", "-T", " idea · ⏎ saves ", tools.Quote(exe) + " idea"}
}

func init() {
	register(extension{
		Name:     "threads",
		Commands: map[string]func([]string) error{"threads": cmdThreads, "idea": cmdIdea, "tree": cmdTree},
		Usage: func(u string) string {
			return insertBefore(u, "  fleet changes [--json]", threadsUsageLines)
		},
		Tmux: func(f *fleet.Fleet) [][]string {
			return [][]string{append([]string{"bind-key", "-n", "M-I"}, ideaPopupArgs(f.Exe)...)}
		},
	})
	recall.Register(recall.Extension{Name: "threads", Day: threadsDay})
}
