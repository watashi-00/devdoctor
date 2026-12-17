// Package check implements a read-only audit of a development environment.
//
// Every probe is unprivileged and local: PATH resolution, toolchain version
// probes, Git/SSH configuration, high-confidence secret scanning, shell
// startup files and repository hygiene. Nothing is uploaded and nothing is
// modified.
package check

import (
	"fmt"
	"time"
)

// Status is the outcome of a single check.
type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusPass    Status = "pass"
	StatusWarn    Status = "warn"
	StatusFail    Status = "fail"
	StatusSkip    Status = "skip"
)

// Icon returns a compact glyph for the status.
func (s Status) Icon() string {
	switch s {
	case StatusPass:
		return "✓"
	case StatusWarn:
		return "!"
	case StatusFail:
		return "✗"
	case StatusSkip:
		return "–"
	case StatusRunning:
		return "◐"
	default:
		return "·"
	}
}

// Label returns a human friendly name for the status.
func (s Status) Label() string {
	switch s {
	case StatusPass:
		return "PASS"
	case StatusWarn:
		return "WARN"
	case StatusFail:
		return "FAIL"
	case StatusSkip:
		return "SKIP"
	case StatusRunning:
		return "RUN"
	default:
		return "WAIT"
	}
}

// Severity ranks issues for sorting and display.
func (s Status) Severity() int {
	switch s {
	case StatusFail:
		return 0
	case StatusWarn:
		return 1
	default:
		return 2
	}
}

// Check identifiers, in execution order.
const (
	CheckPath       = "path"
	CheckToolchains = "toolchains"
	CheckGit        = "git"
	CheckSSH        = "ssh"
	CheckSecrets    = "secrets"
	CheckShell      = "shell"
	CheckProjects   = "projects"
)

// Def describes a check shown in the UI.
type Def struct {
	ID       string
	Title    string
	Category string
	Detail   string
	Weight   float64
}

// Definitions is the canonical list and order of all checks. Weights sum to 100.
var Definitions = []Def{
	{CheckPath, "PATH & environment", "Environment", "PATH entries, duplicates, shadowed commands and path variables", 20},
	{CheckToolchains, "Toolchains", "Toolchains", "Runtimes and package managers, versions, shims and mismatches", 20},
	{CheckGit, "Git configuration", "Git", "Identity, config syntax, includes, signing, editor and credentials", 15},
	{CheckSSH, "SSH & keys", "SSH", "Key types, permissions, orphans, client config and agent", 15},
	{CheckSecrets, "Exposed secrets", "Secrets", "High-confidence tokens and private keys in dotfiles and env files", 20},
	{CheckShell, "Shell & startup", "Shell", "Startup file syntax and speed, login shell, dangling dotfiles", 10},
	{CheckProjects, "Projects", "Projects", "Repository hygiene across your project folders", 0},
}

// Definition returns the definition for an ID.
func Definition(id string) Def {
	for _, d := range Definitions {
		if d.ID == id {
			return d
		}
	}
	return Def{ID: id, Title: id}
}

// Metric is one labelled value in a check result.
type Metric struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Hint  string `json:"hint,omitempty"`
}

// Issue is an actionable finding produced by a check. Secrets are never
// stored in full: Message carries only a masked preview.
type Issue struct {
	Check    string `json:"check"`
	Severity Status `json:"severity"`
	Message  string `json:"message"`
	Hint     string `json:"hint,omitempty"`
	Fix      string `json:"fix,omitempty"`
	Path     string `json:"path,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Line     int    `json:"line,omitempty"`
}

// Result is the outcome of one check.
type Result struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Category string        `json:"category"`
	Status   Status        `json:"status"`
	Score    float64       `json:"score"`
	Message  string        `json:"message"`
	Metrics  []Metric      `json:"metrics,omitempty"`
	Issues   []Issue       `json:"issues,omitempty"`
	Duration time.Duration `json:"duration_ns"`
	Error    string        `json:"error,omitempty"`
}

// HostInfo identifies the machine.
type HostInfo struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
}

// EnvInfo summarises the environment examined by the run.
type EnvInfo struct {
	Profile string `json:"profile,omitempty"`
	Home    string `json:"home,omitempty"`
	WorkDir string `json:"workdir,omitempty"`
	Shell   string `json:"shell,omitempty"`
}

// GradeUnscored is reported when no weighted check contributed to the score
// (for example `--only projects`, or every weighted check was skipped).
const GradeUnscored = "N/A"

// Likely causes for an unhealthy environment.
const (
	CauseHealthy    = "healthy"
	CauseSecrets    = "secrets"
	CauseSSH        = "ssh"
	CauseGit        = "git"
	CausePath       = "path"
	CauseToolchains = "toolchains"
	CauseShell      = "shell"
	CauseProjects   = "projects"
	CauseUnknown    = "unknown"
)

// Summary is the final verdict.
type Summary struct {
	Score    float64  `json:"score"`
	Grade    string   `json:"grade"`
	Verdict  string   `json:"verdict"`
	Cause    string   `json:"cause"`
	Evidence []string `json:"evidence,omitempty"`
	Pass     int      `json:"pass"`
	Warn     int      `json:"warn"`
	Fail     int      `json:"fail"`
	Skip     int      `json:"skip"`
	Issues   []Issue  `json:"issues"`
}

// Report is the complete, serialisable result of a run.
type Report struct {
	Schema      int       `json:"schema"`
	Version     string    `json:"version"`
	StartedAt   time.Time `json:"started_at"`
	FinishedAt  time.Time `json:"finished_at"`
	DurationMS  int64     `json:"duration_ms"`
	Host        HostInfo  `json:"host"`
	Env         EnvInfo   `json:"env"`
	Results     []Result  `json:"results"`
	Summary     Summary   `json:"summary"`
	GeneratedBy string    `json:"generated_by"`
}

// Options controls the depth of a run.
type Options struct {
	// Profile is the active preset name: quick, standard or full.
	Profile string
	// Quick and Full mirror the profile for checks that only need a switch.
	Quick bool
	Full  bool
	// Timeout bounds individual external commands.
	Timeout time.Duration
	// MaxSecretFiles caps how many files the secrets check reads.
	MaxSecretFiles int
	// MaxProjects caps how many repositories the projects check inspects.
	MaxProjects int
	// ShellTiming enables the interactive-shell startup measurement, which
	// runs the user's startup files in a throwaway shell.
	ShellTiming bool
	// Roots are the folders scanned for projects. Empty means none: projects
	// and project-level secret files are only scanned when paths are given.
	Roots []string
	// NoProjects disables the informational project scan.
	NoProjects bool
	// Only restricts the run to the listed check IDs. Empty means all checks.
	Only []string
	// Skip removes the listed check IDs from the run.
	Skip []string
}

// EventType distinguishes engine events.
type EventType int

const (
	// EventProgress reports partial progress for a running check.
	EventProgress EventType = iota
	// EventResult is emitted when a check finishes.
	EventResult
	// EventDone is emitted once with the final report.
	EventDone
)

// Event is streamed from the engine to any front-end (TUI or plain).
type Event struct {
	Type     EventType
	ID       string
	Progress float64
	Note     string
	Result   *Result
	Report   *Report
}

// Clamp restricts v to [lo, hi].
func Clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// FormatDuration renders a duration compactly.
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d >= time.Minute:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	case d >= time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d >= time.Millisecond:
		return fmt.Sprintf("%dms", d.Milliseconds())
	default:
		return d.String()
	}
}

// Plural returns "1 thing" or "N things".
func Plural(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}
