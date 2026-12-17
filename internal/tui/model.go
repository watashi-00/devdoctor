// Package tui implements the interactive terminal UI.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"devdoctor/internal/check"
)

// Runner executes a full audit and streams events.
type Runner func(context.Context, check.Options, func(check.Event)) *check.Report

// Model is the Bubble Tea model for the live dashboard.
type Model struct {
	version string
	opts    check.Options
	run     Runner
	save    func(*check.Report) (string, error)

	width  int
	height int
	ready  bool

	runID    int
	events   chan check.Event
	cancel   context.CancelFunc
	started  time.Time
	elapsed  time.Duration
	frame    int
	lastTick time.Time

	results  map[string]check.Result
	progress map[string]float64
	notes    map[string]string
	running  string

	cursor       int
	detailScroll int
	follow       bool
	finished     bool
	report       *check.Report
	displayScore float64

	// baseReport and rerunIDs are set while a partial rerun (only some checks
	// recomputed after a project folder change) is in flight.
	baseReport *check.Report
	rerunIDs   map[string]bool

	help     bool
	toast    string
	toastAt  time.Time
	quitSoon bool

	pathOpen   bool
	pathInput  []rune
	pathCursor int
	pathErr    string
	pathHint   string
}

type tickMsg time.Time

type eventMsg struct {
	runID int
	event check.Event
	ok    bool
}

type savedMsg struct {
	path string
	err  error
}

// New creates the dashboard model.
func New(version string, opts check.Options, runner Runner) *Model {
	if runner == nil {
		runner = check.Run
	}
	return &Model{
		version:  version,
		opts:     opts,
		run:      runner,
		save:     saveReport,
		results:  map[string]check.Result{},
		progress: map[string]float64{},
		notes:    map[string]string{},
		follow:   true,
		cursor:   0,
	}
}

// Init starts the engine and the animation clock.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.startRun(), tickCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(90*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func waitEvent(ch <-chan check.Event, runID int) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		return eventMsg{runID: runID, event: ev, ok: ok}
	}
}

func (m *Model) startRun() tea.Cmd {
	m.runID++
	runID := m.runID
	m.results = map[string]check.Result{}
	m.progress = map[string]float64{}
	m.notes = map[string]string{}
	m.running = ""
	m.finished = false
	m.report = nil
	m.baseReport = nil
	m.rerunIDs = nil
	m.cursor = 0
	m.detailScroll = 0
	m.follow = true
	m.displayScore = 0
	m.elapsed = 0
	m.started = time.Now()
	m.toast = ""

	return m.launchRun(runID, m.opts)
}

// launchRun starts runner in the background and returns the command that
// waits for its first event. The caller owns runID, state resets and the
// cancel function of the previous run.
func (m *Model) launchRun(runID int, opts check.Options) tea.Cmd {
	ch := make(chan check.Event, 512)
	m.events = ch
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel

	runner := m.run
	go func() {
		runner(ctx, opts, func(ev check.Event) {
			select {
			case ch <- ev:
			case <-ctx.Done():
			}
		})
		close(ch)
	}()

	return waitEvent(ch, runID)
}

// startPartialRun recomputes only the listed checks and keeps the remaining
// results from the last finished report. The partial report is merged in
// handleEvent when the engine emits EventDone.
func (m *Model) startPartialRun(ids []string, opts check.Options) tea.Cmd {
	if m.cancel != nil {
		m.cancel()
	}
	if m.baseReport == nil {
		m.baseReport = m.report
	}
	m.runID++
	runID := m.runID

	m.rerunIDs = make(map[string]bool, len(ids))
	for _, id := range ids {
		m.rerunIDs[id] = true
		// Drop the old result so the check shows as pending/running again.
		delete(m.results, id)
	}
	m.progress = map[string]float64{}
	m.notes = map[string]string{}
	m.running = ""
	m.finished = false
	m.report = nil
	m.follow = true
	m.detailScroll = 0
	m.toast = ""
	if m.baseReport != nil && !m.baseReport.StartedAt.IsZero() {
		m.started = m.baseReport.StartedAt
		m.elapsed = time.Since(m.started)
	} else {
		m.started = time.Now()
		m.elapsed = 0
	}

	return m.launchRun(runID, opts)
}

func (m *Model) restart() tea.Cmd {
	if m.cancel != nil {
		m.cancel()
	}
	return m.startRun()
}

func (m *Model) setToast(text string) {
	m.toast = text
	m.toastAt = time.Now()
}

func (m *Model) saveCmd() tea.Cmd {
	if !m.finished || m.report == nil {
		m.setToast("Report will be ready when the run finishes")
		return nil
	}
	report := m.report
	save := m.save
	return func() tea.Msg {
		path, err := save(report)
		return savedMsg{path: path, err: err}
	}
}

// Update handles messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		return m, nil

	case tickMsg:
		m.frame++
		m.lastTick = time.Time(msg)
		if !m.finished && !m.started.IsZero() {
			m.elapsed = time.Since(m.started)
		}
		target := m.liveScore()
		if m.finished && m.report != nil {
			target = m.report.Summary.Score
		}
		m.displayScore += (target - m.displayScore) * 0.16
		if math.Abs(target-m.displayScore) < 0.1 {
			m.displayScore = target
		}
		if m.toast != "" && time.Since(m.toastAt) > 6*time.Second {
			m.toast = ""
		}
		return m, tickCmd()

	case eventMsg:
		if msg.runID != m.runID {
			return m, nil
		}
		if !msg.ok {
			return m, nil
		}
		return m, m.handleEvent(msg.event)

	case savedMsg:
		if msg.err != nil {
			m.setToast("Save failed: " + msg.err.Error())
		} else {
			m.setToast("Saved → " + msg.path)
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *Model) handleEvent(ev check.Event) tea.Cmd {
	switch ev.Type {
	case check.EventProgress:
		// During a partial rerun, ignore events for checks that keep their
		// previous results.
		if ev.ID != "" && (m.rerunIDs == nil || m.rerunIDs[ev.ID]) {
			m.running = ev.ID
			m.progress[ev.ID] = ev.Progress
			if ev.Note != "" {
				m.notes[ev.ID] = ev.Note
			}
			if m.follow && !m.finished {
				m.cursor = 1 + indexOf(ev.ID)
				m.detailScroll = 0
			}
		}
	case check.EventResult:
		if ev.Result != nil && (m.rerunIDs == nil || m.rerunIDs[ev.Result.ID]) {
			m.results[ev.Result.ID] = *ev.Result
			m.progress[ev.Result.ID] = 1
			if m.running == ev.Result.ID {
				m.running = ""
			}
		}
	case check.EventDone:
		if ev.Report != nil {
			report := ev.Report
			focus := ""
			if m.rerunIDs != nil && m.baseReport != nil {
				ids := make([]string, 0, len(m.rerunIDs))
				for _, def := range check.Definitions {
					if m.rerunIDs[def.ID] {
						ids = append(ids, def.ID)
						focus = def.ID
					}
				}
				report = check.MergeReport(m.baseReport, report, ids...)
				m.baseReport = nil
				m.rerunIDs = nil
			}
			m.report = report
			m.finished = true
			m.running = ""
			m.toast = ""
			m.elapsed = time.Duration(report.DurationMS) * time.Millisecond
			if focus != "" {
				m.cursor = 1 + indexOf(focus)
				m.detailScroll = 0
				m.follow = false
			} else {
				m.selectOutcome()
			}
		}
	}
	return waitEvent(m.events, m.runID)
}

func (m *Model) selectOutcome() {
	if m.report == nil {
		return
	}
	m.detailScroll = 0
	// Prefer the first failure, then the first warning.
	for _, want := range []check.Status{check.StatusFail, check.StatusWarn} {
		for _, res := range m.report.Results {
			if res.Status == want {
				m.cursor = 1 + indexOf(res.ID)
				m.follow = false
				return
			}
		}
	}
	m.cursor = 0
	m.follow = false
}

func indexOf(id string) int {
	for i, def := range check.Definitions {
		if def.ID == id {
			return i
		}
	}
	return 0
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// ctrl+c always quits, including from overlays and the path prompt.
	if msg.String() == "ctrl+c" {
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	}
	if m.help {
		switch msg.String() {
		case "?", "esc", "q", "enter":
			m.help = false
			return m, nil
		}
		return m, nil
	}
	if m.pathOpen {
		return m.handlePathKey(msg)
	}

	switch msg.String() {
	case "q":
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case "?":
		m.help = true
	case "esc":
		m.help = false
	case "up", "k", "shift+tab":
		m.moveCursor(-1)
	case "down", "j", "tab":
		m.moveCursor(1)
	case "pgup", "ctrl+u":
		m.moveCursor(-4)
	case "pgdown", "ctrl+d":
		m.moveCursor(4)
	case "[":
		m.detailScroll = clampInt(m.detailScroll-3, 0, m.detailMaxScroll())
	case "]":
		m.detailScroll = clampInt(m.detailScroll+3, 0, m.detailMaxScroll())
	case "home", "g":
		m.cursor = 0
		m.detailScroll = 0
		m.follow = false
	case "end", "G":
		m.cursor = len(check.Definitions)
		m.detailScroll = 0
		m.follow = false
	case "r":
		if !m.finished {
			m.setToast("Wait for this run to finish (or press q)")
			return m, nil
		}
		return m, m.restart()
	case "p":
		m.openPathPrompt()
	case "s":
		return m, m.saveCmd()
	}
	return m, nil
}

// openPathPrompt opens the project folder picker, seeded with the configured
// roots or the current working directory.
func (m *Model) openPathPrompt() {
	m.help = false
	m.pathOpen = true
	m.pathErr = ""
	m.pathHint = ""
	seed := strings.Join(m.opts.Roots, ", ")
	if strings.TrimSpace(seed) == "" {
		if wd, err := os.Getwd(); err == nil {
			seed = wd
		}
	}
	m.pathInput = []rune(seed)
	m.pathCursor = len(m.pathInput)
}

func (m *Model) closePathPrompt() {
	m.pathOpen = false
	m.pathErr = ""
	m.pathHint = ""
}

func (m *Model) handlePathKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.closePathPrompt()
		return m, nil
	case "enter":
		return m.applyPathPrompt()
	case "tab":
		m.completePath()
		return m, nil
	case "left", "ctrl+b":
		if m.pathCursor > 0 {
			m.pathCursor--
		}
	case "right", "ctrl+f":
		if m.pathCursor < len(m.pathInput) {
			m.pathCursor++
		}
	case "home", "ctrl+a":
		m.pathCursor = 0
	case "end", "ctrl+e":
		m.pathCursor = len(m.pathInput)
	case "backspace", "ctrl+h":
		if m.pathCursor > 0 {
			m.pathInput = append(m.pathInput[:m.pathCursor-1], m.pathInput[m.pathCursor:]...)
			m.pathCursor--
			m.pathErr, m.pathHint = "", ""
		}
	case "delete", "ctrl+d":
		if m.pathCursor < len(m.pathInput) {
			m.pathInput = append(m.pathInput[:m.pathCursor], m.pathInput[m.pathCursor+1:]...)
			m.pathErr, m.pathHint = "", ""
		}
	case "ctrl+u":
		m.pathInput = nil
		m.pathCursor = 0
		m.pathErr, m.pathHint = "", ""
	case " ":
		m.insertPathRunes([]rune{' '})
	default:
		if msg.Type == tea.KeyRunes {
			m.insertPathRunes(msg.Runes)
		}
	}
	return m, nil
}

func (m *Model) insertPathRunes(runes []rune) {
	clean := make([]rune, 0, len(runes))
	for _, r := range runes {
		if r >= 32 {
			clean = append(clean, r)
		}
	}
	if len(clean) == 0 {
		return
	}
	next := make([]rune, 0, len(m.pathInput)+len(clean))
	next = append(next, m.pathInput[:m.pathCursor]...)
	next = append(next, clean...)
	next = append(next, m.pathInput[m.pathCursor:]...)
	m.pathInput = next
	m.pathCursor += len(clean)
	m.pathErr, m.pathHint = "", ""
}

// applyPathPrompt validates the typed folder(s) and, on success, stores them
// as the project roots. When a finished report exists only the root-dependent
// checks are rerun and merged into it; otherwise the whole audit restarts.
func (m *Model) applyPathPrompt() (tea.Model, tea.Cmd) {
	roots, err := parsePathInput(string(m.pathInput))
	if err != nil {
		m.pathErr = err.Error()
		m.pathHint = ""
		return m, nil
	}
	m.closePathPrompt()
	m.opts.Roots = roots
	m.opts.NoProjects = false

	base := m.baseReport
	if base == nil && m.finished && m.report != nil {
		base = m.report
	}
	if base != nil {
		ids := m.affectedChecks()
		if len(ids) == 0 {
			m.setToast("Project folder saved — nothing to rescan with the current check selection")
			return m, nil
		}
		partial := m.opts
		partial.Only = ids
		partial.Skip = nil
		partial.NoProjects = false
		cmd := m.startPartialRun(ids, partial)
		m.setToast("Rescanning " + rescanLabel(ids) + " in " + friendlyRoots(roots) + " …")
		return m, cmd
	}

	cmd := m.restart()
	m.setToast("Scanning " + friendlyRoots(roots) + " …")
	return m, cmd
}

// affectedChecks returns the root-dependent checks that remain enabled by the
// current --only/--skip selection, in execution order.
func (m *Model) affectedChecks() []string {
	var ids []string
	for _, id := range []string{check.CheckSecrets, check.CheckProjects} {
		if check.Selected(id, m.opts.Only, m.opts.Skip) {
			ids = append(ids, id)
		}
	}
	return ids
}

func rescanLabel(ids []string) string {
	switch len(ids) {
	case 2:
		return "secrets and projects"
	case 1:
		return ids[0]
	default:
		return "checks"
	}
}

// parsePathInput splits the prompt text on commas, expands ~ and returns the
// existing folders as clean absolute paths. Duplicates are dropped.
func parsePathInput(raw string) ([]string, error) {
	home, _ := os.UserHomeDir()
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if len(p) >= 2 && ((p[0] == '"' && p[len(p)-1] == '"') || (p[0] == '\'' && p[len(p)-1] == '\'')) {
			p = strings.TrimSpace(p[1 : len(p)-1])
		}
		if p == "" {
			continue
		}
		p = expandTilde(p, home)
		if !filepath.IsAbs(p) {
			abs, err := filepath.Abs(p)
			if err != nil {
				return nil, fmt.Errorf("cannot resolve %q", part)
			}
			p = abs
		}
		p = filepath.Clean(p)
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("folder not found: %s", p)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("not a folder: %s", p)
		}
		key := foldPath(p)
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("enter at least one folder path")
	}
	return out, nil
}

func expandTilde(p, home string) string {
	if home == "" {
		return p
	}
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"), strings.HasPrefix(p, `~\`):
		return filepath.Join(home, p[2:])
	}
	return p
}

func foldPath(s string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(s)
	}
	return s
}

// friendlyPath shows a path with the home directory shortened to ~/.
func friendlyPath(home, p string) string {
	if home != "" {
		if rel, err := filepath.Rel(home, filepath.Clean(p)); err == nil {
			if rel == "." {
				return "~"
			}
			if rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel) {
				return "~/" + filepath.ToSlash(rel)
			}
		}
	}
	return p
}

// friendlyRoots joins up to two roots for display.
func friendlyRoots(roots []string) string {
	home, _ := os.UserHomeDir()
	labels := make([]string, 0, 2)
	for i, r := range roots {
		if i >= 2 {
			labels = append(labels, fmt.Sprintf("+%d more", len(roots)-2))
			break
		}
		labels = append(labels, friendlyPath(home, r))
	}
	return strings.Join(labels, ", ")
}

// completePath completes the folder token under the cursor from directory
// entries: a single match is filled in, several matches extend to their
// longest common prefix.
func (m *Model) completePath() {
	before := string(m.pathInput[:m.pathCursor])
	after := string(m.pathInput[m.pathCursor:])
	comma := strings.LastIndex(before, ",")
	head, token := before[:comma+1], before[comma+1:]
	trimmed := strings.TrimLeft(token, " \t")
	lead := token[:len(token)-len(trimmed)]
	t := strings.TrimRight(trimmed, " \t")
	trail := trimmed[len(t):]

	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	tilde := t == "~" || strings.HasPrefix(t, "~/") || strings.HasPrefix(t, `~\`)
	endsWithSep := strings.HasSuffix(t, "/") || strings.HasSuffix(t, `\`)

	var lookupDir, displayDir, base string
	tildeMode := false
	switch {
	case t == "":
		lookupDir = cwd
	case tilde:
		tildeMode = true
		if t == "~" || endsWithSep {
			lookupDir = expandTilde(t, home)
			displayDir = "~"
			if t != "~" {
				if rel, err := filepath.Rel(home, lookupDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
					displayDir = "~/" + filepath.ToSlash(rel)
				}
			}
		} else {
			expanded := expandTilde(t, home)
			base = filepath.Base(expanded)
			lookupDir = filepath.Dir(expanded)
			if rel, err := filepath.Rel(home, lookupDir); err == nil && !strings.HasPrefix(rel, "..") {
				if rel == "." {
					displayDir = "~"
				} else {
					displayDir = "~/" + filepath.ToSlash(rel)
				}
			} else {
				tildeMode = false
				displayDir = lookupDir
			}
		}
	default:
		if endsWithSep {
			lookupDir = t
			displayDir = strings.TrimRight(t, `/\`)
			if displayDir == "" || strings.HasSuffix(t, ":"+string(os.PathSeparator)) || strings.HasSuffix(t, ":/") {
				displayDir = t
			}
		} else {
			lookupDir = filepath.Dir(t)
			displayDir = filepath.Dir(t)
			base = filepath.Base(t)
			if displayDir == "." || displayDir == "" {
				displayDir = ""
			}
		}
		if !filepath.IsAbs(lookupDir) {
			lookupDir = filepath.Join(cwd, lookupDir)
		}
	}

	entries, err := os.ReadDir(lookupDir)
	if err != nil {
		m.pathHint = "No folder to complete here"
		return
	}
	var matches []string
	prefix := foldPath(base)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if strings.HasPrefix(foldPath(e.Name()), prefix) {
			matches = append(matches, e.Name())
		}
	}
	if len(matches) == 0 {
		m.pathHint = "No matching folder — keep typing the full path"
		return
	}

	joinDir := func(name string) string {
		if tildeMode {
			if displayDir == "~" {
				return "~/" + name
			}
			return displayDir + "/" + name
		}
		if displayDir == "" {
			return name
		}
		return filepath.Join(displayDir, name)
	}

	var completed string
	if len(matches) == 1 {
		completed = joinDir(matches[0]) + string(os.PathSeparator)
		if tildeMode {
			completed = joinDir(matches[0]) + "/"
		}
		m.pathHint = ""
	} else {
		cp := commonPrefix(matches)
		if len(cp) <= len(base) {
			m.pathHint = "Matches: " + strings.Join(matches, ", ")
			return
		}
		completed = joinDir(cp)
		m.pathHint = fmt.Sprintf("%d folders match — keep typing", len(matches))
	}
	newToken := lead + completed + trail
	m.pathInput = []rune(head + newToken + after)
	m.pathCursor = len([]rune(head + newToken))
	m.pathErr = ""
}

func commonPrefix(items []string) string {
	if len(items) == 0 {
		return ""
	}
	prefix := items[0]
	for _, s := range items[1:] {
		n := 0
		for n < len(prefix) && n < len(s) && prefix[n] == s[n] {
			n++
		}
		prefix = prefix[:n]
		if prefix == "" {
			break
		}
	}
	return prefix
}

func (m *Model) moveCursor(delta int) {
	m.follow = false
	m.detailScroll = 0
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor > len(check.Definitions) {
		m.cursor = len(check.Definitions)
	}
}

// View renders the dashboard.
func (m *Model) View() string {
	if !m.ready {
		return "\n  " + brandLine() + "  " + styleMuted.Render("starting") + " " +
			statusGlyph(check.StatusRunning, m.frame) + "\n"
	}
	if m.pathOpen {
		return clampLines(m.viewPathPrompt(max(1, m.height)), m.width, m.height)
	}
	if m.width < 40 || m.height < 12 {
		return m.viewTiny()
	}

	header := m.viewHeader()
	footer := m.viewFooter()
	bodyHeight := m.height - lipglossHeight(header) - lipglossHeight(footer) - 2
	if bodyHeight < 3 {
		bodyHeight = 3
	}
	body := clampLines(m.viewBody(bodyHeight), m.width, bodyHeight)
	return clampLines(header+"\n"+body+"\n"+footer, m.width, m.height)
}

func lipglossHeight(s string) int {
	return len(strings.Split(s, "\n"))
}

// clampLines caps a rendered block to maxLines and truncates any line wider
// than width. It is the last line of defence against a long path, hostname or
// metric pushing the dashboard past the terminal bounds.
func clampLines(s string, width, maxLines int) string {
	lines := strings.Split(s, "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	if width > 0 {
		for i, line := range lines {
			if lipgloss.Width(line) > width {
				lines[i] = fit(line, width)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) viewHeader() string {
	hostBits := nonEmptyStrings(
		strings.ToUpper(m.hostName()),
		m.hostOS(),
		m.envLabel(),
	)
	hostLine := strings.Join(hostBits, "  ·  ")
	elapsed := formatElapsed(m.elapsed)
	done := fmt.Sprintf("%d/%d", len(m.results), len(check.Definitions))
	right := styleMuted.Render(elapsed) + "   " + styleBrand.Bold(true).Render(done)

	large := m.width >= 92 && m.height >= 30
	if large {
		var lines []string
		lines = append(lines, "")
		for i, row := range bigWord("DEVDOCTOR") {
			lines = append(lines, "  "+gradientText(row, m.frame+i*2))
		}
		sub := styleMuted.Render("developer environment health check") + "   " +
			styleFaint.Render("path · toolchains · git · ssh · secrets · shell · projects")
		lines = append(lines, "", "  "+sub)
		line := spread("  "+styleMuted.Render(hostLine), right+"  ", m.width)
		lines = append(lines, line)
		lines = append(lines, "  "+progressBar(m.overallProgress(), m.width-4))
		return strings.Join(lines, "\n")
	}

	line1 := spread("  "+brandLine()+"  "+styleMuted.Render("developer environment health check"), right+"  ", m.width)
	line2 := spread("  "+styleMuted.Render(hostLine), styleMuted.Render(m.activity())+"  ", m.width)
	line3 := "  " + progressBar(m.overallProgress(), m.width-4)
	return strings.Join([]string{line1, line2, line3}, "\n")
}

func (m *Model) viewBody(height int) string {
	if m.pathOpen {
		return m.viewPathPrompt(height)
	}
	if m.help {
		return m.viewHelp(height)
	}

	if m.width < 96 || height < 16 {
		listHeight := len(check.Definitions) + 5
		if listHeight > height {
			listHeight = height
		}
		list := m.viewList(m.width, listHeight)
		remaining := height - listHeight - 1
		if remaining < 5 {
			return clipLines(list, height)
		}
		detail := m.viewDetail(m.width, remaining)
		return list + "\n" + detail
	}

	usable := m.width - 2
	leftWidth := int(float64(usable) * 0.47)
	leftWidth = clampInt(leftWidth, 46, 62)
	rightWidth := usable - leftWidth - 1
	list := m.viewList(leftWidth, height)
	detail := m.viewDetail(rightWidth, height)
	return " " + lipgloss.JoinHorizontal(lipgloss.Top, list, " ", detail)
}

func (m *Model) viewList(width, height int) string {
	inner := width - 4
	if inner < 20 {
		inner = 20
	}
	completed := len(m.results)
	title := styleMuted.Bold(true).Render("CHECKS")
	counter := styleFaint.Render(fmt.Sprintf("%d/%d", completed, len(check.Definitions)))
	lines := []string{spread(title, counter, inner), ""}

	visible := height - 4
	if visible < 3 {
		visible = 3
	}
	total := len(check.Definitions) + 1
	offset := 0
	if total > visible {
		offset = m.cursor - visible/2
		if offset < 0 {
			offset = 0
		}
		if offset > total-visible {
			offset = total - visible
		}
	}

	for i := offset; i < total && len(lines) < visible+2; i++ {
		lines = append(lines, m.listRow(i, inner))
	}

	panel := stylePanel.Width(width - 2).Height(height - 2)
	if m.cursor == 0 || m.finished {
		panel = stylePanelActive.Width(width - 2).Height(height - 2)
	}
	if m.finished {
		// Keep the panel calm once the run is over.
		panel = stylePanel.Width(width - 2).Height(height - 2)
	}
	return panel.Render(strings.Join(lines, "\n"))
}

func (m *Model) listRow(index, inner int) string {
	selected := index == m.cursor
	if index == 0 {
		rightPlain := "overview"
		rightStyled := styleFaint.Render("overview")
		if m.finished && m.report != nil {
			sum := m.report.Summary
			if sum.Grade == check.GradeUnscored {
				rightPlain = "n/a"
				rightStyled = styleFaint.Render("n/a")
			} else {
				rightPlain = fmt.Sprintf("%s %.0f", sum.Grade, sum.Score)
				rightStyled = scoreColor(sum.Score).Bold(true).Render(sum.Grade) + " " +
					styleMuted.Render(fmt.Sprintf("%.0f", sum.Score))
			}
		} else if m.weightedCount() > 0 {
			rightPlain = fmt.Sprintf("%.0f", m.displayScore)
			rightStyled = styleMuted.Render(rightPlain)
		}
		if selected {
			row := spread(" ◈ Overview", rightPlain+" ", inner-1)
			return styleSelAccent.Render("▌") + styleSelected.Render(row)
		}
		row := " " + styleCyan.Render("◈") + " " + styleText.Bold(true).Render("Overview")
		return spread(row, rightStyled+" ", inner)
	}

	def := check.Definitions[index-1]
	res, hasResult := m.results[def.ID]
	status := check.StatusPending
	rightPlain := "·"
	rightStyled := styleFaint.Render("·")
	switch {
	case hasResult:
		status = res.Status
		if def.Weight > 0 && res.Status != check.StatusSkip {
			rightPlain = fmt.Sprintf("%3.0f", res.Score)
			rightStyled = scoreColor(res.Score).Render(rightPlain)
		} else if res.Status == check.StatusSkip {
			rightPlain = "skip"
			rightStyled = styleFaint.Render(rightPlain)
		} else if def.Weight == 0 {
			rightPlain = "info"
			rightStyled = styleFaint.Render(rightPlain)
		}
	case m.running == def.ID:
		status = check.StatusRunning
		rightPlain = fmt.Sprintf("%.0f%%", m.progress[def.ID]*100)
		rightStyled = frameStyle(m.frame).Render(rightPlain)
	}

	if selected {
		row := spread(" "+plainGlyph(status, m.frame)+" "+def.Title, rightPlain+" ", inner-1)
		return styleSelAccent.Render("▌") + styleSelected.Render(row)
	}

	icon := statusGlyph(status, m.frame)
	title := styleText.Render(def.Title)
	if status == check.StatusSkip {
		title = styleFaint.Render(def.Title)
	}
	if status == check.StatusRunning {
		title = styleWhite.Render(def.Title)
	}
	row := " " + icon + " " + title
	return spread(row, rightStyled+" ", inner)
}

func (m *Model) viewDetail(width, height int) string {
	inner := width - 4
	if inner < 16 {
		inner = 16
	}
	panel := stylePanel.Width(width - 2).Height(height - 2)
	if m.cursor == 0 && !m.finished {
		panel = stylePanelActive.Width(width - 2).Height(height - 2)
	}
	content := ""
	if m.cursor == 0 {
		content = m.overviewContent(inner)
	} else {
		content = m.checkContent(check.Definitions[m.cursor-1], inner)
	}
	lines := strings.Split(content, "\n")
	visible := height - 4
	if visible < 1 {
		visible = 1
	}
	body := detailBodyLines(len(lines), visible)
	maxScroll := detailScrollLimit(len(lines), visible)
	scroll := clampInt(m.detailScroll, 0, maxScroll)
	end := scroll + body
	if end > len(lines) {
		end = len(lines)
	}
	shown := lines[scroll:end]
	for i, line := range shown {
		if lipgloss.Width(line) > inner {
			shown[i] = fit(line, inner)
		}
	}
	out := strings.Join(shown, "\n")
	if maxScroll > 0 {
		hint := fmt.Sprintf("↕ lines %d–%d of %d  ·  [ ] scroll", scroll+1, end, len(lines))
		switch {
		case scroll == 0:
			hint = fmt.Sprintf("↕ lines %d–%d of %d  ·  ] scroll", scroll+1, end, len(lines))
		case scroll >= maxScroll:
			hint = fmt.Sprintf("↕ lines %d–%d of %d  ·  [ scroll", scroll+1, end, len(lines))
		}
		out += "\n" + styleFaint.Render(fit(hint, inner))
	}
	return panel.Render(out)
}

// detailBodyLines returns how many content lines fit in the detail pane. When
// the content overflows and there is room, one line is reserved for the scroll
// hint.
func detailBodyLines(total, visible int) int {
	if total > visible && visible >= 3 {
		return visible - 1
	}
	return visible
}

// detailScrollLimit returns the largest useful scroll offset for the pane.
func detailScrollLimit(total, visible int) int {
	if total <= visible {
		return 0
	}
	return total - detailBodyLines(total, visible)
}

// detailViewport mirrors the body layout in viewBody to report the size of the
// detail pane, or zeros when the pane is not shown at this terminal size.
func (m *Model) detailViewport() (width, height int) {
	if !m.ready || m.width < 40 || m.height < 12 {
		return 0, 0
	}
	bodyHeight := m.height - lipglossHeight(m.viewHeader()) - lipglossHeight(m.viewFooter()) - 2
	if bodyHeight < 3 {
		bodyHeight = 3
	}
	if m.width < 96 || bodyHeight < 16 {
		listHeight := len(check.Definitions) + 5
		if listHeight > bodyHeight {
			listHeight = bodyHeight
		}
		remaining := bodyHeight - listHeight - 1
		if remaining < 5 {
			return 0, 0
		}
		return m.width, remaining
	}
	usable := m.width - 2
	leftWidth := clampInt(int(float64(usable)*0.47), 46, 62)
	return usable - leftWidth - 1, bodyHeight
}

// detailMaxScroll returns the largest useful detailScroll value for the
// current selection, content and terminal size.
func (m *Model) detailMaxScroll() int {
	width, height := m.detailViewport()
	if width <= 0 || height <= 0 {
		return 0
	}
	inner := width - 4
	if inner < 16 {
		inner = 16
	}
	var content string
	if m.cursor == 0 {
		content = m.overviewContent(inner)
	} else {
		content = m.checkContent(check.Definitions[m.cursor-1], inner)
	}
	visible := height - 4
	if visible < 1 {
		visible = 1
	}
	return detailScrollLimit(len(strings.Split(content, "\n")), visible)
}

func (m *Model) overviewContent(width int) string {
	lines := []string{spread(styleMuted.Bold(true).Render("OVERVIEW"), m.runBadge(), width), ""}

	if m.weightedCount() == 0 && !m.finished {
		lines = append(lines,
			styleMuted.Render("Warming up the probes…"),
			"",
			statusGlyph(check.StatusRunning, m.frame)+" "+styleText.Render(m.activity()),
			"",
			progressBar(m.overallProgress(), max(10, width)),
			"",
			styleFaint.Render("The dashboard fills in as each stage completes."),
		)
		return strings.Join(lines, "\n")
	}

	unscored := m.finished && m.report != nil && m.report.Summary.Grade == check.GradeUnscored
	score := m.displayScore
	if m.finished && m.report != nil {
		score = m.report.Summary.Score
	}
	if unscored {
		lines = append(lines,
			styleFaint.Render("NO SCORE"),
			"",
			styleText.Render("No weighted checks ran in this selection."),
			"",
			styleFaint.Render(wrapText("Use --only or --skip to include at least one scored check (path, toolchains, git, ssh, secrets or shell).", width)),
			"",
		)
	} else {
		digits := bigText(fmt.Sprintf("%.0f", math.Round(score)))
		grade := ""
		if m.finished && m.report != nil {
			grade = m.report.Summary.Grade
		}

		if width >= 36 {
			var digitLines []string
			for _, row := range digits {
				digitLines = append(digitLines, scoreColor(score).Bold(true).Render(row))
			}
			side := []string{
				styleFaint.Render("SCORE / 100"),
				"",
			}
			if grade != "" {
				side = append(side, gradeBadge(score, grade))
			} else {
				side = append(side, badge("LIVE", styleBrand))
			}
			side = append(side, "",
				styleMuted.Render(fmt.Sprintf("%d of %d checks", len(m.results), len(check.Definitions))))
			left := strings.Join(digitLines, "\n")
			right := strings.Join(side, "\n")
			lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, left, "   ", right), "")
		} else {
			lines = append(lines, scoreColor(score).Bold(true).Render(fmt.Sprintf("%.0f", score))+
				styleFaint.Render(" / 100")+"   "+m.gradeInline(), "")
		}
	}

	if m.finished && m.report != nil {
		summary := m.report.Summary
		lines = append(lines, styleText.Render(wrapText(summary.Verdict, width)), "")
		if summary.Cause != "" && summary.Cause != check.CauseHealthy {
			lines = append(lines, styleMuted.Render("likely cause  ")+styleText.Bold(true).Render(causeTitle(summary.Cause)), "")
			for i, ev := range summary.Evidence {
				if i >= 2 {
					break
				}
				lines = append(lines, styleFaint.Render(wrapText("· "+ev, width)))
			}
			lines = append(lines, "")
		}
	} else if !unscored {
		lines = append(lines, styleMuted.Render("Provisional score while the run is in progress."), "")
	}
	if !unscored {
		lines = append(lines, renderScoreBar(score, max(10, width)), "")
	}

	counts := m.countsLine()
	lines = append(lines, counts)
	if m.report != nil {
		env := m.envLabel()
		if env != "" {
			lines = append(lines, styleFaint.Render(fit(env, width)))
		}
	}
	if len(m.opts.Roots) > 0 {
		lines = append(lines, styleFaint.Render(wrapText("project roots  "+friendlyRoots(m.opts.Roots), width)))
	} else {
		lines = append(lines, styleFaint.Render(wrapText("project roots  none (press p to choose a folder)", width)))
	}

	issues := m.issueList(width, 4)
	if len(issues) > 0 {
		lines = append(lines, "", styleMuted.Bold(true).Render("ISSUES"))
		lines = append(lines, issues...)
	}
	return strings.Join(lines, "\n")
}

func (m *Model) checkContent(def check.Def, width int) string {
	res, hasResult := m.results[def.ID]
	status := check.StatusPending
	if hasResult {
		status = res.Status
	} else if m.running == def.ID {
		status = check.StatusRunning
	}

	title := styleText.Bold(true).Render(strings.ToUpper(def.Title))
	badgeText := statusBadge(status)
	lines := []string{spread(title, badgeText, width), ""}

	if !hasResult {
		if status == check.StatusRunning {
			note := m.notes[def.ID]
			if note == "" {
				note = "Working"
			}
			lines = append(lines,
				styleText.Render(def.Detail),
				"",
				statusGlyph(check.StatusRunning, m.frame)+" "+styleText.Render(note),
				"",
				progressBar(m.progress[def.ID], max(10, width)),
				"",
				styleFaint.Render("Checks run one at a time."),
			)
		} else {
			lines = append(lines,
				styleText.Render(def.Detail),
				"",
				styleFaint.Render("Waiting for earlier stages…"),
			)
		}
		return strings.Join(lines, "\n")
	}

	if res.Message != "" {
		lines = append(lines, styleText.Render(wrapText(res.Message, width)), "")
	}
	if res.Error != "" && res.Status == check.StatusFail {
		lines = append(lines, styleRed.Render(wrapText(res.Error, width)), "")
	}

	for _, metric := range res.Metrics {
		label := fmt.Sprintf("%-18s", fit(metric.Label, 18))
		valueWidth := max(8, width-20)
		line := styleMuted.Render(label) + " " + styleText.Render(fit(metric.Value, valueWidth))
		lines = append(lines, fit(line, width))
	}
	if len(res.Metrics) > 0 {
		lines = append(lines, "")
	}

	if len(res.Issues) > 0 {
		lines = append(lines, styleMuted.Bold(true).Render("FINDINGS"))
		for _, issue := range res.Issues {
			lines = append(lines, statusColor(issue.Severity).Render(issue.Severity.Icon())+" "+
				styleText.Render(wrapText(issue.Message, max(10, width-2))))
			if issue.Hint != "" {
				lines = append(lines, styleFaint.Render(wrapText("  ↳ "+issue.Hint, max(10, width))))
			}
			if issue.Fix != "" {
				lines = append(lines, styleCyan.Render(wrapText("  ↳ fix  "+issue.Fix, max(10, width))))
			}
		}
	} else if hasResult {
		lines = append(lines, styleFaint.Render("No findings for this stage."))
	}
	if def.ID == check.CheckProjects {
		lines = append(lines, "", styleCyan.Render(wrapText("Press p to choose a folder to scan for projects.", width)))
	}
	return strings.Join(lines, "\n")
}

// pathInputView renders the editable path field with a block cursor. Long
// values scroll horizontally so the cursor stays visible.
func pathInputView(text []rune, cursor, width int) string {
	if width < 4 {
		width = 4
	}
	cursor = clampInt(cursor, 0, len(text))
	avail := width - 1
	start := 0
	if cursor > avail {
		start = cursor - avail
	}
	end := start + avail
	if end > len(text) {
		end = len(text)
	}
	var b strings.Builder
	if cursor > start {
		b.WriteString(styleInput.Render(string(text[start:cursor])))
	}
	cur := " "
	if cursor < len(text) {
		cur = string(text[cursor])
	}
	b.WriteString(styleCursor.Render(cur))
	if cursor+1 < end {
		b.WriteString(styleInput.Render(string(text[cursor+1 : end])))
	}
	if used := lipgloss.Width(b.String()); used < width {
		b.WriteString(styleInput.Render(strings.Repeat(" ", width-used)))
	}
	return b.String()
}

func (m *Model) viewPathPrompt(height int) string {
	width := clampInt(m.width-8, 30, 76)
	if width > m.width-2 {
		width = m.width - 2
	}
	if width < 20 {
		width = m.width
	}
	inner := width - 4
	if inner < 8 {
		inner = max(8, width-4)
	}
	lines := []string{
		styleBrand.Bold(true).Render("PROJECT FOLDER"),
		"",
		styleText.Render(wrapText("Type or paste a folder to scan for Git repositories and project secrets.", inner)),
		styleFaint.Render(wrapText("Commas separate several folders. Tab completes, ~ means your home.", inner)),
		"",
		pathInputView(m.pathInput, m.pathCursor, inner),
		"",
	}
	switch {
	case m.pathErr != "":
		lines = append(lines, styleRed.Render(wrapText("✗ "+m.pathErr, inner)))
	case m.pathHint != "":
		lines = append(lines, styleFaint.Render(wrapText(m.pathHint, inner)))
	case len(m.opts.Roots) > 0:
		lines = append(lines, styleMuted.Render(wrapText("Current: "+friendlyRoots(m.opts.Roots), inner)))
	default:
		lines = append(lines, styleFaint.Render("No project folder set yet."))
	}
	lines = append(lines, "",
		wrapText(keyHint("enter", "scan")+"  "+keyHint("tab", "complete")+"  "+keyHint("esc", "cancel"), inner))
	panel := stylePanelActive.Width(width - 2).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, panel)
}

func (m *Model) viewHelp(height int) string {
	width := min(64, m.width-6)
	rows := []string{
		styleBrand.Bold(true).Render("KEYBOARD"),
		"",
		rowHelp("↑ ↓  j k", "move between checks"),
		rowHelp("tab / shift+tab", "next / previous check"),
		rowHelp("home / end", "jump to overview / last check"),
		rowHelp("[ / ]", "scroll the detail pane"),
		rowHelp("p", "choose a project folder to scan"),
		rowHelp("s", "save the JSON report"),
		rowHelp("r", "run the audit again"),
		rowHelp("?", "toggle this help"),
		rowHelp("q", "quit"),
		"",
		styleFaint.Render("The audit is read-only and works offline."),
	}
	panel := stylePanelActive.Width(width - 2).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, panel)
}

func (m *Model) viewFooter() string {
	keys := []string{
		keyHint("↑↓", "move"),
		keyHint("tab", "next"),
		keyHint("p", "path"),
		keyHint("s", "save"),
		keyHint("r", "rerun"),
		keyHint("?", "help"),
		keyHint("q", "quit"),
	}
	if m.width < 100 {
		keys = []string{keyHint("↑↓", "move"), keyHint("tab", "next"), keyHint("p", "path"), keyHint("s", "save"), keyHint("r", "rerun"), keyHint("q", "quit")}
	}
	left := "  " + strings.Join(keys, "  ")

	right := ""
	if m.toast != "" {
		right = styleGreen.Render("✓ " + m.toast)
	} else if m.finished && m.report != nil {
		sum := m.report.Summary
		gradeStyle := scoreColor(sum.Score)
		if sum.Grade == check.GradeUnscored {
			gradeStyle = styleFaint
		}
		right = styleMuted.Render("finished in "+formatElapsed(m.elapsed)) + "  " +
			badge(sum.Grade, gradeStyle)
	} else {
		right = styleMuted.Render(fmt.Sprintf("%.0f%%", m.overallProgress()*100))
	}
	line1 := spread(left, right+"  ", m.width)

	activity := m.activity()
	if activity == "" {
		activity = "ready"
	}
	line2 := spread("  "+statusGlyph(m.currentStatus(), m.frame)+" "+styleMuted.Render(activity),
		styleFaint.Render("devdoctor v"+m.version)+"  ", m.width)

	return line1 + "\n" + line2
}

func (m *Model) viewTiny() string {
	progress := styleBrand.Bold(true).Render("DEVDOCTOR") + " " +
		styleMuted.Render(fmt.Sprintf("%d/%d", len(m.results), len(check.Definitions)))
	line := " " + progress + " " + progressBar(m.overallProgress(), max(4, m.width-18))
	note := m.activity()
	if note == "" {
		note = "starting"
	}
	return "\n" + line + "\n " + statusGlyph(check.StatusRunning, m.frame) + " " +
		styleMuted.Render(fit(note, m.width-4)) + "\n\n " +
		styleFaint.Render(fit("Resize the terminal for the full dashboard, or press q.", m.width-2)) + "\n"
}

func (m *Model) hostName() string {
	if m.report != nil && m.report.Host.Hostname != "" {
		return m.report.Host.Hostname
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "this device"
	}
	return host
}

func (m *Model) hostOS() string {
	if m.report != nil {
		return m.report.Host.OS + "/" + m.report.Host.Arch
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

func (m *Model) envLabel() string {
	profile := m.opts.Profile
	shell := ""
	if m.report != nil {
		if m.report.Env.Profile != "" {
			profile = m.report.Env.Profile
		}
		shell = m.report.Env.Shell
	}
	if profile == "" {
		profile = "standard"
	}
	bits := []string{"profile " + profile}
	if shell != "" {
		bits = append(bits, shell)
	}
	return strings.Join(bits, " · ")
}

func (m *Model) activity() string {
	if m.finished {
		return "audit complete · browse the results"
	}
	if m.running == "" {
		return "preparing checks"
	}
	if note := m.notes[m.running]; note != "" {
		return m.running + " · " + note
	}
	return m.running
}

func (m *Model) currentStatus() check.Status {
	if m.finished {
		return check.StatusPass
	}
	if m.running != "" {
		return check.StatusRunning
	}
	return check.StatusPending
}

func (m *Model) runBadge() string {
	if m.finished {
		return badge("DONE", styleGreen)
	}
	return badge("LIVE", styleBrand)
}

func (m *Model) gradeInline() string {
	if m.finished && m.report != nil {
		return badge(m.report.Summary.Grade, scoreColor(m.report.Summary.Score))
	}
	return badge("LIVE", styleBrand)
}

func causeTitle(cause string) string {
	switch cause {
	case check.CauseSecrets:
		return "exposed secrets"
	case check.CauseSSH:
		return "SSH keys"
	case check.CauseGit:
		return "Git configuration"
	case check.CausePath:
		return "PATH & environment"
	case check.CauseToolchains:
		return "toolchains"
	case check.CauseShell:
		return "shell startup"
	case check.CauseProjects:
		return "project hygiene"
	case check.CauseHealthy:
		return "healthy"
	default:
		return "unknown"
	}
}

func (m *Model) countsLine() string {
	pass, warn, fail, skip := 0, 0, 0, 0
	for _, res := range m.results {
		switch res.Status {
		case check.StatusPass:
			pass++
		case check.StatusWarn:
			warn++
		case check.StatusFail:
			fail++
		default:
			skip++
		}
	}
	var parts []string
	if pass > 0 {
		parts = append(parts, styleGreen.Render(fmt.Sprintf("✓ %d", pass)))
	}
	if warn > 0 {
		parts = append(parts, styleAmber.Render(fmt.Sprintf("! %d", warn)))
	}
	if fail > 0 {
		parts = append(parts, styleRed.Render(fmt.Sprintf("✗ %d", fail)))
	}
	if skip > 0 {
		parts = append(parts, styleFaint.Render(fmt.Sprintf("– %d", skip)))
	}
	if len(parts) == 0 {
		return styleFaint.Render("no results yet")
	}
	return strings.Join(parts, "   ")
}

func (m *Model) issueList(width, limit int) []string {
	var issues []check.Issue
	if m.report != nil {
		issues = m.report.Summary.Issues
	} else {
		for _, def := range check.Definitions {
			if res, ok := m.results[def.ID]; ok {
				issues = append(issues, res.Issues...)
			}
		}
	}
	if len(issues) == 0 {
		return nil
	}
	var out []string
	for _, issue := range issues {
		if len(out) >= limit {
			break
		}
		out = append(out, statusColor(issue.Severity).Render(issue.Severity.Icon())+" "+
			styleText.Render(wrapText(issue.Message, max(8, width-2))))
	}
	if len(issues) > limit {
		out = append(out, styleFaint.Render(fmt.Sprintf("+ %d more · select a failing check", len(issues)-limit)))
	}
	return out
}

func (m *Model) liveScore() float64 {
	var weighted, weights float64
	for _, def := range check.Definitions {
		res, ok := m.results[def.ID]
		if !ok || res.Status == check.StatusSkip || def.Weight == 0 {
			continue
		}
		weighted += def.Weight * res.Score
		weights += def.Weight
	}
	if weights == 0 {
		return 0
	}
	return weighted / weights
}

func (m *Model) weightedCount() int {
	n := 0
	for _, def := range check.Definitions {
		if _, ok := m.results[def.ID]; ok && def.Weight > 0 {
			n++
		}
	}
	return n
}

func (m *Model) overallProgress() float64 {
	sum := 0.0
	for _, def := range check.Definitions {
		if _, ok := m.results[def.ID]; ok {
			sum += 1
			continue
		}
		if def.ID == m.running {
			sum += check.Clamp(m.progress[def.ID], 0, 0.99)
		}
	}
	return sum / float64(len(check.Definitions))
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return fmt.Sprintf("%02ds", secs)
	}
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func clipLines(s string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

// wrapText greedily wraps plain text to width columns. Words longer than the
// width (URLs, paths, hashes) are hard-broken so no line can overflow its panel.
func wrapText(s string, width int) string {
	if width <= 0 {
		return s
	}
	var out []string
	for _, paragraph := range strings.Split(s, "\n") {
		words := strings.Fields(paragraph)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line, lineW := "", 0
		for _, word := range words {
			for lipgloss.Width(word) > width {
				if line != "" {
					out = append(out, line)
					line, lineW = "", 0
				}
				chunk, rest := splitAtWidth(word, width)
				if chunk == "" {
					runes := []rune(word)
					chunk, rest = string(runes[:1]), string(runes[1:])
				}
				out = append(out, chunk)
				word = rest
			}
			if word == "" {
				continue
			}
			ww := lipgloss.Width(word)
			switch {
			case line == "":
				line, lineW = word, ww
			case lineW+1+ww <= width:
				line += " " + word
				lineW += 1 + ww
			default:
				out = append(out, line)
				line, lineW = word, ww
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	for i, line := range out {
		if lipgloss.Width(line) > width {
			out[i] = fit(line, width)
		}
	}
	return strings.Join(out, "\n")
}

// splitAtWidth splits s into the longest prefix that fits in width columns and
// the remainder.
func splitAtWidth(s string, width int) (head, tail string) {
	if width <= 0 {
		return "", s
	}
	w := 0
	for i, r := range s {
		rw := lipgloss.Width(string(r))
		if w+rw > width {
			return s[:i], s[i:]
		}
		w += rw
	}
	return s, ""
}

func rowHelp(key, desc string) string {
	return styleKey.Render(fmt.Sprintf("%-16s", key)) + " " + styleMuted.Render(desc)
}

func nonEmptyStrings(values ...string) []string {
	var out []string
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func saveReport(report *check.Report) (string, error) {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	name := fmt.Sprintf("devdoctor-report-%s.json", report.StartedAt.Format("20060102-150405"))
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		return "", err
	}
	return abs, nil
}

// Report returns the finished report, or nil while the run is in progress.
func (m *Model) Report() *check.Report {
	return m.report
}

// Compile time guard: the UI uses the check package types directly.
var _ = check.StatusPass
