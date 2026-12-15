package main

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/keys"
	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tmux"
)

// The hooks must include pane-focus-in (target slot + cached refresh) next to
// client-resized/client-attached.
func TestConfigureSetsPaneFocusHook(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	configure(&fleet.Fleet{T: c, Exe: "/usr/bin/fleet"})
	// pane-focus-in is a window-scoped hook, so it only shows with -gw.
	// client-resized/client-attached force a real apply; pane-focus-in fires on
	// every pane switch, so it takes the cached path instead.
	for _, h := range []struct{ scope, name, want string }{
		{"-g", "client-resized", "wall apply"},
		{"-g", "client-attached", "wall apply"},
		{"-gw", "pane-focus-in", "wall refresh"},
	} {
		hooks, err := c.Run("show-hooks", h.scope)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for line := range strings.SplitSeq(hooks, "\n") {
			if strings.HasPrefix(line, h.name+"[") {
				found = true
				if !strings.Contains(line, h.want) {
					t.Errorf("%s must run `%s`, got %q", h.name, h.want, line)
				}
			}
		}
		if !found {
			t.Errorf("hook %s is not set", h.name)
		}
	}
}

// DESIGN.md §5e: the pane-focus-in hook makes a focused wall pane the target
// slot, inline, and focusing the overview, the admiral or anything else
// leaves it alone. Runs the configured hook on a real tmux server.
func TestFocusHookSetsTargetForWallPanesOnly(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	ov, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "-x", "200", "-y", "50", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	sup, _ := c.Run("split-window", "-d", "-h", "-t", "f:main", "-P", "-F", "#{pane_id}", "cat")
	w1, _ := c.Run("split-window", "-d", "-h", "-t", "f:main", "-P", "-F", "#{pane_id}", "cat")
	w2, _ := c.Run("split-window", "-d", "-h", "-t", "f:main", "-P", "-F", "#{pane_id}", "cat")
	c.SetPaneOption(ov, "@role", "ov")
	c.SetPaneOption(sup, "@role", "sup")
	c.SetPaneOption(w1, "@role", "wall")
	c.SetPaneOption(w2, "@role", "wall")
	// /bin/true: the hook's `wall refresh` must not run a real fleet here.
	configure(&fleet.Fleet{T: c, Exe: "/bin/true"})
	target := func() string {
		out, _ := c.Run("show-options", "-wqv", "-t", "f:main", "@fleet_target")
		return strings.TrimSpace(out)
	}
	// A detached server fires no focus events, so run the hook as tmux would.
	focus := func(p string) {
		t.Helper()
		if _, err := c.Run("set-hook", "-R", "-t", p, "pane-focus-in"); err != nil {
			t.Fatal(err)
		}
	}
	focus(w1)
	if got := target(); got != w1 {
		t.Fatalf("focus wall pane %s: target %q", w1, got)
	}
	focus(ov)
	focus(sup)
	if got := target(); got != w1 {
		t.Errorf("focusing the overview/admiral changed the target to %q", got)
	}
	focus(w2)
	if got := target(); got != w2 {
		t.Errorf("focus wall pane %s: target %q", w2, got)
	}
}

// The target pane's title starts with a bold ▶ in the select colour and the
// "next out" pane's title ends with a dim mark; other panes are unchanged.
func TestBorderFormatTargetAndNextOut(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	var format string
	for _, a := range tmuxCommands(&fleet.Fleet{T: c, Exe: "/bin/true"}) {
		if len(a) == 4 && a[2] == "pane-border-format" {
			format = a[3]
		}
	}
	pane, _ := c.Run("display-message", "-p", "-t", "f:main", "#{pane_id}")
	for k, v := range map[string]string{"@fleet_agent": "a1", "@fleet_glyph": "●", "@fleet_status": "waiting", "@fleet_color": "#f9e2af"} {
		c.SetPaneOption(pane, k, v)
	}
	expand := func() string {
		out, err := c.Run("display-message", "-p", "-t", pane, format)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	plain := expand()
	if strings.Contains(plain, "▶") || strings.Contains(plain, "next out") {
		t.Fatalf("no target, no next out: %q", plain)
	}
	c.Run("set-option", "-w", "-t", "f:main", "@fleet_target", pane)
	got := expand()
	if want := "#[fg=" + theme.Select + "]#[bold]▶#[nobold] #[fg=#f9e2af]● a1"; !strings.Contains(got, want) {
		t.Errorf("target: %q, want it to contain %q", got, want)
	}
	c.Run("set-option", "-w", "-t", "f:main", "@fleet_target", "")
	c.Run("set-option", "-w", "-t", "f:main", "@fleet_next_out", pane)
	got = expand()
	if !strings.HasSuffix(strings.TrimSpace(got), "waiting#[default] #[fg="+theme.Gone+"]· next out#[default]") {
		t.Errorf("next out: %q", got)
	}
	c.Run("set-option", "-w", "-t", "f:main", "@fleet_next_out", "")
	c.SetPaneOption(pane, "@fleet_hud", "ctx 40% · lead admiral")
	if got := expand(); got != plain {
		t.Errorf("hud shows unzoomed: %q, want %q", got, plain)
	}
	c.Run("split-window", "-d", "-t", pane, "cat")
	c.Run("resize-pane", "-Z", "-t", pane)
	if got, want := expand(), "a1#[nobold] #[fg="+theme.Text+"]waiting#[fg="+theme.Muted+"] · ctx 40% · lead admiral"; !strings.Contains(got, want) {
		t.Errorf("zoomed hud: %q, want it to contain %q", got, want)
	}
}

// Every fleet pane runs a program that turns mouse reporting on (Copilot,
// Claude, the overview TUI), so tmux's default drag binding handed the drag to
// the program and copy-mode never started: the drag selected nothing, ADR-28's
// copy-command never ran, and with `mouse on` the terminal made no native
// selection either, so the clipboard stayed empty (ADR-38). The bindings must
// not test mouse_any_flag, and tmux must accept them.
func TestMouseDragSelectsOverAppMouse(t *testing.T) {
	binds := map[string]string{}
	for _, c := range tmuxCommands(&fleet.Fleet{Exe: "/bin/true"}) {
		if len(c) == 4 && c[0] == "bind-key" && c[1] == "-n" {
			binds[c[2]] = c[3]
		}
	}
	for _, k := range mouseSelectKeys {
		v, ok := binds[k]
		if !ok {
			t.Fatalf("%s is not bound", k)
		}
		if strings.Contains(v, "mouse_any_flag") {
			t.Errorf("%s still gives the drag to the pane's program: %q", k, v)
		}
		if !strings.Contains(v, "copy-mode") {
			t.Errorf("%s must start a tmux selection: %q", k, v)
		}
		// The overview acts on the left-button release (ADR-31), which tmux
		// swallows once it takes the drag, so it keeps the old behaviour.
		if !strings.Contains(v, "#{m:ov*,#{@role}}") {
			t.Errorf("%s must leave the overview's clicks alone: %q", k, v)
		}
	}
	if !strings.Contains(binds["DoubleClick1Pane"], "copy-pipe-and-cancel") ||
		!strings.Contains(binds["TripleClick1Pane"], "copy-pipe-and-cancel") {
		t.Error("double and triple click must pipe the word or line to copy-command")
	}

	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	for _, k := range mouseSelectKeys {
		v := binds[k]
		if _, err := c.Run("bind-key", "-n", k, v); err != nil {
			t.Fatalf("tmux rejected the %s binding %q: %v", k, v, err)
		}
		got, err := c.Run("list-keys", "-T", "root")
		if err != nil {
			t.Fatal(err)
		}
		var line string
		for l := range strings.SplitSeq(got, "\n") {
			if strings.Contains(l, " "+k+" ") {
				line = l
			}
		}
		if !strings.Contains(line, "copy-mode") {
			t.Errorf("%s round-tripped as %q", k, line)
		}
	}
}

// TestTmuxBindingsMatchRegistry: every root-table Alt key and every wall
// chord key fleet up binds is in the keys registry, and vice versa.
func TestTmuxBindingsMatchRegistry(t *testing.T) {
	bound, chord := map[string]bool{}, map[string]bool{}
	var statusRight, popup []string
	// An extension's bindings come from its Tmux commands.
	f := &fleet.Fleet{Exe: "/opt/my fleet/fleet"}
	for _, c := range append(tmuxCommands(f), extTmux(f)...) {
		if len(c) > 3 && c[0] == "bind-key" && c[1] == "-n" && strings.HasPrefix(c[2], "M-") {
			bound[c[2]] = true
			if c[2] == keys.HelpTmuxKey {
				popup = c
			}
		}
		if len(c) > 4 && c[0] == "bind-key" && c[1] == "-T" && c[2] == keys.ChordTable {
			chord[c[3]] = true
		}
		if len(c) == 4 && c[0] == "set-option" && c[2] == "status-right" {
			statusRight = c
		}
	}
	reg := keys.TmuxKeys()
	for k := range bound {
		if !reg[k] {
			t.Errorf("tmux binds %s but the keys registry doesn't list it", k)
		}
	}
	for k := range reg {
		if !bound[k] {
			t.Errorf("keys registry lists %s but fleet up doesn't bind it", k)
		}
	}
	regChord := keys.ChordKeys()
	if !reflect.DeepEqual(chord, regChord) {
		t.Errorf("-T %s binds %v, keys registry claims %v", keys.ChordTable, chord, regChord)
	}
	if statusRight == nil || popup == nil {
		t.Fatal("tmuxCommands must set status-right and bind the help popup")
	}
	if !strings.Contains(statusRight[3], "Alt-? all keys") || strings.Contains(statusRight[3], "M-") {
		t.Errorf("status-right %q", statusRight[3])
	}
	if got := popup[len(popup)-1]; popup[3] != "run-shell" || !strings.HasSuffix(got, `"'/opt/my fleet/fleet' keys --popup"`) {
		t.Errorf("popup command %q", got)
	}
}

// The wall border shows a ◆ in the team colour after the agent name, and
// expands exactly as before for a pane without a team.
func TestBorderFormatTeamMark(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	var format string
	for _, a := range tmuxCommands(&fleet.Fleet{T: c, Exe: "/usr/bin/fleet"}) {
		if len(a) == 4 && a[2] == "pane-border-format" {
			format = a[3]
		}
	}
	old := strings.Replace(format, "#{?@fleet_team, #[fg=#{@fleet_team_color}]◆,}", "", 1)
	if format == "" || old == format {
		t.Fatalf("format has no team mark: %q", format)
	}
	pane, _ := c.Run("display-message", "-p", "-t", "f:main", "#{pane_id}")
	for k, v := range map[string]string{"@fleet_agent": "a1", "@fleet_glyph": "●", "@fleet_status": "waiting", "@fleet_color": "#f9e2af"} {
		c.SetPaneOption(pane, k, v)
	}
	expand := func(f string) string {
		out, err := c.Run("display-message", "-p", "-t", pane, f)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got, want := expand(format), expand(old); got != want {
		t.Errorf("no team: got %q, want today's %q", got, want)
	}
	c.SetPaneOption(pane, "@fleet_team", "alpha")
	c.SetPaneOption(pane, "@fleet_team_color", "#89b4fa")
	got := expand(format)
	if !strings.Contains(got, "● a1 #[fg=#89b4fa]◆ #[fg=") || strings.Contains(got, "alpha") {
		t.Errorf("team: %q", got)
	}
}

// The window title and an agent's border name the profile it runs on (ADR-296).
func TestTitleAndBorderShowProfile(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	var border string
	for _, a := range tmuxCommands(&fleet.Fleet{T: c, Exe: "/usr/bin/fleet"}) {
		if len(a) == 4 && a[2] == "pane-border-format" {
			border = a[3]
		}
	}
	pane, _ := c.Run("display-message", "-p", "-t", "f:main", "#{pane_id}")
	expand := func(f string) string {
		t.Helper()
		out, err := c.Run("display-message", "-p", "-t", pane, f)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		opts  map[string]string
		title string
	}{
		{"bare pane", nil, "fleet"},
		{"agent without tag", map[string]string{"@fleet_agent": "a1", "@fleet_status": "idle"}, "a1"},
		{"agent", map[string]string{"@fleet_agent": "a1", "@fleet_status": "idle", "@fleet_profile": "claude-work"}, "a1 · claude-work"},
		{"main admiral", map[string]string{"@role": "sup", "@fleet_admiral_profile": "copilot"}, "admiral main · copilot"},
		{"named admiral", map[string]string{"@role": "sup", "@fleet_admiral_name": "ops", "@fleet_admiral_profile": "claude-personal"}, "admiral ops · claude-personal"},
	} {
		for _, k := range []string{"@role", "@fleet_agent", "@fleet_status", "@fleet_profile", "@fleet_admiral_name", "@fleet_admiral_profile"} {
			c.UnsetPaneOption(pane, k)
		}
		for k, v := range tc.opts {
			c.SetPaneOption(pane, k, v)
		}
		if got := expand(titleFormat); got != tc.title {
			t.Errorf("%s: title %q, want %q", tc.name, got, tc.title)
		}
		if p := tc.opts["@fleet_profile"]; p != "" && !strings.Contains(expand(border), p+" · idle") {
			t.Errorf("%s: border %q lacks %q", tc.name, expand(border), p+" · idle")
		}
	}
}

// Lavender (theme.Select) means "the ▶ target slot" and nothing else, so the
// active pane border and the pane-number overlay must not use it; the active
// pane is told apart by brightness instead (ADR-37).
func TestSelectColourIsTargetOnly(t *testing.T) {
	opts := map[string]string{}
	for _, c := range tmuxCommands(&fleet.Fleet{Exe: "/bin/true"}) {
		if len(c) == 4 && c[0] == "set-option" && c[1] == "-g" {
			opts[c[2]] = c[3]
		}
	}
	for _, o := range []string{"pane-active-border-style", "display-panes-active-colour"} {
		if v, ok := opts[o]; !ok || strings.Contains(v, theme.Select) {
			t.Errorf("%s = %q, must not use the select colour", o, v)
		}
	}
	if !strings.Contains(opts["pane-active-border-style"], theme.Text) {
		t.Errorf("the active border must be the bright neutral: %q", opts["pane-active-border-style"])
	}
	// Unfocused panes recede, but stay a step above the resting Overlay1 so an
	// emphasised pane you are not in is still readable.
	if want := "fg=" + theme.Overlay2 + ",bg=" + theme.Base; opts["window-style"] != want {
		t.Errorf("window-style = %q, want %q", opts["window-style"], want)
	}
	if want := "fg=" + theme.Text + ",bg=" + theme.Base; opts["window-active-style"] != want {
		t.Errorf("window-active-style = %q, want %q", opts["window-active-style"], want)
	}
	if !strings.Contains(targetMark, theme.Select) {
		t.Error("the ▶ target mark must keep the select colour")
	}
}

// A theme swaps the tmux chrome too: the border marks and the window styles
// are rebuilt from the active palette (ADR-55).
func TestTmuxOptionsFollowTheTheme(t *testing.T) {
	t.Cleanup(func() {
		if err := theme.Load(theme.Default); err != nil {
			t.Fatal(err)
		}
	})
	if err := theme.Load("graphite"); err != nil {
		t.Fatal(err)
	}
	opts := map[string]string{}
	for _, c := range tmuxCommands(&fleet.Fleet{Exe: "/bin/true"}) {
		if len(c) == 4 && c[0] == "set-option" && c[1] == "-g" {
			opts[c[2]] = c[3]
		}
	}
	if want := "fg=" + theme.Text + ",bg=" + theme.Base; opts["window-active-style"] != want {
		t.Errorf("window-active-style = %q, want %q", opts["window-active-style"], want)
	}
	if !strings.Contains(targetMark, theme.Select) {
		t.Errorf("the ▶ mark kept a stale colour: %q", targetMark)
	}
}

// With one admiral (@fleet_multi unset) the border title and the status-line
// badge render exactly as they did before several admirals existed. The badge
// leads status-right, so the window tabs after status-left never move when
// it comes and goes (ADR-182).
func TestSingleAdmiralChromeUnchanged(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	var border, left, right string
	for _, a := range tmuxCommands(&fleet.Fleet{T: c, Exe: "/bin/true"}) {
		if len(a) == 4 && a[2] == "pane-border-format" {
			border = a[3]
		}
		if len(a) == 4 && a[2] == "status-left" {
			left = a[3]
		}
		if len(a) == 4 && a[2] == "status-right" {
			right = a[3]
		}
	}
	// The badge is a steady dot: no blink attribute, no background block (ADR-75, ADR-81).
	if strings.Contains(right, "blink") || strings.Contains(right, "bg="+theme.Waiting) {
		t.Errorf("status-right badge blinks: %q", right)
	}
	oldBorder := " #{?#{==:#{@role},sup},#[fg=" + theme.Supervisor + "]#[bold]admiral#[default]#{?@fleet_admiral_profile,#[fg=" + theme.Muted + "] · #{@fleet_admiral_profile}#[default],}#{?@fleet_ctx,#[fg=#{@fleet_ctx_color}] · ctx #{@fleet_ctx}#[default],},#{?#{==:#{@role},ov},#[fg=" + theme.Text + "]#[bold]overview#[default]," + targetMark + "#[fg=#{?@fleet_color,#{@fleet_color},default}]#{@fleet_glyph} #{@fleet_agent}" + pinMark + "#{?@fleet_team, #[fg=#{@fleet_team_color}]◆,} #[fg=" + theme.Muted + "]#{@fleet_status}#[default]" + nextOutMark + "}} "
	oldLeft := "#[fg=" + theme.Crust + ",bg=" + theme.Supervisor + ",bold] " + logo.Plain(logo.Line, false)[0] + " #[default] "
	oldBadge := "#{?" + fleet.BadgeOption + ",#[fg=" + theme.Waiting + "] ● #{" + fleet.BadgeOption + "} #[default] ,}"
	pane, _ := c.Run("display-message", "-p", "-t", "f:main", "#{pane_id}")
	expand := func(f string) string {
		out, err := c.Run("display-message", "-p", "-t", pane, f)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	check := func(what string) {
		t.Helper()
		if got, want := expand(border), expand(oldBorder); got != want {
			t.Errorf("%s border: got %q, want %q", what, got, want)
		}
		if got, want := expand(left), expand(oldLeft); got != want {
			t.Errorf("%s status-left: got %q, want %q", what, got, want)
		}
		if got, want := expand(right), expand(oldBadge); !strings.HasPrefix(got, want) {
			t.Errorf("%s status-right: got %q, want it to start with %q", what, got, want)
		}
	}
	for k, v := range map[string]string{"@fleet_agent": "a1", "@fleet_glyph": "●", "@fleet_status": "waiting", "@fleet_color": "#f9e2af"} {
		c.SetPaneOption(pane, k, v)
	}
	c.SetPaneOption(pane, "@fleet_owner", "print") // stale owner tag must not show
	check("agent")
	c.Run("set-option", "-g", fleet.BadgeOption, "3")
	c.Run("set-option", "-g", fleet.BadgeByOption, "stale")
	check("badge")
	// The status line carries no spend: a usage option left by an older
	// fleet must not show (ADR-97 bar removed).
	c.Run("set-option", "-g", "@fleet_usage", "today $250 │ Copilot 3179% of month")
	check("stale usage")
	c.SetPaneOption(pane, "@role", "sup")
	c.SetPaneOption(pane, "@fleet_admiral_profile", "claude")
	c.SetPaneOption(pane, "@fleet_ctx", "42%")
	c.SetPaneOption(pane, "@fleet_ctx_color", "#a6e3a1")
	c.SetPaneOption(pane, "@fleet_admiral_name", "main")
	c.SetPaneOption(pane, "@fleet_admiral_unread", "2")
	check("admiral")
	// With several admirals the split badge and owner chip appear.
	c.Run("set-option", "-g", fleet.MultiOption, "1")
	c.SetPaneOption(pane, "@role", "")
	c.SetPaneOption(pane, "@fleet_owner_color", "#89b4fa")
	if got := expand(right); !strings.Contains(got, "stale") {
		t.Errorf("multi status-right: %q", got)
	}
	if got := expand(border); !strings.Contains(got, " print ") {
		t.Errorf("multi border: %q", got)
	}
}

func TestWallCmdActQuotesExe(t *testing.T) {
	if got, want := wallCmdAct("/usr/bin/fleet", "reset"), `run-shell -b '/usr/bin/fleet admiral act reset --pane "#{pane_id}"'`; got != want {
		t.Errorf("plain exe changed: %q", got)
	}
	got := wallCmdAct("/opt/my fleet/it's", "pick")
	if !strings.Contains(got, `'\''/opt/my fleet/it'\\'\''s'\''`) && !strings.Contains(got, "my fleet") {
		t.Fatalf("exe not present: %q", got)
	}
	if strings.Contains(got, "-b '/opt/my fleet") {
		t.Errorf("exe with a space is not quoted: %q", got)
	}
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "-n", "main", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	if _, err := c.Run("bind-key", "-n", "M-P", got); err != nil {
		t.Fatalf("tmux rejected %q: %v", got, err)
	}
	out, _ := c.Run("list-keys", "-T", "root")
	if !strings.Contains(out, "my fleet") {
		t.Errorf("binding lost the exe: %s", out)
	}
}

// Alt-r opens the quote picker even in a pane scrolled back into copy mode,
// where tmux's default copy-mode M-r (middle-line) used to win over root.
func TestAltRWorksInCopyMode(t *testing.T) {
	c := &tmux.Client{Socket: fmt.Sprintf("fleet-test-%d", rand.Int63()), Config: "/dev/null"}
	t.Cleanup(func() { c.KillServer() })
	if _, err := c.Run("new-session", "-d", "-s", "f", "cat"); err != nil {
		t.Skip("tmux unavailable")
	}
	for _, cmd := range tmuxCommands(&fleet.Fleet{Exe: "/opt/my fleet/fleet"}) {
		if len(cmd) > 3 && cmd[0] == "bind-key" && (cmd[2] == "M-r" || cmd[3] == "M-r") {
			if _, err := c.Run(cmd...); err != nil {
				t.Fatalf("tmux rejected %q: %v", cmd, err)
			}
		}
	}
	for _, table := range []string{"root", "copy-mode"} {
		out, err := c.Run("list-keys", "-T", table, "M-r")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "admiral act reply") {
			t.Errorf("Alt-r in %s runs %q, not the quote picker", table, out)
		}
	}
	if out, _ := c.Run("list-keys", "-T", "copy-mode", "M-r"); !strings.Contains(out, "cancel") {
		t.Errorf("Alt-r in copy mode must leave copy mode first: %q", out)
	}
}
