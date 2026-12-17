package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/teatest"

	"devdoctor/internal/check"
)

// These tests drive a real Bubble Tea program (through teatest) instead of
// calling Update by hand, so key routing, resizing, rendering and program
// shutdown are exercised end to end. The audit engine itself is stubbed.

func plainOutput(b []byte) string {
	return ansi.Strip(string(b))
}

func waitForText(t *testing.T, tm *teatest.TestModel, wants ...string) {
	t.Helper()
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool {
		out := plainOutput(b)
		for _, want := range wants {
			if !strings.Contains(out, want) {
				return false
			}
		}
		return true
	}, teatest.WithDuration(5*time.Second))
}

// emitReportRunner returns a Runner that replays a finished report as events.
// It is instant, which keeps the teatest programs deterministic.
func emitReportRunner(record func(check.Options)) Runner {
	return func(_ context.Context, opts check.Options, emit func(check.Event)) *check.Report {
		if record != nil {
			record(opts)
		}
		rep := demoReport()
		for i := range rep.Results {
			res := rep.Results[i]
			emit(check.Event{Type: check.EventResult, ID: res.ID, Result: &res, Progress: 1})
		}
		emit(check.Event{Type: check.EventDone, Report: rep})
		return rep
	}
}

func TestTeatestHelpOverlayAndQuit(t *testing.T) {
	tm := teatest.NewTestModel(t,
		New("test", check.Options{Profile: "standard"}, emitReportRunner(nil)),
		teatest.WithInitialTermSize(110, 32),
	)
	waitForText(t, tm, "developer environment health check")

	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	waitForText(t, tm, "KEYBOARD", "choose a project folder to scan")

	// ctrl+c must quit even while the help overlay is open.
	tm.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))

	final, ok := tm.FinalModel(t, teatest.WithFinalTimeout(5*time.Second)).(*Model)
	if !ok {
		t.Fatal("final model is not *Model")
	}
	if !final.finished || final.report == nil {
		t.Fatalf("run should have finished before quitting: finished=%v report=%v", final.finished, final.report)
	}
}

func TestTeatestResizeAcrossLayouts(t *testing.T) {
	tm := teatest.NewTestModel(t,
		New("test", check.Options{Profile: "standard"}, emitReportRunner(nil)),
		teatest.WithInitialTermSize(110, 32),
	)
	waitForText(t, tm, "developer environment health check")

	// Tiny terminals switch to the compact layout.
	tm.Send(tea.WindowSizeMsg{Width: 30, Height: 9})
	waitForText(t, tm, "Resize the terminal")

	// A large terminal brings the full wordmark and subtitle back.
	tm.Send(tea.WindowSizeMsg{Width: 120, Height: 40})
	waitForText(t, tm, "developer environment health check")

	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))

	final := tm.FinalModel(t, teatest.WithFinalTimeout(5*time.Second)).(*Model)
	if final.width != 120 || final.height != 40 {
		t.Fatalf("final size = %dx%d, want 120x40", final.width, final.height)
	}
}

func TestTeatestQuitCancelsRunningAudit(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	var once sync.Once

	runner := func(ctx context.Context, _ check.Options, emit func(check.Event)) *check.Report {
		emit(check.Event{Type: check.EventProgress, ID: check.CheckSecrets, Progress: 0.2, Note: "blocking scan in progress"})
		close(started)
		<-ctx.Done()
		once.Do(func() { close(canceled) })
		return nil
	}

	tm := teatest.NewTestModel(t,
		New("test", check.Options{Profile: "standard"}, runner),
		teatest.WithInitialTermSize(100, 30),
	)
	waitForText(t, tm, "blocking scan in progress")

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("runner never started")
	}

	tm.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("quitting did not cancel the running audit")
	}
}

func TestTeatestPathPromptFlow(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "Projects")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var seen []check.Options
	record := func(opts check.Options) {
		mu.Lock()
		seen = append(seen, opts)
		mu.Unlock()
	}

	tm := teatest.NewTestModel(t,
		New("test", check.Options{Profile: "quick"}, emitReportRunner(record)),
		teatest.WithInitialTermSize(110, 32),
	)
	waitForText(t, tm, "developer environment health check")

	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	waitForText(t, tm, "PROJECT FOLDER")

	tm.Send(tea.KeyMsg{Type: tea.KeyCtrlU})
	tm.Type(proj)
	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})

	// The prompt closes and the dashboard (with its header) is drawn again.
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool {
		out := plainOutput(b)
		return !strings.Contains(out, "PROJECT FOLDER") &&
			strings.Contains(out, "developer environment health check")
	}, teatest.WithDuration(5*time.Second), teatest.WithCheckInterval(25*time.Millisecond))

	tm.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))

	final := tm.FinalModel(t, teatest.WithFinalTimeout(5*time.Second)).(*Model)
	if final.pathOpen {
		t.Fatal("path prompt should be closed")
	}
	if len(final.opts.Roots) != 1 || final.opts.Roots[0] != filepath.Clean(proj) {
		t.Fatalf("roots = %v, want [%s]", final.opts.Roots, filepath.Clean(proj))
	}
	if final.opts.NoProjects {
		t.Fatal("choosing a folder should re-enable the project scan")
	}

	mu.Lock()
	defer mu.Unlock()
	var withRoots bool
	for _, opts := range seen {
		if len(opts.Roots) == 1 && opts.Roots[0] == filepath.Clean(proj) {
			withRoots = true
			break
		}
	}
	if !withRoots {
		t.Fatalf("no audit was started with the chosen root: %+v", seen)
	}
}
