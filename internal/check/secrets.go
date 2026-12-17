package check

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

type secretRule struct {
	id         string
	label      string
	re         *regexp.Regexp
	valueGroup int
	generic    bool
	severity   Status
	hint       string
}

const secretIgnoreMarker = "devdoctor:ignore"

var secretRules = []secretRule{
	{
		id: "private-key", label: "Private key block", valueGroup: 0, severity: StatusFail,
		re:   regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |ENCRYPTED |PGP )?PRIVATE KEY-----`),
		hint: "If this key protects anything real, rotate it. Otherwise move it to a 0600 file under ~/.ssh or a secret manager. Add devdoctor:ignore on the line if it is a harmless fixture.",
	},
	{
		id: "github-token", label: "GitHub token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{30,})\b`),
		hint: "Revoke it at github.com/settings/tokens, then store the replacement in a secret manager or an environment variable outside the repo. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "github-pat", label: "GitHub fine-grained token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(github_pat_[A-Za-z0-9_]{22,})\b`),
		hint: "Revoke it at github.com/settings/tokens and switch to gh auth login or a secret manager. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "aws-access-key", label: "AWS access key ID", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b((?:AKIA|ASIA)[0-9A-Z]{16})\b`),
		hint: "Rotate the key in IAM and remove it from the file; prefer SSO or a credential process. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "aws-secret-key", label: "AWS secret access key", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`(?i)aws_secret_access_key\s*[=:]\s*["']?([A-Za-z0-9/+=]{40})`),
		hint: "Rotate the key in IAM and keep long-lived secrets out of dotfiles; prefer SSO or a credential process. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "anthropic-key", label: "Anthropic API key", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(sk-ant-[A-Za-z0-9_-]{20,})\b`),
		hint: "Revoke the key in the Anthropic console and load the new one from the OS keychain or an environment variable. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "openai-key", label: "OpenAI-style API key", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(sk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{20,})\b`),
		hint: "Revoke the key in the provider dashboard and load the new one from the OS keychain or an environment variable. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "stripe-key", label: "Stripe live key", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b([rs]k_live_[0-9A-Za-z]{16,})\b`),
		hint: "Roll the key in the Stripe dashboard; live keys should only live in a secret manager or server environment. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "slack-token", label: "Slack token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(xox[baprs]-[A-Za-z0-9-]{10,})\b`),
		hint: "Revoke the token in the Slack app settings and use an installed app or secret manager instead. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "google-api-key", label: "Google API key", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(AIza[0-9A-Za-z_-]{35})\b`),
		hint: "Restrict or rotate the key in Google Cloud Console; do not keep unrestricted API keys in dotfiles. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "gitlab-token", label: "GitLab token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(glpat-[A-Za-z0-9_-]{20,})\b`),
		hint: "Revoke the token in GitLab user settings and store the new one in a secret manager. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "npm-token", label: "npm access token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(npm_[A-Za-z0-9]{36})\b`),
		hint: "Revoke the token on npmjs.com and run `npm login` or use a granular automation token in CI secrets. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "pypi-token", label: "PyPI token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(pypi-[A-Za-z0-9_-]{30,})\b`),
		hint: "Revoke the token on pypi.org and keep the replacement in ~/.pypirc with mode 0600 or in CI secrets. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "hf-token", label: "Hugging Face token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(hf_[A-Za-z0-9]{30,})\b`),
		hint: "Revoke the token in Hugging Face settings and load the new one from the OS keychain or environment. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "digitalocean-token", label: "DigitalOcean token", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(dop_v1_[a-f0-9]{64})\b`),
		hint: "Revoke the token in the DigitalOcean control panel and store the new one in a secret manager. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "sendgrid-key", label: "SendGrid API key", valueGroup: 1, severity: StatusFail,
		re:   regexp.MustCompile(`\b(SG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43})\b`),
		hint: "Revoke the key in SendGrid and keep the replacement in a secret manager. Add devdoctor:ignore if this is a safe placeholder.",
	},
	{
		id: "generic-secret", label: "Possible secret assignment", valueGroup: 2, generic: true, severity: StatusWarn,
		re:   regexp.MustCompile(`(?i)\b([A-Za-z0-9_.-]*(?:api[_-]?key|secret|token|passw(?:or)?d|access[_-]?key|client[_-]?secret|auth[_-]?token)[A-Za-z0-9_.-]*)\s*[:=]\s*["']?([^\s"'#]{20,})`),
		hint: "If this is a real credential, remove it from the file, load it from the OS keychain or an environment variable, and rotate it if the file is synced or committed. Add devdoctor:ignore on the line if it is a safe placeholder.",
	},
}

var homeSecretSubpaths = []string{
	".aws/credentials", ".aws/config", ".docker/config.json", ".kube/config",
	".netrc", ".npmrc", ".pypirc", ".pgpass", ".my.cnf", ".git-credentials",
	".gem/credentials", ".config/fish/config.fish", ".config/gh/hosts.yml",
	".config/hub", ".config/pip/pip.conf", ".azure/accessTokens.json",
	".boto", ".s3cfg", ".yarnrc.yml",
}

var projectSkipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, ".venv": true, "venv": true,
	"env": true, "target": true, "dist": true, "build": true, "out": true,
	".next": true, ".nuxt": true, ".cache": true, "coverage": true, "__pycache__": true,
	".idea": true, ".tox": true, ".terraform": true, "Pods": true, ".gradle": true,
	"bin": true, "obj": true,
}

func isExampleEnvName(low string) bool {
	if !strings.HasPrefix(low, ".env") {
		return false
	}
	for _, suffix := range []string{".example", ".sample", ".template", ".dist", ".defaults", ".schema"} {
		if strings.HasSuffix(low, suffix) {
			return true
		}
	}
	return false
}

func isProjectSecretCandidate(low string) bool {
	switch {
	case strings.HasPrefix(low, ".env") && !isExampleEnvName(low):
		return true
	case low == ".npmrc", low == ".netrc", low == ".pypirc", low == ".pgpass", low == "credentials.json":
		return true
	case strings.HasPrefix(low, "service-account") && strings.HasSuffix(low, ".json"):
		return true
	case strings.HasSuffix(low, ".pem"), strings.HasSuffix(low, ".key"), strings.HasSuffix(low, ".ppk"):
		return true
	}
	return false
}

// collectSecretFiles returns candidate files in a deterministic order.
func collectSecretFiles(opts Options, penv probeEnv) (files []string, roots []string, capped bool) {
	limit := opts.MaxSecretFiles
	if limit <= 0 {
		limit = 250
	}
	seen := map[string]bool{}
	add := func(path string) bool {
		if len(files) >= limit {
			capped = true
			return false
		}
		if !isRegularFile(path) {
			return true
		}
		if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
			return true
		}
		key := pathKey(path)
		if seen[key] {
			return true
		}
		seen[key] = true
		files = append(files, path)
		return true
	}

	if penv.home != "" {
		if entries, err := os.ReadDir(penv.home); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				low := strings.ToLower(name)
				if isExampleEnvName(low) {
					continue
				}
				ext := strings.ToLower(filepath.Ext(name))
				if strings.HasPrefix(name, ".") || strings.HasPrefix(low, ".env") || ext == ".pem" || ext == ".key" || ext == ".ppk" {
					if !add(filepath.Join(penv.home, name)) {
						return files, roots, capped
					}
				}
			}
		}
		for _, rel := range homeSecretSubpaths {
			if !add(filepath.Join(penv.home, filepath.FromSlash(rel))) {
				return files, roots, capped
			}
		}
	}

	roots = resolveProjectRoots(opts, penv.home)
	for _, root := range roots {
		if capped {
			break
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if len(files) >= limit {
				capped = true
				return fs.SkipAll
			}
			if d.IsDir() {
				if path == root {
					return nil
				}
				name := d.Name()
				if projectSkipDirs[name] || strings.HasPrefix(name, ".") && name != ".github" && name != ".devcontainer" && name != ".config" {
					return filepath.SkipDir
				}
				if rel, relErr := filepath.Rel(root, path); relErr == nil {
					if strings.Count(rel, string(os.PathSeparator)) >= 3 {
						return filepath.SkipDir
					}
				}
				return nil
			}
			low := strings.ToLower(d.Name())
			if isProjectSecretCandidate(low) {
				if !add(path) {
					return fs.SkipAll
				}
			}
			return nil
		})
	}
	return files, roots, capped
}

func isPlaceholderSecret(v string) bool {
	low := strings.ToLower(v)
	if len(low) < 8 {
		return true
	}
	for _, marker := range []string{
		"example", "placeholder", "changeme", "change-me", "change_me", "your_", "your-",
		"yourkey", "dummy", "fake", "sample", "notreal", "not-real", "redacted",
		"insert", "replace", "todo", "xxxx", "000000", "111111", "testkey", "test_key",
		"test-key", "testtoken", "test_token", "test-token",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	unique := map[rune]bool{}
	for _, r := range low {
		unique[r] = true
	}
	return len(unique) < 4
}

// maskSecret returns a short preview that never reveals the secret.
func maskSecret(v string) string {
	r := []rune(strings.TrimSpace(v))
	if len(r) <= 4 {
		return strings.Repeat("•", len(r))
	}
	prefixLen := 4
	if len(r) < 12 {
		prefixLen = 2
	}
	return string(r[:prefixLen]) + "••••" + string(r[len(r)-2:])
}

// looksRandomSecret filters obvious paths and URLs out of generic assignments.
func looksRandomSecret(v string) bool {
	if !(len(v) >= 20) {
		return false
	}
	if strings.Contains(v, "://") {
		scheme := strings.SplitN(v, "://", 2)[1]
		authority := scheme
		if i := strings.IndexAny(authority, "/?#"); i >= 0 {
			authority = authority[:i]
		}
		at := strings.LastIndex(authority, "@")
		if at <= 0 {
			return false
		}
		userinfo := authority[:at]
		return strings.Contains(userinfo, ":") && len(userinfo) >= 8
	}
	if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~/") || strings.HasPrefix(v, `.\`) || strings.HasPrefix(v, "./") {
		return false
	}
	if len(v) >= 3 && v[1] == ':' && (v[2] == '\\' || v[2] == '/') {
		return false
	}
	if strings.HasSuffix(v, "/") || strings.HasSuffix(v, `\`) {
		return false
	}
	var upper, lower, digit bool
	for _, r := range v {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	return digit && (upper || lower)
}

func trimGenericValue(v string) string {
	return strings.TrimRight(v, ".,;:)]}")
}

func shortName(name string) string {
	name = strings.TrimSpace(name)
	r := []rune(name)
	if len(r) > 36 {
		return string(r[:35]) + "…"
	}
	return name
}

// scanContent scans a single file's text and returns masked findings.
func scanContent(home, path string, content []byte, perm os.FileMode, isPOSIX bool) []Issue {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil
	}
	display := shortPath(home, path)
	lines := strings.Split(string(content), "\n")
	var out []Issue
	seen := map[string]bool{}
	lineFindings := 0

	for i, line := range lines {
		if strings.Contains(line, secretIgnoreMarker) {
			continue
		}
		lineKnown := map[string]bool{}
		for _, rule := range secretRules {
			matches := rule.re.FindAllStringSubmatch(line, 6)
			if len(matches) == 0 {
				continue
			}
			for _, m := range matches {
				if rule.valueGroup >= len(m) {
					continue
				}
				value := m[rule.valueGroup]
				name := ""
				if rule.generic {
					if len(m) > 1 {
						name = m[1]
					}
					value = trimGenericValue(value)
					if lineKnown[value] {
						continue
					}
					for known := range lineKnown {
						if known != "" && strings.Contains(known, value) {
							value = ""
							break
						}
					}
					if value == "" || isPlaceholderSecret(value) || !looksRandomSecret(value) {
						continue
					}
				} else {
					if rule.id != "private-key" && isPlaceholderSecret(value) {
						continue
					}
				}
				sum := sha256.Sum256([]byte(rule.id + "|" + value))
				key := string(sum[:])
				if seen[key] {
					continue
				}
				seen[key] = true

				var msg string
				if rule.id == "private-key" {
					msg = fmt.Sprintf("Private key material found in %s:%d.", display, i+1)
				} else if rule.generic {
					msg = fmt.Sprintf("Possible secret in `%s` at %s:%d (%s).", shortName(name), display, i+1, maskSecret(value))
				} else {
					msg = fmt.Sprintf("%s found in %s:%d (%s).", rule.label, display, i+1, maskSecret(value))
				}
				out = append(out, Issue{
					Check: CheckSecrets, Severity: rule.severity, Message: msg,
					Hint: rule.hint, Path: display, Rule: rule.id, Line: i + 1,
				})
				lineFindings++
				lineKnown[value] = true
				if rule.id == "private-key" {
					break
				}
				if lineFindings >= 12 {
					break
				}
			}
			if lineFindings >= 12 {
				break
			}
		}
		if lineFindings >= 12 {
			break
		}
	}

	if len(out) > 0 && isPOSIX && perm != 0 && perm.Perm()&0o077 != 0 {
		out = append(out, Issue{
			Check: CheckSecrets, Severity: StatusWarn,
			Message: fmt.Sprintf("Secrets file %s is readable by other users (mode %04o).", display, perm.Perm()),
			Hint:    "Restrict it to your account so other local users cannot read the credential.",
			Fix:     "chmod 600 " + display,
			Path:    display,
		})
	}
	return out
}

func runSecrets(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckSecrets, Title: Definition(CheckSecrets).Title, Category: Definition(CheckSecrets).Category}
	emitProgress(emit, CheckSecrets, 0.1, "Collecting dotfiles and env files")

	files, roots, capped := collectSecretFiles(opts, penv)
	isPOSIX := runtime.GOOS != "windows"
	var all []Issue
	scanned := 0
	lastEmit := time.Now()
	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		scanned++
		all = append(all, scanContent(penv.home, path, data, info.Mode(), isPOSIX)...)
		if time.Since(lastEmit) > 120*time.Millisecond && len(files) > 0 {
			lastEmit = time.Now()
			emitProgress(emit, CheckSecrets, 0.1+0.8*float64(scanned)/float64(len(files)), "Scanning "+shortPath(penv.home, path))
		}
	}

	total := len(all)
	// Most severe first, then by file and line for stable output.
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Severity.Severity() != all[j].Severity.Severity() {
			return all[i].Severity.Severity() < all[j].Severity.Severity()
		}
		if all[i].Path != all[j].Path {
			return all[i].Path < all[j].Path
		}
		return all[i].Line < all[j].Line
	})

	tmp := res
	tmp.Issues = all
	applyFindings(&tmp)
	res.Status, res.Score = tmp.Status, tmp.Score

	const maxIssues = 30
	if len(all) > maxIssues {
		res.Issues = all[:maxIssues]
	} else {
		res.Issues = all
	}

	fails, warns := countSeverity(all)
	rootLabels := make([]string, 0, len(roots))
	for _, r := range roots {
		rootLabels = append(rootLabels, shortPath(penv.home, r))
	}
	rootValue := "none"
	if len(rootLabels) > 0 {
		rootValue = limitList(rootLabels, 3)
	}
	scanHint := "Dotfiles in home"
	if len(roots) > 0 {
		scanHint = "Dotfiles in home and secret-looking project files"
	}
	if capped {
		scanHint += " (limit reached for this profile)"
	}
	findingValue := "none"
	if total > 0 {
		findingValue = fmt.Sprintf("%d (%d failing, %d warning)", total, fails, warns)
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Files scanned", Value: fmt.Sprintf("%d", scanned), Hint: scanHint},
		Metric{Label: "Findings", Value: findingValue},
		Metric{Label: "Project roots", Value: rootValue},
		Metric{Label: "Excluded", Value: "~/.ssh, binaries", Hint: "SSH keys are audited by the SSH check"},
	)

	if total == 0 {
		res.Message = fmt.Sprintf("No exposed secrets found in %d files.", scanned)
	} else {
		fileCount := map[string]bool{}
		for _, is := range all {
			fileCount[is.Path] = true
		}
		res.Message = fmt.Sprintf("%s found in %s — rotate them and move them to a secret manager.",
			Plural(total, "exposed secret", "exposed secrets"), Plural(len(fileCount), "file", "files"))
	}
	res.Duration = time.Since(started)
	return res
}
