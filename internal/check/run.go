package check

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

type checkFunc func(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result

type step struct {
	id string
	fn checkFunc
}

var steps = []step{
	{CheckPath, runPath},
	{CheckToolchains, runToolchains},
	{CheckGit, runGit},
	{CheckSSH, runSSH},
	{CheckSecrets, runSecrets},
	{CheckShell, runShell},
	{CheckProjects, runProjects},
}

// Run executes every check in order and streams events to emit. It always
// finishes by emitting EventDone with the finalized report.
func Run(ctx context.Context, opts Options, emit func(Event)) *Report {
	if emit == nil {
		emit = func(Event) {}
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	penv := defaultEnv()
	report := &Report{
		Schema:      1,
		Version:     Version,
		StartedAt:   time.Now(),
		GeneratedBy: "devdoctor",
	}
	if hostname, err := os.Hostname(); err == nil {
		report.Host = HostInfo{Hostname: hostname, OS: runtime.GOOS, Arch: runtime.GOARCH}
	} else {
		report.Host = HostInfo{OS: runtime.GOOS, Arch: runtime.GOARCH}
	}
	profile := opts.Profile
	if profile == "" {
		profile = "standard"
	}
	workDir, _ := os.Getwd()
	report.Env = EnvInfo{
		Profile: profile,
		Home:    penv.home,
		WorkDir: workDir,
		Shell:   envShell(),
	}

	start := func(id string) {
		select {
		case <-ctx.Done():
			return
		default:
		}
		emit(Event{Type: EventProgress, ID: id, Progress: 0, Note: "Starting"})
	}
	finish := func(res Result) {
		res.Title = Definition(res.ID).Title
		if res.Category == "" {
			res.Category = Definition(res.ID).Category
		}
		report.Results = append(report.Results, res)
		copy := res
		emit(Event{Type: EventResult, ID: res.ID, Result: &copy, Progress: 1})
	}
	skipped := func(id string) {
		finish(Result{
			ID: id, Title: Definition(id).Title, Category: Definition(id).Category,
			Status: StatusSkip, Message: "Skipped — the run was interrupted.",
		})
	}

	onlySet, skipSet := selectionSet(opts.Only), selectionSet(opts.Skip)
	selectionReason := map[string]string{}
	for _, st := range steps {
		if reason := skipReasonFor(st.id, onlySet, skipSet); reason != "" {
			selectionReason[st.id] = reason
		}
	}

	for _, st := range steps {
		if ctx.Err() != nil {
			skipped(st.id)
			continue
		}
		if reason, off := selectionReason[st.id]; off {
			finish(Result{
				ID: st.id, Title: Definition(st.id).Title, Category: Definition(st.id).Category,
				Status: StatusSkip, Message: reason,
			})
			continue
		}
		if st.id == CheckProjects && opts.NoProjects {
			finish(Result{
				ID: CheckProjects, Title: Definition(CheckProjects).Title, Category: Definition(CheckProjects).Category,
				Status: StatusSkip, Message: "Project scan disabled.",
			})
			continue
		}
		start(st.id)
		finish(st.fn(ctx, opts, penv, emit))
	}

	finalize(report)
	emit(Event{Type: EventDone, Report: report})
	return report
}

// finalize computes scores, grade, counts, cause and the verdict.
func finalize(report *Report) *Report {
	report.FinishedAt = time.Now()
	report.DurationMS = report.FinishedAt.Sub(report.StartedAt).Milliseconds()

	var weighted, weights float64
	var issues []Issue
	byID := map[string]Result{}
	for _, res := range report.Results {
		byID[res.ID] = res
		switch res.Status {
		case StatusPass:
			report.Summary.Pass++
		case StatusWarn:
			report.Summary.Warn++
		case StatusFail:
			report.Summary.Fail++
		default:
			report.Summary.Skip++
		}
		for _, issue := range res.Issues {
			if issue.Severity == StatusFail || issue.Severity == StatusWarn {
				issues = append(issues, issue)
			}
		}
		weight := Definition(res.ID).Weight
		if res.Status == StatusSkip || weight == 0 {
			continue
		}
		weighted += weight * res.Score
		weights += weight
	}
	if weights > 0 {
		report.Summary.Score = round1(weighted / weights)
		report.Summary.Grade = Grade(report.Summary.Score)
		report.Summary.Verdict = verdict(report.Summary.Score, report.Summary.Warn, report.Summary.Fail)
	} else {
		report.Summary.Score = 0
		report.Summary.Grade = GradeUnscored
		report.Summary.Verdict = "No scored checks ran, so there is no score to report."
	}
	report.Summary.Cause, report.Summary.Evidence = diagnose(report, byID)

	sort.SliceStable(issues, func(i, j int) bool {
		return issues[i].Severity.Severity() < issues[j].Severity.Severity()
	})
	if len(issues) > 12 {
		issues = issues[:12]
	}
	report.Summary.Issues = issues
	return report
}

var diagnoseOrder = []string{
	CheckSecrets, CheckSSH, CheckGit, CheckPath, CheckToolchains, CheckShell,
}

func causeFor(id string) string {
	switch id {
	case CheckSecrets:
		return CauseSecrets
	case CheckSSH:
		return CauseSSH
	case CheckGit:
		return CauseGit
	case CheckPath:
		return CausePath
	case CheckToolchains:
		return CauseToolchains
	case CheckShell:
		return CauseShell
	case CheckProjects:
		return CauseProjects
	default:
		return CauseUnknown
	}
}

// diagnose attributes an unhealthy result to the most likely layer using the
// evidence collected by the checks. It never overrides the verdict; it only
// explains where to look first. Priority:
// secrets > ssh > git > path > toolchains > shell > unknown.
func diagnose(report *Report, byID map[string]Result) (string, []string) {
	var evidence []string
	add := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		msg = strings.TrimSpace(msg)
		if msg == "" {
			return
		}
		for _, existing := range evidence {
			if existing == msg {
				return
			}
		}
		if len(evidence) < 4 {
			evidence = append(evidence, msg)
		}
	}

	weightedProblem := false
	scoredRan := false
	for _, res := range report.Results {
		w := Definition(res.ID).Weight
		if w > 0 && res.Status != StatusSkip {
			scoredRan = true
		}
		if w > 0 && (res.Status == StatusWarn || res.Status == StatusFail) {
			weightedProblem = true
		}
	}

	bad := map[string]bool{}
	for _, id := range diagnoseOrder {
		res, ok := byID[id]
		if !ok {
			continue
		}
		if res.Status != StatusWarn && res.Status != StatusFail {
			continue
		}
		if Definition(id).Weight > 0 {
			weightedProblem = true
		}
		bad[id] = true
	}

	// Collect evidence in priority order, at most four lines overall.
	for _, id := range diagnoseOrder {
		if !bad[id] || len(evidence) >= 4 {
			continue
		}
		res := byID[id]
		added := 0
		for _, issue := range res.Issues {
			if issue.Severity != StatusFail && issue.Severity != StatusWarn {
				continue
			}
			add("%s: %s", res.Title, issue.Message)
			added++
			if added >= 2 || len(evidence) >= 4 {
				break
			}
		}
		if added == 0 && res.Message != "" {
			add("%s: %s", res.Title, res.Message)
		}
	}

	if !weightedProblem {
		if proj, ok := byID[CheckProjects]; ok && proj.Status == StatusWarn {
			add("Projects: %s", proj.Message)
		}
		if scoredRan {
			add("All scored checks passed.")
		} else {
			add("No scored checks ran.")
		}
		return CauseHealthy, evidence
	}

	for _, id := range diagnoseOrder {
		if bad[id] {
			return causeFor(id), evidence
		}
	}
	return CauseUnknown, evidence
}

// Grade maps a score to a letter grade.
func Grade(score float64) string {
	switch {
	case score >= 95:
		return "A+"
	case score >= 90:
		return "A"
	case score >= 85:
		return "A-"
	case score >= 80:
		return "B+"
	case score >= 75:
		return "B"
	case score >= 70:
		return "B-"
	case score >= 65:
		return "C+"
	case score >= 60:
		return "C"
	case score >= 50:
		return "D"
	default:
		return "F"
	}
}

func verdict(score float64, warn, fail int) string {
	switch {
	case fail > 0 && score >= 80:
		return "The environment mostly works, but at least one check failed."
	case fail > 0 && score >= 65:
		return "The environment works with noticeable issues and at least one failed check."
	case fail > 0 && score >= 45:
		return "The environment is degraded; failing checks will get in the way of daily work."
	case fail > 0:
		return "The environment is failing essential checks and needs attention."
	case score >= 90 && warn > 0:
		return "The environment is healthy, with minor findings worth a look."
	case score >= 90:
		return "Your development environment is healthy."
	case score >= 80:
		return "The environment works well, with a few rough edges."
	case score >= 65:
		return "The environment works but shows noticeable rough edges."
	case score >= 45:
		return "The environment is degraded and likely to cause friction."
	default:
		return "The environment scored low; several checks need attention."
	}
}

func envShell() string {
	if runtime.GOOS == "windows" {
		if v := strings.TrimSpace(os.Getenv("ComSpec")); v != "" {
			return v
		}
		return "powershell"
	}
	if v := strings.TrimSpace(os.Getenv("SHELL")); v != "" {
		return v
	}
	return ""
}
