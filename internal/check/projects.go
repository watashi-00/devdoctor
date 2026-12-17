package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// resolveProjectRoots expands the roots given with --roots to existing absolute
// directories, removing duplicates and nested duplicates. It never guesses
// folders on its own: with no --roots the result is empty, so nothing outside
// the paths the user explicitly named gets scanned.
func resolveProjectRoots(opts Options, home string) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		abs := expandHome(home, p)
		if !filepath.IsAbs(abs) {
			if resolved, err := filepath.Abs(abs); err == nil {
				abs = resolved
			}
		}
		abs = filepath.Clean(abs)
		if !isDir(abs) {
			return
		}
		key := pathKey(abs)
		if seen[key] {
			return
		}
		for _, existing := range roots {
			if isWithin(abs, existing) {
				return
			}
		}
		seen[key] = true
		roots = append(roots, abs)
	}

	for _, r := range opts.Roots {
		add(r)
	}
	return roots
}

func isWithin(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func isGitRepo(dir string) bool {
	gitPath := filepath.Join(dir, ".git")
	if isDir(gitPath) {
		return true
	}
	return isRegularFile(gitPath)
}

func skipProjectDir(name string) bool {
	if projectSkipDirs[name] {
		return true
	}
	return strings.HasPrefix(name, ".")
}

// discoverRepos finds Git repositories up to two levels below each root.
func discoverRepos(roots []string, limit int) (repos []string, capped bool) {
	if limit <= 0 {
		limit = 40
	}
	seen := map[string]bool{}
	add := func(path string) bool {
		if len(repos) >= limit {
			capped = true
			return false
		}
		key := pathKey(path)
		if seen[key] {
			return true
		}
		seen[key] = true
		repos = append(repos, path)
		return true
	}

	scanned := 0
	const maxEntries = 4000
	for _, root := range roots {
		if capped {
			break
		}
		if isGitRepo(root) {
			if !add(root) {
				break
			}
			continue
		}
		level1, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e1 := range level1 {
			if capped || scanned >= maxEntries {
				capped = capped || scanned >= maxEntries
				break
			}
			if !e1.IsDir() || skipProjectDir(e1.Name()) {
				continue
			}
			scanned++
			child := filepath.Join(root, e1.Name())
			if isGitRepo(child) {
				if !add(child) {
					break
				}
				continue
			}
			level2, err := os.ReadDir(child)
			if err != nil {
				continue
			}
			for _, e2 := range level2 {
				if capped || scanned >= maxEntries {
					capped = capped || scanned >= maxEntries
					break
				}
				if !e2.IsDir() || skipProjectDir(e2.Name()) {
					continue
				}
				scanned++
				grandchild := filepath.Join(child, e2.Name())
				if isGitRepo(grandchild) {
					if !add(grandchild) {
						break
					}
				}
			}
		}
	}
	return repos, capped
}

type repoHygiene struct {
	path       string
	name       string
	dirtyFiles int
	secrets    []string
	error      string
}

var trackedSecretFiles = []string{
	".env", ".env.local", ".env.production", ".npmrc", ".netrc",
	".pypirc", ".pgpass", "credentials.json",
}

func inspectRepo(ctx context.Context, opts Options, penv probeEnv, gitPath, repo string) repoHygiene {
	h := repoHygiene{path: repo, name: filepath.Base(repo)}
	env := envForHome(penv.home)

	statusRes := runCmd(ctx, opts.Timeout, repo, env, gitPath, "status", "--porcelain=v1", "--untracked-files=normal")
	if statusRes.err != nil {
		h.error = firstNonEmpty(firstLine(statusRes.out), errText(statusRes))
		return h
	}
	for _, line := range strings.Split(statusRes.out, "\n") {
		if strings.TrimSpace(line) != "" {
			h.dirtyFiles++
		}
	}

	args := append([]string{"ls-files", "--"}, trackedSecretFiles...)
	lsRes := runCmd(ctx, opts.Timeout, repo, env, gitPath, args...)
	if lsRes.err == nil {
		for _, line := range strings.Split(lsRes.out, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				h.secrets = append(h.secrets, line)
			}
		}
	}
	return h
}

func runProjects(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckProjects, Title: Definition(CheckProjects).Title, Category: Definition(CheckProjects).Category}
	emitProgress(emit, CheckProjects, 0.1, "Locating project folders")

	roots := resolveProjectRoots(opts, penv.home)
	rootLabels := make([]string, 0, len(roots))
	for _, r := range roots {
		rootLabels = append(rootLabels, shortPath(penv.home, r))
	}
	if len(roots) == 0 {
		res.Status = StatusSkip
		res.Message = "No project roots given — pass --roots <dir> to scan repositories."
		res.Metrics = append(res.Metrics,
			Metric{Label: "Project roots", Value: "none (use --roots)"},
			Metric{Label: "Repositories", Value: "not scanned"},
		)
		res.Duration = time.Since(started)
		return res
	}

	gitPath := lookFirst("git", penv)
	if gitPath == "" {
		res.Status = StatusSkip
		res.Message = "git is not installed, so repository hygiene could not be inspected."
		res.Metrics = append(res.Metrics,
			Metric{Label: "Project roots", Value: limitList(rootLabels, 3)},
			Metric{Label: "Repositories", Value: "not inspected"},
		)
		res.Duration = time.Since(started)
		return res
	}

	repos, capped := discoverRepos(roots, opts.MaxProjects)
	if len(repos) == 0 {
		res.Status = StatusSkip
		res.Message = "No Git repositories found under the project folders — nothing to inspect."
		res.Metrics = append(res.Metrics,
			Metric{Label: "Project roots", Value: limitList(rootLabels, 3)},
			Metric{Label: "Repositories", Value: "none"},
		)
		res.Duration = time.Since(started)
		return res
	}

	emitProgress(emit, CheckProjects, 0.3, fmt.Sprintf("Inspecting %s", Plural(len(repos), "repository", "repositories")))
	var dirty, withSecrets []repoHygiene
	errors := 0
	for i, repo := range repos {
		if ctx.Err() != nil {
			break
		}
		emitProgress(emit, CheckProjects, 0.3+0.6*float64(i)/float64(len(repos)), "Inspecting "+shortPath(penv.home, repo))
		h := inspectRepo(ctx, opts, penv, gitPath, repo)
		if h.error != "" {
			errors++
			continue
		}
		if h.dirtyFiles > 0 {
			dirty = append(dirty, h)
		}
		if len(h.secrets) > 0 {
			withSecrets = append(withSecrets, h)
		}
	}

	for _, h := range withSecrets {
		res.Issues = append(res.Issues, Issue{
			Check: CheckProjects, Severity: StatusWarn,
			Message: fmt.Sprintf("Repository %s tracks %s, which usually holds credentials.", h.name, limitList(h.secrets, 3)),
			Hint:    "Untrack the file, add it to .gitignore, and rotate anything that was committed. Keep an example file for onboarding.",
		})
		if len(res.Issues) >= 3 {
			break
		}
	}

	if len(dirty) > 0 {
		var parts []string
		for _, h := range dirty {
			parts = append(parts, fmt.Sprintf("%s (%d changed)", h.name, h.dirtyFiles))
		}
		res.Issues = append(res.Issues, Issue{
			Check: CheckProjects, Severity: StatusWarn,
			Message: fmt.Sprintf("%s with uncommitted or untracked files: %s.", Plural(len(dirty), "repository", "repositories"), limitList(parts, 4)),
			Hint:    "Commit, stash or discard work in progress so future changes are easy to isolate and review.",
		})
	}

	if capped {
		res.Issues = append(res.Issues, Issue{
			Check: CheckProjects, Severity: StatusWarn,
			Message: fmt.Sprintf("Only the first %d repositories were inspected; more were found.", len(repos)),
			Hint:    "Raise --max-projects or pass --roots to focus the scan on the folders you care about.",
		})
	}

	dirtyCount := len(dirty)
	secretCount := 0
	for _, h := range withSecrets {
		secretCount += len(h.secrets)
	}
	repoLabel := fmt.Sprintf("%d", len(repos))
	if capped {
		repoLabel += "+"
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Repositories", Value: repoLabel, Hint: limitList(repoNames(repos), 4)},
		Metric{Label: "Project roots", Value: limitList(rootLabels, 3)},
		Metric{Label: "Uncommitted", Value: fmt.Sprintf("%d", dirtyCount)},
		Metric{Label: "Tracked secret files", Value: fmt.Sprintf("%d", secretCount)},
	)
	if errors > 0 {
		res.Metrics = append(res.Metrics, Metric{Label: "Unreadable", Value: fmt.Sprintf("%d", errors), Hint: "git status failed for these repositories"})
	}

	if len(res.Issues) == 0 {
		res.Status = StatusPass
		res.Score = 100
		res.Message = fmt.Sprintf("%s look clean: no uncommitted work or tracked credential files.", Plural(len(repos), "repository", "repositories"))
	} else {
		res.Status = StatusWarn
		score := 100.0 - 10*float64(len(res.Issues))
		res.Score = round1(clampScore(score))
		res.Message = findingsMessage("Projects", res.Issues)
	}
	res.Duration = time.Since(started)
	return res
}

func repoNames(repos []string) []string {
	names := make([]string, 0, len(repos))
	for _, r := range repos {
		names = append(names, filepath.Base(r))
	}
	return names
}
