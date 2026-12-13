package tips

import (
	"slices"
	"testing"
	"time"

	aifleet "github.com/sturlabragason/fleet"
	"github.com/sturlabragason/fleet/internal/tooluse"
)

// The release gate of ADR-335: a user-facing ADR (one CHANGELOG.md names)
// from RegistryFrom on is a registry feature's or listed in NotFeatures.
func TestRegistryCoversChangelog(t *testing.T) {
	covered := map[int]bool{}
	for _, n := range NotFeatures {
		covered[n] = true
	}
	for _, f := range Features {
		for _, n := range f.ADRs {
			covered[n] = true
		}
	}
	for n := range ChangelogADRs(aifleet.Changelog) {
		if n >= RegistryFrom && !covered[n] {
			t.Errorf("ADR-%d is in CHANGELOG.md but in no feature of internal/tips/features.go: add it to a Feature (or to NotFeatures with a reason)", n)
		}
	}
}

func TestRegistryEntries(t *testing.T) {
	ids := map[string]bool{}
	for _, f := range Features {
		if ids[f.ID] {
			t.Errorf("%s: duplicate id", f.ID)
		}
		ids[f.ID] = true
		if f.Name == "" || f.Say == "" || f.Tool == "" || f.When == "" || len(f.Uses) == 0 || len(f.ADRs) == 0 {
			t.Errorf("%s: name, say, tool, when, uses and adrs are all required", f.ID)
		}
		if f.Default != "on" && f.Default != "opt-in" {
			t.Errorf("%s: default %q, want on or opt-in", f.ID, f.Default)
		}
		if _, ok := ByID(f.Tip); f.Tip != "" && !ok {
			t.Errorf("%s: no tip %q", f.ID, f.Tip)
		}
	}
	for _, tip := range Catalogue {
		if !slices.ContainsFunc(Features, func(f Feature) bool { return f.Tip == tip.ID || slices.Contains(f.Uses, tip.Feature) }) {
			t.Errorf("tip %s is no registry feature's", tip.ID)
		}
	}
}

func TestChangelogADRsOldestDate(t *testing.T) {
	md := "# x\n\n## 2026-12-13\n- b (ADR-7, ADR-9)\n\n## 2026-12-01\n- a, see ADR-7 too\n"
	got := ChangelogADRs(md)
	if got[7] != "2026-12-01" || got[9] != "2026-12-13" || len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	if s := (Feature{ADRs: []int{9, 7}}).Since(got); s != "2026-12-01" {
		t.Errorf("since %q", s)
	}
}

func stateOf(rows []Row) map[string]string {
	m := map[string]string{}
	for _, r := range rows {
		m[r.ID] = r.State
	}
	return m
}

// Used from the tool-use ledger or the tip state, declined when hidden,
// suggested once shown or listed in a brief, else never.
func TestAdoptionAndBrief(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, c := range []tooluse.Call{
		{Time: now, Tool: "fleet_wall", Action: "deck"},
		{Time: now, Tool: "cli", Action: "canvas", Agent: "web"},
		{Time: now, Tool: "fleet_spawn", Args: []string{"leader", "name"}},
	} {
		if err := tooluse.Record(home, c); err != nil {
			t.Fatal(err)
		}
	}
	st := Load(home)
	st.Used["panels"] = now
	st.Hidden["pomodoro"] = true
	st.Shown["rollback"] = now
	if err := st.Save(home); err != nil {
		t.Fatal(err)
	}
	dates := map[int]string{332: "2026-12-12", 286: "2026-12-04", 291: "2026-12-10"}
	got := stateOf(Adoption(home, dates))
	want := map[string]string{"deck": Used, "canvas": Used, "squad": Used, "panels": Used, "pomodoro": Declined, "rollback": Suggested, "threads": Never}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: %s, want %s", id, got[id], w)
		}
	}

	rows := ForBrief(home, dates, 3, now)
	if len(rows) != 3 || rows[0].ID != "rounds" {
		t.Fatalf("brief: new feature first, got %v", rows)
	}
	for _, r := range rows {
		if r.State == Used || r.State == Declined {
			t.Errorf("brief lists %s (%s)", r.ID, r.State)
		}
	}
	if stateOf(Adoption(home, dates))["rounds"] != Suggested {
		t.Error("a feature listed in a brief is suggested")
	}
	next := ForBrief(home, dates, 3, now.Add(time.Hour))
	if next[0].ID != "rounds" || next[1].ID == rows[1].ID {
		t.Errorf("rotation: new stays first, the rest rotate: %v then %v", rows, next)
	}
}
