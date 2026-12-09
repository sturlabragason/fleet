package fleet

import (
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/tools"
)

// Facts a spawn reply states (DESIGN §6.9, fleet#31): which model the
// profile runs and where a queued agent stands.

// Model is the model a profile launches with: the last --model in its args
// or in the user's extra_args for it, else the default_model fleet pins
// (ADR-100); "" when none applies and the tool picks its own default.
func (f *Fleet) Model(profile string) string {
	p, ok := f.Profiles[profile]
	if !ok {
		return ""
	}
	if m := tools.ModelArg(p.Args, f.Prefs.For(profile).ExtraArgs); m != "" || !p.HasModelFlag() {
		return p.CanonicalModel(m)
	}
	return p.CanonicalModel(p.DefaultModel)
}

// QueueSpot is where a queued agent stands in its own lane (ADR-263):
// how many of the lane's queued agents start before it, how many of the
// lane are busy, and the lane's cap and its config key.
type QueueSpot struct {
	Ahead, Busy, Limit int
	Key                string // max_working or max_errands
}

// Spot is name's QueueSpot.
func (f *Fleet) Spot(name string) QueueSpot {
	b, sl := f.Store.Load(), f.slots()
	errand := false
	if a := b.Agents[name]; a != nil {
		errand = sl.lane(a)
	}
	sp := QueueSpot{Busy: countBusy(b, time.Now(), sl, errand), Limit: sl.limit(errand), Key: "max_working"}
	if errand {
		sp.Key = "max_errands"
	}
	for _, a := range QueueOrder(b.Sorted()) {
		if a.Name == name {
			break
		}
		if sl.lane(a) == errand {
			sp.Ahead++
		}
	}
	return sp
}

// AgentModel is the model agent a runs: the one fleet started it with or
// its spawn named (ADR-100), else its profile's.
func (f *Fleet) AgentModel(a *board.Agent) string {
	if a.Model != "" {
		return a.Model
	}
	return f.Model(a.Profile)
}

// SpawnLabel is "<profile>, model <model>", or "<profile>, tool default
// model" when nothing sets one.
func (f *Fleet) SpawnLabel(a *board.Agent) string {
	l := a.Profile + ", tool default model"
	if m := f.AgentModel(a); m != "" {
		l = a.Profile + ", model " + m
	}
	return l
}
