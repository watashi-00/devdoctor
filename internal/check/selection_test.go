package check

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResolveSelection(t *testing.T) {
	only, skip, err := ResolveSelection(nil, nil)
	if err != nil || len(only) != 0 || len(skip) != 0 {
		t.Fatalf("empty selection: only=%v skip=%v err=%v", only, skip, err)
	}

	only, skip, err = ResolveSelection([]string{"git", "secrets,path", " PATH "}, []string{"projects,shell"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{CheckPath, CheckGit, CheckSecrets}; !reflect.DeepEqual(only, want) {
		t.Errorf("only = %v, want %v (canonical execution order)", only, want)
	}
	if want := []string{CheckShell, CheckProjects}; !reflect.DeepEqual(skip, want) {
		t.Errorf("skip = %v, want %v", skip, want)
	}

	cases := []struct {
		name       string
		only       []string
		skip       []string
		substring  string
		listsValid bool
	}{
		{"unknown in only", []string{"git", "python"}, nil, `unknown check "python" for --only`, true},
		{"unknown in skip", nil, []string{"nope"}, `unknown check "nope" for --skip`, true},
		{"overlap", []string{"git"}, []string{"git"}, `both --only and --skip`, false},
	}
	for _, tc := range cases {
		_, _, err := ResolveSelection(tc.only, tc.skip)
		if err == nil {
			t.Errorf("%s: expected an error", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.substring) {
			t.Errorf("%s: error = %q, want mention of %q", tc.name, err, tc.substring)
		}
		if tc.listsValid && (!strings.Contains(err.Error(), CheckPath) || !strings.Contains(err.Error(), CheckSecrets)) {
			t.Errorf("%s: error should list the valid check IDs: %q", tc.name, err)
		}
	}
}

func TestSelected(t *testing.T) {
	cases := []struct {
		name string
		id   string
		only []string
		skip []string
		want bool
	}{
		{"no selection", CheckGit, nil, nil, true},
		{"only match", CheckGit, []string{"git"}, nil, true},
		{"only other", CheckGit, []string{"path"}, nil, false},
		{"only comma list", CheckSecrets, []string{"secrets,projects"}, nil, true},
		{"skip match", CheckGit, nil, []string{"git"}, false},
		{"skip comma list", CheckProjects, nil, []string{"secrets,projects"}, false},
		{"only with skip removing another", CheckSecrets, []string{"secrets", "projects"}, []string{"projects"}, true},
		{"blank values are ignored", CheckPath, []string{" , "}, []string{""}, true},
	}
	for _, tc := range cases {
		if got := Selected(tc.id, tc.only, tc.skip); got != tc.want {
			t.Errorf("%s: Selected(%q, %v, %v) = %v, want %v", tc.name, tc.id, tc.only, tc.skip, got, tc.want)
		}
	}
}

func TestRunSelectionSkipsDisabledChecks(t *testing.T) {
	// --only projects combined with NoProjects makes every check skip, so the
	// test stays fast and deterministic.
	opts := Options{
		Profile:    "quick",
		Timeout:    200 * time.Millisecond,
		Only:       []string{CheckProjects},
		NoProjects: true,
	}
	var events []Event
	report := Run(context.Background(), opts, func(ev Event) { events = append(events, ev) })

	if len(report.Results) != len(Definitions) {
		t.Fatalf("got %d results, want %d", len(report.Results), len(Definitions))
	}
	for _, res := range report.Results {
		if res.Status != StatusSkip {
			t.Errorf("%s: status = %s, want skip", res.ID, res.Status)
		}
		if res.ID == CheckProjects {
			if res.Message != "Project scan disabled." {
				t.Errorf("projects message = %q", res.Message)
			}
			continue
		}
		if res.Message != "Not selected for this run (--only)." {
			t.Errorf("%s: message = %q", res.ID, res.Message)
		}
	}
	if report.Summary.Grade != GradeUnscored {
		t.Errorf("grade = %q, want %q", report.Summary.Grade, GradeUnscored)
	}
	if report.Summary.Score != 0 {
		t.Errorf("score = %v, want 0 when nothing was scored", report.Summary.Score)
	}
	if !strings.Contains(report.Summary.Verdict, "No scored checks ran") {
		t.Errorf("verdict = %q", report.Summary.Verdict)
	}
	if report.Summary.Cause != CauseHealthy {
		t.Errorf("cause = %q, want %q", report.Summary.Cause, CauseHealthy)
	}
	if joined := strings.Join(report.Summary.Evidence, " "); !strings.Contains(joined, "No scored checks ran.") {
		t.Errorf("evidence = %v", report.Summary.Evidence)
	}
	if last := events[len(events)-1]; last.Type != EventDone || last.Report != report {
		t.Errorf("last event is not EventDone with the report: %+v", last)
	}
}

func TestRunSkipAllChecks(t *testing.T) {
	opts := Options{Profile: "quick", Timeout: 200 * time.Millisecond, Skip: CheckIDs()}
	report := Run(context.Background(), opts, nil)
	for _, res := range report.Results {
		if res.Status != StatusSkip {
			t.Errorf("%s: status = %s, want skip", res.ID, res.Status)
		}
		if res.Message != "Skipped for this run (--skip)." {
			t.Errorf("%s: message = %q", res.ID, res.Message)
		}
	}
	if report.Summary.Grade != GradeUnscored || report.Summary.Skip != len(Definitions) {
		t.Fatalf("unexpected summary: %+v", report.Summary)
	}
	if report.Summary.Pass != 0 || report.Summary.Warn != 0 || report.Summary.Fail != 0 {
		t.Fatalf("skipped checks leaked into counts: %+v", report.Summary)
	}
}

func TestFinalizeUnscoredWhenWeightedChecksSkip(t *testing.T) {
	report := &Report{StartedAt: time.Now()}
	for _, def := range Definitions {
		status := StatusSkip
		if def.ID == CheckProjects {
			status = StatusWarn
		}
		score := 0.0
		var issues []Issue
		if status == StatusWarn {
			score = 80
			issues = []Issue{{Check: def.ID, Severity: StatusWarn, Message: "uncommitted files"}}
		}
		report.Results = append(report.Results, mkResult(def.ID, status, score, issues...))
	}
	finalize(report)
	if report.Summary.Grade != GradeUnscored {
		t.Fatalf("grade = %q, want %q", report.Summary.Grade, GradeUnscored)
	}
	if report.Summary.Score != 0 {
		t.Fatalf("score = %v, want 0", report.Summary.Score)
	}
	joined := strings.Join(report.Summary.Evidence, "\n")
	if !strings.Contains(joined, "No scored checks ran.") || !strings.Contains(joined, "Projects:") {
		t.Fatalf("evidence = %v", report.Summary.Evidence)
	}
	if report.Summary.Cause != CauseHealthy {
		t.Fatalf("cause = %q, want healthy", report.Summary.Cause)
	}
}
