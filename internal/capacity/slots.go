package capacity

import (
	"fmt"
	"math"
)

// Machine sizing (ADR-273): how many agents this machine can run working
// at once, from live readings. Measured on 2026-12-02 (31 GiB, agents in a
// 6-core CPU quota): an agent's harness holds 0.4-0.6 GiB, up to 1.4 GiB
// while it builds; an agent that only waits (on CI, on a reply) uses no
// CPU; at 8 working the slice spent 15% of each minute waiting for CPU.

// AgentRAM is the memory budgeted per extra agent: between the idle
// harness and a build's peak. PROPOSED by us.
const AgentRAM = 1 << 30

// AgentsPerCore is how many working agents one core of CPU carries: they
// mostly wait on the model, and the bursts are builds. Measured: 6 cores
// were saturating at 12. PROPOSED by us.
const AgentsPerCore = 2

// CPUHot is the CPU pressure (percent of the last minute with a task
// waiting for a CPU) at and over which no more agents should start.
// PROPOSED by us.
const CPUHot = 25.0

// Machine is one reading of the machine's headroom.
type Machine struct {
	Busy     int     // agents counted against max_working now
	Avail    uint64  // MemAvailable, bytes; 0 = no reading
	MinFree  uint64  // the memory guard's floor, bytes
	Cores    float64 // CPU the agents may use: their slice's quota, else every CPU
	Pressure float64 // CPU pressure avg60 percent; <0 = no reading
}

// Slots is the estimate: how many agents may work at once, the reading that
// binds it ("ram" or "cpu") and a line that says why.
type Slots struct {
	Safe    int
	Binding string
	RAM     int
	CPU     int
	Why     string
}

// Estimate is the safe number of working agents: the lower of what the free
// memory above the guard's floor and the CPU carry. Hot CPU holds it at
// the agents already working, so nothing new starts until it cools.
func Estimate(m Machine) Slots {
	ram := math.MaxInt
	if m.Avail > 0 {
		spare := uint64(0)
		if m.Avail > m.MinFree {
			spare = m.Avail - m.MinFree
		}
		ram = m.Busy + int(spare/AgentRAM)
	}
	cpu := max(1, int(m.Cores*AgentsPerCore))
	hot := m.Pressure >= CPUHot
	if hot {
		cpu = min(cpu, max(1, m.Busy))
	}
	s := Slots{RAM: ram, CPU: cpu, Safe: max(1, min(ram, cpu)), Binding: "cpu"}
	if ram < cpu {
		s.Binding = "ram"
	}
	cpuWhy := fmt.Sprintf("cpu %d (%.1f cores x %d)", cpu, m.Cores, AgentsPerCore)
	if hot {
		cpuWhy = fmt.Sprintf("cpu %d (pressure %.0f%% >= %.0f%%, holding)", cpu, m.Pressure, CPUHot)
	}
	ramWhy := "ram ? (no reading)"
	if m.Avail > 0 {
		ramWhy = fmt.Sprintf("ram %d (%.1f GiB free over the %.1f GiB floor, 1 GiB per agent)", ram,
			float64(m.Avail-min(m.Avail, m.MinFree))/(1<<30), float64(m.MinFree)/(1<<30))
	}
	s.Why = ramWhy + ", " + cpuWhy
	return s
}

// Adaptive is the working cap when [defaults] max_working_auto is on: the
// estimate, never over the ceiling and never under 1.
func Adaptive(s Slots, ceiling int) int { return max(1, min(s.Safe, ceiling)) }
