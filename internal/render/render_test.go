package render

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"devdoctor/internal/check"
)

func sampleReport(score float64, pathStatus check.Status, pathScore float64) *check.Report {
	rep := &check.Report{
		Schema:      1,
		Version:     "test",
		StartedAt:   time.Now().Add(-3 * time.Second),
		FinishedAt:  time.Now(),
		DurationMS:  3000,
		Host:        check.HostInfo{Hostname: "demo", OS: "linux", Arch: "amd64"},
		Env:         check.EnvInfo{Profile: "standard", Home: "/home/demo", WorkDir: "/home/demo/src/app", Shell: "/bin/zsh"},
		GeneratedBy: "devdoctor",
	}
	for _, def := range check.Definitions {
		res := check.Result{
			ID: def.ID, Title: def.Title, Category: def.Category,
			Status: check.StatusPass, Score: 100, Message: "clean",
			Metrics: []check.Metric{{Label: "PATH entries", Value: "69 entries"}, {Label: "Count", Value: "1"}},
		}
		if def.ID == check.CheckPath {
			res.Status = pathStatus
			res.Score = pathScore
			res.Message = "PATH changed"
			res.Metrics = []check.Metric{{Label: "PATH entries", Value: "70 entries"}, {Label: "New metric", Value: "x"}}
			if pathStatus == check.StatusPass {
				res.Metrics = []check.Metric{{Label: "PATH entries", Value: "69 entries"}, {Label: "Count", Value: "1"}}
			}
			if pathStatus != check.StatusPass {
				res.Issues = []check.Issue{{Check: check.CheckPath, Severity: pathStatus, Message: "PATH issue"}}
			}
		}
		rep.Results = append(rep.Results, res)
	}
	rep.Summary = check.Summary{
		Score: score, Grade: check.Grade(score),
		Verdict: "Verdict text", Cause: check.CauseHealthy,
		Pass: 6, Warn: 1, Fail: 0, Skip: 0,
		Evidence: []string{"All scored checks passed."},
		Issues:   []check.Issue{{Check: check.CheckShell, Severity: check.StatusWarn, Message: "Shell startup slow", Hint: "Lazy load", Fix: "edit profile"}},
	}
	return rep
}

func TestPlainAndJSON(t *testing.T) {
	rep := sampleReport(91, check.StatusWarn, 90)
	var buf bytes.Buffer
	Plain(&buf, rep)
	out := buf.String()
	for _, want := range []string{"DEVDOCTOR", "PATH & environment", "SUMMARY", "ISSUES", "Shell startup slow", "edit profile", "Likely cause", "profile standard"} {
		if !strings.Contains(out, want) {
			t.Errorf("plain output missing %q:\n%s", want, out)
		}
	}

	buf.Reset()
	if err := JSON(&buf, rep); err != nil {
		t.Fatal(err)
	}
	var decoded check.Report
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if decoded.Summary.Score != 91 || len(decoded.Results) != len(check.Definitions) {
		t.Fatalf("JSON round-trip lost data: %+v", decoded.Summary)
	}
}

func TestPlainUnscoredSummary(t *testing.T) {
	rep := sampleReport(0, check.StatusSkip, 0)
	rep.Summary.Score = 0
	rep.Summary.Grade = check.GradeUnscored
	rep.Summary.Verdict = "No scored checks ran, so there is no score to report."
	rep.Summary.Cause = check.CauseHealthy
	rep.Summary.Evidence = []string{"No scored checks ran."}
	rep.Summary.Pass, rep.Summary.Warn, rep.Summary.Fail = 0, 0, 0
	rep.Summary.Skip = len(check.Definitions)
	for i := range rep.Results {
		rep.Results[i].Status = check.StatusSkip
		rep.Results[i].Score = 0
		rep.Results[i].Message = "Not selected for this run (--only)."
		rep.Results[i].Issues = nil
	}
	var buf bytes.Buffer
	Plain(&buf, rep)
	out := buf.String()
	for _, want := range []string{"SUMMARY", "n/a — no scored checks ran", "No scored checks ran, so there is no score to report.", "7 skipped"} {
		if !strings.Contains(out, want) {
			t.Errorf("unscored plain output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "0/100") || strings.Contains(out, "Grade F") {
		t.Errorf("unscored plain output invented a failing score:\n%s", out)
	}
}

func TestLoadReportAndCompare(t *testing.T) {
	dir := t.TempDir()
	before := sampleReport(95, check.StatusPass, 100)
	after := sampleReport(81, check.StatusWarn, 70)
	beforePath := filepath.Join(dir, "before.json")
	afterPath := filepath.Join(dir, "after.json")

	write := func(path string, rep *check.Report) {
		var buf bytes.Buffer
		if err := JSON(&buf, rep); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(beforePath, before)
	write(afterPath, after)

	loadedBefore, err := LoadReport(beforePath)
	if err != nil {
		t.Fatal(err)
	}
	loadedAfter, err := LoadReport(afterPath)
	if err != nil {
		t.Fatal(err)
	}
	diff := Compare(loadedBefore, loadedAfter)
	if diff.ScoreDelta != -14 {
		t.Fatalf("ScoreDelta = %v, want -14", diff.ScoreDelta)
	}
	if !diff.HasRegression {
		t.Fatal("expected a regression to be flagged")
	}
	foundPath := false
	for _, c := range diff.Checks {
		if c.ID == check.CheckPath {
			foundPath = true
			if c.Before == nil || c.After == nil || c.Before.Status == c.After.Status {
				t.Fatalf("status change missing: %+v", c)
			}
			if !strings.Contains(c.StatusChange, "regressed") {
				t.Fatalf("StatusChange = %q", c.StatusChange)
			}
			hasChanged, hasRemoved, hasAdded := false, false, false
			for _, m := range c.Metrics {
				switch {
				case m.Label == "PATH entries" && m.State == "changed":
					hasChanged = true
				case m.Label == "Count" && m.State == "removed":
					hasRemoved = true
				case m.Label == "New metric" && m.State == "added":
					hasAdded = true
				}
			}
			if !hasChanged || !hasRemoved || !hasAdded {
				t.Fatalf("metric diff incomplete: %+v", c.Metrics)
			}
		}
	}
	if !foundPath {
		t.Fatalf("path check diff missing: %+v", diff.Checks)
	}

	var buf bytes.Buffer
	PlainCompare(&buf, diff)
	if !strings.Contains(buf.String(), "DEVDOCTOR") || !strings.Contains(buf.String(), "CHECKS") {
		t.Fatalf("unexpected compare output:\n%s", buf.String())
	}
	buf.Reset()
	if err := CompareJSON(&buf, diff); err != nil {
		t.Fatal(err)
	}
	var decoded Diff
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid compare JSON: %v", err)
	}

	if _, err := LoadReport(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("expected an error for a missing file")
	}
	badPath := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badPath, []byte(`{"hello":"world"}`), 0o644)
	if _, err := LoadReport(badPath); err == nil {
		t.Error("expected an error for a non-report JSON file")
	}
}
