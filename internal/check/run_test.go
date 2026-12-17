package check

import (
	"context"
	"strings"
	"testing"
	"time"
)

func mkResult(id string, status Status, score float64, issues ...Issue) Result {
	d := Definition(id)
	return Result{
		ID: id, Title: d.Title, Category: d.Category,
		Status: status, Score: score, Issues: issues,
	}
}

func TestRunCanceledEmitsDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var events []Event
	report := Run(ctx, Options{Profile: "quick", Timeout: time.Second}, func(ev Event) {
		events = append(events, ev)
	})
	if report == nil {
		t.Fatal("Run returned nil report")
	}
	if report.GeneratedBy != "devdoctor" || report.Schema != 1 {
		t.Fatalf("unexpected report header: %+v", report)
	}
	if report.Env.Profile != "quick" {
		t.Fatalf("Env.Profile = %q, want quick", report.Env.Profile)
	}
	if len(report.Results) != len(Definitions) {
		t.Fatalf("got %d results, want %d", len(report.Results), len(Definitions))
	}

	done := 0
	var resultIDs []string
	for _, ev := range events {
		switch ev.Type {
		case EventResult:
			if ev.Result == nil {
				t.Fatal("EventResult without result")
			}
			resultIDs = append(resultIDs, ev.Result.ID)
			if ev.Result.Title == "" || ev.Result.Category == "" {
				t.Fatalf("result missing title/category: %+v", ev.Result)
			}
		case EventDone:
			done++
			if ev.Report != report {
				t.Fatal("EventDone carried a different report pointer")
			}
		}
	}
	if done != 1 {
		t.Fatalf("EventDone emitted %d times, want 1", done)
	}
	if len(events) == 0 || events[len(events)-1].Type != EventDone {
		t.Fatal("EventDone was not the last event")
	}
	if len(resultIDs) != len(Definitions) {
		t.Fatalf("got %d result events, want %d", len(resultIDs), len(Definitions))
	}
	for i, def := range Definitions {
		if resultIDs[i] != def.ID {
			t.Fatalf("result event %d = %q, want %q", i, resultIDs[i], def.ID)
		}
		if report.Results[i].Status != StatusSkip {
			t.Fatalf("%s: status = %s, want skip", def.ID, report.Results[i].Status)
		}
	}
	if report.Summary.Skip != len(Definitions) {
		t.Fatalf("Summary.Skip = %d, want %d", report.Summary.Skip, len(Definitions))
	}
}

func TestFinalizeWeightedScore(t *testing.T) {
	started := time.Now().Add(-2 * time.Second)
	report := &Report{
		Schema:    1,
		Version:   "test",
		StartedAt: started,
		Results: []Result{
			mkResult(CheckPath, StatusFail, 30, Issue{
				Check: CheckPath, Severity: StatusFail, Message: "PATH contains unsafe entries.",
			}),
			mkResult(CheckToolchains, StatusWarn, 90, Issue{
				Check: CheckToolchains, Severity: StatusWarn, Message: "`python` is shadowed.",
			}),
			mkResult(CheckGit, StatusPass, 100),
			mkResult(CheckSSH, StatusPass, 100),
			mkResult(CheckSecrets, StatusPass, 100),
			mkResult(CheckShell, StatusPass, 100),
			mkResult(CheckProjects, StatusPass, 100),
		},
	}
	finalize(report)

	// (20*30 + 20*90 + 15*100 + 15*100 + 20*100 + 10*100) / 100 = 84.0
	if report.Summary.Score != 84 {
		t.Fatalf("score = %v, want 84", report.Summary.Score)
	}
	if report.Summary.Grade != "B+" {
		t.Fatalf("grade = %q, want B+", report.Summary.Grade)
	}
	if report.Summary.Pass != 5 || report.Summary.Warn != 1 || report.Summary.Fail != 1 || report.Summary.Skip != 0 {
		t.Fatalf("counts = pass %d warn %d fail %d skip %d", report.Summary.Pass, report.Summary.Warn, report.Summary.Fail, report.Summary.Skip)
	}
	if report.Summary.Cause != CausePath {
		t.Fatalf("cause = %q, want %q", report.Summary.Cause, CausePath)
	}
	if len(report.Summary.Issues) != 2 {
		t.Fatalf("summary issues = %d, want 2", len(report.Summary.Issues))
	}
	if report.Summary.Issues[0].Severity != StatusFail {
		t.Fatalf("issues are not sorted fail-first: %+v", report.Summary.Issues)
	}
	if !strings.Contains(report.Summary.Verdict, "at least one check failed") {
		t.Fatalf("verdict = %q", report.Summary.Verdict)
	}
	if report.FinishedAt.Before(started) || report.DurationMS < 1000 {
		t.Fatalf("timing not finalized: finished=%v duration=%dms", report.FinishedAt, report.DurationMS)
	}
}

func TestFinalizeSkipsUnweightedAndSkippedChecks(t *testing.T) {
	report := &Report{
		StartedAt: time.Now(),
		Results: []Result{
			mkResult(CheckPath, StatusPass, 100),
			mkResult(CheckToolchains, StatusSkip, 0),
			mkResult(CheckGit, StatusSkip, 0),
			mkResult(CheckSSH, StatusSkip, 0),
			mkResult(CheckSecrets, StatusSkip, 0),
			mkResult(CheckShell, StatusSkip, 0),
			mkResult(CheckProjects, StatusWarn, 70),
		},
	}
	finalize(report)
	if report.Summary.Score != 100 {
		t.Fatalf("score = %v, want 100 (skipped and unweighted checks excluded)", report.Summary.Score)
	}
	if report.Summary.Cause != CauseHealthy {
		t.Fatalf("cause = %q, want healthy", report.Summary.Cause)
	}
	if len(report.Summary.Evidence) == 0 || !strings.Contains(strings.Join(report.Summary.Evidence, " "), "All scored checks passed") {
		t.Fatalf("evidence = %v", report.Summary.Evidence)
	}
}

func TestDiagnosePriority(t *testing.T) {
	build := func(overrides map[string]Status) (*Report, map[string]Result) {
		report := &Report{StartedAt: time.Now()}
		byID := map[string]Result{}
		for _, def := range Definitions {
			status := StatusPass
			if s, ok := overrides[def.ID]; ok {
				status = s
			}
			score := 100.0
			var issues []Issue
			if status == StatusWarn {
				score = 90
				issues = []Issue{{Check: def.ID, Severity: StatusWarn, Message: def.ID + " warning"}}
			}
			if status == StatusFail {
				score = 0
				issues = []Issue{{Check: def.ID, Severity: StatusFail, Message: def.ID + " failure"}}
			}
			res := mkResult(def.ID, status, score, issues...)
			report.Results = append(report.Results, res)
			byID[def.ID] = res
		}
		return report, byID
	}

	cases := []struct {
		name      string
		overrides map[string]Status
		want      string
		evidence  string
	}{
		{"healthy", nil, CauseHealthy, "All scored checks passed."},
		{"secrets beats ssh", map[string]Status{CheckSecrets: StatusWarn, CheckSSH: StatusFail, CheckGit: StatusWarn, CheckPath: StatusFail}, CauseSecrets, "Exposed secrets:"},
		{"ssh beats git", map[string]Status{CheckSSH: StatusFail, CheckGit: StatusWarn}, CauseSSH, "SSH & keys:"},
		{"git beats path", map[string]Status{CheckGit: StatusWarn, CheckPath: StatusFail}, CauseGit, "Git configuration:"},
		{"path beats toolchains", map[string]Status{CheckPath: StatusWarn, CheckToolchains: StatusFail, CheckShell: StatusFail}, CausePath, "PATH & environment:"},
		{"toolchains beats shell", map[string]Status{CheckToolchains: StatusWarn, CheckShell: StatusFail}, CauseToolchains, "Toolchains:"},
		{"shell last", map[string]Status{CheckShell: StatusFail}, CauseShell, "Shell & startup:"},
		{"projects are informational", map[string]Status{CheckProjects: StatusWarn}, CauseHealthy, "All scored checks passed."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report, byID := build(tc.overrides)
			cause, evidence := diagnose(report, byID)
			if cause != tc.want {
				t.Fatalf("cause = %q, want %q (evidence=%v)", cause, tc.want, evidence)
			}
			joined := strings.Join(evidence, "\n")
			if !strings.Contains(joined, tc.evidence) {
				t.Fatalf("evidence = %v, want mention of %q", evidence, tc.evidence)
			}
			if len(evidence) > 4 {
				t.Fatalf("evidence has %d lines, want at most 4", len(evidence))
			}
		})
	}
}

func TestDiagnoseEvidenceIsCappedAndOrdered(t *testing.T) {
	report := &Report{StartedAt: time.Now()}
	byID := map[string]Result{}
	for _, def := range Definitions {
		res := mkResult(def.ID, StatusPass, 100)
		if def.ID == CheckSecrets {
			res.Status = StatusFail
			res.Score = 0
			res.Issues = []Issue{
				{Check: CheckSecrets, Severity: StatusFail, Message: "first secret"},
				{Check: CheckSecrets, Severity: StatusFail, Message: "second secret"},
				{Check: CheckSecrets, Severity: StatusFail, Message: "third secret"},
			}
		}
		if def.ID == CheckGit {
			res.Status = StatusWarn
			res.Score = 90
			res.Issues = []Issue{{Check: CheckGit, Severity: StatusWarn, Message: "git warning"}}
		}
		report.Results = append(report.Results, res)
		byID[def.ID] = res
	}
	cause, evidence := diagnose(report, byID)
	if cause != CauseSecrets {
		t.Fatalf("cause = %q", cause)
	}
	if len(evidence) != 3 {
		t.Fatalf("evidence lines = %d, want 3: %v", len(evidence), evidence)
	}
	joined := strings.Join(evidence, "\n")
	if !strings.Contains(joined, "first secret") || !strings.Contains(joined, "second secret") || !strings.Contains(joined, "git warning") {
		t.Fatalf("unexpected evidence: %v", evidence)
	}
	if strings.Contains(joined, "third secret") {
		t.Fatalf("evidence should stop at two issues per check: %v", evidence)
	}
}
