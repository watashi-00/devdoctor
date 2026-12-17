package check

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

type startupFile struct {
	name   string
	path   string
	shell  string // bash, zsh, sh, fish, powershell
	label  string
	weight int
}

// startupCandidates returns the shell startup files that exist for this
// platform, in a stable order.
func startupCandidates(penv probeEnv) []startupFile {
	var all []startupFile
	if runtime.GOOS == "windows" {
		docs := filepath.Join(penv.home, "Documents")
		profiles := []struct{ name, path string }{
			{"PowerShell profile", filepath.Join(docs, "PowerShell", "Microsoft.PowerShell_profile.ps1")},
			{"Windows PowerShell profile", filepath.Join(docs, "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")},
			{"PowerShell profile (OneDrive)", filepath.Join(penv.home, "OneDrive", "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")},
			{"Windows PowerShell profile (OneDrive)", filepath.Join(penv.home, "OneDrive", "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")},
		}
		for _, p := range profiles {
			all = append(all, startupFile{name: shortPath(penv.home, p.path), path: p.path, shell: "powershell", label: p.name})
		}
		// Git Bash users on Windows keep POSIX startup files in the home dir.
		for _, p := range []struct{ name, dir string }{
			{".bashrc", penv.home}, {".bash_profile", penv.home}, {".profile", penv.home},
		} {
			path := filepath.Join(p.dir, p.name)
			all = append(all, startupFile{name: p.name, path: path, shell: shellForFile(p.name), label: p.name})
		}
	} else {
		shells := []struct{ name, shell string }{
			{".bashrc", "bash"}, {".bash_profile", "bash"}, {".bash_login", "bash"},
			{".profile", "sh"},
			{".zshenv", "zsh"}, {".zprofile", "zsh"}, {".zshrc", "zsh"}, {".zlogin", "zsh"},
		}
		for _, s := range shells {
			path := filepath.Join(penv.home, s.name)
			all = append(all, startupFile{name: s.name, path: path, shell: s.shell, label: s.name})
		}
		fish := filepath.Join(xdgConfigDir(penv.home), "fish", "config.fish")
		all = append(all, startupFile{name: shortPath(penv.home, fish), path: fish, shell: "fish", label: "fish config"})
	}
	var existing []startupFile
	for _, f := range all {
		if isRegularFile(f.path) {
			existing = append(existing, f)
		}
	}
	return existing
}

func shellForFile(name string) string {
	switch {
	case strings.Contains(name, "zsh"):
		return "zsh"
	case strings.Contains(name, "fish"):
		return "fish"
	case name == ".profile":
		return "sh"
	default:
		return "bash"
	}
}

func shellBinary(shell string, penv probeEnv) string {
	candidates := map[string][]string{
		"bash":       {"bash"},
		"zsh":        {"zsh"},
		"sh":         {"sh", "bash"},
		"fish":       {"fish"},
		"powershell": {"pwsh", "powershell"},
	}[shell]
	for _, name := range candidates {
		if p := lookFirst(name, penv); p != "" {
			return p
		}
	}
	return ""
}

// encodePowerShell encodes a script for -EncodedCommand (UTF-16LE base64).
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	buf := make([]byte, 0, len(units)*2)
	for _, u := range units {
		buf = append(buf, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

const psParseScript = `$errs = $null
$tokens = $null
[System.Management.Automation.Language.Parser]::ParseFile($env:DEVDOCTOR_SHELL_FILE, [ref]$tokens, [ref]$errs) | Out-Null
if ($errs -and $errs.Count -gt 0) {
  foreach ($e in $errs) { Write-Output ("" + $e.Extent.StartLineNumber + ": " + $e.Message) }
  exit 1
}
exit 0`

// checkStartupSyntax runs a non-executing syntax check with the owning shell.
// It returns (ok, skipped, detail).
func checkStartupSyntax(ctx context.Context, opts Options, penv probeEnv, f startupFile) (ok bool, skipped bool, detail string) {
	bin := shellBinary(f.shell, penv)
	if bin == "" {
		return true, true, f.shell + " not installed"
	}
	var r cmdResult
	switch f.shell {
	case "bash", "sh":
		r = runCmd(ctx, opts.Timeout, "", nil, bin, "-n", f.path)
	case "zsh":
		r = runCmd(ctx, opts.Timeout, "", nil, bin, "-f", "-n", f.path)
	case "fish":
		r = runCmd(ctx, opts.Timeout, "", nil, bin, "--no-execute", f.path)
	case "powershell":
		env := append(os.Environ(), "DEVDOCTOR_SHELL_FILE="+f.path)
		r = runCmd(ctx, opts.Timeout, "", env, bin, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShell(psParseScript))
	default:
		return true, true, "unsupported shell"
	}
	if r.timedOut {
		return false, false, "syntax check timed out"
	}
	if r.err != nil {
		detail := firstNonEmpty(firstLine(r.out), errText(r))
		return false, false, detail
	}
	return true, false, ""
}

// measureStartup times one interactive login shell start.
func measureStartup(ctx context.Context, opts Options, penv probeEnv) (label string, elapsed time.Duration, timedOut bool, ok bool) {
	type target struct {
		label string
		bin   string
		args  []string
	}
	var targetSpec target
	if runtime.GOOS == "windows" {
		if p := lookFirst("pwsh", penv); p != "" {
			targetSpec = target{"pwsh", p, []string{"-NoLogo", "-Command", "exit"}}
		} else if p := lookFirst("powershell", penv); p != "" {
			targetSpec = target{"powershell", p, []string{"-NoLogo", "-Command", "exit"}}
		}
	} else {
		shell := strings.TrimSpace(os.Getenv("SHELL"))
		name := filepath.Base(shell)
		switch name {
		case "bash", "zsh", "fish":
			if p := lookFirst(name, penv); p != "" {
				targetSpec = target{name, p, []string{"-i", "-l", "-c", "exit"}}
			}
		}
		if targetSpec.bin == "" {
			for _, name := range []string{"zsh", "bash", "fish"} {
				if p := lookFirst(name, penv); p != "" {
					targetSpec = target{name, p, []string{"-i", "-l", "-c", "exit"}}
					break
				}
			}
		}
	}
	if targetSpec.bin == "" {
		return "", 0, false, false
	}
	timeout := opts.Timeout
	if timeout < 5*time.Second {
		timeout = 5 * time.Second
	}
	started := time.Now()
	r := runCmd(ctx, timeout, penv.home, nil, targetSpec.bin, targetSpec.args...)
	elapsed = time.Since(started)
	if r.timedOut {
		return targetSpec.label, timeout, true, true
	}
	return targetSpec.label, elapsed, false, true
}

func runShell(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckShell, Title: Definition(CheckShell).Title, Category: Definition(CheckShell).Category}
	emitProgress(emit, CheckShell, 0.1, "Finding shell startup files")

	files := startupCandidates(penv)
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.name)
	}

	syntaxChecked := 0
	syntaxSkipped := 0
	for i, f := range files {
		if ctx.Err() != nil {
			break
		}
		emitProgress(emit, CheckShell, 0.2+0.5*float64(i)/float64(max(1, len(files))), "Checking "+f.name)
		ok, skipped, detail := checkStartupSyntax(ctx, opts, penv, f)
		if skipped {
			syntaxSkipped++
			continue
		}
		syntaxChecked++
		if !ok {
			res.Issues = append(res.Issues, Issue{
				Check: CheckShell, Severity: StatusFail,
				Message: fmt.Sprintf("%s has a syntax error: %s", f.name, detail),
				Hint:    fmt.Sprintf("An interactive %s session stops at the error, so PATH entries and aliases after it never load.", f.label),
				Fix:     fmt.Sprintf("check the syntax with your %s binary, then reopen the terminal", f.shell),
				Path:    f.name,
			})
		}
	}

	// Dangling symlinks in the home directory (dotfiles managed by stow, chezmoi, etc.).
	emitProgress(emit, CheckShell, 0.75, "Checking dotfile symlinks")
	dangling := 0
	if entries, err := os.ReadDir(penv.home); err == nil {
		checked := 0
		for _, e := range entries {
			if checked >= 400 {
				break
			}
			checked++
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			full := filepath.Join(penv.home, e.Name())
			if _, statErr := os.Stat(full); statErr != nil {
				dangling++
				if dangling <= 3 {
					res.Issues = append(res.Issues, Issue{
						Check: CheckShell, Severity: StatusWarn,
						Message: fmt.Sprintf("Dangling symlink in home: %s points to a missing target.", shortPath(penv.home, full)),
						Hint:    "Stale dotfile symlinks hide the configuration you think you have. Re-link it or remove the link.",
					})
				}
			}
		}
	}

	// Login shell.
	loginShell := "n/a"
	shellBin := ""
	if runtime.GOOS == "windows" {
		switch {
		case lookFirst("pwsh", penv) != "":
			shellBin = "pwsh"
		case lookFirst("powershell", penv) != "":
			shellBin = "powershell"
		default:
			shellBin = "cmd"
		}
		loginShell = shellBin
	} else {
		shellEnv := strings.TrimSpace(os.Getenv("SHELL"))
		if shellEnv == "" {
			loginShell = "unset"
			res.Issues = append(res.Issues, Issue{
				Check: CheckShell, Severity: StatusWarn,
				Message: "SHELL is not set, so tools cannot tell which login shell you use.",
				Hint:    "Set SHELL in your session environment (for example /bin/bash or /bin/zsh).",
			})
		} else {
			loginShell = filepath.Base(shellEnv)
			shellBin = loginShell
			if !isExecutableFile(shellEnv) {
				if p := lookFirst(loginShell, penv); p != "" {
					res.Issues = append(res.Issues, Issue{
						Check: CheckShell, Severity: StatusWarn,
						Message: fmt.Sprintf("SHELL points to %s, which does not exist; %s is on PATH instead.", shellEnv, p),
						Hint:    "Update SHELL to the path of your real shell binary.",
					})
				} else {
					res.Issues = append(res.Issues, Issue{
						Check: CheckShell, Severity: StatusWarn,
						Message: fmt.Sprintf("SHELL points to %s, which does not exist or is not executable.", shellEnv),
						Hint:    "Update SHELL to the path of your real shell binary.",
					})
				}
			}
		}
	}

	// Startup timing (interactive). This runs startup files in a throwaway shell.
	timingLabel := "not timed"
	if opts.ShellTiming {
		emitProgress(emit, CheckShell, 0.9, "Timing interactive shell startup")
		label, elapsed, timedOut, ok := measureStartup(ctx, opts, penv)
		if ok {
			if timedOut {
				timingLabel = fmt.Sprintf("over %s (%s)", FormatDuration(elapsed), label)
				res.Issues = append(res.Issues, Issue{
					Check: CheckShell, Severity: StatusWarn,
					Message: fmt.Sprintf("A new %s terminal takes longer than %s to become interactive.", label, FormatDuration(elapsed)),
					Hint:    "Slow startup makes every terminal tab feel sluggish and often means a version manager runs on every shell. Defer heavy init to lazy loading.",
				})
			} else {
				timingLabel = fmt.Sprintf("%s (%s)", FormatDuration(elapsed), label)
				if elapsed > 1500*time.Millisecond {
					res.Issues = append(res.Issues, Issue{
						Check: CheckShell, Severity: StatusWarn,
						Message: fmt.Sprintf("Shell startup takes %s (%s, interactive login); under 1.5s is comfortable.", FormatDuration(elapsed), label),
						Hint:    "Move version managers (nvm, pyenv, rbenv, conda) to lazy loading and remove duplicate PATH work from startup files.",
					})
				}
			}
		}
	}

	filesLabel := "none"
	if len(files) > 0 {
		filesLabel = fmt.Sprintf("%d (%s)", len(files), limitList(names, 3))
	}
	checkNote := fmt.Sprintf("%d checked", syntaxChecked)
	if syntaxSkipped > 0 {
		checkNote += fmt.Sprintf(", %d skipped (shell not installed)", syntaxSkipped)
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Startup files", Value: filesLabel},
		Metric{Label: "Syntax", Value: checkNote},
		Metric{Label: "Login shell", Value: loginShell},
		Metric{Label: "Startup time", Value: timingLabel, Hint: "Interactive login shell, when enabled by the profile"},
		Metric{Label: "Dangling symlinks", Value: fmt.Sprintf("%d", dangling)},
	)

	applyFindings(&res)
	switch {
	case len(files) == 0 && len(res.Issues) == 0:
		res.Message = "No shell startup files found — nothing to validate."
	case len(res.Issues) == 0:
		res.Message = fmt.Sprintf("Shell startup looks clean: %s parsed and startup is %s.", Plural(syntaxChecked, "file", "files"), timingLabel)
	default:
		res.Message = findingsMessage("Shell startup", res.Issues)
	}
	res.Duration = time.Since(started)
	return res
}
