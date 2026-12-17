package check

import (
	"context"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

type toolSpec struct {
	name      string
	label     string
	alts      []string
	args      []string
	essential bool
	parse     func(string) string
	eolMin    []int
}

func reFirst(re *regexp.Regexp, out string) string {
	m := re.FindStringSubmatch(out)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

var (
	reGitVer       = regexp.MustCompile(`git version (\d+\.\d+(?:\.\d+)?)`)
	reGoVer        = regexp.MustCompile(`go version go(\d+\.\d+(?:\.\d+)?)`)
	reNodeVer      = regexp.MustCompile(`v?(\d+\.\d+\.\d+)`)
	reSemver       = regexp.MustCompile(`(\d+\.\d+\.\d+)`)
	reMinor        = regexp.MustCompile(`(\d+\.\d+)`)
	rePythonVer    = regexp.MustCompile(`(?i)python (\d+\.\d+(?:\.\d+)?)`)
	rePipVer       = regexp.MustCompile(`(?m)^pip (\S+) from`)
	rePipPython    = regexp.MustCompile(`\(python (\d+\.\d+)`)
	reRustcVer     = regexp.MustCompile(`rustc (\d+\.\d+\.\d+)`)
	reCargoVer     = regexp.MustCompile(`cargo (\d+\.\d+\.\d+)`)
	reJavaVer      = regexp.MustCompile(`version "([^"]+)"`)
	reKubectlVer   = regexp.MustCompile(`v(\d+\.\d+\.\d+)`)
	reGhVer        = regexp.MustCompile(`gh version (\d+\.\d+\.\d+)`)
	rePhpVer       = regexp.MustCompile(`PHP (\d+\.\d+\.\d+)`)
	reRubyVer      = regexp.MustCompile(`ruby (\d+\.\d+\.\d+)`)
	reTerraformVer = regexp.MustCompile(`Terraform v(\d+\.\d+\.\d+)`)
	reCodeVer      = regexp.MustCompile(`(\d+\.\d+\.\d+)`)
	reMakeVer      = regexp.MustCompile(`GNU Make (\d+\.\d+)`)
	reClangVer     = regexp.MustCompile(`version (\d+\.\d+\.\d+)`)
)

var toolSpecs = []toolSpec{
	{name: "git", label: "Git", args: []string{"--version"}, essential: true, parse: func(o string) string { return reFirst(reGitVer, o) }},
	{name: "go", label: "Go", args: []string{"version"}, essential: true, parse: func(o string) string { return reFirst(reGoVer, o) }, eolMin: []int{1, 23}},
	{name: "node", label: "Node.js", args: []string{"--version"}, essential: true, parse: func(o string) string { return reFirst(reNodeVer, o) }, eolMin: []int{20}},
	{name: "npm", label: "npm", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }},
	{name: "pnpm", label: "pnpm", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }},
	{name: "yarn", label: "Yarn", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }},
	{name: "bun", label: "Bun", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }},
	{name: "deno", label: "Deno", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }},
	{name: "python", label: "Python", alts: []string{"python3"}, args: []string{"--version"}, essential: true, parse: func(o string) string { return reFirst(rePythonVer, o) }, eolMin: []int{3, 10}},
	{name: "pip", label: "pip", args: []string{"--version"}, essential: true, parse: func(o string) string { return reFirst(rePipVer, o) }},
	{name: "rustc", label: "Rust", args: []string{"--version"}, parse: func(o string) string { return reFirst(reRustcVer, o) }},
	{name: "cargo", label: "Cargo", args: []string{"--version"}, parse: func(o string) string { return reFirst(reCargoVer, o) }},
	{name: "java", label: "Java", args: []string{"-version"}, parse: func(o string) string { return reFirst(reJavaVer, o) }, eolMin: []int{17}},
	{name: "dotnet", label: ".NET SDK", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }, eolMin: []int{8}},
	{name: "docker", label: "Docker", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }},
	{name: "kubectl", label: "kubectl", args: []string{"version", "--client"}, parse: func(o string) string { return reFirst(reKubectlVer, o) }},
	{name: "gh", label: "GitHub CLI", args: []string{"--version"}, parse: func(o string) string { return reFirst(reGhVer, o) }},
	{name: "php", label: "PHP", args: []string{"--version"}, parse: func(o string) string { return reFirst(rePhpVer, o) }, eolMin: []int{8, 2}},
	{name: "ruby", label: "Ruby", args: []string{"--version"}, parse: func(o string) string { return reFirst(reRubyVer, o) }, eolMin: []int{3, 1}},
	{name: "terraform", label: "Terraform", args: []string{"version"}, parse: func(o string) string { return reFirst(reTerraformVer, o) }},
	{name: "code", label: "VS Code CLI", args: []string{"--version"}, parse: func(o string) string { return reFirst(reCodeVer, o) }},
	{name: "make", label: "GNU Make", args: []string{"--version"}, parse: func(o string) string { return reFirst(reMakeVer, o) }},
	{name: "gcc", label: "GCC", args: []string{"--version"}, parse: func(o string) string { return reFirst(reSemver, o) }},
	{name: "clang", label: "Clang", args: []string{"--version"}, parse: func(o string) string { return reFirst(reClangVer, o) }},
}

type toolOutcome struct {
	spec         toolSpec
	resolvedName string
	path         string
	version      string
	raw          string
	found        bool
	ok           bool
	errMsg       string
}

func parseNums(v string) []int {
	v = strings.TrimSpace(v)
	parts := strings.Split(v, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n := 0
		for _, r := range p {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		nums = append(nums, n)
	}
	return nums
}

// versionBelow reports whether ver is older than the min baseline.
func versionBelow(ver string, min []int) bool {
	nums := parseNums(ver)
	if len(nums) == 0 {
		return false
	}
	for i := 0; i < len(min); i++ {
		cur := 0
		if i < len(nums) {
			cur = nums[i]
		}
		if cur < min[i] {
			return true
		}
		if cur > min[i] {
			return false
		}
	}
	return false
}

func normalizeJavaVersion(v string) string {
	if strings.HasPrefix(v, "1.") {
		return v[2:]
	}
	return v
}

func minLabel(min []int) string {
	parts := make([]string, len(min))
	for i, n := range min {
		parts[i] = fmt.Sprint(n)
	}
	return strings.Join(parts, ".")
}

func parsePipPython(raw string) string {
	return reFirst(rePipPython, raw)
}

func stubHint() string {
	if runtime.GOOS == "windows" {
		return "Disable the alias in Settings → Apps → Advanced app settings → App execution aliases, or install the real tool so the command resolves to it."
	}
	return "Install the real tool so the command resolves to it."
}

func runToolchains(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckToolchains, Title: Definition(CheckToolchains).Title, Category: Definition(CheckToolchains).Category}
	emitProgress(emit, CheckToolchains, 0.1, "Locating toolchains on PATH")

	outcomes := make([]toolOutcome, len(toolSpecs))
	stubAliases := map[string]string{}

	for i, spec := range toolSpecs {
		o := toolOutcome{spec: spec}
		names := append([]string{spec.name}, spec.alts...)
		for _, n := range names {
			matches := lookPathAll(n, penv)
			if len(matches) == 0 {
				continue
			}
			if isStoreAlias(matches[0]) {
				if _, exists := stubAliases[n]; !exists {
					stubAliases[n] = matches[0]
				}
				continue
			}
			o.resolvedName = n
			o.path = matches[0]
			o.found = true
			break
		}
		if !o.found {
			for _, n := range names {
				if _, isStub := stubAliases[n]; isStub {
					o.resolvedName = n
				}
			}
		}
		outcomes[i] = o
	}

	emitProgress(emit, CheckToolchains, 0.35, "Probing versions")
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range outcomes {
		if !outcomes[i].found {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			o := &outcomes[i]
			r := runCmd(ctx, opts.Timeout, "", nil, o.path, o.spec.args...)
			o.raw = r.out
			if r.timedOut {
				o.errMsg = fmt.Sprintf("timed out after %s", opts.Timeout)
				return
			}
			if r.err != nil {
				o.errMsg = firstLine(r.out)
				if o.errMsg == "" {
					o.errMsg = r.err.Error()
				}
				return
			}
			v := o.spec.parse(r.out)
			if v == "" {
				o.errMsg = "unexpected output: " + firstLine(r.out)
				return
			}
			o.version = v
			o.ok = true
		}(i)
	}
	wg.Wait()
	emitProgress(emit, CheckToolchains, 0.8, "Comparing versions")

	byName := map[string]*toolOutcome{}
	for i := range outcomes {
		byName[outcomes[i].spec.name] = &outcomes[i]
	}

	// Store alias stubs, even when an alternative command works.
	for _, spec := range toolSpecs {
		names := append([]string{spec.name}, spec.alts...)
		for _, n := range names {
			stubPath, isStub := stubAliases[n]
			if !isStub {
				continue
			}
			o := byName[spec.name]
			hasWorking := o != nil && o.ok
			severity := StatusWarn
			if !hasWorking && spec.essential {
				severity = StatusFail
			}
			msg := fmt.Sprintf("`%s` resolves to a Microsoft Store alias stub (%s), not a real %s install.", n, shortPath(penv.home, stubPath), spec.label)
			if hasWorking && n != o.resolvedName {
				msg = fmt.Sprintf("`%s` resolves to a Microsoft Store alias stub (%s); commands that call `%s` directly will fail, although `%s` works.", n, shortPath(penv.home, stubPath), n, o.resolvedName)
			}
			res.Issues = append(res.Issues, Issue{
				Check: CheckToolchains, Severity: severity,
				Message: msg, Hint: stubHint(),
			})
		}
	}

	var foundMetrics []Metric
	var notFound []string
	okCount := 0
	for i := range outcomes {
		o := &outcomes[i]
		name := o.spec.name
		if o.found && !o.ok {
			if strings.Contains(o.errMsg, "Python was not found") || strings.Contains(o.errMsg, "Microsoft Store") {
				severity := StatusWarn
				if o.spec.essential {
					severity = StatusFail
				}
				res.Issues = append(res.Issues, Issue{
					Check: CheckToolchains, Severity: severity,
					Message: fmt.Sprintf("`%s` is a Microsoft Store alias stub rather than a real %s install.", o.resolvedName, o.spec.label),
					Hint:    stubHint(),
				})
				continue
			}
			severity := StatusWarn
			if o.spec.essential {
				severity = StatusFail
			}
			detail := o.errMsg
			if detail == "" {
				detail = "unknown error"
			}
			res.Issues = append(res.Issues, Issue{
				Check: CheckToolchains, Severity: severity,
				Message: fmt.Sprintf("`%s` is on PATH at %s but `%s` failed: %s.", o.resolvedName,
					shortPath(penv.home, o.path), strings.Join(o.spec.args, " "), detail),
				Hint: fmt.Sprintf("Remove the broken shim or reinstall %s.", o.spec.label),
			})
			continue
		}
		if !o.ok {
			if _, isStub := stubAliases[o.resolvedName]; !isStub {
				notFound = append(notFound, name)
			}
			continue
		}
		okCount++
		label := name
		if o.resolvedName != "" && o.resolvedName != name {
			label = fmt.Sprintf("%s (%s)", name, o.resolvedName)
		}
		foundMetrics = append(foundMetrics, Metric{
			Label: label, Value: o.version, Hint: shortPath(penv.home, o.path),
		})

		ver := o.version
		if name == "java" {
			ver = normalizeJavaVersion(ver)
		}
		if len(o.spec.eolMin) > 0 && versionBelow(ver, o.spec.eolMin) {
			res.Issues = append(res.Issues, Issue{
				Check: CheckToolchains, Severity: StatusWarn,
				Message: fmt.Sprintf("`%s` %s is older than the supported baseline (%s+).", o.spec.label, o.version, minLabel(o.spec.eolMin)),
				Hint:    "Upgrade to a maintained release; old runtimes miss security fixes and break modern tooling.",
			})
		}
	}

	if python, pip := byName["python"], byName["pip"]; python != nil && pip != nil && python.ok && pip.ok {
		pipPy := parsePipPython(pip.raw)
		pyParts := parseNums(python.version)
		pyMinor := ""
		if len(pyParts) >= 2 {
			pyMinor = fmt.Sprintf("%d.%d", pyParts[0], pyParts[1])
		}
		if pipPy != "" && pyMinor != "" && pipPy != pyMinor {
			res.Issues = append(res.Issues, Issue{
				Check: CheckToolchains, Severity: StatusFail,
				Message: fmt.Sprintf("`pip` belongs to Python %s (%s) but `python` is %s (%s).", pipPy,
					shortPath(penv.home, pip.path), python.version, shortPath(penv.home, python.path)),
				Hint: "Packages installed with pip will land in a different interpreter than the one python runs. Reinstall pip for the active Python or fix the order of PATH.",
			})
		}
	}

	companion := func(runtimeName, managerName string) {
		rt, mgr := byName[runtimeName], byName[managerName]
		_, mgrStub := stubAliases[managerName]
		if rt != nil && rt.ok && (mgr == nil || !mgr.ok) && !mgrStub {
			res.Issues = append(res.Issues, Issue{
				Check: CheckToolchains, Severity: StatusWarn,
				Message: fmt.Sprintf("`%s` is installed but `%s` was not found on PATH.", runtimeName, managerName),
				Hint:    "Reinstall the runtime with its package manager so both commands are available.",
			})
		}
	}
	companion("python", "pip")
	companion("node", "npm")
	companion("rustc", "cargo")

	if okCount == 0 && len(res.Issues) == 0 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckToolchains, Severity: StatusFail,
			Message: "No common development toolchains were found on PATH.",
			Hint:    "Install the runtimes you use and make sure their bin directories are on PATH.",
		})
	}

	var detected []string
	for i := range outcomes {
		if outcomes[i].ok {
			detected = append(detected, outcomes[i].spec.name)
		}
	}
	res.Metrics = append(res.Metrics, Metric{
		Label: "Detected", Value: fmt.Sprintf("%d of %d probed", okCount, len(toolSpecs)), Hint: limitList(detected, 8),
	})
	res.Metrics = append(res.Metrics, foundMetrics...)
	if len(notFound) > 0 {
		res.Metrics = append(res.Metrics, Metric{Label: "Not on PATH", Value: limitList(notFound, 8), Hint: "Fine unless you expect them"})
	}

	applyFindings(&res)
	if len(res.Issues) == 0 {
		res.Message = fmt.Sprintf("%d toolchains resolved and answered version probes.", okCount)
	} else {
		res.Message = findingsMessage("Toolchains", res.Issues)
	}
	res.Duration = time.Since(started)
	return res
}
