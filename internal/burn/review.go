package burn

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sturlabragason/fleet/internal/page"
)

// BranchSummary describes one fleet/burn-* branch for the morning review page.
type BranchSummary struct {
	Repo    string `json:"repo,omitempty"` // repository directory name
	Branch  string `json:"branch"`
	Commits int    `json:"commits"`
	Subject string `json:"subject"`
	Stat    string `json:"stat"`
}

// CollectReviewBranches gathers fleet/burn-* branches from the repos of dirs
// (the working directory and each +burn task's dir), once per repository:
// worktrees of one repo share its branches. A dir that fails is skipped and
// its error returned alongside the branches found in the others.
func CollectReviewBranches(ctx context.Context, dirs []string) ([]BranchSummary, error) {
	seen := map[string]bool{}
	var all []BranchSummary
	var errs []error
	for _, d := range dirs {
		common, err := gitOut(ctx, d, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: not a git repository: %w", d, err))
			continue
		}
		common = strings.TrimSpace(common)
		if seen[common] {
			continue
		}
		seen[common] = true
		bs, err := CollectBurnBranches(ctx, d)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		repo := filepath.Base(strings.TrimSuffix(common, string(filepath.Separator)+".git"))
		for i := range bs {
			bs[i].Repo = repo
		}
		all = append(all, bs...)
	}
	return all, errors.Join(errs...)
}

// CollectBurnBranches inspects git in dir for local fleet/burn-* branches ahead of main.
func CollectBurnBranches(ctx context.Context, dir string) ([]BranchSummary, error) {
	out, err := gitOut(ctx, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/fleet/burn-*")
	if err != nil {
		return nil, fmt.Errorf("list burn branches: %w", err)
	}
	base := ""
	for _, cand := range []string{"main", "master", "origin/HEAD", "HEAD"} {
		if _, err := gitOut(ctx, dir, "rev-parse", "--verify", cand); err == nil {
			base = cand
			break
		}
	}
	if base == "" {
		return nil, fmt.Errorf("resolve base branch in %s: no main, master, or HEAD ref", dir)
	}
	var branches []BranchSummary
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		br := strings.TrimSpace(line)
		if br == "" {
			continue
		}
		rng := base + ".." + br
		logOut, err := gitOut(ctx, dir, "log", "--oneline", rng)
		if err != nil {
			continue
		}
		lines := nonEmptyLines(logOut)
		subject := "(no commits ahead of " + base + ")"
		if len(lines) > 0 {
			subject = lines[0]
		}
		stat, _ := gitOut(ctx, dir, "diff", "--stat", base+"..."+br)
		branches = append(branches, BranchSummary{
			Branch:  br,
			Commits: len(lines),
			Subject: subject,
			Stat:    strings.TrimSpace(stat),
		})
	}
	return branches, nil
}

// BranchAhead counts branch's commits in dir's repo that none of bases
// has; gone when the branch no longer exists.
func BranchAhead(ctx context.Context, dir, branch string, bases []string) (ahead int, gone bool) {
	if _, err := gitOut(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return 0, true
	}
	if len(bases) == 0 {
		return 0, false
	}
	out, err := gitOut(ctx, dir, append([]string{"rev-list", "--count", "--no-merges", branch, "--not"}, bases...)...)
	if err != nil {
		return 0, false
	}
	ahead, _ = strconv.Atoi(strings.TrimSpace(out))
	return ahead, false
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	b, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func nonEmptyLines(s string) []string {
	var out []string
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// ReviewPage is the artifact the morning review publishes as; each day
// replaces the last.
const ReviewPage = "burn-review"

// ReviewBrief is the morning review as an ADR-197 status page: every
// fleet/burn-* branch that waits for the user, oldest work first as git
// lists it.
func ReviewBrief(now time.Time, branches []BranchSummary) page.Brief {
	n := len(branches)
	b := page.Brief{
		Page:   ReviewPage,
		Kind:   "status",
		Title:  fmt.Sprintf("Burn review %s: %d branch(es) wait for you", now.Format("2 Jan"), n),
		Date:   now.Format("2006-01-02 15:04"),
		Author: "fleet burn",
		Summary: page.Summary{
			Answer: fmt.Sprintf("%d burn branch(es) wait for your review. Burn agents never merge themselves.", n),
		},
		KPIs: []page.KPI{{Value: fmt.Sprint(n), Label: "branches to review", State: map[bool]string{true: "warn", false: "ok"}[n > 0]}},
	}
	if n == 0 {
		b.Status = []page.StatusRow{{Item: "Nothing waits on you", State: "ok"}}
		return b
	}
	b.Summary.Ask = "Review each branch, then merge it with `fleet merge` or delete it."
	t := &page.Table{Columns: []string{"Repo", "Branch", "Commits", "Last commit", "Changes"}}
	for _, br := range branches {
		item := "`" + br.Branch + "`"
		if br.Repo != "" {
			item = br.Repo + " " + item
		}
		t.Rows = append(t.Rows, []string{br.Repo, "`" + br.Branch + "`", fmt.Sprint(br.Commits), noCites(words(br.Subject, 20)), statSummary(br.Stat)})
		b.Status = append(b.Status, page.StatusRow{Item: item, State: "warn", Note: noCites(words(br.Subject, 25)), Next: "Review it, then `fleet merge` it or delete the branch."})
		if br.Stat != "" {
			b.Details = append(b.Details, page.Detail{Heading: item, Text: noCites(clip(br.Stat, 3000))})
		}
	}
	b.Sections = []page.Section{{
		Heading: "Branches waiting",
		Text:    "Each `fleet/burn-*` branch with work that is not on main, in the repos of the `+burn` tasks.",
		Table:   t,
	}}
	return b
}

// statSummary is the last line of git diff --stat: files changed and lines.
func statSummary(stat string) string {
	lines := nonEmptyLines(stat)
	if len(lines) == 0 {
		return "-"
	}
	return lines[len(lines)-1]
}
