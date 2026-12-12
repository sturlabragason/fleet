package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/canvas"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/web"
)

const canvasUsage = "usage: fleet canvas put FILE [--as NAME] | ls [--json] | open [--url]"

// cmdCanvas runs `fleet canvas` (ADR-332): agents publish visuals to the
// live canvas, the user opens it beside the wall.
func cmdCanvas(f *fleet.Fleet, args []string) error {
	if len(args) == 0 {
		return errors.New(canvasUsage)
	}
	sub := map[string]func(*fleet.Fleet, []string) error{"put": canvasPut, "ls": canvasLs, "open": canvasOpen}[args[0]]
	if sub == nil {
		return errors.New(canvasUsage)
	}
	return sub(f, args[1:])
}

// canvasAgent is whose visual this is: the calling agent, else "user".
func canvasAgent(f *fleet.Fleet) string { return cmp.Or(f.Whoami(""), "user") }

func canvasPut(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("canvas put", flag.ContinueOnError)
	as := fs.String("as", "", "name it shows under (default: the file's name)")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New(canvasUsage)
	}
	src := fs.Arg(0)
	data, err := os.ReadFile(src) //nolint:gosec // the caller names its own file
	if err != nil {
		return fmt.Errorf("canvas put: %w", err)
	}
	agent, name := canvasAgent(f), cmp.Or(*as, filepath.Base(src))
	if _, err := canvas.Put(f.Home, agent, name, data); err != nil {
		return err
	}
	fmt.Printf("canvas: %s/%s is live at %s (fleet canvas open shows it)\n", agent, name, canvasBase()+web.CanvasPath)
	return nil
}

func canvasLs(f *fleet.Fleet, args []string) error {
	items, err := canvas.List(f.Home)
	if err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "--json" {
		return printJSON(os.Stdout, items)
	}
	for _, it := range items {
		fmt.Printf("%s  %-16s %s\n", it.Mod.Format("15:04:05"), it.Agent, it.Name)
	}
	return nil
}

// canvasBase is fleet web's base URL as a browser on this machine reaches it.
func canvasBase() string {
	listen := envOr("FLEET_WEB_LISTEN", "127.0.0.1:7777")
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified())) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// canvasOpen opens the canvas through the browser guard, starting fleet web
// in the background when it isn't running; --url prints the URL instead.
func canvasOpen(f *fleet.Fleet, args []string) error {
	ctx := context.Background()
	token, err := web.LoadToken(f.Home)
	if err != nil {
		return err
	}
	if err := ensureWeb(ctx, f); err != nil {
		return err
	}
	u := canvasBase() + web.CanvasPath + "?token=" + token
	if len(args) > 0 && args[0] == "--url" {
		fmt.Println(u)
		return nil
	}
	return cmdBrowserGuard([]string{"xdg-open", u})
}

// ensureWeb starts `fleet web` detached unless something listens on its
// address, then waits up to 5s for it.
func ensureWeb(ctx context.Context, f *fleet.Fleet) error {
	addr := strings.TrimPrefix(canvasBase(), "http://")
	if webUp(ctx, addr) {
		return nil
	}
	// Detached: the server outlives this command, so nothing cancels it. It
	// acts as the user, so it carries no agent identity.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), f.Exe, "web")
	sysx.Detach(cmd)
	var env []string
	for _, e := range sysx.DropOwner(os.Environ()) {
		if !strings.HasPrefix(e, "TMUX_PANE=") {
			env = append(env, e)
		}
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start fleet web: %w", err)
	}
	_ = cmd.Process.Release()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if webUp(ctx, addr) {
			return nil
		}
	}
	return fmt.Errorf("fleet web did not come up on %s; run `fleet web` to see why", addr)
}

func webUp(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
