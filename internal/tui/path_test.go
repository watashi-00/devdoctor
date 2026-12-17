package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"devdoctor/internal/check"
)

func stubRunner(context.Context, check.Options, func(check.Event)) *check.Report {
	return &check.Report{}
}

func typeRunes(m *Model, s string) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func specialKey(m *Model, t tea.KeyType) {
	m.Update(tea.KeyMsg{Type: t})
}

func TestPathPromptFlow(t *testing.T) {
	tmp := t.TempDir()
	proj := filepath.Join(tmp, "Projects")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	m := New("test", check.Options{Profile: "quick", NoProjects: true}, stubRunner)
	m.width, m.height, m.ready = 100, 30, true

	// Open the picker with p. It starts with a non-empty seed (cwd or roots).
	typeRunes(m, "p")
	if !m.pathOpen {
		t.Fatal("p did not open the path prompt")
	}
	if len(m.pathInput) == 0 {
		t.Fatal("path prompt should be seeded with the current folder")
	}
	view := m.View()
	assertViewFits(t, "path prompt", view, m.width, m.height)
	if !strings.Contains(view, "PROJECT FOLDER") {
		t.Fatalf("path overlay not rendered: %q", view)
	}

	// Clear the seed and type a real folder.
	specialKey(m, tea.KeyCtrlU)
	if len(m.pathInput) != 0 || m.pathCursor != 0 {
		t.Fatalf("ctrl+u did not clear the input: %q cursor=%d", string(m.pathInput), m.pathCursor)
	}
	typeRunes(m, proj)
	if got := string(m.pathInput); got != proj {
		t.Fatalf("pathInput = %q, want %q", got, proj)
	}

	specialKey(m, tea.KeyEnter)
	if m.pathOpen {
		t.Fatal("enter on a valid folder should close the prompt")
	}
	if len(m.opts.Roots) != 1 || m.opts.Roots[0] != filepath.Clean(proj) {
		t.Fatalf("roots = %v, want [%s]", m.opts.Roots, filepath.Clean(proj))
	}
	if m.opts.NoProjects {
		t.Fatal("choosing a folder should re-enable the project scan")
	}
	if !strings.Contains(m.toast, "Scanning") {
		t.Fatalf("expected a scanning toast, got %q", m.toast)
	}
	if m.cancel != nil {
		m.cancel()
	}

	// Esc cancels without changing the roots.
	typeRunes(m, "p")
	specialKey(m, tea.KeyEsc)
	if m.pathOpen {
		t.Fatal("esc should close the prompt")
	}
	if len(m.opts.Roots) != 1 || m.opts.Roots[0] != filepath.Clean(proj) {
		t.Fatalf("esc changed roots: %v", m.opts.Roots)
	}

	// An invalid folder keeps the prompt open and shows an inline error.
	typeRunes(m, "p")
	specialKey(m, tea.KeyCtrlU)
	typeRunes(m, filepath.Join(tmp, "does-not-exist"))
	specialKey(m, tea.KeyEnter)
	if !m.pathOpen {
		t.Fatal("invalid folder should keep the prompt open")
	}
	if !strings.Contains(m.pathErr, "folder not found") {
		t.Fatalf("pathErr = %q, want folder not found", m.pathErr)
	}
	if len(m.opts.Roots) != 1 || m.opts.Roots[0] != filepath.Clean(proj) {
		t.Fatalf("invalid folder changed roots: %v", m.opts.Roots)
	}
	badView := m.View()
	assertViewFits(t, "path error", badView, m.width, m.height)
	if !strings.Contains(badView, "folder not found") {
		t.Fatalf("inline error not rendered: %q", badView)
	}
	specialKey(m, tea.KeyEsc)

	// A file is rejected too.
	file := filepath.Join(tmp, "plain.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	typeRunes(m, "p")
	specialKey(m, tea.KeyCtrlU)
	typeRunes(m, file)
	specialKey(m, tea.KeyEnter)
	if m.pathOpen == false || !strings.Contains(m.pathErr, "not a folder") {
		t.Fatalf("file path should be rejected as not a folder: open=%v err=%q", m.pathOpen, m.pathErr)
	}
	specialKey(m, tea.KeyEsc)
}

func TestCtrlCQuitsFromOverlays(t *testing.T) {
	isQuit := func(t *testing.T, cmd tea.Cmd) {
		t.Helper()
		if cmd == nil {
			t.Fatal("ctrl+c returned no command")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("ctrl+c did not return tea.Quit")
		}
	}
	newModel := func(t *testing.T) *Model {
		t.Helper()
		m := New("test", check.Options{Profile: "quick"}, stubRunner)
		m.width, m.height, m.ready = 100, 30, true
		return m
	}

	t.Run("dashboard", func(t *testing.T) {
		m := newModel(t)
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		isQuit(t, cmd)
	})
	t.Run("help overlay", func(t *testing.T) {
		m := newModel(t)
		m.help = true
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		isQuit(t, cmd)
		if !m.help {
			t.Fatal("help state should not change when quitting")
		}
	})
	t.Run("path prompt", func(t *testing.T) {
		m := newModel(t)
		m.openPathPrompt()
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		isQuit(t, cmd)
	})
}

func TestPathPromptSeededWithRoots(t *testing.T) {
	m := New("test", check.Options{Profile: "quick", Roots: []string{"~/Projects"}}, stubRunner)
	m.width, m.height, m.ready = 100, 30, true
	typeRunes(m, "p")
	if got := string(m.pathInput); got != "~/Projects" {
		t.Fatalf("seed = %q, want existing roots", got)
	}
	view := m.View()
	if !strings.Contains(view, "Current: ~/Projects") {
		t.Fatalf("prompt should show the current roots: %q", view)
	}
}

func TestPathInputEditing(t *testing.T) {
	m := New("test", check.Options{}, stubRunner)
	m.width, m.height, m.ready = 100, 30, true
	m.openPathPrompt()
	m.pathInput = []rune("abc")
	m.pathCursor = 3

	specialKey(m, tea.KeyLeft)
	if m.pathCursor != 2 {
		t.Fatalf("left: cursor = %d, want 2", m.pathCursor)
	}
	typeRunes(m, "X")
	if got := string(m.pathInput); got != "abXc" || m.pathCursor != 3 {
		t.Fatalf("insert: input = %q cursor = %d", got, m.pathCursor)
	}
	specialKey(m, tea.KeyBackspace)
	if got := string(m.pathInput); got != "abc" || m.pathCursor != 2 {
		t.Fatalf("backspace: input = %q cursor = %d", got, m.pathCursor)
	}
	specialKey(m, tea.KeyHome)
	if m.pathCursor != 0 {
		t.Fatalf("home: cursor = %d", m.pathCursor)
	}
	specialKey(m, tea.KeyDelete)
	if got := string(m.pathInput); got != "bc" || m.pathCursor != 0 {
		t.Fatalf("delete: input = %q cursor = %d", got, m.pathCursor)
	}
	specialKey(m, tea.KeyEnd)
	if m.pathCursor != 2 {
		t.Fatalf("end: cursor = %d", m.pathCursor)
	}
	typeRunes(m, " ")
	if got := string(m.pathInput); got != "bc " {
		t.Fatalf("space: input = %q", got)
	}
	specialKey(m, tea.KeyCtrlU)
	if len(m.pathInput) != 0 || m.pathCursor != 0 {
		t.Fatalf("ctrl+u: input = %q cursor = %d", string(m.pathInput), m.pathCursor)
	}
}

func TestParsePathInput(t *testing.T) {
	tmp := t.TempDir()
	a := filepath.Join(tmp, "a")
	b := filepath.Join(tmp, "b")
	for _, dir := range []string{a, b} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(tmp, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	roots, err := parsePathInput(` "` + a + `" , ` + a + `, ` + b + ` `)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Clean(a), filepath.Clean(b)}
	if len(roots) != 2 || roots[0] != want[0] || roots[1] != want[1] {
		t.Fatalf("roots = %v, want %v", roots, want)
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		roots, err := parsePathInput("~")
		if err != nil {
			t.Fatalf("~ should resolve to the home folder: %v", err)
		}
		if len(roots) != 1 || roots[0] != filepath.Clean(home) {
			t.Fatalf("~ resolved to %v, want %s", roots, filepath.Clean(home))
		}
	}

	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"", "at least one folder"},
		{" ,  ", "at least one folder"},
		{filepath.Join(tmp, "missing"), "folder not found"},
		{file, "not a folder"},
	} {
		if _, err := parsePathInput(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parsePathInput(%q) error = %v, want mention of %q", tc.raw, err, tc.want)
		}
	}
}

func TestPathCompletion(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"alpha", "alpine", "beta"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := New("test", check.Options{}, stubRunner)
	m.width, m.height, m.ready = 100, 30, true
	m.pathOpen = true

	// Several matches extend to their longest common prefix.
	m.pathInput = []rune(filepath.Join(root, "al"))
	m.pathCursor = len(m.pathInput)
	m.completePath()
	if got, want := string(m.pathInput), filepath.Join(root, "alp"); got != want {
		t.Fatalf("common prefix completion = %q, want %q", got, want)
	}
	if m.pathErr != "" || !strings.Contains(m.pathHint, "2 folders match") {
		t.Fatalf("hint = %q err = %q", m.pathHint, m.pathErr)
	}
	if m.pathCursor != len(m.pathInput) {
		t.Fatalf("cursor = %d, want at end (%d)", m.pathCursor, len(m.pathInput))
	}

	// One match fills in the folder name and a trailing separator.
	m.pathInput = []rune(filepath.Join(root, "alph"))
	m.pathCursor = len(m.pathInput)
	m.completePath()
	if got, want := string(m.pathInput), filepath.Join(root, "alpha")+string(os.PathSeparator); got != want {
		t.Fatalf("unique completion = %q, want %q", got, want)
	}
	if m.pathHint != "" {
		t.Fatalf("hint should clear on unique completion: %q", m.pathHint)
	}

	// No match leaves the input alone and explains why.
	m.pathInput = []rune(filepath.Join(root, "zzz"))
	m.pathCursor = len(m.pathInput)
	m.completePath()
	if got, want := string(m.pathInput), filepath.Join(root, "zzz"); got != want {
		t.Fatalf("no-match completion changed input to %q", got)
	}
	if !strings.Contains(m.pathHint, "No matching folder") {
		t.Fatalf("no-match hint = %q", m.pathHint)
	}
}

func TestCommonPrefix(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"alpha"}, "alpha"},
		{[]string{"alpha", "alpine"}, "alp"},
		{[]string{"alpha", "beta"}, ""},
		{[]string{"same", "same"}, "same"},
	}
	for _, tc := range cases {
		if got := commonPrefix(tc.in); got != tc.want {
			t.Errorf("commonPrefix(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPathPromptViewsFit(t *testing.T) {
	sizes := [][2]int{{120, 40}, {100, 30}, {70, 20}, {50, 16}, {40, 12}, {30, 10}}
	for _, size := range sizes {
		m := finishedDenseModel(size[0], size[1])
		m.opts.Roots = []string{filepath.Join(string(os.PathSeparator), "very", "long", "path", "that", "keeps", "going", "and", "going")}
		m.openPathPrompt()
		m.pathInput = []rune(filepath.Join(m.opts.Roots[0], "nested", "folder", "with", "a", "long", "name"))
		m.pathCursor = len(m.pathInput)
		view := m.View()
		assertViewFits(t, "path modal", view, size[0], size[1])
		if !strings.Contains(view, "PROJECT FOLDER") {
			t.Fatalf("%dx%d: path modal missing title: %q", size[0], size[1], view)
		}

		m.pathErr = "folder not found: a-very-long-path-that-should-wrap-inside-the-panel-without-overflowing-anything"
		m.pathHint = ""
		assertViewFits(t, "path modal error", m.View(), size[0], size[1])

		m.pathErr = ""
		m.pathHint = "Matches: alpha, alpine, alphanumeric, alphabet, alpinejs, alps"
		assertViewFits(t, "path modal hint", m.View(), size[0], size[1])
	}
}

func TestProjectsDetailHintsPathKey(t *testing.T) {
	m := New("test", check.Options{Profile: "standard"}, nil)
	m.width, m.height, m.ready = 100, 30, true
	rep := demoReport()
	m.report = rep
	m.finished = true
	m.results = map[string]check.Result{}
	for _, res := range rep.Results {
		m.results[res.ID] = res
	}
	res := m.results[check.CheckProjects]
	res.Status = check.StatusSkip
	res.Score = 0
	res.Message = "No project roots given — pass --roots <dir> to scan repositories."
	res.Issues = nil
	res.Metrics = []check.Metric{
		{Label: "Project roots", Value: "none (use --roots)"},
		{Label: "Repositories", Value: "not scanned"},
	}
	m.results[check.CheckProjects] = res
	m.cursor = 1 + indexOf(check.CheckProjects)

	view := m.View()
	assertViewFits(t, "projects skip detail", view, m.width, m.height)
	if !strings.Contains(view, "Press p to choose a folder") {
		t.Fatalf("projects detail should hint at p: %q", view)
	}

	m.help = true
	help := m.View()
	if !strings.Contains(help, "choose a project folder") {
		t.Fatalf("help overlay should document p: %q", help)
	}
}
