package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sturlabragason/fleet/internal/acphost"
	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/selfexe"
	"github.com/sturlabragason/fleet/internal/spend"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/todo"
	"golang.org/x/term"
)

const acpHostUsage = "usage: fleet acp-host <name> [--dir D] [--session ID] [--prompt-file F] [--copilot-events] [--mode M] [--mcp JSON] [--meta JSON] [--unset-env A,B] [--profile P] [--model M] [--admiral] -- <argv...>"

// cmdACPHost runs one ACP agent in this terminal (its tmux window) until it
// is stopped or its child exits (DESIGN §7d, ADR-74).
func cmdACPHost(args []string) error {
	if len(args) == 0 || args[0] == "" || args[0][0] == '-' {
		return fmt.Errorf("%s", acpHostUsage)
	}
	name := args[0]
	fs := flag.NewFlagSet("acp-host", flag.ContinueOnError)
	dir := fs.String("dir", "", "the agent's working dir")
	session := fs.String("session", "", "resume or load this session")
	promptFile := fs.String("prompt-file", "", "send this file's text as the first prompt (the file is removed once sent)")
	copilotEvents := fs.Bool("copilot-events", false, "opt in to Copilot's session events")
	mode := fs.String("mode", "", "session mode to set (session/set_mode) after the session starts")
	mcpJSON := fs.String("mcp", "", `MCP servers for the session, as {"mcpServers":{...}} with stdio servers`)
	metaJSON := fs.String("meta", "", "_meta object for session/new, load and resume (claude-agent-acp options)")
	unset := fs.String("unset-env", "", "comma-separated variables the agent must not inherit")
	profile := fs.String("profile", "", "the fleet profile, shown in the pane's header")
	model := fs.String("model", "", "the model the session must run, switched over ACP when the agent names another (ADR-112)")
	admiral := fs.Bool("admiral", false, "the admiral's host: its permission requests are answered only in this pane (ADR-227)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	argv := fs.Args()
	if len(argv) == 0 {
		return fmt.Errorf("%s", acpHostUsage)
	}
	mcp, err := acphost.ParseMCP(*mcpJSON)
	if err != nil {
		return err
	}
	meta, err := hostMeta(*metaJSON)
	if err != nil {
		return err
	}
	// A second host for the same agent must fail before it eats the first
	// prompt that belongs to the running one's spawn.
	if _, err := acphost.Call(logx.Home(), name, acphost.Request{Op: acphost.OpState}, 500*time.Millisecond); err == nil {
		return fmt.Errorf("acp-host: %s: a host is already running", name)
	}
	prompt, sent, err := hostPrompt(*promptFile)
	if err != nil {
		return err
	}
	logx.Init()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	defer stop()
	cfg := acphost.Config{
		Home: logx.Home(), Name: name, Dir: *dir, Argv: argv, Env: acphost.FilterEnv(os.Environ(), splitEnvList(*unset)),
		SessionID: *session, Prompt: prompt, OnPromptSent: sent, CopilotEvents: *copilotEvents,
		Mode: *mode, Model: *model, MCP: mcp, Meta: meta, Profile: *profile, Admiral: *admiral,
		Out: os.Stdout, In: os.Stdin,
	}
	animOn := hostFleetHooks(&cfg)
	defer hostTerminal(ctx, &cfg, animOn)()
	return acphost.Run(ctx, cfg)
}

// hostMeta checks the --meta JSON.
func hostMeta(metaJSON string) (json.RawMessage, error) {
	if metaJSON == "" {
		return nil, nil
	}
	if !json.Valid([]byte(metaJSON)) {
		return nil, fmt.Errorf("acp-host: --meta is not JSON")
	}
	return json.RawMessage(metaJSON), nil
}

// splitEnvList splits the comma-separated --unset-env list.
func splitEnvList(unset string) []string {
	var drop []string
	for k := range strings.SplitSeq(unset, ",") {
		if k = strings.TrimSpace(k); k != "" {
			drop = append(drop, k)
		}
	}
	return drop
}

// hostPrompt reads the --prompt-file text. The file goes only once its
// prompt is with the agent (sent): a host that fails to start leaves it for
// the next one.
func hostPrompt(promptFile string) (prompt string, sent func(), err error) {
	if promptFile == "" {
		return "", nil, nil
	}
	b, err := os.ReadFile(promptFile)
	if err != nil {
		return "", nil, err
	}
	return string(b), func() { _ = os.Remove(promptFile) }, nil
}

// hostFleetHooks wires the host to the fleet: the usage footer reads spend
// as fleet spend does (ADR-151); the user's own prompts go on the agent's
// queue (ADR-164). It returns whether animation is on.
func hostFleetHooks(cfg *acphost.Config) bool {
	f, err := fleet.Open()
	if err != nil {
		return true
	}
	name, profile, admiral := cfg.Name, cfg.Profile, cfg.Admiral
	cfg.OnUserPrompt = func(text string, held bool) {
		if admiral {
			f.AdmiralPrompt(name, text)
			return
		}
		kind := todo.Prompt
		if held {
			kind = todo.Queued
		}
		f.Tweak(name, kind, "user: "+text)
	}
	cfg.Spend = func(sid string) (spend.Spend, bool) {
		return f.SpendOf(&board.Agent{Name: name, Profile: profile, SessionID: sid, Driver: board.DriverACP})
	}
	return f.Prefs.Animation()
}

// hostTerminal gives a terminal the input line: raw key presses, so Esc
// cancels and Ctrl-C never stops the agent (ADR-82). It returns what puts
// the terminal back.
func hostTerminal(ctx context.Context, cfg *acphost.Config, animOn bool) (restore func()) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return func() {}
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return func() {}
	}
	os.Stdout.WriteString(acphost.ScreenOn + acphost.PasteOn + acphost.MouseOn + acphost.FocusOn)
	cfg.Keys = true
	// fleet's tmux titles every pane with the agent and its status.
	cfg.Bordered = os.Getenv("TMUX") != ""
	cfg.Color = theme.Profile(os.Environ())
	cfg.Backdrop = os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	cfg.Still = !animOn || logo.Still(os.Getenv)
	if !cfg.Still {
		cfg.BgSeed = rand.Uint64() | 1
	}
	cfg.Size = func() (int, int) {
		w, h, err := term.GetSize(int(os.Stdout.Fd()))
		if err != nil {
			return 0, 0
		}
		return w, h
	}
	winch := make(chan os.Signal, 1)
	sysx.NotifyResize(winch)
	cfg.Resized = winch
	// The admiral is not an agent: there is nothing to take over.
	if exe, err := selfexe.Path(); err == nil && !cfg.Admiral {
		name := cfg.Name
		cfg.Takeover = func(say func(string)) error { return paneTakeover(ctx, exe, logx.Home(), name, say) }
	}
	return func() {
		signal.Stop(winch)
		os.Stdout.WriteString(acphost.FocusOff + acphost.MouseOff + acphost.PasteOff + acphost.ScreenOff)
		_ = term.Restore(fd, old) // exiting; nothing to do if it fails
	}
}

// paneTakeover runs `fleet takeover <name>` for Ctrl-T in the pane. The
// takeover kills this pane and every process under it, so it runs outside
// the pane's process tree: a shell starts it in the background in a new
// session and exits. Its output goes to a log; if the host is still alive
// when that log fills, the takeover failed and the pane shows why.
func paneTakeover(ctx context.Context, exe, home, name string, say func(string)) error {
	log := filepath.Join(acphost.Dir(home), name+".takeover.log")
	_ = os.Remove(log)
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `"$0" takeover "$1" >"$2" 2>&1 </dev/null &`, exe, name, log)
	sysx.Detach(cmd)
	// The user pressed the key, not the agent: without TMUX_PANE the CLI
	// does not take the call for one from this agent's pane (leaderScope).
	cmd.Env = acphost.FilterEnv(os.Environ(), []string{"TMUX_PANE", sysx.OwnerEnv})
	if err := cmd.Run(); err != nil {
		return err
	}
	go func() {
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
			if b, err := os.ReadFile(log); err == nil && len(strings.TrimSpace(string(b))) > 0 {
				time.Sleep(250 * time.Millisecond) // let it finish writing
				b, _ = os.ReadFile(log)
				say("! " + strings.TrimSpace(string(b)))
				return
			}
		}
	}()
	return nil
}
