package cgroup

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// PressureFile is the machine-wide CPU pressure file; tests replace it.
var PressureFile = "/proc/pressure/cpu"

// CPUQuota is the tightest cpu.max quota on dir or one of its parents, in
// cores ("600000 100000" is 6), and the directory it is set on. ok is false
// when no level sets one (every cpu.max reads "max").
func CPUQuota(dir string) (cores float64, at string, ok bool) {
	for d := dir; strings.HasPrefix(d, fsRoot) && d != fsRoot; d = filepath.Dir(d) {
		b, err := os.ReadFile(filepath.Join(d, "cpu.max"))
		if err != nil {
			continue
		}
		f := strings.Fields(string(b))
		if len(f) != 2 || f[0] == "max" {
			continue
		}
		q, e1 := strconv.ParseFloat(f[0], 64)
		p, e2 := strconv.ParseFloat(f[1], 64)
		if e1 != nil || e2 != nil || p <= 0 {
			continue
		}
		if c := q / p; !ok || c < cores {
			cores, at, ok = c, d, true
		}
	}
	return cores, at, ok
}

// CPUPressure is the "some avg60" of dir's cpu.pressure, or of
// PressureFile when dir is "": the percentage of the last minute in which
// at least one task waited for a CPU.
func CPUPressure(dir string) (float64, error) {
	path := PressureFile
	if dir != "" {
		path = filepath.Join(dir, "cpu.pressure")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read cpu pressure: %w", err)
	}
	for l := range strings.SplitSeq(string(b), "\n") {
		rest, ok := strings.CutPrefix(l, "some ")
		if !ok {
			continue
		}
		for kv := range strings.FieldsSeq(rest) {
			if v, ok := strings.CutPrefix(kv, "avg60="); ok {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return 0, fmt.Errorf("parse %s avg60: %w", path, err)
				}
				return n, nil
			}
		}
	}
	return 0, fmt.Errorf("%s: no some avg60", path)
}
