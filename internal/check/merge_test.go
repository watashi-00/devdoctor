package check

import (
	"strings"
	"testing"
	"time"
)

func mergeResult(id string, status Status, score float64, msg string, issues ...Issue) Result {
	r := mkResult(id, status, score, issues...)
	r.Message = msg
	return r
}

func resultIndexByID(results []Result, id string) int {
	for i, r := range results {
		if r.ID == id {
			return i
		}
	}
	return -1
}

func baselineForMerge() *Report {
	rep := &Report{
		Schema: 1, Version: "test",
		StartedAt: time.Now().Add(-30 * time.Second),
		Host:      HostInfo{Hostname: "demo", OS: "linux", Arch: "amd64"},
		Env:       EnvInfo{Profile: "standard"},
	}
	for _, def := range Definitions {
		rep.Results = append(rep.Results, mergeResult(def.ID, StatusPass, 100, "ok"))
	}
	rep.Results[resultIndexByID(rep.Results, CheckProjects)] =
		mergeResult(CheckProjects, StatusSkip, 0, "No project roots given — pass --roots <dir> to scan repositories.")
	finalize(rep)
	return rep
}

func TestMergeReportReplacesOnlyListedChecks(t *testing.T) {
	base := baselineForMerge()
	if base.Summary.Score != 100 || base.Summary.Pass != 6 || base.Summary.Skip != 1 || base.Summary.Fail != 0 {
		t.Fatalf("unexpected baseline summary: %+v", base.Summary)
	}

	fresh := &Report{Schema: 1, StartedAt: time.Now()}
	for _, def := range Definitions {
		res := mergeResult(def.ID, StatusSkip, 0, "Not selected for this run (--only).")
		switch def.ID {
		case CheckSecrets:
			res = mergeResult(CheckSecrets, StatusFail, 40, "1 exposed secret found in 1 file.",
				Issue{Check: CheckSecrets, Severity: StatusFail, Message: "GitHub token in ~/proj/.env"})
		case CheckProjects:
			res = mergeResult(CheckProjects, StatusWarn, 80, "Projects has 1 warning.",
				Issue{Check: CheckProjects, Severity: StatusWarn, Message: "1 repository with uncommitted files."})
		}
		fresh.Results = append(fresh.Results, res)
	}

	merged := MergeReport(base, fresh, CheckSecrets, CheckProjects)
	if merged == base || merged == fresh {
		t.Fatal("MergeReport should return a new report")
	}
	if merged.StartedAt != base.StartedAt {
		t.Fatalf("StartedAt changed: %v -> %v", base.StartedAt, merged.StartedAt)
	}
	if merged.Host != base.Host || merged.Env != base.Env || merged.Schema != base.Schema || merged.Version != base.Version {
		t.Fatalf("metadata not preserved: %+v", merged)
	}
	if len(merged.Results) != len(Definitions) {
		t.Fatalf("got %d results, want %d", len(merged.Results), len(Definitions))
	}
	for i, def := range Definitions {
		if merged.Results[i].ID != def.ID {
			t.Fatalf("result %d = %q, want canonical order %q", i, merged.Results[i].ID, def.ID)
		}
	}

	secrets := merged.Results[resultIndexByID(merged.Results, CheckSecrets)]
	if secrets.Status != StatusFail || secrets.Score != 40 {
		t.Fatalf("secrets result not replaced: %+v", secrets)
	}
	projects := merged.Results[resultIndexByID(merged.Results, CheckProjects)]
	if projects.Status != StatusWarn || projects.Score != 80 {
		t.Fatalf("projects result not replaced: %+v", projects)
	}
	// Unlisted checks keep their baseline result even though fresh skipped them.
	git := merged.Results[resultIndexByID(merged.Results, CheckGit)]
	if git.Status != StatusPass || git.Score != 100 {
		t.Fatalf("unlisted git result was overwritten: %+v", git)
	}

	// Score: weights 80 at 100 + secrets 20 at 40 = 88.
	if merged.Summary.Score != 88 || merged.Summary.Grade != Grade(88) {
		t.Fatalf("summary score/grade = %v/%q, want 88/%q", merged.Summary.Score, merged.Summary.Grade, Grade(88))
	}
	if merged.Summary.Pass != 5 || merged.Summary.Warn != 1 || merged.Summary.Fail != 1 || merged.Summary.Skip != 0 {
		t.Fatalf("counts = pass %d warn %d fail %d skip %d", merged.Summary.Pass, merged.Summary.Warn, merged.Summary.Fail, merged.Summary.Skip)
	}
	if merged.Summary.Cause != CauseSecrets {
		t.Fatalf("cause = %q, want %q", merged.Summary.Cause, CauseSecrets)
	}
	if len(merged.Summary.Evidence) == 0 || !strings.Contains(strings.Join(merged.Summary.Evidence, " "), "GitHub token") {
		t.Fatalf("evidence = %v", merged.Summary.Evidence)
	}
	if len(merged.Summary.Issues) != 2 {
		t.Fatalf("summary issues = %+v, want 2", merged.Summary.Issues)
	}
	if merged.Summary.Issues[0].Severity != StatusFail || merged.Summary.Issues[1].Severity != StatusWarn {
		t.Fatalf("summary issues not ordered fail-first: %+v", merged.Summary.Issues)
	}
	if merged.FinishedAt.Before(base.StartedAt) || merged.DurationMS != merged.FinishedAt.Sub(merged.StartedAt).Milliseconds() {
		t.Fatalf("timestamps inconsistent: started=%v finished=%v duration=%d", merged.StartedAt, merged.FinishedAt, merged.DurationMS)
	}
	if merged.DurationMS < 29000 {
		t.Fatalf("DurationMS = %d, want the baseline elapsed time included", merged.DurationMS)
	}

	// The baseline must not be mutated.
	if base.Summary.Score != 100 || base.Summary.Fail != 0 {
		t.Fatalf("baseline summary mutated: %+v", base.Summary)
	}
	baseProjects := base.Results[resultIndexByID(base.Results, CheckProjects)]
	if baseProjects.Status != StatusSkip {
		t.Fatalf("baseline results mutated: %+v", baseProjects)
	}
}

func TestMergeReportEdgeCases(t *testing.T) {
	base := baselineForMerge()
	fresh := &Report{StartedAt: time.Now()}
	pathWarn := mergeResult(CheckPath, StatusWarn, 70, "path warn")
	fresh.Results = []Result{pathWarn}

	if got := MergeReport(nil, fresh, CheckPath); got != fresh {
		t.Fatal("nil base should return the fresh report")
	}
	if got := MergeReport(base, nil, CheckPath); got != base {
		t.Fatal("nil fresh should return the baseline")
	}
	if got := MergeReport(base, fresh); got != base {
		t.Fatal("empty ids should return the baseline")
	}

	// Missing IDs in fresh are ignored; present IDs are merged.
	partial := MergeReport(base, fresh, CheckPath, CheckShell)
	if got := partial.Results[resultIndexByID(partial.Results, CheckPath)]; got.Status != StatusWarn || got.Score != 70 {
		t.Fatalf("path not merged: %+v", got)
	}
	if got := partial.Results[resultIndexByID(partial.Results, CheckShell)]; got.Status != StatusPass || got.Score != 100 {
		t.Fatalf("missing fresh ID overwrote baseline: %+v", got)
	}

	// A result missing from the base is appended in canonical order.
	sparse := &Report{Schema: 1, StartedAt: time.Now()}
	sparse.Results = []Result{
		mergeResult(CheckShell, StatusPass, 100, "ok"),
		mergeResult(CheckPath, StatusPass, 100, "ok"),
	}
	added := MergeReport(sparse, fresh, CheckPath)
	ids := make([]string, 0, len(added.Results))
	for _, r := range added.Results {
		ids = append(ids, r.ID)
	}
	want := []string{CheckPath, CheckShell}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] {
		t.Fatalf("merged order = %v, want %v", ids, want)
	}

	// An informational projects warning is reported but does not move the score.
	warnFresh := &Report{StartedAt: time.Now(), Results: []Result{
		mergeResult(CheckProjects, StatusWarn, 80, "dirty",
			Issue{Check: CheckProjects, Severity: StatusWarn, Message: "dirty repo"}),
	}}
	withProjects := MergeReport(base, warnFresh, CheckProjects)
	if withProjects.Summary.Warn != 1 || withProjects.Summary.Score != 100 || withProjects.Summary.Cause != CauseHealthy {
		t.Fatalf("informational projects warning should not change score: %+v", withProjects.Summary)
	}
	if len(withProjects.Summary.Issues) != 1 {
		t.Fatalf("projects warning should appear in summary issues: %+v", withProjects.Summary.Issues)
	}
}
