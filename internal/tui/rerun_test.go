package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"devdoctor/internal/check"
)

func reportResultIndex(rep *check.Report, id string) int {
	for i, r := range rep.Results {
		if r.ID == id {
			return i
		}
	}
	return -1
}

func reportResult(rep *check.Report, id string) check.Result {
	if i := reportResultIndex(rep, id); i >= 0 {
		return rep.Results[i]
	}
	return check.Result{}
}

// newPartialRunner simulates a partial audit for secrets and projects. It
// records the options it receives, emits events (including one unaffected
// check that the TUI must ignore) and returns the partial report.
func newPartialRunner() (Runner, chan check.Options) {
	optsCh := make(chan check.Options, 4)
	runner := func(_ context.Context, opts check.Options, emit func(check.Event)) *check.Report {
		optsCh <- opts
		secretsRes := check.Result{
			ID: check.CheckSecrets, Title: "Exposed secrets", Category: "Secrets",
			Status: check.StatusFail, Score: 40, Message: "1 exposed secret found in 1 file.",
			Issues: []check.Issue{{Check: check.CheckSecrets, Severity: check.StatusFail, Message: "GitHub token in .env"}},
		}
		projectsRes := check.Result{
			ID: check.CheckProjects, Title: "Projects", Category: "Projects",
			Status: check.StatusWarn, Score: 80, Message: "Projects has 1 warning.",
			Issues: []check.Issue{{Check: check.CheckProjects, Severity: check.StatusWarn, Message: "1 repository with uncommitted files."}},
		}
		emit(check.Event{Type: check.EventProgress, ID: check.CheckSecrets, Progress: 0.5, Note: "Scanning project .env"})
		emit(check.Event{Type: check.EventResult, ID: check.CheckSecrets, Result: &secretsRes})
		skipPath := check.Result{ID: check.CheckPath, Title: "PATH & environment", Status: check.StatusSkip, Message: "Not selected for this run (--only)."}
		emit(check.Event{Type: check.EventResult, ID: check.CheckPath, Result: &skipPath})
		emit(check.Event{Type: check.EventProgress, ID: check.CheckProjects, Progress: 0.5, Note: "Inspecting repos"})
		emit(check.Event{Type: check.EventResult, ID: check.CheckProjects, Result: &projectsRes})

		rep := &check.Report{Schema: 1, Version: "test", StartedAt: time.Now()}
		for _, def := range check.Definitions {
			res := check.Result{ID: def.ID, Title: def.Title, Category: def.Category, Status: check.StatusSkip, Message: "Not selected for this run (--only)."}
			switch def.ID {
			case check.CheckSecrets:
				res = secretsRes
			case check.CheckProjects:
				res = projectsRes
			}
			rep.Results = append(rep.Results, res)
		}
		emit(check.Event{Type: check.EventDone, Report: rep})
		return rep
	}
	return runner, optsCh
}

func waitForRunnerOpts(t *testing.T, ch chan check.Options) check.Options {
	t.Helper()
	select {
	case opts := <-ch:
		return opts
	case <-time.After(2 * time.Second):
		t.Fatal("runner was not started")
		return check.Options{}
	}
}

func finishedModelForRerun(t *testing.T, runner Runner, opts check.Options) (*Model, *check.Report) {
	t.Helper()
	m := New("test", opts, runner)
	m.width, m.height, m.ready = 110, 32, true
	base := demoReport()
	i := reportResultIndex(base, check.CheckProjects)
	base.Results[i].Status = check.StatusSkip
	base.Results[i].Score = 0
	base.Results[i].Message = "No project roots given — pass --roots <dir> to scan repositories."
	base.Results[i].Issues = nil
	base.Results[i].Metrics = nil
	m.report = base
	m.finished = true
	m.results = map[string]check.Result{}
	for _, res := range base.Results {
		m.results[res.ID] = res
	}
	m.elapsed = 12 * time.Second
	m.displayScore = base.Summary.Score
	return m, base
}

func TestPartialRerunAfterChoosingPath(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "Projects")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	runner, optsCh := newPartialRunner()
	m, base := finishedModelForRerun(t, runner, check.Options{Profile: "standard"})
	baseSeconds := base.Summary.Score
	baseSecrets := reportResult(base, check.CheckSecrets)
	baseShell := reportResult(base, check.CheckShell)

	typeRunes(m, "p")
	specialKey(m, tea.KeyCtrlU)
	typeRunes(m, proj)
	specialKey(m, tea.KeyEnter)

	if m.pathOpen {
		t.Fatal("prompt should close after a valid folder")
	}
	if len(m.opts.Roots) != 1 || m.opts.Roots[0] != filepath.Clean(proj) || m.opts.NoProjects {
		t.Fatalf("roots/NoProjects not updated: %+v", m.opts)
	}
	if m.finished || m.report != nil {
		t.Fatalf("partial rerun should be in flight: finished=%v report=%v", m.finished, m.report)
	}
	if m.baseReport != base {
		t.Fatal("baseReport should hold the finished report during the rerun")
	}
	if len(m.rerunIDs) != 2 || !m.rerunIDs[check.CheckSecrets] || !m.rerunIDs[check.CheckProjects] {
		t.Fatalf("rerunIDs = %v, want secrets and projects", m.rerunIDs)
	}
	if _, ok := m.results[check.CheckSecrets]; ok {
		t.Fatal("secrets result should be cleared while it reruns")
	}
	if _, ok := m.results[check.CheckProjects]; ok {
		t.Fatal("projects result should be cleared while it reruns")
	}
	if got := m.results[check.CheckPath]; got.Status != check.StatusPass {
		t.Fatalf("unaffected result should stay visible: %+v", got)
	}
	if m.opts.Only != nil || m.opts.Skip != nil {
		t.Fatalf("partial selection leaked into model opts: %+v", m.opts)
	}
	if !strings.Contains(m.toast, "Rescanning secrets and projects") {
		t.Fatalf("toast = %q", m.toast)
	}
	if !m.started.Equal(base.StartedAt) {
		t.Fatalf("timer should continue from the baseline start: %v vs %v", m.started, base.StartedAt)
	}

	opts := waitForRunnerOpts(t, optsCh)
	if len(opts.Only) != 2 || opts.Only[0] != check.CheckSecrets || opts.Only[1] != check.CheckProjects {
		t.Fatalf("partial runner Only = %v, want [secrets projects]", opts.Only)
	}
	if len(opts.Skip) != 0 || opts.NoProjects || len(opts.Roots) != 1 || opts.Roots[0] != filepath.Clean(proj) {
		t.Fatalf("partial runner options wrong: %+v", opts)
	}

	// The live view must fit while the partial rerun is in progress.
	assertViewFits(t, "partial live", m.View(), m.width, m.height)

	// Drive the simulated engine events through the model.
drain:
	for {
		select {
		case ev, ok := <-m.events:
			if !ok {
				t.Fatal("event channel closed before EventDone")
			}
			m.handleEvent(ev)
			if ev.Type == check.EventDone {
				break drain
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for EventDone")
		}
	}

	if !m.finished || m.report == nil {
		t.Fatal("merged report should finish the run")
	}
	if m.baseReport != nil || m.rerunIDs != nil {
		t.Fatalf("rerun state not cleared: base=%v ids=%v", m.baseReport != nil, m.rerunIDs)
	}
	if m.report == base {
		t.Fatal("finished report should be a merged copy, not the baseline pointer")
	}
	if !m.report.StartedAt.Equal(base.StartedAt) {
		t.Fatalf("merged StartedAt = %v, want baseline %v", m.report.StartedAt, base.StartedAt)
	}

	// Replaced results.
	if got := reportResult(m.report, check.CheckSecrets); got.Status != check.StatusFail || got.Score != 40 {
		t.Fatalf("merged secrets = %+v", got)
	}
	if got := reportResult(m.report, check.CheckProjects); got.Status != check.StatusWarn || got.Score != 80 {
		t.Fatalf("merged projects = %+v", got)
	}
	// Unaffected results survive, including the ignored skip event for path.
	if got := reportResult(m.report, check.CheckPath); got.Status != check.StatusPass || got.Score != 92 {
		t.Fatalf("merged path = %+v, want preserved baseline result", got)
	}
	if got := reportResult(m.report, check.CheckShell); got.Status != baseShell.Status || got.Score != baseShell.Score {
		t.Fatalf("merged shell = %+v, want %+v", got, baseShell)
	}
	if got := m.results[check.CheckPath]; got.Status != check.StatusPass {
		t.Fatalf("live results path overwritten by ignored event: %+v", got)
	}

	// Summary recomputed: pass 4, warn 2 (shell + projects), fail 1 (secrets).
	// Score = (80*92 + 20*40 + 10*55) / 100 = 77.9.
	wantScore := 77.9
	if m.report.Summary.Score != wantScore || m.report.Summary.Grade != check.Grade(wantScore) {
		t.Fatalf("merged summary = %.1f/%s, want %.1f/%s", m.report.Summary.Score, m.report.Summary.Grade, wantScore, check.Grade(wantScore))
	}
	if m.report.Summary.Pass != 4 || m.report.Summary.Warn != 2 || m.report.Summary.Fail != 1 || m.report.Summary.Skip != 0 {
		t.Fatalf("merged counts = pass %d warn %d fail %d skip %d", m.report.Summary.Pass, m.report.Summary.Warn, m.report.Summary.Fail, m.report.Summary.Skip)
	}
	if m.report.Summary.Cause != check.CauseSecrets {
		t.Fatalf("merged cause = %q, want %q", m.report.Summary.Cause, check.CauseSecrets)
	}
	if !strings.Contains(strings.Join(m.report.Summary.Evidence, " "), "GitHub token") {
		t.Fatalf("merged evidence = %v", m.report.Summary.Evidence)
	}

	// The chosen path's result is focused, the toast clears and the timer
	// reflects the merged total duration.
	if m.cursor != 1+indexOf(check.CheckProjects) {
		t.Fatalf("cursor = %d, want Projects (%d)", m.cursor, 1+indexOf(check.CheckProjects))
	}
	if m.toast != "" {
		t.Fatalf("toast should clear when the rerun finishes: %q", m.toast)
	}
	if want := time.Duration(m.report.DurationMS) * time.Millisecond; m.elapsed != want {
		t.Fatalf("elapsed = %v, want %v", m.elapsed, want)
	}
	assertViewFits(t, "partial done", m.View(), m.width, m.height)
	if cmd := m.saveCmd(); cmd == nil {
		t.Fatal("saving should work after the merged report finishes")
	}

	// The baseline report stays untouched.
	if base.Summary.Score != baseSeconds || reportResult(base, check.CheckSecrets).Score != baseSecrets.Score || reportResult(base, check.CheckSecrets).Status != baseSecrets.Status {
		t.Fatalf("baseline report was mutated: %+v", base.Summary)
	}
	if reportResult(base, check.CheckProjects).Status != check.StatusSkip {
		t.Fatal("baseline projects result was mutated")
	}
}

func TestPathPromptWithoutAffectedChecksSkipsRerun(t *testing.T) {
	tmp := t.TempDir()
	var calls int32
	runner := func(context.Context, check.Options, func(check.Event)) *check.Report {
		atomic.AddInt32(&calls, 1)
		return &check.Report{}
	}
	m, base := finishedModelForRerun(t, runner, check.Options{Profile: "standard", Only: []string{check.CheckPath}})

	typeRunes(m, "p")
	specialKey(m, tea.KeyCtrlU)
	typeRunes(m, tmp)
	specialKey(m, tea.KeyEnter)

	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("runner called %d times, want 0 when neither secrets nor projects is selected", got)
	}
	if !m.finished || m.report != base {
		t.Fatal("existing report should stay untouched when nothing is rescanned")
	}
	if len(m.opts.Roots) != 1 || m.opts.Roots[0] != filepath.Clean(tmp) {
		t.Fatalf("roots = %v, want [%s]", m.opts.Roots, filepath.Clean(tmp))
	}
	if !strings.Contains(m.toast, "nothing to rescan") {
		t.Fatalf("toast = %q, want explanation that nothing is selected to rescan", m.toast)
	}
	if m.baseReport != nil || m.rerunIDs != nil {
		t.Fatalf("no rerun state should be set: base=%v ids=%v", m.baseReport != nil, m.rerunIDs)
	}
}

func TestAffectedChecksFollowSelection(t *testing.T) {
	cases := []struct {
		name string
		only []string
		skip []string
		want []string
	}{
		{"default", nil, nil, []string{check.CheckSecrets, check.CheckProjects}},
		{"only path", []string{check.CheckPath}, nil, nil},
		{"only projects", []string{check.CheckProjects}, nil, []string{check.CheckProjects}},
		{"only secrets", []string{check.CheckSecrets}, nil, []string{check.CheckSecrets}},
		{"skip secrets", nil, []string{check.CheckSecrets}, []string{check.CheckProjects}},
		{"skip both", nil, []string{check.CheckSecrets, check.CheckProjects}, nil},
		{"only secrets and projects", []string{check.CheckSecrets, check.CheckProjects}, nil, []string{check.CheckSecrets, check.CheckProjects}},
	}
	for _, tc := range cases {
		m := &Model{opts: check.Options{Only: tc.only, Skip: tc.skip}}
		got := m.affectedChecks()
		if len(got) != len(tc.want) {
			t.Errorf("%s: affectedChecks = %v, want %v", tc.name, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: affectedChecks = %v, want %v", tc.name, got, tc.want)
				break
			}
		}
	}
}

func TestRescanLabel(t *testing.T) {
	if got := rescanLabel([]string{check.CheckSecrets, check.CheckProjects}); got != "secrets and projects" {
		t.Errorf("two checks label = %q", got)
	}
	if got := rescanLabel([]string{check.CheckProjects}); got != "projects" {
		t.Errorf("one check label = %q", got)
	}
}
