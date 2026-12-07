package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/logx"
)

// FloorplanSpec is the floorplan companion (ADR-207): a command that takes
// <repo root> <graph out dir> and leaves a floorplan in <out>/floorplan
// (index.html and query.mjs). scripts/fleet-floorplan is one, wrapping
// haydenschmitty/floorplan; any repo works, and one with
// .fleet/floorplan/architecture.json gets its own map instead of a generated one.
var FloorplanSpec = companion.Register(companion.Spec{
	Name:    "floorplan",
	Bins:    []string{"fleet-floorplan"},
	Env:     []string{"FLEET_FLOORPLAN"},
	Feature: "code floorplan beside the graph (fleet graph)",
	Hint:    "link fleet's scripts/fleet-floorplan onto PATH and clone a vetted haydenschmitty/floorplan to ~/.local/share/floorplan",
})

// NodeSpec is Node.js, which runs the floorplan's query.mjs for `fleet
// graph find|show` (ADR-282 amendment).
var NodeSpec = companion.Register(companion.Spec{
	Name:    "node",
	Env:     []string{"FLEET_NODE"},
	Version: []string{"--version"},
	Feature: "floorplan lookups (fleet graph find|show)",
	Hint:    "install Node.js 18 or newer from your package manager",
})

const (
	floorplanTime = 5 * time.Minute
	queryTime     = 30 * time.Second
)

// Query runs the floorplan's query.mjs in out with verb (find or show) and
// args, and records it in reads.jsonl as a read the agent asked for, so the
// done gate counts it (ADR-282). It returns query.mjs's output, also on a
// failed run, whose error text query.mjs prints there.
func Query(ctx context.Context, home, out, verb string, args []string) ([]byte, error) {
	q := FloorplanQuery(out)
	if !exists(q) {
		return nil, fmt.Errorf("no floorplan in %s; fleet graph builds one when the floorplan companion is installed", out)
	}
	tool, err := companion.Find(NodeSpec)
	if err != nil {
		return nil, fmt.Errorf("find node: %w", err)
	}
	res, err := tool.Run(ctx, companion.Opts{Timeout: queryTime, Env: []string{"GRAPHIFY_OUT=" + out}}, append([]string{q, verb}, args...)...)
	if err != nil {
		return res, fmt.Errorf("floorplan %s: %w", verb, err)
	}
	Record(home, "floorplan", false, queryHits(res))
	return res, nil
}

// queryHits is how many results a query.mjs reply holds: the length of a
// JSON array (find), else 1 (show).
func queryHits(out []byte) int {
	var hits []json.RawMessage
	if json.Unmarshal(out, &hits) == nil {
		return len(hits)
	}
	return 1
}

// HasFloorplan says whether a floorplan agents can query sits in out.
func HasFloorplan(out string) bool { return exists(FloorplanQuery(out)) }

// FloorplanQuery is the floorplan's lookup CLI in a graph out dir.
func FloorplanQuery(out string) string { return filepath.Join(out, "floorplan", "query.mjs") }

// buildFloorplan runs the floorplan companion after a good graph build. It
// is optional and never fails the build: without the companion it does
// nothing, and a failed run keeps the previous floorplan.
func buildFloorplan(ctx context.Context, root, out string) {
	tool, err := companion.Find(FloorplanSpec)
	if err != nil {
		return
	}
	log := logx.For("graphify")
	start := time.Now()
	if _, err := tool.Run(ctx, companion.Opts{Timeout: floorplanTime, Low: true, Clean: true, Env: floorplanEnv(out)}, root, out); err != nil {
		log.Warn("floorplan build failed", "root", root, "err", err)
		return
	}
	log.Info("floorplan built", "root", root, "secs", time.Since(start).Seconds())
}

// floorplanEnv is the run's environment on top of the clean one: the graph
// out dir and the user's FLOORPLAN_* settings (checkout, vetted commit).
func floorplanEnv(out string) []string {
	env := []string{"GRAPHIFY_OUT=" + out}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "FLOORPLAN_") {
			env = append(env, kv)
		}
	}
	return env
}
