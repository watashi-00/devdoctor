package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// pathProbeTools are common developer commands checked for shadowing.
var pathProbeTools = []string{
	"python", "python3", "pip", "pip3", "node", "npm", "npx", "yarn", "pnpm",
	"bun", "deno", "go", "gofmt", "git", "gh", "cargo", "rustc", "rustup",
	"java", "javac", "mvn", "gradle", "dotnet", "docker", "kubectl", "code",
	"make", "gcc", "clang", "ruby", "php", "composer", "terraform", "aws",
	"az", "gcloud", "uv", "poetry", "pyenv", "rbenv", "nvm", "fnm", "volta",
	"scoop", "choco", "winget", "brew", "ssh", "curl",
}

type pathVar struct {
	name   string
	isList bool
}

var pathVars = []pathVar{
	{"JAVA_HOME", false},
	{"GOROOT", false},
	{"GOPATH", true},
	{"GOMODCACHE", false},
	{"CARGO_HOME", false},
	{"RUSTUP_HOME", false},
	{"VIRTUAL_ENV", false},
	{"CONDA_PREFIX", false},
	{"DOTNET_ROOT", false},
	{"ANDROID_HOME", false},
	{"ANDROID_SDK_ROOT", false},
	{"PYENV_ROOT", false},
	{"NVM_DIR", false},
	{"NVM_HOME", false},
	{"NVM_SYMLINK", false},
	{"SDKMAN_DIR", false},
}

func pathKey(p string) string {
	key := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

func samePath(a, b string) bool {
	return pathKey(a) == pathKey(b)
}

func runPath(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckPath, Title: Definition(CheckPath).Title, Category: Definition(CheckPath).Category}
	emitProgress(emit, CheckPath, 0.1, "Inspecting PATH entries")

	dirs := pathDirs(penv.pathEnv)
	if len(dirs) == 0 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusFail,
			Message: "PATH is empty or unset, so no command can be resolved.",
			Hint:    "Add your toolchain bin directories to PATH and reopen the terminal.",
		})
		applyFindings(&res)
		res.Message = findingsMessage("PATH and environment", res.Issues)
		res.Duration = time.Since(started)
		return res
	}

	cwd, _ := os.Getwd()
	var unsafe, missing []string
	var missingLabels []string
	unique := map[string]int{}
	var dupOrder []string
	dupCounts := map[string]int{}
	existingCount := 0
	nonEmpty := 0

	for _, raw := range dirs {
		if raw == "" {
			unsafe = append(unsafe, "empty entry (= current directory)")
			continue
		}
		nonEmpty++
		if !filepath.IsAbs(raw) {
			unsafe = append(unsafe, fmt.Sprintf("%q (relative)", raw))
			continue
		}
		clean := filepath.Clean(raw)
		abs := clean
		if runtime.GOOS == "windows" {
			if parsed, err := filepath.Abs(clean); err == nil {
				abs = parsed
			}
		}
		if cwd != "" {
			if cwdResolved, err := filepath.EvalSymlinks(cwd); err == nil && samePath(abs, cwdResolved) {
				unsafe = append(unsafe, fmt.Sprintf("%s (current directory)", shortPath(penv.home, clean)))
			} else if samePath(abs, cwd) {
				unsafe = append(unsafe, fmt.Sprintf("%s (current directory)", shortPath(penv.home, clean)))
			}
		}
		key := pathKey(clean)
		if _, seen := unique[key]; seen {
			if _, counted := dupCounts[key]; !counted {
				dupOrder = append(dupOrder, clean)
			}
			dupCounts[key]++
			continue
		}
		unique[key] = 1
		if !isDir(clean) {
			missing = append(missing, clean)
			continue
		}
		existingCount++
	}

	unsafe = uniqueStrings(unsafe)
	if len(unsafe) > 0 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusFail,
			Message: "PATH contains unsafe entries: " + limitList(unsafe, 3) + ".",
			Hint:    "A relative or current-directory entry lets programs in any folder shadow real tools. Remove it from PATH.",
		})
	}

	emitProgress(emit, CheckPath, 0.4, "Resolving tool precedence")
	shadowed := map[string][]string{}
	var shadowNames []string
	for _, tool := range pathProbeTools {
		matches := lookPathAll(tool, penv)
		if len(matches) > 1 {
			shadowed[tool] = matches
			shadowNames = append(shadowNames, tool)
		}
	}
	if len(shadowNames) > 0 && len(shadowNames) <= 2 {
		for _, tool := range shadowNames {
			matches := shadowed[tool]
			res.Issues = append(res.Issues, Issue{
				Check: CheckPath, Severity: StatusWarn,
				Message: fmt.Sprintf("`%s` is shadowed: %s wins over %s.", tool,
					shortPath(penv.home, matches[0]), shortPath(penv.home, matches[1])),
				Hint: "Decide which install should own the command, then remove the other directory from PATH or reorder it.",
			})
		}
	} else if len(shadowNames) > 2 {
		var parts []string
		for _, tool := range shadowNames {
			matches := shadowed[tool]
			parts = append(parts, fmt.Sprintf("%s (%s over %s)", tool,
				shortPath(penv.home, matches[0]), shortPath(penv.home, matches[1])))
		}
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusWarn,
			Message: fmt.Sprintf("%s are shadowed in PATH: %s.", Plural(len(shadowNames), "command", "commands"), limitList(parts, 4)),
			Hint:    "Reorder PATH so the toolchain you expect comes first, and remove stale install directories.",
		})
	}

	if len(dupOrder) > 0 {
		var parts []string
		for _, p := range dupOrder {
			parts = append(parts, fmt.Sprintf("%s ×%d", shortPath(penv.home, p), dupCounts[pathKey(p)]+1))
		}
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusWarn,
			Message: fmt.Sprintf("PATH repeats %s: %s.", Plural(len(dupOrder), "directory", "directories"), limitList(parts, 3)),
			Hint:    "Duplicates make PATH longer and harder to reason about; keep one copy of each directory.",
		})
	}

	if len(missing) > 0 {
		// Group by directory name for a compact list.
		for _, p := range missing {
			missingLabels = append(missingLabels, shortPath(penv.home, p))
		}
		severity := StatusWarn
		if nonEmpty > 0 && len(missing)*2 >= nonEmpty {
			severity = StatusFail
		}
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: severity,
			Message: fmt.Sprintf("%s on PATH %s not exist: %s.",
				Plural(len(missing), "entry", "entries"), map[bool]string{true: "does", false: "do"}[len(missing) == 1], limitList(missingLabels, 4)),
			Hint: "Remove uninstalled tool directories from PATH; they slow lookup and hide typos.",
		})
	}

	if len(dirs) > 48 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusWarn,
			Message: fmt.Sprintf("PATH has %d entries, which is fragile and slow to resolve.", len(dirs)),
			Hint:    "Consolidate toolchains under one manager or trim entries you no longer use.",
		})
	}

	emitProgress(emit, CheckPath, 0.75, "Checking environment variables")
	missingVars := map[string]string{}
	var setVars []string
	for _, v := range pathVars {
		raw := strings.TrimSpace(os.Getenv(v.name))
		if raw == "" {
			continue
		}
		setVars = append(setVars, v.name)
		check := expandHome(penv.home, raw)
		if v.isList {
			parts := filepath.SplitList(check)
			if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
				continue
			}
			check = expandHome(penv.home, parts[0])
		}
		if strings.Contains(check, "%") || strings.Contains(check, "$") {
			continue
		}
		if !filepath.IsAbs(check) {
			if abs, err := filepath.Abs(check); err == nil {
				check = abs
			}
		}
		if !fileExists(check) {
			missingVars[v.name] = check
		}
	}
	if len(missingVars) > 0 {
		names := make([]string, 0, len(missingVars))
		for _, v := range pathVars {
			if p, ok := missingVars[v.name]; ok {
				names = append(names, fmt.Sprintf("%s → %s", v.name, shortPath(penv.home, p)))
			}
		}
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusWarn,
			Message: fmt.Sprintf("%s point to missing directories: %s.",
				Plural(len(names), "environment variable", "environment variables"), limitList(names, 3)),
			Hint: "Unset or update stale variables; they confuse editors, build tools and IDEs.",
		})
	}

	if ph := strings.TrimSpace(os.Getenv("PYTHONHOME")); ph != "" {
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusWarn,
			Message: fmt.Sprintf("PYTHONHOME is set (%s); it overrides Python's own path detection.", shortPath(penv.home, ph)),
			Hint:    "Unset PYTHONHOME unless you intentionally run an isolated Python; it commonly breaks virtualenvs and pip.",
		})
	}
	if ve, cp := strings.TrimSpace(os.Getenv("VIRTUAL_ENV")), strings.TrimSpace(os.Getenv("CONDA_PREFIX")); ve != "" && cp != "" && !samePath(ve, cp) {
		res.Issues = append(res.Issues, Issue{
			Check: CheckPath, Severity: StatusWarn,
			Message: "Both VIRTUAL_ENV and CONDA_PREFIX are set; Python tooling may pick the wrong environment.",
			Hint:    "Deactivate one of the environments so only one interpreter is advertised.",
		})
	}

	shadowSummary := "none"
	if len(shadowNames) > 0 {
		shadowSummary = limitList(shadowNames, 6)
	}
	envSummary := "clean"
	if len(setVars) > 0 {
		envSummary = fmt.Sprintf("%d set · %d stale", len(setVars), len(missingVars))
	}
	lengthChars := len(penv.pathEnv)
	res.Metrics = append(res.Metrics,
		Metric{Label: "PATH entries", Value: fmt.Sprintf("%d entries · %d existing · %d chars", len(dirs), existingCount, lengthChars)},
		Metric{Label: "Shadowed", Value: shadowSummary, Hint: "Earlier PATH entries win"},
		Metric{Label: "Env vars", Value: envSummary, Hint: limitList(setVars, 6)},
		Metric{Label: "Unsafe entries", Value: fmt.Sprintf("%d", len(unsafe))},
	)

	applyFindings(&res)
	if len(res.Issues) == 0 {
		res.Message = fmt.Sprintf("PATH is clean: %d entries, %d tools probed, no shadowed commands.", len(dirs), len(pathProbeTools))
	} else {
		res.Message = findingsMessage("PATH and environment", res.Issues)
	}
	res.Duration = time.Since(started)
	return res
}
