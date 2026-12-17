package main

import (
	"testing"

	"devdoctor/internal/check"
)

func TestApplyTimingFlags(t *testing.T) {
	reset := func() {
		flagTiming = false
		flagNoTiming = false
	}
	defer reset()

	reset()
	opts := check.Options{ShellTiming: false}
	if err := applyTimingFlags(&opts); err != nil || opts.ShellTiming {
		t.Fatalf("default: opts.ShellTiming = %v, err = %v", opts.ShellTiming, err)
	}

	flagTiming = true
	opts = check.Options{ShellTiming: false}
	if err := applyTimingFlags(&opts); err != nil || !opts.ShellTiming {
		t.Fatalf("--timing: opts.ShellTiming = %v, err = %v", opts.ShellTiming, err)
	}

	flagTiming = false
	flagNoTiming = true
	opts = check.Options{ShellTiming: true}
	if err := applyTimingFlags(&opts); err != nil || opts.ShellTiming {
		t.Fatalf("--no-timing: opts.ShellTiming = %v, err = %v", opts.ShellTiming, err)
	}

	flagTiming = true
	flagNoTiming = true
	opts = check.Options{ShellTiming: true}
	if err := applyTimingFlags(&opts); err == nil {
		t.Fatal("expected an error when --timing and --no-timing are combined")
	}
}

func TestParseFailOn(t *testing.T) {
	valid := map[string]string{
		"":         "fail",
		"fail":     "fail",
		"FAIL":     "fail",
		"warn":     "warn",
		"warning":  "warn",
		"never":    "never",
		"off":      "never",
		"  warn  ": "warn",
	}
	for in, want := range valid {
		got, err := parseFailOn(in)
		if err != nil || got != want {
			t.Errorf("parseFailOn(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"always", "error", "strict"} {
		if _, err := parseFailOn(bad); err == nil {
			t.Errorf("parseFailOn(%q): expected an error", bad)
		}
	}
}

func TestGateExitCode(t *testing.T) {
	scored := func(score float64, warn, fail int) *check.Report {
		return &check.Report{Summary: check.Summary{
			Score: score, Grade: check.Grade(score), Warn: warn, Fail: fail,
		}}
	}
	unscored := &check.Report{Summary: check.Summary{Grade: check.GradeUnscored}}

	cases := []struct {
		name     string
		report   *check.Report
		failOn   string
		minScore float64
		want     int
	}{
		{"healthy default", scored(100, 0, 0), "fail", 0, 0},
		{"warn only default passes", scored(92, 1, 0), "fail", 0, 0},
		{"fail default fails", scored(80, 0, 1), "fail", 0, 1},
		{"warn gate passes clean", scored(100, 0, 0), "warn", 0, 0},
		{"warn gate fails on warning", scored(92, 1, 0), "warn", 0, 1},
		{"warn gate fails on failure", scored(70, 0, 1), "warn", 0, 1},
		{"never gate ignores failure", scored(40, 2, 3), "never", 0, 0},
		{"min-score met", scored(85, 0, 0), "fail", 85, 0},
		{"min-score missed", scored(84.9, 0, 0), "fail", 85, 1},
		{"min-score ignores never gate", scored(84.9, 0, 0), "never", 85, 1},
		{"unscored with min-score fails", unscored, "never", 0.1, 1},
		{"unscored without min-score passes", unscored, "fail", 0, 0},
		{"nil report", nil, "fail", 90, 0},
	}
	for _, tc := range cases {
		if got := gateExitCode(tc.report, tc.failOn, tc.minScore); got != tc.want {
			t.Errorf("%s: gateExitCode = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestNewRootCommandWiring(t *testing.T) {
	root := newRootCommand()
	if root.Use != "devdoctor" {
		t.Fatalf("root.Use = %q", root.Use)
	}
	for _, name := range []string{"quick", "full", "json", "plain", "save", "no-color", "timeout", "max-files", "max-projects", "roots", "no-projects", "timing", "no-timing", "only", "skip", "fail-on", "min-score"} {
		if root.Flags().Lookup(name) == nil {
			t.Errorf("missing root flag --%s", name)
		}
	}
	subcommands := map[string]bool{}
	for _, c := range root.Commands() {
		subcommands[c.Name()] = true
	}
	for _, name := range []string{"version", "compare", "completion"} {
		if !subcommands[name] {
			t.Errorf("missing subcommand %q", name)
		}
	}
	compare, _, err := root.Find([]string{"compare"})
	if err != nil || compare == nil || compare.Name() != "compare" {
		t.Fatalf("compare subcommand not found: %v", err)
	}
	if compare.Flags().Lookup("json") == nil {
		t.Error("compare is missing --json")
	}
	completion, _, err := root.Find([]string{"completion"})
	if err != nil || completion == nil || completion.Name() != "completion" {
		t.Fatalf("completion subcommand not found: %v", err)
	}
}
