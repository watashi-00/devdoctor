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

func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

// envForHome returns an environment pinned to home when tests use a temporary
// home, or nil to inherit the real environment.
func envForHome(home string) []string {
	realHome, _ := os.UserHomeDir()
	if home == "" || filepath.Clean(home) == filepath.Clean(realHome) {
		return nil
	}
	env := os.Environ()
	env = setEnv(env, "HOME", home)
	if runtime.GOOS == "windows" {
		env = setEnv(env, "USERPROFILE", home)
	}
	env = setEnv(env, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	return env
}

func xdgConfigDir(home string) string {
	if v := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); v != "" && filepath.Clean(home) == realHomeClean() {
		return v
	}
	return filepath.Join(home, ".config")
}

func realHomeClean() string {
	h, _ := os.UserHomeDir()
	return filepath.Clean(h)
}

func looksLikeEmail(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t") {
		return false
	}
	at := strings.LastIndex(s, "@")
	if at <= 0 || at == len(s)-1 {
		return false
	}
	domain := s[at+1:]
	return strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

func stripConfigValue(v string) string {
	v = strings.TrimSpace(v)
	inQuote := false
	for i, r := range v {
		if r == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (r == '#' || r == ';') && i > 0 {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func runGit(ctx context.Context, opts Options, penv probeEnv, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckGit, Title: Definition(CheckGit).Title, Category: Definition(CheckGit).Category}
	emitProgress(emit, CheckGit, 0.1, "Locating git")

	gitPath := lookFirst("git", penv)
	if gitPath == "" {
		res.Issues = append(res.Issues, Issue{
			Check: CheckGit, Severity: StatusFail,
			Message: "git is not installed or not on PATH.",
			Hint:    "Install Git and reopen the terminal so the git command resolves.",
		})
		applyFindings(&res)
		res.Message = findingsMessage("Git configuration", res.Issues)
		res.Duration = time.Since(started)
		return res
	}
	gitEnv := envForHome(penv.home)
	verRes := runCmd(ctx, opts.Timeout, "", gitEnv, gitPath, "--version")
	gitVersion := ""
	if verRes.err != nil {
		res.Issues = append(res.Issues, Issue{
			Check: CheckGit, Severity: StatusFail,
			Message: fmt.Sprintf("git failed to run: %s.", firstNonEmpty(firstLine(verRes.out), errText(verRes))),
			Hint:    "Reinstall Git; the binary on PATH is not working.",
		})
		applyFindings(&res)
		res.Message = findingsMessage("Git configuration", res.Issues)
		res.Duration = time.Since(started)
		return res
	}
	gitVersion = reFirst(reGitVer, verRes.out)
	if gitVersion == "" {
		gitVersion = firstLine(verRes.out)
	}

	var configFiles []string
	candidates := []string{
		filepath.Join(penv.home, ".gitconfig"),
		filepath.Join(xdgConfigDir(penv.home), "git", "config"),
	}
	for _, c := range candidates {
		if isRegularFile(c) {
			configFiles = append(configFiles, c)
		}
	}
	shortFiles := make([]string, 0, len(configFiles))
	for _, f := range configFiles {
		shortFiles = append(shortFiles, shortPath(penv.home, f))
	}

	emitProgress(emit, CheckGit, 0.35, "Reading global git config")
	listRes := runCmd(ctx, opts.Timeout, "", gitEnv, gitPath, "config", "--global", "--list", "-z")
	entries := []cfgEntry{}
	configBroken := false
	switch {
	case listRes.err == nil:
		for _, rec := range splitNUL(listRes.out) {
			k, v, ok := strings.Cut(rec, "\n")
			if !ok {
				continue
			}
			entries = append(entries, cfgEntry{strings.ToLower(strings.TrimSpace(k)), v})
		}
	case strings.Contains(strings.ToLower(listRes.out), "unable to read config file"):
		// No global config file yet: valid, just empty.
	default:
		configBroken = true
		res.Issues = append(res.Issues, Issue{
			Check: CheckGit, Severity: StatusFail,
			Message: fmt.Sprintf("Global git config has a syntax error: %s", firstNonEmpty(firstLine(listRes.out), errText(listRes))),
			Hint:    "Fix the reported file and line; git commands fail or misbehave until the config parses.",
			Fix:     "git config --global --edit",
		})
	}

	get := func(key string) string {
		val := ""
		for _, e := range entries {
			if e.key == key {
				val = e.value
			}
		}
		return strings.TrimSpace(val)
	}
	getAll := func(match func(string) bool) []string {
		var out []string
		for _, e := range entries {
			if match(e.key) && strings.TrimSpace(e.value) != "" {
				out = append(out, strings.TrimSpace(e.value))
			}
		}
		return out
	}

	name := get("user.name")
	email := get("user.email")
	signingLabel := "off"
	if !configBroken {
		emitProgress(emit, CheckGit, 0.55, "Checking identity and risky settings")
		missingName, missingEmail := name == "", email == ""
		if missingName {
			sev := StatusWarn
			if missingEmail {
				sev = StatusFail
			}
			res.Issues = append(res.Issues, Issue{
				Check: CheckGit, Severity: sev,
				Message: "Git user.name is not set.",
				Hint:    "Commits will fail or be misattributed until your identity is configured.",
				Fix:     `git config --global user.name "Your Name"`,
			})
		}
		if missingEmail {
			sev := StatusWarn
			if missingName {
				sev = StatusFail
			}
			res.Issues = append(res.Issues, Issue{
				Check: CheckGit, Severity: sev,
				Message: "Git user.email is not set.",
				Hint:    "Commits will fail or be misattributed until your identity is configured.",
				Fix:     `git config --global user.email "you@example.com"`,
			})
		}
		if !missingEmail && !looksLikeEmail(email) {
			res.Issues = append(res.Issues, Issue{
				Check: CheckGit, Severity: StatusWarn,
				Message: fmt.Sprintf("Git user.email looks malformed: %s.", email),
				Hint:    "Check for typos; forges and mail maps rely on a valid address.",
				Fix:     `git config --global user.email "you@example.com"`,
			})
		}

		autocrlf := strings.ToLower(get("core.autocrlf"))
		if runtime.GOOS != "windows" && autocrlf == "true" {
			res.Issues = append(res.Issues, Issue{
				Check: CheckGit, Severity: StatusWarn,
				Message: "core.autocrlf=true rewrites line endings to CRLF on checkout, which can break scripts and diffs on " + runtime.GOOS + ".",
				Hint:    "Use input so files are normalized on commit but kept as-is on checkout.",
				Fix:     "git config --global core.autocrlf input",
			})
		}

		if editor := get("core.editor"); editor != "" {
			token := editor
			if fields := strings.Fields(editor); len(fields) > 0 {
				token = strings.Trim(fields[0], `"'`)
			}
			exists := false
			if strings.ContainsAny(token, `/\`) || strings.HasPrefix(token, "~") {
				exists = fileExists(expandHome(penv.home, token))
			} else if token != "" {
				exists = lookFirst(token, penv) != ""
			}
			if !exists {
				res.Issues = append(res.Issues, Issue{
					Check: CheckGit, Severity: StatusWarn,
					Message: fmt.Sprintf("core.editor is set to `%s` but `%s` was not found.", editor, token),
					Hint:    "Git commands that open an editor will fail. Install the editor CLI or point core.editor at one that exists.",
				})
			}
		}

		helpers := getAll(func(k string) bool {
			return k == "credential.helper" || (strings.HasPrefix(k, "credential.") && strings.HasSuffix(k, ".helper"))
		})
		plainStore := false
		for _, h := range helpers {
			if strings.HasPrefix(h, "!") {
				continue
			}
			if strings.Contains(strings.ToLower(h), "store") {
				plainStore = true
			}
		}
		if plainStore {
			res.Issues = append(res.Issues, Issue{
				Check: CheckGit, Severity: StatusWarn,
				Message: "Git credential.helper=store saves credentials in plain text (~/.git-credentials).",
				Hint:    "Use an OS keychain helper instead: manager on Windows, osxkeychain on macOS, libsecret on Linux (cache is a weaker fallback).",
				Fix:     "git config --global credential.helper " + defaultCredentialHelper(),
			})
		}

		signingKey := get("user.signingkey")
		gpgsign := strings.ToLower(get("commit.gpgsign"))
		gpgFormat := strings.ToLower(get("gpg.format"))
		gpgProgram := get("gpg.program")
		gpgBin := "gpg"
		if fields := strings.Fields(gpgProgram); len(fields) > 0 {
			gpgBin = strings.Trim(fields[0], `"'`)
		}
		gpgFound := lookFirst(gpgBin, penv) != "" || fileExists(expandHome(penv.home, gpgBin))
		if gpgsign == "true" || signingKey != "" {
			if gpgFormat == "" {
				gpgFormat = "openpgp"
			}
			signingLabel = "enabled (" + gpgFormat + ")"
		}
		if gpgFormat == "ssh" {
			if signingKey != "" && strings.ContainsAny(signingKey, `/\`) || strings.HasPrefix(signingKey, "~") {
				keyPath := expandHome(penv.home, signingKey)
				if !filepath.IsAbs(keyPath) {
					keyPath = filepath.Join(penv.home, keyPath)
				}
				if !fileExists(keyPath) {
					res.Issues = append(res.Issues, Issue{
						Check: CheckGit, Severity: StatusWarn,
						Message: fmt.Sprintf("user.signingkey points to a missing SSH key: %s.", shortPath(penv.home, keyPath)),
						Hint:    "Signed commits will fail until the key exists or user.signingkey is updated.",
						Fix:     "git config --global user.signingkey ~/.ssh/id_ed25519.pub",
					})
				}
			}
		} else if (signingKey != "" || gpgsign == "true") && !gpgFound {
			res.Issues = append(res.Issues, Issue{
				Check: CheckGit, Severity: StatusWarn,
				Message: fmt.Sprintf("Commit signing is configured but `%s` was not found; signed commits will fail.", gpgBin),
				Hint:    "Install GnuPG or set gpg.program to the signing tool you use, or disable commit.gpgsign.",
			})
		}

		// Static scan for include.path / includeIf.*.path pointing to missing files.
		for _, file := range configFiles {
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			section := ""
			for i, rawLine := range strings.Split(string(data), "\n") {
				line := strings.TrimSpace(rawLine)
				if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
					continue
				}
				if strings.HasPrefix(line, "[") {
					section = strings.ToLower(line)
					continue
				}
				if !strings.HasPrefix(section, "[include") {
					continue
				}
				key, val, ok := strings.Cut(line, "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(key), "path") {
					continue
				}
				val = strings.Trim(strings.TrimSpace(stripConfigValue(val)), `"`)
				if val == "" {
					continue
				}
				inc := expandHome(penv.home, val)
				if !filepath.IsAbs(inc) {
					inc = filepath.Join(filepath.Dir(file), inc)
				}
				if !fileExists(inc) {
					res.Issues = append(res.Issues, Issue{
						Check: CheckGit, Severity: StatusWarn,
						Message: fmt.Sprintf("Git include points to a missing file: %s (from %s:%d).", shortPath(penv.home, inc), shortPath(penv.home, file), i+1),
						Hint:    "Git silently skips missing includes, so settings such as signing or identity may be missing. Restore the file or remove the include.",
					})
				}
			}
		}
	}

	identity := "not configured"
	if name != "" || email != "" {
		identity = strings.TrimSpace(name + " <" + email + ">")
	}
	configLabel := "none"
	if len(shortFiles) > 0 {
		configLabel = limitList(shortFiles, 2)
	}
	helperLabel := "unset"
	if helpers := getAll(func(k string) bool {
		return k == "credential.helper" || (strings.HasPrefix(k, "credential.") && strings.HasSuffix(k, ".helper"))
	}); len(helpers) > 0 {
		helperLabel = limitList(helpers, 3)
	}
	res.Metrics = append(res.Metrics,
		Metric{Label: "Git", Value: gitVersion, Hint: shortPath(penv.home, gitPath)},
		Metric{Label: "Identity", Value: identity},
		Metric{Label: "Global config", Value: configLabel},
	)
	if !configBroken {
		branch := get("init.defaultbranch")
		if branch == "" {
			branch = "unset"
		}
		autocrlf := get("core.autocrlf")
		if autocrlf == "" {
			autocrlf = "unset"
		}
		editor := get("core.editor")
		if editor == "" {
			editor = "unset"
		}
		res.Metrics = append(res.Metrics,
			Metric{Label: "Default branch", Value: branch},
			Metric{Label: "Autocrlf", Value: autocrlf},
			Metric{Label: "Editor", Value: editor},
			Metric{Label: "Credential helper", Value: helperLabel},
			Metric{Label: "Commit signing", Value: signingLabel},
		)
	}

	applyFindings(&res)
	if len(res.Issues) == 0 {
		res.Message = "Git is configured: identity set, config parses cleanly and no risky settings were found."
	} else {
		res.Message = findingsMessage("Git configuration", res.Issues)
	}
	res.Duration = time.Since(started)
	return res
}

type cfgEntry struct {
	key   string
	value string
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func errText(r cmdResult) string {
	if r.timedOut {
		return "timed out"
	}
	if r.err != nil {
		return r.err.Error()
	}
	return "unknown error"
}

func defaultCredentialHelper() string {
	switch runtime.GOOS {
	case "windows":
		return "manager"
	case "darwin":
		return "osxkeychain"
	default:
		return "cache"
	}
}
