package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/spf13/cobra"

	"devdoctor/internal/check"
	"devdoctor/internal/config"
	"devdoctor/internal/render"
	"devdoctor/internal/tui"
)

var version = "0.1.0-dev"

var (
	flagQuick       bool
	flagFull        bool
	flagTimeout     time.Duration
	flagMaxFiles    int
	flagMaxProjects int
	flagJSON        bool
	flagPlain       bool
	flagNoColor     bool
	flagSave        string
	flagRoots       []string
	flagNoProjects  bool
	flagTiming      bool
	flagNoTiming    bool
	flagOnly        []string
	flagSkip        []string
	flagFailOn      string
	flagMinScore    float64

	exitCode int
)

func main() {
	root := newRootCommand()
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, errorStyle.Render("error: ")+err.Error())
		os.Exit(2)
	}
	os.Exit(exitCode)
}

var (
	errorStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171")).Bold(true)
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#8B8B9E"))
	keyStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#5EEAD4")).Bold(true)
)

func newRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "devdoctor",
		Short: "Audit a developer machine for a healthy, secure setup",
		Long: strings.Join([]string{
			keyStyle.Render("DEVDOCTOR") + " checks the local development environment for the things that",
			"quietly break a workday: PATH shadowing, broken toolchains, Git and SSH",
			"misconfiguration, exposed secrets, shell startup errors and repository hygiene.",
			"",
			"Every check is read-only, unprivileged and offline by default. Nothing is",
			"uploaded and nothing on disk is modified. It works on Windows, macOS and Linux.",
			"",
			dimStyle.Render("Run without flags for the interactive dashboard. Exit code is 1 when any check fails."),
		}, "\n"),
		Example: strings.Join([]string{
			"  devdoctor                      # interactive dashboard",
			"  devdoctor --quick              # fast pass (shallower scans, no shell timing)",
			"  devdoctor --full               # thorough pass (more files and repositories)",
			"  devdoctor --json > report.json",
			"  devdoctor --plain --save report.json",
			"  devdoctor --only path,git,secrets  # run a subset of checks",
			"  devdoctor --skip projects --plain  # drop a check from the run",
			"  devdoctor --fail-on warn --min-score 85  # stricter CI gate",
			"  devdoctor --roots ~/Projects --roots ~/src",
			"  devdoctor compare baseline.json current.json",
			"  devdoctor completion zsh > ~/.zsh/completions/_devdoctor",
		}, "\n"),
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE:          run,
	}

	root.SetVersionTemplate("devdoctor {{.Version}}\n")
	root.CompletionOptions.DisableDefaultCmd = true

	flags := root.Flags()
	flags.BoolVar(&flagQuick, "quick", false, "quick pass: shallower scans and no shell startup timing")
	flags.BoolVar(&flagFull, "full", false, "thorough pass: more files and repositories")
	flags.DurationVar(&flagTimeout, "timeout", 0, "timeout for a single external command (e.g. 5s)")
	flags.IntVar(&flagMaxFiles, "max-files", 0, "maximum files read by the secrets check (10-5000)")
	flags.IntVar(&flagMaxProjects, "max-projects", 0, "maximum repositories inspected (max 1000)")
	flags.StringSliceVar(&flagRoots, "roots", nil, "folders to scan for projects (opt-in; repeatable or comma-separated)")
	flags.BoolVar(&flagNoProjects, "no-projects", false, "skip the informational project scan")
	flags.BoolVar(&flagTiming, "timing", false, "force interactive shell startup timing")
	flags.BoolVar(&flagNoTiming, "no-timing", false, "skip interactive shell startup timing")
	flags.StringSliceVar(&flagOnly, "only", nil, "run only these checks: path, toolchains, git, ssh, secrets, shell, projects")
	flags.StringSliceVar(&flagSkip, "skip", nil, "skip these checks (same names as --only)")
	flags.StringVar(&flagFailOn, "fail-on", "fail", "exit 1 when a check reaches this status: fail, warn or never")
	flags.Float64Var(&flagMinScore, "min-score", 0, "exit 1 when the score is below this value (0-100)")
	flags.BoolVar(&flagJSON, "json", false, "print the full report as JSON and exit")
	flags.BoolVar(&flagPlain, "plain", false, "disable the interactive dashboard")
	flags.BoolVar(&flagNoColor, "no-color", false, "disable ANSI colors")
	flags.StringVar(&flagSave, "save", "", "write the JSON report to this path when the run ends")

	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintf(cmd.OutOrStdout(), "devdoctor %s\n", version)
			return nil
		},
	})

	root.AddCommand(newCompareCommand())
	root.AddCommand(newCompletionCommand(root))

	return root
}

func newCompletionCommand(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:       "completion [bash|zsh|fish|powershell]",
		Short:     "Generate a shell completion script",
		Long:      "Prints a completion script for the requested shell to stdout.",
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			switch args[0] {
			case "bash":
				return root.GenBashCompletion(out)
			case "zsh":
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(out)
			default:
				return fmt.Errorf("unsupported shell %q", args[0])
			}
		},
	}
}

func newCompareCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "compare BEFORE.json AFTER.json",
		Short: "Diff two saved JSON reports check by check",
		Long: strings.Join([]string{
			"Compares two reports written by --save or --json.",
			"For every check it shows status and score changes, changed metrics,",
			"plus context such as profile, shell and working directory.",
		}, "\n"),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if flagNoColor || os.Getenv("NO_COLOR") != "" {
				lipgloss.SetColorProfile(termenv.Ascii)
			}
			before, err := render.LoadReport(args[0])
			if err != nil {
				return err
			}
			after, err := render.LoadReport(args[1])
			if err != nil {
				return err
			}
			diff := render.Compare(before, after)
			if asJSON {
				return render.CompareJSON(cmd.OutOrStdout(), diff)
			}
			render.PlainCompare(cmd.OutOrStdout(), diff)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the diff as JSON")
	cmd.Flags().BoolVar(&flagNoColor, "no-color", false, "disable ANSI colors")
	return cmd
}

func run(cmd *cobra.Command, _ []string) error {
	check.Version = version

	if flagQuick && flagFull {
		return fmt.Errorf("--quick and --full cannot be combined")
	}
	failOn, err := parseFailOn(flagFailOn)
	if err != nil {
		return err
	}
	if flagMinScore < 0 || flagMinScore > 100 {
		return fmt.Errorf("--min-score must be between 0 and 100")
	}
	only, skip, err := check.ResolveSelection(flagOnly, flagSkip)
	if err != nil {
		return err
	}
	profile := config.ProfileStandard
	if flagQuick {
		profile = config.ProfileQuick
	}
	if flagFull {
		profile = config.ProfileFull
	}

	opts, err := config.Build(profile, flagTimeout, flagMaxFiles, flagMaxProjects, flagRoots, flagNoProjects)
	if err != nil {
		return err
	}
	opts.Only, opts.Skip = only, skip
	if err := applyTimingFlags(&opts); err != nil {
		return err
	}

	if flagNoColor || os.Getenv("NO_COLOR") != "" {
		lipgloss.SetColorProfile(termenv.Ascii)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	interactive := !flagJSON && !flagPlain && isTerminal(os.Stdout) && isTerminal(os.Stdin)
	if interactive {
		model := tui.New(version, opts, check.Run)
		program := tea.NewProgram(model, tea.WithAltScreen())
		final, err := program.Run()
		if err != nil {
			return err
		}
		if m, ok := final.(*tui.Model); ok {
			if report := m.Report(); report != nil {
				if flagSave != "" {
					if err := writeReport(flagSave, report); err != nil {
						return err
					}
					fmt.Fprintln(os.Stderr, dimStyle.Render("report saved to ")+flagSave)
				}
				exitCode = gateExitCode(report, failOn, flagMinScore)
			}
		}
		return nil
	}

	progress := &progressPrinter{enabled: !flagJSON && isTerminal(os.Stderr)}
	report := check.Run(ctx, opts, progress.handle)
	progress.done()

	if flagJSON {
		if err := render.JSON(os.Stdout, report); err != nil {
			return err
		}
	} else {
		render.Plain(os.Stdout, report)
	}

	if flagSave != "" {
		if err := writeReport(flagSave, report); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, dimStyle.Render("report saved to ")+flagSave)
	}

	exitCode = gateExitCode(report, failOn, flagMinScore)
	return nil
}

// gateExitCode maps a finished report to the process exit code according to
// --fail-on and --min-score. Execution errors (exit 2) are handled elsewhere.
func gateExitCode(report *check.Report, failOn string, minScore float64) int {
	if report == nil {
		return 0
	}
	switch failOn {
	case "warn":
		if report.Summary.Fail > 0 || report.Summary.Warn > 0 {
			return 1
		}
	case "never":
		// Results never fail the run; --min-score can still gate it below.
	default:
		if report.Summary.Fail > 0 {
			return 1
		}
	}
	if minScore > 0 && (report.Summary.Grade == check.GradeUnscored || report.Summary.Score < minScore) {
		return 1
	}
	return 0
}

func parseFailOn(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "fail":
		return "fail", nil
	case "warn", "warning", "warnings":
		return "warn", nil
	case "never", "none", "off":
		return "never", nil
	default:
		return "", fmt.Errorf("invalid --fail-on value %q (use fail, warn or never)", v)
	}
}

func applyTimingFlags(opts *check.Options) error {
	if flagTiming && flagNoTiming {
		return fmt.Errorf("--timing and --no-timing cannot be combined")
	}
	if flagTiming {
		opts.ShellTiming = true
	}
	if flagNoTiming {
		opts.ShellTiming = false
	}
	return nil
}

func writeReport(path string, report *check.Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

type progressPrinter struct {
	enabled bool
	last    time.Time
	frame   int
}

var progressFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (p *progressPrinter) handle(ev check.Event) {
	if !p.enabled {
		return
	}
	switch ev.Type {
	case check.EventProgress:
		if time.Since(p.last) < 90*time.Millisecond && ev.Progress < 1 {
			return
		}
		p.last = time.Now()
		p.frame++
		label := ev.ID
		if ev.ID == "" {
			label = "devdoctor"
		}
		line := fmt.Sprintf("\r  %s %-12s %-52s",
			progressFrames[p.frame%len(progressFrames)],
			label,
			truncate(ev.Note, 52),
		)
		fmt.Fprint(os.Stderr, line)
	case check.EventResult:
		if ev.Result == nil {
			return
		}
		status := ev.Result.Status.Icon()
		fmt.Fprintf(os.Stderr, "\r  %s %-12s %s %-50s\n",
			status, ev.Result.ID, ev.Result.Status.Label(), truncate(ev.Result.Message, 50))
		p.last = time.Time{}
	case check.EventDone:
		fmt.Fprint(os.Stderr, "\r"+strings.Repeat(" ", 82)+"\r")
	}
}

func (p *progressPrinter) done() {
	if p.enabled {
		fmt.Fprint(os.Stderr, "\r"+strings.Repeat(" ", 82)+"\r")
	}
}

func truncate(s string, width int) string {
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	if width <= 1 {
		return string(runes[:width])
	}
	return string(runes[:width-1]) + "…"
}
