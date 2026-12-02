package web

import (
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/tips"
)

// tip is the tip the page shows: the one on show, or the /phone tip for a
// phone that has not opened /phone yet (ADR-259). nil for none.
func (s *Server) tip(phone bool) *tips.Tip {
	cfg, _ := prefs.LoadTips() // a broken config file is reported by the poll
	if t, ok := tips.ForWeb(s.F.Home, cfg, phone, time.Now()); ok {
		return &t
	}
	return nil
}

// isPhone is a mobile browser's user agent (they all carry "Mobi").
func isPhone(ua string) bool { return strings.Contains(ua, "Mobi") }

// hideTip is the page's "don't show again"; Name is the tip id.
func (s *Server) hideTip(a Action) (string, error) {
	id, err := fleet.HideTip(s.F.T, s.F.Home, a.Name)
	return "tip " + id + " hidden", err
}

// notePhone records that the user found /phone, so its tip stops.
func (s *Server) notePhone() {
	if err := tips.MarkUsed(s.F.Home, "/phone", time.Now()); err != nil {
		logx.For("web").Warn("tips", "err", err)
	}
}
