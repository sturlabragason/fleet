package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sturlabragason/fleet/internal/board"
	"github.com/sturlabragason/fleet/internal/burn"
	"github.com/sturlabragason/fleet/internal/fleet"
	"github.com/sturlabragason/fleet/internal/page"
	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/runs"
)

func cmdBurn(f *fleet.Fleet, args []string) error {
	fs := flag.NewFlagSet("burn", flag.ContinueOnError)
	tick := fs.Bool("tick", false, "timer tick mode: evaluate burnable profiles and append to logs/burn.jsonl")
	live := fs.Bool("live", false, "override dry_run = true and actually spawn/wrap-up agents for this run")
	dryRun := fs.Bool("dry-run", false, "override dry_run = false and log the plan without spawning or messaging")
	asJSON := fs.Bool("json", false, "output JSON")
	profileFlag := fs.String("profile", "", "check only this profile")
	review := fs.Bool("review", false, "publish the morning review page of the fleet/burn-* branches waiting for review and tell the admiral its link (a tick does this once a day from 06:00)")
	outPath := fs.String("out", "", "with --review or --report: write the page here (- for stdout) instead of publishing it")
	report := fs.Bool("report", false, "publish the burn report artifact for the burn windows since the last report and tell the admiral its link (ADR-235)")
	sinceFlag := fs.String("since", "", "with --report: cover the burn windows that end after this (24h, 3d or 2006-01-02); default: since the last report")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx := context.Background()
	now := time.Now()

	if *review {
		return runBurnReview(ctx, f, now, *outPath, os.Stdout)
	}
	if *report {
		return burnReportCmd(ctx, f, *sinceFlag, *outPath, now)
	}

	cfg := f.Prefs.Burn()
	if *live {
		cfg.DryRun = false
	}
	if *dryRun {
		cfg.DryRun = true
	}

	profiles, err := burnProfiles(cfg, *profileFlag)
	if err != nil {
		return err
	}
	if len(profiles) == 0 {
		if *asJSON {
			return writeBurnJSON(os.Stdout, burn.TickResult{At: now, DryRun: cfg.DryRun})
		}
		fmt.Println("fleet burn: no profiles configured in [burn] profiles (config.toml); nothing to do.")
		return nil
	}

	res, agents := burnPlan(ctx, f, cfg, profiles, now)
	if !res.DryRun {
		executeBurnActions(f, &res)
	}

	if *tick {
		burnAfterTick(ctx, f, res, agents, now, *asJSON)
	}

	if *asJSON {
		return writeBurnJSON(os.Stdout, res)
	}
	writeBurnText(os.Stdout, res)
	return nil
}

// burnPlan gathers a tick's inputs (quotas, runs, tasks, the board) and
// plans it. agents is the board it read.
func burnPlan(ctx context.Context, f *fleet.Fleet, cfg prefs.Burn, profiles []string, now time.Time) (burn.TickResult, []*board.Agent) {
	quotas := burnQuotas(ctx, f, cfg, profiles, now)
	// The whole ledger: a burn task that ran is never respawned, however long ago.
	history, runErr := runs.Read(f.Home, time.Time{})
	tasks, taskErr := burn.ReadTasks(ctx, cfg.Tag)
	if runErr != nil && taskErr == nil {
		// Without the ledger the respawn, in-use and one-run guards are blind.
		tasks, taskErr = nil, fmt.Errorf("read run ledger: %w", runErr)
	}
	taskErrStr := ""
	if taskErr != nil {
		taskErrStr = taskErr.Error()
	}

	cwd, _ := os.Getwd()
	tasks = burn.DropPendingReview(ctx, tasks, cwd)

	agents := burnBoard(f)
	holds, stopped := burnQuotaHolds(f, cfg, agents, now)
	active := burn.ActiveFromBoard(agents)
	for i := range active {
		if stopped[active[i].Name] {
			active[i].Live = false
		}
	}

	return burn.Plan(burn.PlanInput{
		Now:         now,
		Config:      cfg,
		MaxWorking:  f.MaxWorking(),
		Quotas:      quotas,
		Runs:        history,
		Tasks:       tasks,
		TaskError:   taskErrStr,
		Active:      active,
		DefaultDir:  cwd,
		ModelErrors: burnModelErrors(f, cfg, profiles),
		Holds:       holds,
	}), agents
}

// burnReportCmd is fleet burn --report.
func burnReportCmd(ctx context.Context, f *fleet.Fleet, sinceFlag, outPath string, now time.Time) error {
	var since time.Time
	if sinceFlag != "" {
		var err error
		if since, err = parseSince(sinceFlag, now); err != nil {
			return err
		}
	}
	agents, err := f.Refresh()
	if err != nil {
		fmt.Fprintf(os.Stderr, "fleet burn: warning: board refresh: %v\n", err)
	}
	history, _ := runs.Read(f.Home, now.AddDate(0, 0, -30))
	return runBurnReport(ctx, f, burnReportOpts{since: since, outPath: outPath}, agents, history, now, os.Stdout)
}

// burnProfiles is the [burn] profiles allowlist, narrowed to --profile.
func burnProfiles(cfg prefs.Burn, profileFlag string) ([]string, error) {
	p := strings.TrimSpace(profileFlag)
	if p == "" {
		return cfg.Profiles, nil
	}
	// --profile narrows the allowlist, never widens it: an owner's opt-in is the gate.
	if !slices.Contains(cfg.Profiles, p) {
		return nil, fmt.Errorf("profile %q is not in [burn] profiles; add it there to allow burning it", p)
	}
	return []string{p}, nil
}

// burnQuotas reads each profile's quota with its configured reader.
func burnQuotas(ctx context.Context, f *fleet.Fleet, cfg prefs.Burn, profiles []string, now time.Time) []burn.Quota {
	quotas := make([]burn.Quota, 0, len(profiles))
	for _, p := range profiles {
		pcfg := cfg.ForProfile(p)
		prof := f.Profiles[p]
		rname := pcfg.Reader
		if rname == "" {
			rname = burn.InferReader(p, prof.Command)
		}
		r := burn.NewReader(rname)
		if r == nil {
			quotas = append(quotas, burn.Quota{
				Profile:   p,
				Reader:    rname,
				Available: false,
				Error:     fmt.Sprintf("unknown or unset quota reader %q (set [burn.%s] reader)", rname, p),
				FetchedAt: now,
			})
			continue
		}
		quotas = append(quotas, r.Read(ctx, p, pcfg, expandProfileEnv(prof.Env)))
	}
	return quotas
}

// burnBoard refreshes the board as `fleet ls` does: the timer runs with no
// TUI open, and a stale "working" entry with no pane would hold a burn slot.
// A failed refresh falls back to the stored board.
func burnBoard(f *fleet.Fleet) []*board.Agent {
	agents, err := f.Refresh()
	if err == nil {
		return agents
	}
	fmt.Fprintf(os.Stderr, "fleet burn: warning: board refresh: %v\n", err)
	agents = nil
	for _, a := range f.Store.Load().Agents {
		agents = append(agents, a)
	}
	return agents
}

// burnAfterTick logs a tick, reports a burn window it may have closed and
// publishes the morning review when it is due.
func burnAfterTick(ctx context.Context, f *fleet.Fleet, res burn.TickResult, agents []*board.Agent, now time.Time, asJSON bool) {
	if err := burn.AppendLog(f.Home, res); err != nil {
		fmt.Fprintf(os.Stderr, "fleet burn: warning: %v\n", err)
	}
	// A live tick that starts nothing may close a burn window: report it.
	if len(burn.Spans([]burn.TickResult{res})) == 0 {
		history, _ := runs.Read(f.Home, now.AddDate(0, 0, -30))
		var w io.Writer = os.Stdout
		if asJSON {
			w = os.Stderr // keep stdout valid JSON
		}
		if err := runBurnReport(ctx, f, burnReportOpts{auto: true}, agents, history, now, w); err != nil {
			fmt.Fprintf(os.Stderr, "fleet burn: warning: burn report: %v\n", err)
		}
	}
	if st, _ := burn.ReadPublished(f.Home); !res.DryRun && st.ReviewDue(now) {
		if err := runBurnReview(ctx, f, now, "", io.Discard); err != nil {
			fmt.Fprintf(os.Stderr, "fleet burn: warning: morning review: %v\n", err)
		}
	}
}

// burnModelErrors asks each profile's tool whether it offers the models
// [burn] group_models names, as fleet spawn does, so a refused model skips
// its group with the reason instead of failing every spawn.
func burnModelErrors(f *fleet.Fleet, cfg prefs.Burn, profiles []string) map[string]string {
	out := map[string]string{}
	for _, p := range profiles {
		for _, m := range cfg.ForProfile(p).GroupModels {
			if m == "" {
				continue
			}
			if _, done := out[burn.ModelKey(p, m)]; done {
				continue
			}
			out[burn.ModelKey(p, m)] = ""
			if err := f.CheckModel(p, m); err != nil {
				out[burn.ModelKey(p, m)] = err.Error()
			}
		}
	}
	return out
}

func executeBurnActions(f *fleet.Fleet, res *burn.TickResult) {
	for i := range res.Profiles {
		pp := &res.Profiles[i]
		for j := range pp.WrapUps {
			w := &pp.WrapUps[j]
			if err := f.Send(w.Agent, burn.WrapUpMessage(w.Profile, w.TimeToReset)); err != nil {
				w.Error = err.Error()
			} else {
				w.Sent = true
			}
		}
		for j := range pp.Kills {
			k := &pp.Kills[j]
			// Logged before the close so the closed run's record counts it.
			f.Store.AppendEvent(board.Event{Time: time.Now(), Agent: k.Agent, Profile: k.Profile, Kind: board.KindBurnKill, Detail: k.Reason})
			if err := f.Close(k.Agent); err != nil {
				k.Error = err.Error()
			} else {
				k.Closed = true
			}
			f.TellAdmiral(fmt.Sprintf("fleet burn: closed %s on %s: %s", k.Agent, k.Profile, k.Reason))
		}
		for j := range pp.PlannedSpawns {
			burnSpawn(f, &pp.PlannedSpawns[j])
		}
	}
}

// burnSpawn starts one planned burn agent with its window end and maximum
// reasoning effort on the card, and tells the admiral in one line.
func burnSpawn(f *fleet.Fleet, sp *burn.SpawnPlan) {
	yes := true
	opts := fleet.SpawnOpts{
		Worktree: &yes,
		Effort:   sp.Effort,
		Model:    sp.Model,
		Card: &board.Card{
			Goal:      sp.Task.Description,
			Result:    "result.md",
			May:       []string{fleet.ReviewOnly},
			BurnUntil: sp.Until,
			Args:      sp.Args,
		},
	}
	if _, err := f.SpawnWith(opts, sp.Agent, sp.Profile, sp.Dir, sp.Prompt); err != nil {
		sp.Error = err.Error()
		return // SpawnWith told the admiral when a burn guard refused it
	}
	sp.Spawned = true
	f.TellAdmiral(fmt.Sprintf("fleet burn: started %s on %s until %s", sp.Agent, sp.Profile, sp.Until.Local().Format("Mon 15:04")))
}

// runBurnReview builds the morning review of every fleet/burn-* branch
// waiting for the user and publishes it as the burn-review artifact (or
// writes it to outPath), records it for fleet_brief and tells the admiral
// the link. With no branch to review it publishes nothing.
func runBurnReview(ctx context.Context, f *fleet.Fleet, now time.Time, outPath string, stdout io.Writer) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getwd: %w", err)
	}
	// Burn agents work in their task's repo, so look there as well as here.
	dirs := []string{cwd}
	tasks, err := burn.ReadTasks(ctx, f.Prefs.Burn().Tag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fleet burn: warning: only %s reviewed: %v\n", cwd, err)
	}
	for _, t := range tasks {
		dirs = append(dirs, t.WorkDir(cwd))
	}
	branches, err := burn.CollectReviewBranches(ctx, dirs)
	if err != nil {
		if len(branches) == 0 {
			return err
		}
		fmt.Fprintf(os.Stderr, "fleet burn: warning: %v\n", err)
	}
	b := burn.ReviewBrief(now, branches)
	if p := page.Check(b); len(p) > 0 {
		return fmt.Errorf("burn review does not meet the page format (ADR-197):\n  %s", strings.Join(p, "\n  "))
	}
	if outPath != "" {
		return writeBurnPageHTML(b, outPath, stdout)
	}
	st, _ := burn.ReadPublished(f.Home)
	st.ReviewAt, st.ReviewURL, st.ReviewBranches = now, "", len(branches)
	if len(branches) > 0 {
		out, err := publishPage(ctx, b, true)
		if err != nil {
			return err
		}
		st.ReviewURL = urlRe.FindString(out)
		if st.ReviewURL == "" {
			st.ReviewURL = "artifact " + b.Page
		}
	}
	if err := burn.WritePublished(f.Home, st); err != nil {
		fmt.Fprintf(os.Stderr, "fleet burn: warning: save review state: %v\n", err)
	}
	if len(branches) == 0 {
		fmt.Fprintln(stdout, "fleet burn: no burn branches wait for review")
		return nil
	}
	note := fmt.Sprintf("burn morning review published: %s (%d burn branch(es) wait for review). Give the user the link.", st.ReviewURL, len(branches))
	f.TellAdmiral(note)
	fmt.Fprintln(stdout, note)
	return nil
}

func expandProfileEnv(env map[string]string) map[string]string {
	if len(env) == 0 {
		return nil
	}
	out := make(map[string]string, len(env))
	for k, v := range env {
		out[k] = os.ExpandEnv(v)
	}
	return out
}

func writeBurnJSON(w io.Writer, res burn.TickResult) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(res)
}

func writeBurnText(out io.Writer, res burn.TickResult) {
	mode := "DRY-RUN"
	if !res.DryRun {
		mode = "LIVE"
	}
	fmt.Fprintf(out, "fleet burn [%s] %s · +burn tasks: %d\n", mode, res.At.Format("2006-01-02 15:04 MST"), res.TasksFound)
	if res.TaskError != "" {
		fmt.Fprintf(out, "  tasks: %s\n", res.TaskError)
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "PROFILE\tREADER\tLEFT\tRESET IN\tN\tACTION")
	for _, pp := range res.Profiles {
		left := "-"
		resetIn := "-"
		if pp.Window != nil {
			left = fmt.Sprintf("%.1f%%", pp.Window.RemainingPct)
			if pp.Window.LimitTokens > 0 {
				left = fmt.Sprintf("%.1f%% (%dM/%dM)", pp.Window.RemainingPct, pp.Window.RemainingTokens/1_000_000, pp.Window.LimitTokens/1_000_000)
			}
			if pp.TimeToReset > 0 {
				resetIn = pp.TimeToReset.Round(time.Minute).String()
			}
		}
		action := pp.SkipReason
		if len(pp.WrapUps) > 0 {
			action = fmt.Sprintf("wrap-up %d agent(s)", len(pp.WrapUps))
		} else if len(pp.PlannedSpawns) > 0 {
			verb := "would spawn"
			if !res.DryRun {
				verb = "spawned"
			}
			action = fmt.Sprintf("%s %d agent(s)", verb, len(pp.PlannedSpawns))
		}
		name := pp.Profile
		if pp.Group != "" {
			name += "/" + pp.Group
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d/%d\t%s\n", name, pp.Reader, left, resetIn, pp.CappedN, pp.ComputedN, action)
	}
	_ = tw.Flush()
	for _, pp := range res.Profiles {
		for _, sp := range pp.PlannedSpawns {
			verb := "would spawn"
			if sp.Spawned {
				verb = "spawned"
			}
			line := fmt.Sprintf("  %s %s (%s, effort=%s): %s", verb, sp.Agent, sp.Profile, sp.Effort, sp.Task.Description)
			if sp.Model != "" {
				line = fmt.Sprintf("  %s %s (%s, model=%s, effort=%s): %s", verb, sp.Agent, sp.Profile, sp.Model, sp.Effort, sp.Task.Description)
			}
			if sp.Error != "" {
				line += " [error: " + sp.Error + "]"
			}
			fmt.Fprintln(out, line)
		}
		for _, wu := range pp.WrapUps {
			verb := "would wrap-up"
			if wu.Sent {
				verb = "wrapped-up"
			}
			line := fmt.Sprintf("  %s %s (%s, reset in %s)", verb, wu.Agent, wu.Profile, wu.TimeToReset.Round(time.Minute))
			if wu.Error != "" {
				line += " [error: " + wu.Error + "]"
			}
			fmt.Fprintln(out, line)
		}
	}
}
