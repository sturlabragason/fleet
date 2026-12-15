package fleet

import (
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/sturlabragason/fleet/internal/capacity"
	"github.com/sturlabragason/fleet/internal/cgroup"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/prefs"
)

// Machine sizing (ADR-273): the safe number of working agents from live
// RAM and CPU readings, shown in fleet_status, and the adaptive working cap
// that [defaults] max_working_auto turns on. Account quota stays with the
// account gate (ADR-218): a queued agent on a held account takes no slot.

// cpuReading is the agents' CPU budget in cores and its pressure: the
// tightest cpu.max over fleet's own cgroup (agents start next to it, in the
// same slice) and that slice's pressure, else every CPU and the machine's
// pressure. A var so tests can fake it.
var cpuReading = func() (float64, float64) {
	cores, dir := float64(runtime.NumCPU()), ""
	if scope, err := cgroup.Of(os.Getpid()); err == nil {
		if c, at, ok := cgroup.CPUQuota(scope); ok {
			cores, dir = c, at
		}
	}
	p, err := cgroup.CPUPressure(dir)
	if err != nil {
		logx.For("fleet").Debug("capacity: no cpu pressure", "err", err)
		return cores, -1
	}
	return cores, p
}

// working counts the busy agents of both lanes (errands use the machine
// too) and, of those, the errands.
func (f *Fleet) working() (all, errands int) {
	now := time.Now()
	for _, a := range f.Store.Load().Agents {
		if busy(a, now) {
			all++
			if isErrand(a) {
				errands++
			}
		}
	}
	return all, errands
}

// machineSlots is the estimate for now under p.
func (f *Fleet) machineSlots(p *prefs.Prefs) capacity.Slots {
	busy, _ := f.working()
	m := capacity.Machine{Busy: busy, Pressure: -1}
	if mem := p.Memory(); mem.Guard {
		m.MinFree = mem.MinFree
	}
	if free, err := f.freeMem(); err == nil {
		m.Avail = free
	}
	m.Cores, m.Pressure = cpuReading()
	return capacity.Estimate(m)
}

// workCap is the work lane's cap under p: max_working, or with
// max_working_auto set the machine estimate under that ceiling.
func (f *Fleet) workCap(p *prefs.Prefs) int {
	if c := p.MaxWorkingAuto(); c > 0 {
		return f.autoCap(p, f.machineSlots(p), c)
	}
	return p.MaxWorking()
}

// autoCap is the adaptive work-lane cap under ceiling c. The estimate is
// machine-wide, but with an errand lane the cap is compared against work
// agents only, so busy errands come off it first.
func (f *Fleet) autoCap(p *prefs.Prefs, s capacity.Slots, c int) int {
	if p.MaxErrands() > 0 {
		_, errands := f.working()
		s.Safe -= errands
	}
	return capacity.Adaptive(s, c)
}

// Slots is the agents busy now and the work lane's cap (0 = no cap), for
// the ghost header (ADR-342).
func (f *Fleet) Slots() (busy, limit int) {
	busy, _ = f.working()
	return busy, f.workCap(f.livePrefs())
}

// CapacityLine is fleet_status's capacity line: the safe estimate, what
// binds it, and the cap in force.
func (f *Fleet) CapacityLine() string {
	p := f.livePrefs()
	s := f.machineSlots(p)
	limit := fmt.Sprintf("max_working %d", p.MaxWorking())
	if c := p.MaxWorkingAuto(); c > 0 {
		limit = fmt.Sprintf("max_working %d (auto, ceiling %d)", f.autoCap(p, s, c), c)
	}
	busy, _ := f.working()
	return fmt.Sprintf("capacity: %d safe, bound by %s: %s; %d working, %s", s.Safe, s.Binding, s.Why, busy, limit)
}
