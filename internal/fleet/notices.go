package fleet

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/mail"
	"github.com/sturlabragason/fleet/internal/status"
	"github.com/sturlabragason/fleet/internal/supervisor"
	"github.com/sturlabragason/fleet/internal/tmux"
)

// noticesOpt holds the notices told for a pane: its process id, then the
// hash of each notice told while that process runs (ADR-274). A new process
// in the pane (a respawn) starts the list over.
const noticesOpt = "@fleet_notices"

// noticeShow is how long a tool notice stays on the status line.
const noticeShow = "10000"

// admiralNoticeEvery is how often the resident poll reads an admiral's
// screen for tool notices; an agent's is read on every refresh anyway.
const admiralNoticeEvery = 5 * time.Second

type noticeWatch struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// toolNotices raises the tool warnings on pane's screen as fleet notices: a
// status-line message and a log line, once per notice per process.
func (f *Fleet) toolNotices(who, pane string, set status.Set, text string) {
	ns := set.Notices(text)
	if len(ns) == 0 {
		return
	}
	pid, err := f.T.Run("display-message", "-p", "-t", pane, "#{pane_pid}")
	if err != nil {
		return // the pane went away; nothing to tell
	}
	told := strings.Fields(f.T.PaneOption(pane, noticesOpt))
	if len(told) == 0 || told[0] != pid {
		told = []string{pid}
	}
	log := logx.For("notice")
	n := len(told)
	for _, nt := range ns {
		msg := nt.Text
		h := noticeHash(nt.Key)
		if slices.Contains(told[1:], h) {
			continue
		}
		told = append(told, h)
		log.Warn("tool notice", "who", who, "pane", pane, "notice", msg)
		if _, err := f.T.Run("display-message", "-d", noticeShow, "-l", fmt.Sprintf("fleet: %s: %s", who, msg)); err != nil {
			log.Warn("show tool notice", "who", who, "err", err)
		}
	}
	if len(told) > n {
		f.T.SetPaneOption(pane, noticesOpt, strings.Join(told, " "))
	}
}

func noticeHash(s string) string {
	h := fnv.New32a()
	h.Write([]byte(s))
	return fmt.Sprintf("%08x", h.Sum32())
}

// admiralNotices reads a live admiral pane in tmux for tool notices, at most
// every admiralNoticeEvery. An admiral under acp-host draws the tool's
// notices itself (ADR-229).
func (f *Fleet) admiralNotices(name string, p tmux.PaneInfo, now time.Time) {
	f.notices.mu.Lock()
	if f.notices.last == nil {
		f.notices.last = map[string]time.Time{}
	}
	due := now.Sub(f.notices.last[name]) >= admiralNoticeEvery
	if due {
		f.notices.last[name] = now
	}
	f.notices.mu.Unlock()
	if !due || f.admiralOnACP(mail.BoxOf(name)) {
		return
	}
	prof := supervisor.CurrentOf(f.Home, f.T, Session+":main", name).Profile
	if prof == "" {
		prof = "copilot"
	}
	set := prof
	if pr, ok := f.Profiles[prof]; ok && pr.Patterns != "" {
		set = pr.Patterns
	}
	if len(f.Patterns[set].Notice) == 0 {
		return
	}
	text, err := f.T.Capture(p.ID, 0)
	if err != nil {
		return
	}
	who := "admiral"
	if name != supervisor.Main {
		who += " " + name
	}
	f.toolNotices(who, p.ID, f.Patterns[set], text)
}
