package fleet

import (
	"os"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/sysx"
	"github.com/sturlabragason/fleet/internal/tips"
	"github.com/sturlabragason/fleet/internal/tmux"
)

// TipOption is the tmux user option the status line shows a tip from
// (`fleet up`, ADR-259); unset while no tip is up.
const TipOption = "@fleet_tip"

// tipEvery is how often the resident poll looks at tips; the tip state and
// the run ledger are files, so not on every poll.
const tipEvery = 20 * time.Second

// NoTips turns tips off in this process whatever the config says; tests
// that run the resident poll set it so wakes stay exact.
var NoTips bool

// TipSignals is what the board says that can make a tip timely.
func (f *Fleet) TipSignals(now time.Time) tips.Signals {
	var s tips.Signals
	oldest := now
	for _, a := range f.Store.Load().Agents {
		s.Live++
		if a.OpenAsk() {
			s.OpenAsks++
			if a.Report.At.Before(oldest) {
				oldest = a.Report.At
			}
		}
		if st := a.Shown(); (st == "error" || st == "stuck") && s.Broken == "" {
			s.Broken = a.Name
		}
		if !a.RecycleTold.IsZero() && now.Sub(a.RecycleTold) < time.Hour {
			s.Recycled = true
		}
	}
	if s.OpenAsks > 0 {
		s.OldestAsk = now.Sub(oldest)
	}
	return s
}

// syncTip moves the tip rotation and sets TipOption to the tip on show. It
// reports a change of the option.
func (f *Fleet) syncTip(snap *tmux.Snapshot, now time.Time) bool {
	if !f.Tips || NoTips || now.UnixNano() < f.tipsNext.Load() {
		return false
	}
	f.tipsNext.Store(now.Add(tipEvery).UnixNano())
	cfg, err := prefs.LoadTips()
	if err != nil {
		logx.For("tips").Warn("config", "err", err)
	}
	want := ""
	if t, ok := tips.Next(f.Home, f.TipSignals(now), cfg, now); ok {
		want = StatusTip(t)
	}
	return f.setOptIn(snap, TipOption, want)
}

// StatusTip is a tip as the status line shows it. It is shown through
// #{@fleet_tip}, whose value tmux does not expand, but the status line
// still reads #[...] styles in it, so # is doubled.
func StatusTip(t tips.Tip) string {
	return strings.ReplaceAll("tip: "+t.Text()+" ✕", "#", "##")
}

// wakeTip is the tip line a wake to the admiral carries, once per tip; ""
// when there is none to pass on.
func (f *Fleet) wakeTip() string {
	if NoTips {
		return ""
	}
	cfg, _ := prefs.LoadTips() // a broken config file is reported by the poll
	t, ok := tips.ForAdmiral(f.Home, cfg, time.Now())
	if !ok {
		return ""
	}
	return " " + tips.AdmiralLine(t)
}

// HideTip hides a tip for good (id or "current") and, when that takes the
// tip on show down, clears TipOption at once instead of at the next poll.
func HideTip(t *tmux.Client, home, id string) (string, error) {
	id, err := tips.Hide(home, id)
	if err != nil {
		return id, err
	}
	cfg, _ := prefs.LoadTips() // a broken config file is reported by the poll
	if _, on := tips.Showing(home, cfg, time.Now()); !on {
		t.Run("set-option", "-gu", TipOption)
	}
	return id, nil
}

// NoteUse records a CLI command or web page the user ran, so its tip is
// no longer suggested. Commands an agent runs (its pane sets FLEET_OWNER,
// ADR-122) are not the user's and are skipped.
func NoteUse(home, feature string) {
	if os.Getenv(sysx.OwnerEnv) != "" {
		return
	}
	if err := tips.MarkUsed(home, feature, time.Now()); err != nil {
		logx.For("tips").Warn("mark used", "feature", feature, "err", err)
	}
}
