package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/peer"
)

// PeerBackend is what a Backend adds once fleets are paired (ADR-115): the
// local store. Nil means not set up. The TUI is the user, so its approve
// and deny call the store directly.
type PeerBackend interface {
	Peer() fleet.PeerStore
}

// TaintBackend is the taint gate's side of the board (ADR-116 a): which
// admirals read remote text, and the user's clear.
type TaintBackend interface {
	Taints() map[string]peer.Taint
	ClearTaint(admiral string) error
}

func taints(be Backend) map[string]peer.Taint {
	if tb, ok := be.(TaintBackend); ok {
		return tb.Taints()
	}
	return nil
}

// remoteView is the open remote inbox: metadata of recent mail and the
// sends waiting for the user. Remote text is never drawn here; the owning
// admiral reads it, framed, with fleet_peer action=inbox.
type remoteView struct {
	open      bool
	msgs      []peer.Message
	approvals []peer.Approval
	peers     map[string]peer.Peer // by alias: fingerprint and scope
	boards    []peer.RemoteBoard   // paired fleets' shared boards (ADR-116 d)
	sel       int                  // index into approvals
	err       string
}

type remoteMsg struct {
	peers     []peer.Peer
	msgs      []peer.Message
	approvals []peer.Approval
	boards    []peer.RemoteBoard
	err       error
}

// remoteUnreadBackend counts unread remote mail by the admiral that reads
// it now: a closed owner's mail counts for main (ADR-116 d).
type remoteUnreadBackend interface {
	RemoteUnreadBy() map[string]int
}

// remoteUnread is polled with the agents: unread remote mail per admiral.
func remoteUnread(be Backend) map[string]int {
	pb, ok := be.(PeerBackend)
	if !ok || pb.Peer() == nil {
		return nil
	}
	if rb, ok := be.(remoteUnreadBackend); ok {
		return rb.RemoteUnreadBy()
	}
	u, err := pb.Peer().Unread()
	if err != nil {
		return nil
	}
	return u
}

func (m *Model) peerStore() fleet.PeerStore {
	if pb, ok := m.be.(PeerBackend); ok {
		return pb.Peer()
	}
	return nil
}

// loadRemote reads the inbox (without marking anything read) and the
// pending approvals off the UI loop.
func (m *Model) loadRemote() tea.Cmd {
	st := m.peerStore()
	if st == nil {
		return func() tea.Msg { return remoteMsg{err: fmt.Errorf("no paired fleets: `fleet peer invite` starts one")} }
	}
	return func() tea.Msg { return readRemote(st, nil) }
}

// readRemote fetches what the view shows; info, when err is nil, becomes
// the view's status line.
func readRemote(st fleet.PeerStore, info error) remoteMsg {
	ps, err := st.Peers()
	if err != nil {
		return remoteMsg{err: err}
	}
	ms, err := st.Inbox(peer.InboxOpts{Limit: 20})
	if err != nil {
		return remoteMsg{err: err}
	}
	as, err := st.Approvals(true)
	if err != nil {
		return remoteMsg{peers: ps, msgs: ms, err: err}
	}
	bs, err := st.Boards()
	if err == nil {
		err = info
	}
	return remoteMsg{peers: ps, msgs: ms, approvals: as, boards: bs, err: err}
}

// remoteKey handles keys while the remote inbox is open.
func (m *Model) remoteKey(k string) tea.Cmd {
	r := &m.rx().view
	switch k {
	case "q", "esc", "i":
		*r = remoteView{}
	case "ctrl+c":
		return tea.Quit
	case "up", "k":
		r.sel = max(r.sel-1, 0)
	case "down", "j":
		r.sel = min(r.sel+1, max(len(r.approvals)-1, 0))
	case "r":
		return m.loadRemote()
	case "c":
		tb, ok := m.be.(TaintBackend)
		if !ok || len(m.rx().taint) == 0 {
			return nil
		}
		names := sortedKeys(m.rx().taint)
		return func() tea.Msg {
			for _, n := range names {
				if err := tb.ClearTaint(n); err != nil {
					logx.For("ui").Error("clear taint", "admiral", n, "err", err)
					return taintMsg{taint: tb.Taints(), err: err}
				}
				logx.For("ui").Info("taint cleared", "admiral", n)
			}
			return taintMsg{taint: tb.Taints(), info: "cleared the taint of " + strings.Join(names, ", ")}
		}
	case "y", "n":
		if r.sel >= len(r.approvals) {
			return nil
		}
		st, id := m.peerStore(), r.approvals[r.sel].ID
		if st == nil {
			return nil
		}
		approve := k == "y"
		return func() tea.Msg {
			var err error
			verb := "approved"
			if approve {
				err = st.Approve(context.Background(), id)
			} else {
				verb = "denied"
				err = st.Deny(id)
			}
			if err != nil {
				logx.For("ui").Error("peer approval", "id", id, "approve", approve, "err", err)
				return remoteMsg{err: err}
			}
			return readRemote(st, infoErr(verb+" "+id))
		}
	}
	return nil
}

// infoErr carries a success line through remoteMsg.err.
type infoErr string

func (e infoErr) Error() string { return string(e) }

// remoteLines draws the remote inbox in place of the tiles.
func (m *Model) remoteLines() []string {
	r := m.rx().view
	idle := lipgloss.NewStyle().Foreground(colIdle)
	bold := lipgloss.NewStyle().Bold(true)
	var l []string
	l = append(l, bold.Render(" remote inbox")+idle.Render(" · untrusted mail from paired fleets; the admiral reads it with fleet_peer action=inbox"))
	if r.err != "" {
		l = append(l, " "+r.err)
	}
	if len(m.rx().taint) > 0 {
		l = append(l, "", bold.Render(" tainted admirals")+idle.Render(" · they read remote text, so spawn, send, answer, close and peer sends need your yes in chat until you clear it"))
		for _, n := range sortedKeys(m.rx().taint) {
			t := m.rx().taint[n]
			why := "since " + t.Since.Local().Format("01-02 15:04") + " · from " + oneLine(strings.Join(t.Peers, ", "), 80)
			if t.Err != "" {
				why = oneLine(t.Err, 120)
			}
			l = append(l, fmt.Sprintf("  %s %s · %s", taintMark, oneLine(n, 40), why))
		}
	}
	l = append(l, "", bold.Render(fmt.Sprintf(" waiting for you (%d)", len(r.approvals))))
	if len(r.approvals) == 0 {
		l = append(l, idle.Render("  nothing to approve"))
	}
	for i, a := range r.approvals {
		mark := "  "
		if i == r.sel {
			mark = targetStyle.Render("▶ ")
		}
		l = append(l, fmt.Sprintf("%s%s → %s · %d file(s) · from admiral %s · %s", mark, oneLine(a.ID, 40), oneLine(a.Peer, 24),
			len(a.Files), fleet.PeerOwner(a.From), a.Created.Format("01-02 15:04")))
		if i != r.sel {
			continue
		}
		// Every file is listed, whatever the preview holds: this is what
		// the user says yes to.
		for _, f := range a.Files {
			l = append(l, "     file "+oneLine(f, 400))
		}
		pv := strings.Split(strings.TrimRight(a.Preview, "\n"), "\n")
		if len(pv) > previewLines {
			pv = append(pv[:previewLines], fmt.Sprintf("… %d more lines", len(pv)-previewLines))
		}
		for _, x := range pv {
			l = append(l, idle.Render("     "+oneLine(x, 400)))
		}
	}
	l = append(l, "", bold.Render(fmt.Sprintf(" recent mail (%d)", len(r.msgs))))
	if len(r.msgs) == 0 {
		l = append(l, idle.Render("  none"))
	}
	for _, x := range r.msgs {
		state := "read"
		if !x.Read {
			state = "unread"
		}
		p := r.peers[x.Peer]
		scope := strings.Join(p.Scope, ",")
		if scope == "" {
			scope = "text only"
		}
		files := ""
		if len(x.Files) > 0 {
			var names []string
			for _, f := range x.Files {
				names = append(names, oneLine(f.Path, 120))
			}
			files = " · staged: " + strings.Join(names, ", ")
		}
		l = append(l, fmt.Sprintf("  %s %s · %s · %s · %s · %d bytes · to %s · %s%s", x.Received.Format("01-02 15:04"), oneLine(x.Peer, 24),
			oneLine(p.Identity(), 60), oneLine(p.Fingerprint, 24), oneLine(scope, 40), len(x.Text), fleet.PeerOwner(x.Admiral), state, files))
	}
	l = append(l, m.boardLines()...)
	help := " ↑↓ select · y approve · n deny · r refresh · Esc close"
	if len(m.rx().taint) > 0 {
		help = " ↑↓ select · y approve · n deny · c clear taint · r refresh · Esc close"
	}
	l = append(l, "", idle.Render(help))
	for i := range l {
		l[i] = ansi.Truncate(l[i], m.w, "…")
	}
	return l
}

// boardRows caps the agents drawn per remote board.
const boardRows = 20

// boardLines draws each paired fleet's shared board: names, status, age and
// profile (goals when the sharer sent them). All of it is remote text, so
// it goes through oneLine and is never handed to an admiral.
func (m *Model) boardLines() []string {
	bs := m.rx().view.boards
	if len(bs) == 0 {
		return nil
	}
	idle := lipgloss.NewStyle().Foreground(colIdle)
	bold := lipgloss.NewStyle().Bold(true)
	l := []string{"", bold.Render(" remote boards") + idle.Render(" · read-only, shared by the paired fleet; names and goals are theirs, untrusted")}
	for _, b := range bs {
		p := m.rx().view.peers[b.Peer]
		l = append(l, fmt.Sprintf("  %s · %s · %d agents · %s ago", oneLine(b.Peer, 24), oneLine(p.Identity(), 60), len(b.Agents), ago(b.Received)))
		for i, a := range b.Agents {
			if i == boardRows {
				l = append(l, idle.Render(fmt.Sprintf("     … %d more", len(b.Agents)-boardRows)))
				break
			}
			row := fmt.Sprintf("     %-20s %-10s %6s  %s", oneLine(a.Name, 40), oneLine(a.Status, 24), ago(a.Since), oneLine(a.Profile, 32))
			if a.Goal != "" {
				row += " · " + oneLine(a.Goal, 120)
			}
			l = append(l, row)
		}
	}
	return l
}

// ago is a short age: 45s, 12m, 3h, 2d; "-" for a zero time.
func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := max(time.Since(t), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// oneLine is remote-supplied text made safe for one tile line: no control
// characters (escape sequences included), at most n runes.
func oneLine(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > n {
		s = string(r[:n]) + "…"
	}
	return s
}

// remoteBadge is the header's unread remote count, split by admiral when
// mail waits for more than one; "" when nothing is unread.
func remoteBadge(by map[string]int) string {
	var names []string
	total := 0
	for a, n := range by {
		if n > 0 {
			names = append(names, a)
			total += n
		}
	}
	if total == 0 {
		return ""
	}
	if len(names) == 1 && names[0] == "main" {
		return fmt.Sprintf("  %s %d remote", remoteMark, total)
	}
	sort.Strings(names)
	var parts []string
	for _, a := range names {
		parts = append(parts, fmt.Sprintf("%s %d", a, by[a]))
	}
	return "  " + remoteMark + " remote " + strings.Join(parts, " · ")
}

// previewLines caps the selected approval's preview in the view.
const previewLines = 12

// remoteMark opens the remote-mail badge, the glyph the admiral border uses.
const remoteMark = "⇄"

// taintMsg is the taint state after a clear.
type taintMsg struct {
	taint map[string]peer.Taint
	info  string
	err   error
}

// taintMark heads the header's taint badge and the view's taint lines.
const taintMark = "⚠"

// taintBadge is the header's list of tainted admirals; "" when none.
func taintBadge(t map[string]peer.Taint) string {
	if len(t) == 0 {
		return ""
	}
	return "  " + taintMark + " tainted " + strings.Join(sortedKeys(t), " · ")
}

func sortedKeys(t map[string]peer.Taint) []string {
	var names []string
	for n := range t {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
