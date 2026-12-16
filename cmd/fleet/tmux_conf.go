package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/keys"
	"github.com/sturlabragason/fleet/internal/logo"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/theme"
	"github.com/sturlabragason/fleet/internal/tools"
)

// configure sets server options, key bindings, hooks and border polish, and
// records which set it applied in chromeOption, for hotApply.
func configure(f *fleet.Fleet) { configureWith(f, append(tmuxCommands(f), extTmux(f)...)) }

// configureWith is configure with the commands already built.
func configureWith(f *fleet.Fleet, cmds [][]string) {
	for _, a := range cmds {
		f.T.Run(a...)
	}
	f.T.Run("set-option", "-g", chromeOption, chromeStamp(cmds))
}

// chromeOption holds the stamp of the tmux commands configure last ran.
const chromeOption = "@fleet_chrome"

// chromeStamp identifies a set of tmux commands: a release that changes an
// option, hook or binding changes it.
func chromeStamp(cmds [][]string) string {
	h := sha256.New()
	for _, a := range cmds {
		for _, s := range a {
			h.Write([]byte(s))
			h.Write([]byte{0})
		}
		h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// hotApply brings a running fleet's tmux server up to this binary without
// `fleet up` (ADR-111): the watcher runs it each time it starts, which
// includes re-exec'ing into a new release (ADR-62). Every command configure
// runs is idempotent, so it only runs when the stamp differs. It reports
// whether it re-applied anything.
func hotApply(f *fleet.Fleet) bool {
	if !f.T.HasSession(fleet.Session) {
		return false
	}
	rethemeWith(f, false)
	cmds := append(tmuxCommands(f), extTmux(f)...)
	cur, _ := f.T.Run("show-options", "-gqv", chromeOption)
	applied := strings.TrimSpace(cur) != chromeStamp(cmds)
	if applied {
		configure(f)
		logx.For("watch").Info("re-applied tmux options for this build", "commands", len(cmds))
	}
	if n := relinkClients(f); n > 0 {
		logx.For("watch").Info("re-attached clients for OSC 8 hyperlinks", "clients", n)
	}
	return applied
}

// hyperlinkTerms is the TERM pattern fleet gives tmux's hyperlinks feature.
const hyperlinkTerms = "xterm*"

// relinkedOption lists the client pids relinkClients already re-attached.
// Renamed when a feature joins the set, so each client is re-attached once more.
const relinkedOption = "@fleet_relinked_extkeys"

type staleClient struct{ name, pid, session string }

// staleLinkClients picks from list-clients output (name, pid, termname,
// termfeatures, session, control mode; tab-separated) the clients that
// should have tmux's hyperlinks feature but lack it, skipping the pids in
// done.
func staleLinkClients(listing, done string) []staleClient {
	skip := map[string]bool{}
	for p := range strings.FieldsSeq(done) {
		skip[p] = true
	}
	var out []staleClient
	for l := range strings.SplitSeq(listing, "\n") {
		c := strings.Split(l, "\t")
		if len(c) < 6 || c[0] == "" || c[4] == "" || c[5] == "1" || skip[c[1]] {
			continue
		}
		if ok, _ := path.Match(hyperlinkTerms, c[2]); !ok {
			continue
		}
		feats := strings.Split(c[3], ",")
		if slices.Contains(feats, "hyperlinks") && slices.Contains(feats, "extkeys") {
			continue
		}
		out = append(out, staleClient{name: c[0], pid: c[1], session: c[4]})
	}
	return out
}

// relinkClients re-attaches, in place, every client that attached before
// fleet set terminal-features[91] and [92] (hyperlinks, extkeys). tmux reads terminal features
// only when a client attaches, so a terminal still attached from an older
// build, or from before the watcher hot-applied the option, gets every OSC 8
// link as plain text: the terminal's own URL detection then stops at the
// row's end and a wrapped URL opens cut off. detach-client -E execs a new
// client in the same process and terminal, so the user sees one redraw. Each
// pid is re-attached at most once, so a terminal tmux will not give the
// feature to is not re-attached on every watcher start.
func relinkClients(f *fleet.Fleet) int {
	out, err := f.T.Run("list-clients", "-F",
		"#{client_name}\t#{client_pid}\t#{client_termname}\t#{client_termfeatures}\t#{client_session}\t#{client_control_mode}")
	if err != nil || strings.TrimSpace(out) == "" {
		return 0
	}
	done, _ := f.T.Run("show-options", "-gqv", relinkedOption)
	stale := staleLinkClients(out, done)
	if len(stale) == 0 {
		return 0
	}
	sock, _ := f.T.Run("display-message", "-p", "#{socket_path}")
	sock = strings.TrimSpace(sock)
	tm, err := exec.LookPath("tmux")
	if sock == "" || err != nil {
		return 0
	}
	n := 0
	for _, c := range stale {
		cmd := "exec env -u TMUX -u TMUX_PANE " + tools.Quote(tm) + " -u -S " + tools.Quote(sock) +
			" attach-session -t " + tools.Quote("="+c.session)
		if _, err := f.T.Run("detach-client", "-t", c.name, "-E", cmd); err != nil {
			continue
		}
		done = strings.TrimSpace(done + " " + c.pid)
		n++
	}
	f.T.Run("set-option", "-g", relinkedOption, done)
	return n
}

// tmuxCommands returns the tmux commands configure runs. Pure, so tests can
// check the key bindings against the keys registry without tmux.
// titleFormat is the terminal title: "admiral <name> · <profile>" on an
// admiral, "<agent> · <profile>" on an agent pane, else "fleet" (ADR-296).
const titleFormat = "#{?#{==:#{@role},sup},admiral #{?@fleet_admiral_name,#{@fleet_admiral_name},main}#{?@fleet_admiral_profile, · #{@fleet_admiral_profile},},#{?@fleet_agent,#{@fleet_agent}#{?@fleet_profile, · #{@fleet_profile},},fleet}}"

func tmuxCommands(f *fleet.Fleet) [][]string {
	exe := tools.Quote(f.Exe)
	// --notify and Silent: a result or error is a tmux message, never view
	// mode over the wall (these run on every focus change and resize).
	wallCmd := func(a string) string { return "run-shell -b '" + tools.Silent(f.Exe+" wall "+a+" --notify") + "'" }
	set := [][]string{
		{"set-option", "-g", "mouse", "on"},
		{"set-option", "-s", "escape-time", "10"},
		// Synchronized output: tmux paints each update in one go, so
		// VTE/Ptyxis (whose TERM tmux does not know has it) stops showing
		// half-drawn frames and a cursor that jumps out of the active pane
		// on every overview repaint. Terminals without it ignore the mode.
		// A fixed index, not -a: `fleet up` runs again on every attach.
		{"set-option", "-s", "terminal-features[90]", "xterm*:sync"},
		// OSC 8 hyperlinks: without this tmux keeps the link in the pane
		// but sends the outer terminal plain text, so a URL wrapped across
		// rows is clickable only up to the line break.
		// tmux applies it only at attach; relinkClients re-attaches older clients.
		{"set-option", "-s", "terminal-features[91]", hyperlinkTerms + ":hyperlinks"},
		// Extended keys: tmux forwards Shift+Enter and other modified keys
		// to a pane that asks for them, so Claude Code adds a newline
		// instead of submitting. "on", not "always": a pane that never asks
		// gets plain keys. Also applied only at attach (relinkClients).
		{"set-option", "-s", "extended-keys", "on"},
		{"set-option", "-s", "terminal-features[92]", hyperlinkTerms + ":extkeys"},
		{"set-option", "-g", "pane-border-status", "top"},
		// The terminal's window title names the focused pane and the
		// profile it runs on, so a glance at the taskbar says which
		// account you type into (ADR-296).
		{"set-option", "-g", "set-titles", "on"},
		{"set-option", "-g", "set-titles-string", titleFormat},
		// Panes learn when they gain and lose focus: an acp pane shows its
		// key hints only while focused (ADR-121).
		{"set-option", "-s", "focus-events", "on"},
		{"set-option", "-g", "pane-border-lines", "heavy"},
		{"set-option", "-g", "pane-border-style", "fg=" + theme.Surface1},
		// Not Select: Lavender means "target slot" and nothing else (ADR-37).
		{"set-option", "-g", "pane-active-border-style", "fg=" + theme.Text},
		{"set-option", "-g", "pane-border-format",
			" #{?#{==:#{@role},sup},#[fg=#{?" + fleet.MultiOption + ",#{@fleet_admiral_color}," + theme.Supervisor + "}]#[bold]admiral#{?" + fleet.MultiOption + ", #{@fleet_admiral_name},}#[default]#{?@fleet_admiral_profile,#[fg=" + theme.Muted + "] · #{@fleet_admiral_profile}#[default],}#{?" + fleet.MultiOption + ",#{?@fleet_admiral_unread,#[fg=" + theme.Waiting + "] · ● #{@fleet_admiral_unread}#[default],},}#{?@fleet_admiral_ext,#[fg=" + theme.Waiting + "] · #{@fleet_admiral_ext}#[default],}#{?@fleet_ctx,#[fg=#{@fleet_ctx_color}] · ctx #{@fleet_ctx}#[default],}#{?@fleet_rc,#[fg=#{@fleet_rc_color}] · rc #{@fleet_rc}#[default],},#{?#{m:ov*,#{@role}},#[fg=" + theme.Text + "]#[bold]overview#[default],#{?#{==:#{@role},side},#[fg=" + theme.Supervisor + "]#[bold]#{@fleet_glyph}#[default]," + hudMark + targetMark + ownerMark + "#[fg=#{?@fleet_color,#{@fleet_color},default}]#{@fleet_glyph} #{@fleet_agent}" + pinMark + noReportMark + "#{?@fleet_team, #[fg=#{@fleet_team_color}]◆,}" + whereMark + " #[fg=" + theme.Muted + "]#{?@fleet_profile,#{@fleet_profile} · ,}#{@fleet_status}#{?@fleet_progress, #{@fleet_progress},}#[default]" + nextOutMark + "}}}} "},
		// Unfocused panes recede one step (Overlay2, 5.8:1 on Base: still
		// readable, so an emphasised pane you are not in stays legible).
		{"set-option", "-g", "window-style", "fg=" + theme.Overlay2 + ",bg=" + theme.Base},
		{"set-option", "-g", "window-active-style", "fg=" + theme.Text + ",bg=" + theme.Base},
		{"set-option", "-g", "status-style", "fg=" + theme.Text + ",bg=" + theme.Mantle},
		{"set-option", "-g", "message-style", "fg=" + theme.Text + ",bg=" + theme.Surface0},
		// Popups and menus (help, preview, pickers, right-click) in the
		// theme, on the panes' ground rather than the terminal's default
		// black; the border and title at least 4.5:1 (popupChrome).
		{"set-option", "-g", "popup-style", popupChrome().text},
		{"set-option", "-g", "popup-border-style", popupChrome().border},
		{"set-option", "-g", "popup-border-lines", "rounded"},
		{"set-option", "-g", "menu-style", popupChrome().text},
		{"set-option", "-g", "menu-selected-style", popupChrome().selected},
		{"set-option", "-g", "menu-border-style", popupChrome().border},
		{"set-option", "-g", "menu-border-lines", "rounded"},
		{"set-option", "-g", "message-command-style", "fg=" + theme.Text + ",bg=" + theme.Surface0},
		{"set-option", "-g", "mode-style", "fg=" + theme.Base + ",bg=" + theme.Select},
		{"set-option", "-g", "copy-mode-match-style", "fg=" + theme.Base + ",bg=" + theme.Waiting},
		{"set-option", "-g", "copy-mode-current-match-style", "fg=" + theme.Base + ",bg=" + theme.WaitingAlt},
		{"set-option", "-g", "display-panes-colour", theme.Overlay0},
		{"set-option", "-g", "display-panes-active-colour", theme.Text},
		{"set-option", "-g", "clock-mode-colour", theme.Supervisor},
		{"set-option", "-g", "status-left", "#[fg=" + theme.Crust + ",bg=" + theme.Supervisor + ",bold] " + logo.Plain(logo.Line, false)[0] + " #[default] "},
		{"set-option", "-g", "status-left-length", "100"},
		{"set-option", "-g", "window-status-separator", ""},
		{"set-option", "-g", "window-status-format", "#[fg=" + theme.Overlay1 + "] #I #W "},
		{"set-option", "-g", "window-status-current-format", "#[fg=" + theme.Crust + ",bg=" + theme.Select + ",bold] #I #W #[default]"},
		// The unread-report badge (ADR-36), a steady ● in the waiting colour (ADR-81), is set by the resident poll: the watcher when live (ADR-75), else the overview.
		// It leads the right-aligned block, so coming and going moves no window tab (ADR-182).
		// A tip (ADR-259) takes the hint's place while one is up.
		{"set-option", "-g", "status-right", statusBadge() + statusTipOrHint(keys.Hint(keys.ScopeTmux, statusRightLen-1)) + " "},
		{"set-option", "-g", "status-right-length", strconv.Itoa(statusRightLen + badgeLen)},
		{"set-hook", "-g", "client-resized", wallCmd("apply")},
		{"set-hook", "-g", "client-attached", wallCmd("apply")},
		// Focusing a wall pane makes it the target slot (DESIGN.md §5e), inline
		// so no process runs per click; the overview and admiral leave it alone.
		// The refresh fires on every pane switch, so it takes the cached path:
		// an unchanged layout string costs one tmux round trip.
		// An agent pane's focus also shows its while-you-were-away recap (ADR-246).
		{"set-hook", "-g", "pane-focus-in", targetHook + " ; " + awayHook(f.Exe) + " ; " + wallCmd("refresh")},
		{"bind-key", "-n", "M-Left", "select-pane", "-L"},
		{"bind-key", "-n", "M-Right", "select-pane", "-R"},
		{"bind-key", "-n", "M-Up", "select-pane", "-U"},
		{"bind-key", "-n", "M-Down", "select-pane", "-D"},
		{"bind-key", "-n", "M-n", wallCmd("next")},
		{"bind-key", "-n", "M-z", "resize-pane", "-Z"},
		{"bind-key", "-n", "M-x", wallCmd("hide-focused")},
		{"bind-key", "-n", "M-X", wallCmd("toggle-all")},
		{"bind-key", "-n", "M-s", wallCmd("sup")},
		{"bind-key", "-n", "M-S", wallCmd("side")},
		{"bind-key", "-n", "M-c", wallCmd("chips")},
		{"bind-key", "-n", "M-v", "run-shell -b '" + tools.Silent(f.Exe+" sidepane fold-toggle") + "'"},
		{"bind-key", "-n", "M-o", "select-pane", "-t", "{marked}"},
		// M-R, M-P and M-r act on the focused admiral, or ask which (DESIGN §6.12).
		{"bind-key", "-n", "M-R", wallCmdAct(f.Exe, "reset")},
		{"bind-key", "-n", "M-P", wallCmdAct(f.Exe, "pick")},
		{"bind-key", "-n", "M-r", wallCmdAct(f.Exe, "reply")},
		// A pane scrolled back is in copy mode, whose own M-r (middle-line) wins over root.
		{"bind-key", "-T", "copy-mode", "M-r", "send-keys -X cancel ; " + wallCmdAct(f.Exe, "reply")},
		append([]string{"bind-key", "-n", keys.HelpTmuxKey}, fitPopup(fitW(keys.PopupWidth()), fitH(keys.PopupHeight()+logo.HeadRows),
			"-T", " fleet keys · / filter · q close ", exe+" keys --popup")...),
		append([]string{"bind-key", "-n", keys.ChangesTmuxKey}, changesPopupArgs(exe)...),
		changesStatusClick(exe),
	}
	for _, p := range []string{"1", "2", "4", "6", "9", "m"} {
		set = append(set, []string{"bind-key", "-n", "M-" + p, wallCmd("preset " + p)})
		// Chord for terminals that grab Alt+digit (Ptyxis/GNOME use it for tabs).
		set = append(set, []string{"bind-key", "-T", "fleetwall", p, wallCmd("preset " + p)})
	}
	// These drags move panes out of the wall order or make untracked panes.
	for _, k := range []string{"M-MouseDrag1Pane", "M-MouseDrag1Border", "C-MouseDrag1Pane"} {
		set = append(set, []string{"unbind-key", "-n", k})
	}
	set = append(set, []string{"bind-key", "-n", "M-w", "switch-client", "-T", "fleetwall", "\\;", "display-message", "wall layout: press 1 2 4 6 9 or m (release Alt first)"})
	cc := hostCopyCommand(f.Exe)
	set = append(set, mouseSelectBindings(cc != "")...)
	if cc != "" {
		set = append(set, []string{"set-option", "-s", "copy-command", cc})
	}
	// Alt-y: the focused agent's or admiral's last command to the clipboard (ADR-329).
	copyLast := "run-shell -b " + tools.Quote(tools.Silent(tools.Quote(f.Exe)+` copy --pane "#{pane_id}"`))
	set = append(set, []string{"bind-key", "-n", "M-y", copyLast},
		[]string{"bind-key", "-T", "copy-mode", "M-y", "send-keys -X cancel ; " + copyLast})
	return set
}

// chrome is the tmux styles of fleet's popups and menus.
type chrome struct{ text, border, selected string }

// popupChrome takes every popup and menu colour from the active theme:
// Text on Base (the panes' ground), a border and title in Overlay2 (or Text
// when Overlay2 is below 4.5:1, WCAG 2.2 SC 1.4.3), and the selected menu
// item inverted, so it doesn't rest on colour alone.
func popupChrome() chrome {
	p := theme.Active()
	return chrome{
		text:     "fg=" + p.Text + ",bg=" + p.Base,
		border:   "fg=" + p.Readable(p.Overlay2) + ",bg=" + p.Base,
		selected: "fg=" + p.Base + ",bg=" + p.Text + ",bold",
	}
}

// mouseSelectBindings makes a left-button drag select text for the clipboard
// in every agent pane (ADR-38). tmux's defaults hand the drag to the pane's
// program whenever it asked for the mouse (`#{mouse_any_flag}`), and every
// fleet pane runs such a program: Copilot, Claude and the overview TUI all
// turn mouse reporting on. With `mouse on` the terminal does not make a
// native selection either, so a drag-select produced nothing to copy and
// ADR-28's copy-command never ran. Dropping the mouse_any_flag test gives the
// drag to tmux; clicks, the wheel and the right-click menu still reach the
// program, which is what the TUIs use. With copied (a copy-command is set),
// each copy says so in a tmux message: the highlight goes on release, and
// with no sign of the copy users fell back to Shift-drag, which crosses into
// the next pane (ADR-329).
func mouseSelectBindings(copied bool) [][]string {
	// Selecting in copy-mode already works, so there the drag keeps going to
	// the mode (send-keys -M); the copy-mode table's MouseDragEnd1Pane runs
	// copy-pipe-and-cancel, which pipes through copy-command. The overview is
	// the other exception: it acts on the left-button release (click a card,
	// ADR-31), and tmux swallows the release once it takes the drag, so a
	// click that slips one cell would do nothing. It holds no text worth
	// copying, so it keeps tmux's old behaviour. ov* is the overview and
	// the two-monitor idle mirror (ov-mirror, ADR-316).
	keep := "if-shell -F '#{||:#{pane_in_mode},#{m:ov*,#{@role}}}' 'send-keys -M' "
	// run-shell -d 0.3 leaves the highlight on screen long enough to see.
	pipe := "send-keys -X copy-pipe-and-cancel"
	if copied {
		pipe += ` ; display-message -d 2500 "` + copiedMessage + `"`
	}
	grab := func(selection string) string {
		return keep + "'copy-mode -H ; send-keys -X " + selection + " ; run-shell -d 0.3 ; " + pipe + "'"
	}
	set := [][]string{
		{"bind-key", "-n", "MouseDrag1Pane", keep + "'copy-mode -M'"},
		{"bind-key", "-n", "DoubleClick1Pane", "select-pane -t = ; " + grab("select-word")},
		{"bind-key", "-n", "TripleClick1Pane", "select-pane -t = ; " + grab("select-line")},
	}
	// A click whose pointer slips a cell or two is a drag to tmux; copying it
	// put stray fragments on the clipboard. A drag that ends within
	// slipCells of its start on the same row is cancelled instead.
	d := "#{e|-:#{selection_end_x},#{selection_start_x}}"
	n := strconv.Itoa(slipCells)
	slip := "#{&&:#{==:#{selection_start_y},#{selection_end_y}},#{&&:#{e|<:" + d + "," + n + "},#{e|>:" + d + ",-" + n + "}}}"
	end := "if-shell -F '" + slip + "' 'send-keys -X cancel' '" + pipe + "'"
	for _, table := range []string{"copy-mode", "copy-mode-vi"} {
		set = append(set, []string{"bind-key", "-T", table, "MouseDragEnd1Pane", end})
	}
	return set
}

// slipCells is how far a click may slip on one row and still not copy.
const slipCells = 3

// copiedMessage confirms a mouse copy and names Alt-y.
const copiedMessage = "copied to the clipboard · Alt-y copies the last command an agent gave you"

// mouseSelectKeys are the root-table keys mouseSelectBindings rebinds.
var mouseSelectKeys = []string{"MouseDrag1Pane", "DoubleClick1Pane", "TripleClick1Pane"}

const statusRightLen = 120 // fits the full tmux hint (keys.Hint ScopeTmux) plus a space

// badgeLen is the room status-right keeps for the badge before the hint:
// fleet.Badge clips its name list to 32 cells, so its text stays under it.
const badgeLen = 50

// statusBadge is the unread-report badge at the start of status-right, in
// the active palette.
func statusBadge() string {
	return "#{?" + fleet.BadgeOption + ",#[fg=" + theme.Waiting + "]#{?#{&&:#{" + fleet.MultiOption + "},#{" + fleet.BadgeByOption + "}},#{" + fleet.BadgeByOption + "}, ● #{" + fleet.BadgeOption + "} }#[default] ,}"
}

// statusTipOrHint is the tip on show (@fleet_tip, ADR-259), clickable to
// hide it for good, else the key hint. Commas in the hint are escaped for
// the conditional.
func statusTipOrHint(hint string) string {
	return "#{?" + fleet.TipOption + ",#[fg=" + theme.Subtext0 + "]#[range=user|" + tipStatusRange + "]#{" + fleet.TipOption + "}#[norange]," +
		"#[fg=" + theme.Overlay1 + "]" + strings.ReplaceAll(clickableChanges(hint), ",", "#,") + "}"
}

// targetHook runs on pane-focus-in: a focused wall pane becomes the target
// slot (@fleet_target on its window).
const targetHook = `if-shell -F '#{==:#{@role},wall}' 'set-option -wF @fleet_target "#{pane_id}"'`

// awayHook runs on pane-focus-in: a focused agent pane shows what changed
// since the user last looked at it, and stamps the look (ADR-246).
func awayHook(exe string) string {
	return `if-shell -F '#{&&:#{==:#{@role},wall},#{@fleet_agent}}' "run-shell -b '` +
		tools.Silent(exe+" away --seen #{@fleet_agent}") + `'"`
}

// The border-title marks carry palette colours, so they are rebuilt whenever
// the active palette changes (ADR-55).
var (
	// targetMark starts the border title of the target pane with a bold ▶ in
	// the select colour; the agent colour that follows still applies.
	targetMark string
	// pinMark follows the agent name on a pinned pane's border (@fleet_pin,
	// DESIGN.md §5e): ⚑ in Overlay1, then the name colour again.
	pinMark string
	// noReportMark follows the pin on the border of an agent that went idle
	// mid-task without a report (@fleet_noreport, ADR-68): … in Waiting, or
	// muted when it is the user's agent ("user").
	noReportMark string
	// nextOutMark ends the title of the pane a card would evict (no target,
	// full wall).
	nextOutMark string
	// whereMark is the badge of an agent that runs off this machine
	// (@fleet_where, ADR-150): "☁ homelab" reversed on Subtext0, a neutral
	// ink no team or status colour uses, before the status word.
	whereMark string
	// ownerMark is the owner chip on an agent's border while several
	// admirals exist (@fleet_owner is only set then, DESIGN §6.12).
	ownerMark string
	// hudMark opens the ghost HUD (ADR-342): a zoomed agent pane whose
	// @fleet_hud the ghost overview set after a dive shows its name, status
	// and the HUD instead of the usual title; the title's closing brace ends
	// it. Without @fleet_hud (classic) the title is unchanged.
	hudMark string
)

func init() {
	theme.OnChange(func() {
		targetMark = "#{?#{==:#{pane_id},#{@fleet_target}},#[fg=" + theme.Select + "]#[bold]▶#[nobold] ,}"
		noReportMark = "#{?#{==:#{@fleet_noreport},1}, #[fg=" + theme.Waiting + "]…#[fg=#{?@fleet_color,#{@fleet_color},default}],}" +
			"#{?#{==:#{@fleet_noreport},user}, #[fg=" + theme.Muted + "]…#[fg=#{?@fleet_color,#{@fleet_color},default}],}"
		pinMark = "#{?@fleet_pin, #[fg=" + theme.Overlay1 + "]⚑#[fg=#{?@fleet_color,#{@fleet_color},default}],}"
		ownerMark = "#{?" + fleet.MultiOption + ",#{?@fleet_owner,#[fg=" + theme.Crust + "#,bg=#{@fleet_owner_color}#,bold] #{@fleet_owner} #[default] ,},}"
		whereMark = "#{?@fleet_where, #[fg=" + theme.Crust + "#,bg=" + theme.Subtext0 + "#,bold] #{@fleet_where} #[default],}"
		nextOutMark = "#{?#{==:#{pane_id},#{@fleet_next_out}}, #[fg=" + theme.Gone + "]· next out#[default],}"
		hudMark = "#{?#{&&:#{window_zoomed_flag},#{@fleet_hud}},#[fg=" + theme.Select + "]#[bold]#{@fleet_agent}#[nobold] #[fg=" + theme.Text + "]#{@fleet_status}#[fg=" + theme.Muted + "] · #{@fleet_hud}#[default],"
	})
}

// wallCmdAct is the key binding that runs `fleet admiral act VERB` for the
// focused pane.
func wallCmdAct(exe, verb string) string {
	return "run-shell -b " + tools.Quote(tools.Quote(exe)+" admiral act "+verb+` --pane "#{pane_id}"`)
}
