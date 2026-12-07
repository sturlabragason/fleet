package main

import "testing"

func TestCIRunsState(t *testing.T) {
	t.Parallel()
	const br, sha = "fleet/a", "abc"
	other := ciRun{ID: 9, Branch: "main", HeadSha: sha, Status: "completed", Conclusion: "failure"}
	tests := []struct {
		name   string
		runs   []ciRun
		why    string
		failed int64
	}{
		{"none", nil, ciNoRun, 0},
		{"same sha on another branch only", []ciRun{other}, ciNoRun, 0},
		{"older head on the branch", []ciRun{{Branch: br, HeadSha: "old", Status: "in_progress"}}, ciNoRun, 0},
		{"running", []ciRun{other, {Branch: br, HeadSha: sha, Status: "queued"}}, ciRunning, 0},
		{"red", []ciRun{{ID: 7, Branch: br, HeadSha: sha, Status: "completed", Conclusion: "failure"}}, "CI failure on its head", 7},
		{"green", []ciRun{other, {Branch: br, HeadSha: sha, Status: "completed", Conclusion: "success"},
			{Branch: br, HeadSha: sha, Status: "completed", Conclusion: "skipped"}}, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			why, failed := ciRunsState(tt.runs, br, sha)
			if why != tt.why || failed != tt.failed {
				t.Errorf("got (%q, %d), want (%q, %d)", why, failed, tt.why, tt.failed)
			}
		})
	}
}
