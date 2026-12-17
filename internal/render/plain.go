// Package render prints reports for non-interactive use.
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"devdoctor/internal/check"
)

var (
	styleBrand = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#2DD4BF"})
	styleTitle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#E6EDF3"})
	styleDim   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"})
	stylePass  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}).Bold(true)
	styleWarn  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}).Bold(true)
	styleFail  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"}).Bold(true)
	styleSkip  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#64748B"})
	styleCyan  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#7DD3FC"})
	styleRed   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"}).Bold(true)
)

func statusStyle(s check.Status) lipgloss.Style {
	switch s {
	case check.StatusPass:
		return stylePass
	case check.StatusWarn:
		return styleWarn
	case check.StatusFail:
		return styleFail
	default:
		return styleSkip
	}
}

// JSON writes the report as indented JSON.
func JSON(w io.Writer, report *check.Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

// Plain writes a readable, copy-friendly report.
func Plain(w io.Writer, report *check.Report) {
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s  %s\n", styleBrand.Render("DEVDOCTOR"), styleDim.Render("developer environment health check"))
	host := report.Host.Hostname
	if host == "" {
		host = "unknown host"
	}
	fmt.Fprintf(w, "  %s\n", styleDim.Render(fmt.Sprintf(
		"v%s · %s · %s/%s · %s",
		report.Version, host, report.Host.OS, report.Host.Arch,
		report.StartedAt.Format("2006-01-02 15:04:05"),
	)))
	envLine := strings.Join(nonEmpty(
		"profile "+report.Env.Profile,
		report.Env.Shell,
		report.Env.WorkDir,
	), " · ")
	if envLine != "" {
		fmt.Fprintf(w, "  %s\n", styleDim.Render(envLine))
	}

	lastCategory := ""
	for _, res := range report.Results {
		if res.Category != lastCategory {
			lastCategory = res.Category
			fmt.Fprintf(w, "\n  %s\n", styleDim.Render(strings.ToUpper(res.Category)))
		}
		icon := statusStyle(res.Status).Render(res.Status.Icon())
		status := statusStyle(res.Status).Render(fmt.Sprintf("%-4s", res.Status.Label()))
		score := ""
		if res.Status != check.StatusSkip && check.Definition(res.ID).Weight > 0 {
			score = styleDim.Render(fmt.Sprintf("%3.0f", res.Score))
		}
		fmt.Fprintf(w, "  %s %-22s %s %s\n", icon, styleTitle.Render(res.Title), status, score)
		if res.Message != "" {
			fmt.Fprintf(w, "    %s\n", styleDim.Render(res.Message))
		}
		if res.Error != "" {
			fmt.Fprintf(w, "    %s\n", styleRed.Render(res.Error))
		}
		for _, metric := range res.Metrics {
			label := fmt.Sprintf("%-21s", metric.Label)
			line := fmt.Sprintf("    %s %s", styleDim.Render(label), metric.Value)
			if metric.Hint != "" {
				line += styleDim.Render("  · " + metric.Hint)
			}
			fmt.Fprintln(w, line)
		}
		fmt.Fprintln(w)
	}

	s := report.Summary
	fmt.Fprintf(w, "  %s\n", styleDim.Render("SUMMARY"))
	if s.Grade == check.GradeUnscored {
		fmt.Fprintf(w, "  %s %s   %s\n",
			styleTitle.Render("Score"),
			styleSkip.Render("n/a — no scored checks ran"),
			styleDim.Render("(checks selected with --only/--skip or skipped)"),
		)
	} else {
		fmt.Fprintf(w, "  %s %s   %s   %s\n",
			styleTitle.Render("Score"),
			styleBrand.Render(fmt.Sprintf("%.0f/100", s.Score)),
			scoreBar(s.Score, 24),
			statusStyle(gradeStatus(s.Score)).Render("Grade "+s.Grade),
		)
	}
	fmt.Fprintf(w, "  %s\n", s.Verdict)
	if s.Cause != "" {
		fmt.Fprintf(w, "  %s %s\n", styleDim.Render("Likely cause"), causeLabel(s.Cause))
		for _, ev := range s.Evidence {
			fmt.Fprintf(w, "    %s\n", styleDim.Render("· "+ev))
		}
	}
	fmt.Fprintf(w, "  %s\n", styleDim.Render(fmt.Sprintf(
		"%d passed · %d warnings · %d failed · %d skipped · %.1fs",
		s.Pass, s.Warn, s.Fail, s.Skip, float64(report.DurationMS)/1000,
	)))

	if len(s.Issues) > 0 {
		fmt.Fprintf(w, "\n  %s\n", styleDim.Render("ISSUES"))
		for _, issue := range s.Issues {
			fmt.Fprintf(w, "  %s %s\n", statusStyle(issue.Severity).Render(issue.Severity.Icon()), issue.Message)
			if issue.Hint != "" {
				fmt.Fprintf(w, "    %s\n", styleDim.Render("↳ "+issue.Hint))
			}
			if issue.Fix != "" {
				fmt.Fprintf(w, "    %s\n", styleCyan.Render("↳ fix  "+issue.Fix))
			}
		}
	}

	fmt.Fprintf(w, "\n  %s\n", styleDim.Render("Save a report with --save report.json and diff two runs with `devdoctor compare before.json after.json`."))
	fmt.Fprintln(w)
}

func causeLabel(cause string) string {
	switch cause {
	case check.CauseSecrets:
		return styleFail.Render("exposed secrets") + styleDim.Render(" — rotate credentials before anything else")
	case check.CauseSSH:
		return styleWarn.Render("SSH keys") + styleDim.Render(" — key permissions or client config break connections")
	case check.CauseGit:
		return styleWarn.Render("Git configuration") + styleDim.Render(" — identity or config problems break commits")
	case check.CausePath:
		return styleWarn.Render("PATH & environment") + styleDim.Render(" — commands resolve to the wrong place or not at all")
	case check.CauseToolchains:
		return styleWarn.Render("toolchains") + styleDim.Render(" — runtimes or package managers are broken or mismatched")
	case check.CauseShell:
		return styleWarn.Render("shell startup") + styleDim.Render(" — startup files fail or slow the shell")
	case check.CauseProjects:
		return styleWarn.Render("project hygiene") + styleDim.Render(" — repository findings only, no scored impact")
	case check.CauseHealthy:
		return stylePass.Render("healthy") + styleDim.Render(" — nothing points at a broken area")
	default:
		return styleDim.Render(cause)
	}
}

func scoreBar(score float64, width int) string {
	filled := int(check.Clamp(score/100*float64(width), 0, float64(width)))
	style := stylePass
	switch {
	case score < 60:
		style = styleFail
	case score < 80:
		style = styleWarn
	}
	return style.Render(strings.Repeat("█", filled)) + styleSkip.Render(strings.Repeat("░", width-filled))
}

func gradeStatus(score float64) check.Status {
	switch {
	case score >= 80:
		return check.StatusPass
	case score >= 60:
		return check.StatusWarn
	default:
		return check.StatusFail
	}
}

func nonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}
