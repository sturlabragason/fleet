package fleet

import (
	"context"
	"time"

	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/usage"
)

// Usage meters for the usage side pane (ADR-330): every window of every
// [burn] profile whose reader is not ai-usagebar (those are the accounts
// readUsage reads). Each reader runs at most once per its interval across
// every fleet process; the pane only reads the cache.

// agyEvery is how often agy's quota is read: one read is a 3 s, ~330 MB
// process (measured 12 Dec 2026), so less often than the others.
const agyEvery = 15 * time.Minute

// meterEvery is a reader's interval.
func meterEvery(reader string) time.Duration {
	if reader == "agy" {
		return agyEvery
	}
	return usageEvery
}

// readMeters reads the [burn] profiles' quotas whose interval is due and
// saves their windows.
func (f *Fleet) readMeters(now time.Time) {
	cfg := f.livePrefs().Burn()
	meters := map[string]capacity.Meter{}
	for _, p := range cfg.Profiles {
		pcfg := cfg.ForProfile(p)
		prof := f.Profiles[p]
		rname := pcfg.Reader
		if rname == "" {
			rname = burn.InferReader(p, prof.Command)
		}
		r := burn.NewReader(rname)
		if r == nil || r.Name() == (burn.UsageBarReader{}).Name() {
			continue
		}
		if ok, _ := f.claimStamp("usage-"+p, now, meterEvery(r.Name())); !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		q := r.Read(ctx, p, pcfg, burn.ProfileEnv(prof.Env))
		cancel()
		if m, ok := meterOf(q, now); ok {
			meters[p] = m
		} else {
			logx.For("capacity").Debug("no usage meter", "profile", p, "err", q.Error)
		}
	}
	f.saveUsage(nil, meters)
}

// meterOf turns a reader's quota into percent-used windows; a quota with
// no percent windows is no meter.
func meterOf(q burn.Quota, now time.Time) (capacity.Meter, bool) {
	if !q.Available {
		return capacity.Meter{}, false
	}
	m := capacity.Meter{At: now}
	for _, w := range q.Windows {
		if w.Kind != "5h" && w.Kind != "weekly" {
			continue
		}
		m.Windows = append(m.Windows, capacity.Window{Group: w.Group, Kind: w.Kind, Used: 100 - w.RemainingPct, Reset: w.ResetAt})
	}
	return m, len(m.Windows) > 0
}

// copilotMeter saves fleet's share of the Copilot month allowance (ADR-97)
// as the "copilot" meter: Copilot has no 5-hour or weekly window.
func (f *Fleet) copilotMeter(now time.Time, l *usage.Ledger, c usage.Config) {
	pct, _, ok := c.CopilotPct(l.MonthAIC(now))
	if !ok {
		return
	}
	u := now.UTC()
	reset := time.Date(u.Year(), u.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	f.saveUsage(nil, map[string]capacity.Meter{"copilot": {At: now,
		Windows: []capacity.Window{{Kind: "month", Used: float64(pct), Reset: reset}}}})
}
