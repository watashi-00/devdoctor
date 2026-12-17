package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"devdoctor/internal/check"
)

func demoReport() *check.Report {
	rep := &check.Report{
		Schema:     1,
		Version:    "test",
		StartedAt:  time.Now().Add(-12 * time.Second),
		FinishedAt: time.Now(),
		DurationMS: 12000,
		Host:       check.HostInfo{Hostname: "demo-host", OS: "windows", Arch: "amd64"},
		Env:        check.EnvInfo{Profile: "standard", Home: `C:\Users\demo`, WorkDir: `C:\Users\demo\Projects\app`, Shell: "pwsh"},
	}
	for _, def := range check.Definitions {
		res := check.Result{
			ID: def.ID, Title: def.Title, Category: def.Category,
			Status: check.StatusPass, Score: 92,
			Message: "Everything looks good on this stage.",
			Metrics: []check.Metric{
				{Label: "Entries", Value: "42 entries · 40 existing"},
				{Label: "Shadowed", Value: "none", Hint: "Earlier PATH entries win"},
			},
			Duration: time.Second,
		}
		if def.ID == check.CheckShell {
			res.Status = check.StatusWarn
			res.Score = 55
			res.Message = "Shell startup has 1 warning."
			res.Issues = []check.Issue{{
				Check: def.ID, Severity: check.StatusWarn,
				Message: "Shell startup takes 2.3s (pwsh, interactive login).",
				Hint:    "Move version managers to lazy loading.",
				Fix:     "comment out the slow block in your PowerShell profile",
			}}
		}
		rep.Results = append(rep.Results, res)
	}
	rep.Summary = check.Summary{
		Score: 88, Grade: "A-", Verdict: "The environment works well, with a few rough edges.",
		Pass: 5, Warn: 1, Fail: 0, Skip: 1,
		Issues: []check.Issue{{
			Check: check.CheckShell, Severity: check.StatusWarn,
			Message: "Shell startup takes 2.3s (pwsh, interactive login).",
			Hint:    "Move version managers to lazy loading.",
		}},
	}
	return rep
}

func TestViewFitsTerminal(t *testing.T) {
	sizes := [][2]int{{120, 40}, {100, 30}, {90, 24}, {70, 20}, {50, 16}, {30, 10}, {100, 16}, {96, 16}, {92, 30}}
	for _, size := range sizes {
		m := New("test", check.Options{Profile: "standard"}, nil)
		m.width, m.height, m.ready = size[0], size[1], true
		m.report = demoReport()
		m.finished = true
		m.results = map[string]check.Result{}
		for _, res := range m.report.Results {
			m.results[res.ID] = res
		}
		m.elapsed = 12 * time.Second
		m.displayScore = 88

		for cursor := 0; cursor <= len(check.Definitions); cursor++ {
			m.cursor = cursor
			view := m.View()
			if strings.TrimSpace(view) == "" {
				t.Fatalf("%dx%d: empty view", size[0], size[1])
			}
			if lines := strings.Split(view, "\n"); len(lines) > size[1] {
				t.Fatalf("%dx%d cursor %d: view has %d lines, terminal has %d",
					size[0], size[1], cursor, len(lines), size[1])
			}
			for _, line := range strings.Split(view, "\n") {
				if w := lipgloss.Width(line); w > size[0] {
					t.Fatalf("%dx%d cursor %d: line width %d exceeds terminal: %q",
						size[0], size[1], cursor, w, line)
				}
			}
		}
	}
}

func denseReport() *check.Report {
	rep := demoReport()
	rep.Host.Hostname = "a-very-long-workstation-hostname.internal.example"
	rep.Env.WorkDir = `C:\Users\demo\Projects\a-very-long-organization-name\a-very-long-repository-name\packages\backend`
	rep.Summary.Score = 47
	rep.Summary.Grade = "D"
	rep.Summary.Verdict = "The environment works, but several checks need attention. Start with exposed secrets and PATH shadowing, then re-run the audit to confirm whether the toolchain and shell problems disappear."
	rep.Summary.Cause = check.CauseSecrets
	rep.Summary.Evidence = []string{
		"Exposed secrets: GitHub token found in ~/.zshrc:12 (ghp_••••ab).",
		"Exposed secrets: Possible secret in `MY_SERVICE_TOKEN` at ~/Projects/app/.env:4 (Zx9Q••••Lm).",
		"PATH & environment: 5 commands are shadowed in PATH and the first entry wins.",
	}
	longHint := "Revoke the token in the provider dashboard and load the replacement from the OS keychain or an environment variable outside the repository. Add devdoctor:ignore on the line if it is a safe placeholder."
	issue := check.Issue{
		Check: check.CheckSecrets, Severity: check.StatusFail,
		Message: "GitHub token found in ~/Projects/a-very-long-repository-name/packages/backend/.env.local:12 (ghp_••••ab).",
		Hint:    longHint,
		Fix:     `go install example.com/a-very-long-tool-path/cmd/tool@latest`,
	}
	rep.Summary.Issues = append(rep.Summary.Issues, issue, issue, issue, issue, issue, issue)
	for i := range rep.Results {
		res := &rep.Results[i]
		res.Message = res.Message + " Extended detail that goes on and on about a very long path C:/Users/demo/Projects/a-very-long-organization-name/a-very-long-repository-name/packages/backend/.env.local and never seems to stop."
		res.Metrics = append(res.Metrics,
			check.Metric{Label: "A very long metric label that overflows", Value: "8,000,123 characters in a single unbroken-value-that-should-be-truncated-cleanly"},
			check.Metric{Label: "Note", Value: ""},
		)
		res.Issues = append(res.Issues, issue, issue, issue, issue)
		if res.ID == check.CheckSecrets {
			res.Status = check.StatusFail
			res.Score = 0
		}
	}
	return rep
}

func TestViewFitsTerminalWithDenseContent(t *testing.T) {
	sizes := [][2]int{{120, 40}, {100, 30}, {90, 24}, {70, 20}, {50, 16}, {30, 10}, {100, 16}, {96, 16}, {97, 17}, {40, 12}, {39, 11}}
	for _, size := range sizes {
		for _, state := range []string{"finished", "running", "help"} {
			m := New("test", check.Options{Profile: "standard"}, nil)
			m.width, m.height, m.ready = size[0], size[1], true
			rep := denseReport()
			m.elapsed = 12 * time.Second
			m.displayScore = 47
			if state == "running" {
				m.report = nil
				m.results = map[string]check.Result{}
				m.running = check.CheckSecrets
				m.progress[check.CheckSecrets] = 0.62
				m.notes[check.CheckSecrets] = "Scanning ~/Projects/a-very-long-repository-name/packages/backend/.env.local with a note that should be clipped cleanly"
			} else {
				m.report = rep
				m.finished = true
				m.results = map[string]check.Result{}
				for _, res := range rep.Results {
					m.results[res.ID] = res
				}
				m.help = state == "help"
			}
			maxCursor := len(check.Definitions)
			if state == "help" {
				maxCursor = 0
			}
			for cursor := 0; cursor <= maxCursor; cursor++ {
				m.cursor = cursor
				view := m.View()
				if strings.TrimSpace(view) == "" {
					t.Fatalf("%s %dx%d cursor %d: empty view", state, size[0], size[1], cursor)
				}
				lines := strings.Split(view, "\n")
				if len(lines) > size[1] {
					t.Fatalf("%s %dx%d cursor %d: view has %d lines, terminal has %d",
						state, size[0], size[1], cursor, len(lines), size[1])
				}
				for _, line := range lines {
					if w := lipgloss.Width(line); w > size[0] {
						t.Fatalf("%s %dx%d cursor %d: line width %d exceeds terminal: %q",
							state, size[0], size[1], cursor, w, line)
					}
				}
			}
		}
	}
}

func TestHelpAndNarrow(t *testing.T) {
	m := New("test", check.Options{}, nil)
	m.width, m.height, m.ready = 72, 22, true
	m.report = demoReport()
	m.finished = true
	m.help = true
	view := m.View()
	if !strings.Contains(view, "KEYBOARD") {
		t.Fatalf("help overlay not rendered: %q", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(line) > m.width {
			t.Fatalf("help line too wide: %q", line)
		}
	}
}

func TestLargeHeaderShowsBranding(t *testing.T) {
	m := New("test", check.Options{Profile: "standard"}, nil)
	m.width, m.height, m.ready = 120, 40, true
	m.report = demoReport()
	m.finished = true
	view := m.View()
	if !strings.Contains(view, "developer environment health check") {
		t.Fatalf("subtitle missing from large header")
	}
	if !strings.Contains(view, "profile standard") {
		t.Fatalf("profile missing from header")
	}
	// The 5-row block wordmark should render.
	if rows := bigWord("DEVDOCTOR"); len(rows) != 5 || lipgloss.Width(strings.TrimSpace(rows[0])) < 30 {
		t.Fatalf("unexpected wordmark: %v", rows)
	}
}

func TestLiveModelFlow(t *testing.T) {
	m := New("test", check.Options{Profile: "standard"}, nil)
	m.width, m.height, m.ready = 110, 32, true

	progress := check.Event{Type: check.EventProgress, ID: check.CheckSecrets, Progress: 0.4, Note: "Scanning ~/.npmrc"}
	m.handleEvent(progress)
	if m.running != check.CheckSecrets || m.progress[check.CheckSecrets] != 0.4 {
		t.Fatalf("progress was not applied: %+v", m)
	}
	if m.cursor != 1+indexOf(check.CheckSecrets) {
		t.Fatalf("follow mode did not move the cursor: %d", m.cursor)
	}

	res := check.Result{ID: check.CheckSecrets, Title: "Exposed secrets", Category: "Secrets", Status: check.StatusFail, Score: 50}
	done := check.Event{Type: check.EventResult, ID: check.CheckSecrets, Result: &res}
	m.handleEvent(done)
	if m.results[check.CheckSecrets].Status != check.StatusFail {
		t.Fatal("result was not stored")
	}
	if m.running != "" {
		t.Fatalf("running should clear after result, got %q", m.running)
	}

	report := demoReport()
	m.handleEvent(check.Event{Type: check.EventDone, Report: report})
	if !m.finished || m.report == nil {
		t.Fatal("done event did not finish the model")
	}
	if m.cursor != 1+indexOf(check.CheckShell) {
		t.Fatalf("expected first warning to be selected, cursor=%d", m.cursor)
	}
	if m.Report() != report {
		t.Fatal("Report() did not return the finished report")
	}
}

func TestSettingToastOnEarlySave(t *testing.T) {
	m := New("test", check.Options{}, nil)
	if cmd := m.saveCmd(); cmd != nil {
		t.Fatal("save before finish should not return a command")
	}
	if m.toast == "" {
		t.Fatal("expected a toast explaining the report is not ready")
	}
}

func assertViewFits(t *testing.T, label, view string, width, height int) {
	t.Helper()
	if strings.TrimSpace(view) == "" {
		t.Fatalf("%s: empty view", label)
	}
	lines := strings.Split(view, "\n")
	if len(lines) > height {
		t.Fatalf("%s: view has %d lines, terminal has %d", label, len(lines), height)
	}
	for _, line := range lines {
		if w := lipgloss.Width(line); w > width {
			t.Fatalf("%s: line width %d exceeds terminal width %d: %q", label, w, width, line)
		}
	}
}

func pressKey(m *Model, key string, r rune) {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
	switch key {
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	}
	m.Update(msg)
}

func finishedDenseModel(width, height int) *Model {
	m := New("test", check.Options{Profile: "standard"}, nil)
	m.width, m.height, m.ready = width, height, true
	rep := denseReport()
	m.report = rep
	m.finished = true
	m.results = map[string]check.Result{}
	for _, res := range rep.Results {
		m.results[res.ID] = res
	}
	m.elapsed = 12 * time.Second
	m.displayScore = 47
	return m
}

func TestDetailScroll(t *testing.T) {
	m := finishedDenseModel(100, 24)
	m.cursor = 1 + indexOf(check.CheckSecrets)
	m.detailScroll = 0

	max := m.detailMaxScroll()
	if max <= 0 {
		t.Fatalf("expected the dense check detail to overflow, max scroll = %d", max)
	}
	top := m.View()
	assertViewFits(t, "top", top, m.width, m.height)
	if !strings.Contains(top, "↕ lines 1–") || !strings.Contains(top, "·  ] scroll") {
		t.Fatalf("top view should show the overflow hint with a scroll-down arrow: %q", top)
	}

	// Scroll far past the end: it must clamp at the last page.
	for i := 0; i < 100; i++ {
		pressKey(m, "]", ']')
	}
	if m.detailScroll != max {
		t.Fatalf("detailScroll = %d, want clamped to max %d", m.detailScroll, max)
	}
	bottom := m.View()
	assertViewFits(t, "bottom", bottom, m.width, m.height)
	if !strings.Contains(bottom, "↕ lines") || !strings.Contains(bottom, "[ scroll") {
		t.Fatalf("bottom view missing scroll hint: %q", bottom)
	}
	if bottom == top {
		t.Fatal("scrolling did not change the rendered view")
	}

	// Mid-scroll shows both directions.
	for i := 0; i < 2; i++ {
		pressKey(m, "[", '[')
	}
	mid := m.View()
	assertViewFits(t, "mid", mid, m.width, m.height)
	if !strings.Contains(mid, "[ ] scroll") {
		t.Fatalf("mid view missing two-way scroll hint: %q", mid)
	}

	// Scrolling back past the start clamps to zero.
	for i := 0; i < 100; i++ {
		pressKey(m, "[", '[')
	}
	if m.detailScroll != 0 {
		t.Fatalf("detailScroll = %d, want 0", m.detailScroll)
	}
	if m.View() != top {
		t.Fatal("returning to the top should restore the original view")
	}

	// Changing the selection resets the scroll offset.
	for i := 0; i < 5; i++ {
		pressKey(m, "]", ']')
	}
	pressKey(m, "down", 0)
	if m.cursor != 2+indexOf(check.CheckSecrets) {
		t.Fatalf("cursor = %d after down", m.cursor)
	}
	if m.detailScroll != 0 {
		t.Fatalf("detailScroll = %d after moving selection, want 0", m.detailScroll)
	}
}

func TestDetailScrollWhenPaneHidden(t *testing.T) {
	// Small terminals stack the list and detail; when the detail pane is not
	// shown there is nothing to scroll and the keys must not panic.
	for _, tc := range []struct {
		width, height int
		visible       bool
	}{
		{50, 16, false}, // list only: no room for the detail pane
		{30, 10, false},
		{100, 16, false},
		{70, 26, true}, // stacked layout with a detail pane
	} {
		m := finishedDenseModel(tc.width, tc.height)
		m.cursor = 1 + indexOf(check.CheckSecrets)
		max := m.detailMaxScroll()
		if tc.visible && max <= 0 {
			t.Fatalf("%dx%d: expected a visible, scrollable detail pane, max=%d", tc.width, tc.height, max)
		}
		if !tc.visible && max != 0 {
			t.Fatalf("%dx%d: detail pane is hidden, max scroll should be 0, got %d", tc.width, tc.height, max)
		}
		for i := 0; i < 20; i++ {
			pressKey(m, "]", ']')
			pressKey(m, "[", '[')
		}
		view := m.View()
		assertViewFits(t, "small scroll", view, tc.width, tc.height)
	}
}

func unscoredReport() *check.Report {
	rep := demoReport()
	rep.Env.Profile = "quick"
	rep.Summary = check.Summary{
		Score:   0,
		Grade:   check.GradeUnscored,
		Verdict: "No scored checks ran, so there is no score to report.",
		Cause:   check.CauseHealthy,
		Skip:    len(check.Definitions),
		Evidence: []string{
			"No scored checks ran.",
		},
	}
	for i := range rep.Results {
		rep.Results[i].Status = check.StatusSkip
		rep.Results[i].Score = 0
		rep.Results[i].Message = "Not selected for this run (--only)."
		rep.Results[i].Issues = nil
	}
	return rep
}

func TestUnscoredReportViews(t *testing.T) {
	sizes := [][2]int{{120, 40}, {100, 30}, {70, 20}, {50, 16}}
	for _, size := range sizes {
		m := New("test", check.Options{Profile: "quick", Only: []string{check.CheckProjects}}, nil)
		m.width, m.height, m.ready = size[0], size[1], true
		rep := unscoredReport()
		m.report = rep
		m.finished = true
		m.results = map[string]check.Result{}
		for _, res := range rep.Results {
			m.results[res.ID] = res
		}
		m.elapsed = 3 * time.Second
		m.cursor = 0
		view := m.View()
		assertViewFits(t, "unscored overview", view, size[0], size[1])
		if _, paneHeight := m.detailViewport(); paneHeight > 0 && !strings.Contains(view, "No weighted checks ran") {
			t.Errorf("%dx%d: unscored overview missing explanation:\n%s", size[0], size[1], view)
		}
		if strings.Contains(view, "GRADE F") || strings.Contains(view, "0/100") {
			t.Errorf("%dx%d: unscored overview should not show a numeric grade:\n%s", size[0], size[1], view)
		}
		if !strings.Contains(view, "n/a") && !strings.Contains(view, "N/A") {
			t.Errorf("%dx%d: unscored overview should mark the score as n/a:\n%s", size[0], size[1], view)
		}
		for cursor := 1; cursor <= len(check.Definitions); cursor++ {
			m.cursor = cursor
			assertViewFits(t, "unscored check", m.View(), size[0], size[1])
		}
	}
}
