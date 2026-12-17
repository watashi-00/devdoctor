package check

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Version is overridden at build time with -ldflags.
var Version = "0.1.0-dev"

// probeEnv is the subset of the process environment the checks inspect. It is
// injectable so tests can point checks at temporary homes and PATHs.
type probeEnv struct {
	home    string
	pathEnv string
}

func defaultEnv() probeEnv {
	home, _ := os.UserHomeDir()
	return probeEnv{home: home, pathEnv: os.Getenv("PATH")}
}

// pathDirs splits PATH into entries, stripping surrounding whitespace and
// quotes. Empty entries are preserved because they are meaningful (and risky).
func pathDirs(pathEnv string) []string {
	if pathEnv == "" {
		return nil
	}
	raw := strings.Split(pathEnv, string(os.PathListSeparator))
	out := make([]string, len(raw))
	for i, d := range raw {
		d = strings.TrimSpace(d)
		if len(d) >= 2 && strings.HasPrefix(d, `"`) && strings.HasSuffix(d, `"`) {
			d = d[1 : len(d)-1]
		}
		out[i] = d
	}
	return out
}

var cachedPathext []string

func pathexts() []string {
	if runtime.GOOS != "windows" {
		return []string{""}
	}
	if cachedPathext != nil {
		return cachedPathext
	}
	raw := os.Getenv("PATHEXT")
	if raw == "" {
		raw = ".COM;.EXE;.BAT;.CMD"
	}
	var out []string
	for _, e := range strings.Split(raw, ";") {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || e == ".ps1" || e == ".vbs" || e == ".js" {
			continue
		}
		out = append(out, e)
	}
	if len(out) == 0 {
		out = []string{".exe"}
	}
	cachedPathext = out
	return out
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return info.Mode().IsRegular()
	}
	return info.Mode()&0o111 != 0
}

func candidateNames(name string) []string {
	if runtime.GOOS != "windows" {
		return []string{name}
	}
	if ext := filepath.Ext(name); ext != "" {
		return []string{name}
	}
	exts := pathexts()
	out := make([]string, 0, len(exts))
	for _, e := range exts {
		out = append(out, name+e)
	}
	return out
}

// lookPathAll returns every executable matching name in PATH order (absolute
// directory entries only, duplicates removed).
func lookPathAll(name string, penv probeEnv) []string {
	var out []string
	seen := map[string]bool{}
	names := candidateNames(name)
	for _, dir := range pathDirs(penv.pathEnv) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		for _, candidate := range names {
			full := filepath.Join(dir, candidate)
			if !isExecutableFile(full) {
				continue
			}
			key := filepath.Clean(full)
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, filepath.Clean(full))
		}
	}
	return out
}

// lookFirst returns the first match for name on PATH, or "".
func lookFirst(name string, penv probeEnv) string {
	matches := lookPathAll(name, penv)
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// isStoreAlias reports whether path is a zero-byte Microsoft Store app
// execution alias (python3.exe and friends). Running those opens the Store or
// fails with exit code 9009, so they must never be treated as real tools.
func isStoreAlias(path string) bool {
	if runtime.GOOS != "windows" || path == "" {
		return false
	}
	lower := strings.ToLower(filepath.ToSlash(path))
	if !strings.Contains(lower, "/microsoft/windowsapps/") {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == 0
}

type cmdResult struct {
	out      string
	exit     int
	err      error
	timedOut bool
}

// runCmd executes a command with a timeout and returns combined output.
func runCmd(ctx context.Context, timeout time.Duration, dir string, env []string, name string, args ...string) cmdResult {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if env != nil {
		cmd.Env = env
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.CombinedOutput()
	res := cmdResult{out: strings.TrimSpace(string(out))}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.exit = ee.ExitCode()
		} else {
			res.exit = -1
		}
	}
	res.err = err
	if cctx.Err() == context.DeadlineExceeded {
		res.timedOut = true
	}
	if err == nil {
		res.exit = 0
	}
	return res
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 160 {
			return string(runes[:159]) + "…"
		}
		return line
	}
	return ""
}

// expandHome replaces a leading ~ with home.
func expandHome(home, p string) string {
	p = strings.TrimSpace(p)
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		p = p[1 : len(p)-1]
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

// shortPath renders a path with the home directory replaced by ~ and forward
// slashes for readability.
func shortPath(home, p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if home != "" {
		if rel, err := filepath.Rel(home, clean); err == nil {
			if rel == "." {
				return "~"
			}
			if !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
				return "~/" + filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(clean)
}

// uniqueStrings removes duplicates while preserving order.
func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}

func clampScore(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// applyFindings derives score and status from the findings of a weighted
// check. Fail findings cost 30 points, warnings 10; the check fails when it
// has a failure or drops to 60 or below.
func applyFindings(res *Result) {
	score := 100.0
	hasFail, hasWarn := false, false
	for _, is := range res.Issues {
		switch is.Severity {
		case StatusFail:
			hasFail = true
			score -= 30
		case StatusWarn:
			hasWarn = true
			score -= 10
		}
	}
	res.Score = round1(clampScore(score))
	switch {
	case hasFail || res.Score <= 60:
		res.Status = StatusFail
	case hasWarn || res.Score < 90:
		res.Status = StatusWarn
	default:
		res.Status = StatusPass
	}
}

func countSeverity(issues []Issue) (fails, warns int) {
	for _, is := range issues {
		switch is.Severity {
		case StatusFail:
			fails++
		case StatusWarn:
			warns++
		}
	}
	return fails, warns
}

// findingsMessage builds the standard "N findings" sentence for a check.
func findingsMessage(subject string, issues []Issue) string {
	fails, warns := countSeverity(issues)
	total := fails + warns
	switch {
	case total == 0:
		return ""
	case total == 1 && warns == 1:
		return subject + " has 1 warning."
	case total == 1 && fails == 1:
		return subject + " has 1 failure."
	case fails == 0:
		return fmt.Sprintf("%s has %s.", subject, Plural(warns, "warning", "warnings"))
	case warns == 0:
		return fmt.Sprintf("%s has %s.", subject, Plural(fails, "failure", "failures"))
	default:
		return fmt.Sprintf("%s has %s and %s.", subject, Plural(fails, "failure", "failures"), Plural(warns, "warning", "warnings"))
	}
}

func emitProgress(emit func(Event), id string, frac float64, note string) {
	if emit == nil {
		return
	}
	emit(Event{Type: EventProgress, ID: id, Progress: Clamp(frac, 0, 1), Note: note})
}

// splitNUL splits git's -z output into records.
func splitNUL(s string) []string {
	parts := strings.Split(s, "\x00")
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// limitList joins items separated by ", " and appends "+N more" when the list
// is longer than max.
func limitList(items []string, maxItems int) string {
	if len(items) <= maxItems {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:maxItems], ", ") + fmt.Sprintf(" (+%d more)", len(items)-maxItems)
}
