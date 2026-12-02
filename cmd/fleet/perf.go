package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/perf"
	"github.com/sturlabragason/fleet/internal/runs"
	"github.com/sturlabragason/fleet/internal/sessions"
	"github.com/sturlabragason/fleet/internal/supervisor"
)

// perfAgentKey is the run-ledger field the agents' table groups by for
// each admiral --by: the worker playbook hash stands in for the admiral
// rules hash.
var perfAgentKey = map[string]string{"instr": "playbook", "model": "model", "week": "week"}

// perfReport is what `fleet perf --json` prints.
type perfReport struct {
	Since   time.Time  `json:"since"`
	By      string     `json:"by"`
	Admiral []perf.Row `json:"admiral"`
	Agents  []runs.Row `json:"agents"`
}

// cmdPerf is fleet perf (ADR-277): the admiral's reply shape from its
// session logs and the agents' scorecard from the run ledger, grouped so a
// change of instructions or model shows up as a new row.
func cmdPerf(f *fleet.Fleet, args []string) error {
	keys := strings.Join(slices.Sorted(maps.Keys(perf.Keys)), ", ")
	fs := flag.NewFlagSet("perf", flag.ContinueOnError)
	since := fs.String("since", "14d", "window: a duration (7d) or a date (2006-01-02)")
	by := fs.String("by", "instr", "group by "+keys)
	asJSON := fs.Bool("json", false, "machine-readable report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key, ok := perf.Keys[*by]
	if !ok {
		return fmt.Errorf("--by %q: want one of %s", *by, keys)
	}
	from, err := parseSince(*since, time.Now())
	if err != nil {
		return err
	}
	rep := perfReport{Since: from, By: *by, Admiral: perf.Summarize(admiralReplies(f, from), key)}
	rs, err := runs.Read(f.Home, from)
	if err != nil {
		return err
	}
	agentBy := perfAgentKey[*by]
	if agentBy == "" {
		agentBy = "playbook"
	}
	rep.Agents = runs.Summarize(rs, runs.Keys[agentBy])
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(rep)
	}
	return writePerf(os.Stdout, rep, agentBy)
}

func writePerf(w io.Writer, rep perfReport, agentBy string) error {
	fmt.Fprintf(w, "Admiral replies since %s, by %s (budget %d lines):\n", rep.Since.Local().Format(time.DateOnly), rep.By, perf.Budget)
	if err := perf.Write(w, rep.Admiral); err != nil {
		return err
	}
	fmt.Fprintf(w, "\nAgent runs, by %s:\n", agentBy)
	return runs.Write(w, rep.Agents)
}

// admiralReplies reads every admiral session updated since from: main's
// dir and every dir under admirals/, also of admirals since removed.
func admiralReplies(f *fleet.Fleet, from time.Time) []perf.Reply {
	names := map[string]string{filepath.Join(f.Home, "admiral"): supervisor.Main}
	ds, _ := filepath.Glob(filepath.Join(f.Home, "admirals", "*"))
	for _, d := range ds {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			names[d] = filepath.Base(d)
		}
	}
	ss, err := f.Sessions(sessions.Opts{All: true, Since: from, Dirs: slices.Collect(maps.Keys(names))})
	if err != nil {
		logx.For("perf").Warn("list admiral sessions", "err", err)
	}
	var out []perf.Reply
	for _, s := range ss {
		rs, err := readReplies(s)
		if err != nil {
			logx.For("perf").Warn("read admiral session", "session", s.ID, "err", err)
		}
		for _, r := range rs {
			if !r.T.Before(from) {
				r.Admiral = names[s.Dir]
				out = append(out, r)
			}
		}
	}
	return out
}

func readReplies(s sessions.Session) ([]perf.Reply, error) {
	path, read := s.Path, perf.ReadClaude
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path, read = filepath.Join(path, "events.jsonl"), perf.ReadCopilot
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer fh.Close()
	return read(fh, s.ID)
}
