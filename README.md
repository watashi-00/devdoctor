# devdoctor

**Developer environment health check.** `devdoctor` audits a local machine for the problems that quietly ruin a workday — PATH shadowing, broken toolchains, Git and SSH misconfiguration, exposed secrets, shell startup errors and messy project folders — and explains what broke, why, and how to fix it.

- **Read-only and offline.** Nothing is uploaded, nothing on disk is changed, no admin rights are required, and no network calls are made. Project folders are only scanned when you name them with `--roots`.
- **Single static binary.** One compiled executable for Windows, macOS and Linux; no runtime dependencies.
- **Interactive dashboard or scriptable output.** A full-screen TUI for humans, plain text or JSON for scripts and CI.
- **Scored and diagnostic.** A weighted 0–100 score, letter grade, verdict, likely root cause with evidence, and concrete fixes.

```
  DEVDOCTOR  developer environment health check
  v0.1.0-dev · watashi · windows/amd64 · 2026-12-16 22:46:26
  profile quick · C:\WINDOWS\system32\cmd.exe · C:\Users\nova2\devdoctor

  ENVIRONMENT
  ✗ PATH & environment     FAIL  30
  ...
  SUMMARY
  Score 74/100   █████████████████░░░░░░░   Grade B-
  The environment works with noticeable issues and at least one failed check.
  Likely cause exposed secrets — rotate credentials before anything else
```

## Install / build

Requires Go 1.27+.

```sh
git clone <repo> devdoctor && cd devdoctor
go build -o devdoctor ./cmd/devdoctor        # macOS / Linux
go build -o devdoctor.exe ./cmd/devdoctor    # Windows

./devdoctor                                  # macOS / Linux
.\devdoctor.exe                              # Windows PowerShell
```

> On Windows, always give the output a `.exe` extension. PowerShell does not
> run extensionless files from the current directory, and `.\devdoctor` would
> appear to do nothing. To call it from anywhere, put the folder containing
> `devdoctor.exe` on your `PATH`.

Cross-compile for other platforms:

```sh
GOOS=linux   GOARCH=amd64 go build -o dist/devdoctor-linux-amd64   ./cmd/devdoctor
GOOS=darwin  GOARCH=arm64 go build -o dist/devdoctor-darwin-arm64  ./cmd/devdoctor
GOOS=windows GOARCH=amd64 go build -o dist/devdoctor-windows-amd64.exe ./cmd/devdoctor
```

Stamp a release version with `-ldflags "-X main.version=1.0.0"`, or run `make dist VERSION=1.0.0` to cross-compile every target with the version and trim flags applied.

## Usage

```sh
devdoctor                        # interactive dashboard
devdoctor --plain                # copy-friendly text report (no TUI)
devdoctor --json                 # full report as JSON on stdout
devdoctor --save report.json     # also write the JSON report
devdoctor --quick                # faster pass: shallower scans, no shell timing
devdoctor --full                 # thorough pass: more files and repositories
devdoctor --plain --save report.json
devdoctor --only path,git,secrets    # run just a subset of checks
devdoctor --skip projects --plain    # drop a check from the run
devdoctor --fail-on warn --min-score 85   # stricter CI gate
devdoctor --roots ~/Projects --roots ~/src   # opt in to scanning project folders
devdoctor compare baseline.json current.json
devdoctor completion zsh > _devdoctor
devdoctor version
```

The interactive dashboard starts automatically when **stdin and stdout are both terminals** and neither `--plain` nor `--json` is given. Piped output (CI, `| jq`, redirects) always falls back to plain text. Inside the dashboard, press `p` to choose which folder to scan for projects.

### Flags

| Flag | Description |
| --- | --- |
| `--quick` | Quick profile: 3s command timeout, up to 90 secret files and 15 repositories, shell timing off. |
| `--full` | Thorough profile: 8s command timeout, up to 600 secret files and 120 repositories. |
| `--timeout <dur>` | Override the per-command timeout (200ms–60s). |
| `--max-files <n>` | Files read by the secrets scan (10–5000). |
| `--max-projects <n>` | Repositories inspected (max 1000). |
| `--roots <dir>` | Folder(s) to scan for Git repositories and project secret files; repeatable or comma-separated. **Opt-in:** nothing outside `$HOME` dotfiles is scanned unless a root is given. In the dashboard, press `p` to pick the same folders interactively. |
| `--no-projects` | Skip the informational project scan. |
| `--timing` / `--no-timing` | Force the interactive shell startup timing on or off. |
| `--json` | Print the report as JSON and exit. |
| `--plain` | Disable the interactive dashboard. |
| `--save <path>` | Write the JSON report to `<path>` when the run ends. |
| `--no-color` | Disable ANSI colors (also honours `NO_COLOR`). |
| `--only <list>` | Run only the listed checks (comma-separated or repeated). |
| `--skip <list>` | Skip the listed checks (same names as `--only`). |
| `--fail-on <level>` | Exit 1 when a check is at or above this status: `fail` (default), `warn` or `never`. |
| `--min-score <n>` | Exit 1 when the weighted score is below `<n>` (0–100). |

Check names are `path`, `toolchains`, `git`, `ssh`, `secrets`, `shell` and `projects`. Unknown names, or a check listed in both `--only` and `--skip`, exit with code 2. Checks excluded by selection appear as `skip` with the reason recorded. If the selection leaves no scored checks (for example `--only projects`), the grade is reported as `N/A` rather than an invented `F`.

`--quick` and `--full` are mutually exclusive, as are `--timing` and `--no-timing`; invalid combinations exit with code 2.

### Interactive dashboard keys

| Key | Action |
| --- | --- |
| `↑` `↓` / `j` `k` | Move between the overview and each check |
| `tab` / `shift+tab` | Next / previous check |
| `pgup` `pgdn` / `ctrl+u` `ctrl+d` | Move four rows |
| `home` `g` / `end` `G` | Jump to the overview / last check |
| `[` / `]` | Scroll the detail pane up / down |
| `p` | Choose project folder(s) to scan; after a finished run only `secrets` and `projects` are rescanned and merged into the report |
| `s` | Save the JSON report once the run has finished |
| `r` | Run the audit again |
| `?` | Toggle the help overlay |
| `q` / `ctrl+c` | Quit |

While a check runs, its spinner, progress bar and current activity stream live; when the audit finishes, the cursor jumps to the first failing check (or the first warning) so the most important problem is selected immediately.

### Choosing a project folder inside the dashboard

No project folder is scanned until you name one. Press `p` anywhere in the dashboard to open the **Project folder** prompt:

- The field is pre-filled with the configured `--roots` (or the current directory when no roots were given). Clear it with `ctrl+u`, edit with the arrow keys / `backspace`, or paste a path.
- `Tab` completes folder names — a single match is filled in, several matches extend to their longest common prefix.
- Separate multiple folders with commas; quotes and `~` are supported.
- `enter` validates that every path is a folder, stores them as roots and re-enables the project scan if `--no-projects` was used. When a report has already finished, only `secrets` and `projects` (the root-dependent checks still enabled by `--only` / `--skip`) are rescanned and merged into the existing report — unaffected checks keep their results, while score, grade, verdict, cause and evidence are recomputed for the whole merged report. With no finished report yet (or when neither check is selected) the full audit runs instead; if nothing is selected to rescan, the folder is saved with a notice. Invalid paths stay in the prompt with an inline error.
- `esc` cancels without changing anything.

The overview shows the active project roots, and the Projects detail pane reminds you to press `p` when no folder has been chosen yet.

## Checks and weights

The score is the weighted average of every non-skipped, weighted check. Weights sum to 100.

| Check | Weight | What it validates |
| --- | --- | --- |
| **PATH & environment** | 20 | Empty/relative/current-directory PATH entries, duplicates, missing directories, shadowed commands, PATH length, stale environment variables. |
| **Toolchains** | 20 | Presence and `--version` health of git, go, node, npm, pnpm, yarn, bun, deno, python, pip, rustc, cargo, java, dotnet, docker, kubectl, gh, php, ruby, terraform, code, make, gcc, clang; broken shims and major-version consistency (e.g. Node vs npm). |
| **Git configuration** | 15 | Identity (`user.name`, `user.email`) and well-formed email, config parse errors, risky settings (`core.autocrlf=true` on non-Windows, `credential.helper=store`), missing editor binary, commit signing pointed at a missing key or `gpg`, missing `include.path` files, unset `init.defaultBranch`. |
| **SSH & keys** | 15 | Private key permissions (POSIX modes and Windows ACLs), weak or passphrase-less key warnings, key type/size, orphaned public keys, `config` syntax and `IdentityFile` resolution. |
| **Exposed secrets** | 20 | High-confidence token formats (GitHub, AWS, OpenAI/Anthropic/Stripe/Slack/Google/GitLab/npm/PyPI/Hugging Face/DigitalOcean/SendGrid keys, private key blocks) and generic secret assignments in dotfiles and project `.env`-style files. Values are always masked; adding `devdoctor:ignore` to a line excludes that line from the scan. |
| **Shell & startup** | 10 | Syntax of existing startup files (`bash -n`, `zsh -n`, `fish --no-execute`, PowerShell parser), dangling dotfile symlinks in `$HOME`, `SHELL` validity, and interactive startup time (when enabled). |
| **Projects** *(informational)* | 0 | Uncommitted changes and tracked credential files (`.env`, `.npmrc`, `.netrc`, …) in Git repositories under the `--roots` folders. Only scanned when at least one root is given; otherwise the check reports `skip`. Shown in reports and verdicts, excluded from the score. |

A check may be `skip` when the concept does not apply (for example no Git repositories, git not installed, or no `--roots` given for the project scan), or when it is excluded by `--only` / `--skip`. Skipped checks are excluded from the weighted score. Without `--roots`, the secrets check still scans dotfiles in `$HOME` but leaves project folders untouched.

### Scoring, grade and verdict

- Each weighted check starts at 100. Fail findings cost 30 points, warnings cost 10. A check fails if it has a failure finding or its score is 60 or below; it warns if it has a warning or scores below 90.
- Grades: `A+` ≥ 95, `A` ≥ 90, `A-` ≥ 85, `B+` ≥ 80, `B` ≥ 75, `B-` ≥ 70, `C+` ≥ 65, `C` ≥ 60, `D` ≥ 50, `F` below 50. When no weighted check ran, the grade is `N/A` and the verdict says there is no score to report.
- The diagnosis walks checks in priority order — **secrets → SSH → Git → PATH → toolchains → shell** — and reports the first with a finding, with up to four pieces of evidence. The verdict combines score, counts and failures.

## Reports and comparison

`--json` and `--save` emit the same versioned schema (`schema: 1`): host, environment, per-check results (status, score, message, metrics, issues with hints and fixes), and the summary (score, grade, verdict, cause, evidence, issues).

```sh
devdoctor --plain --save baseline.json
# ...fix things...
devdoctor --plain --save current.json
devdoctor compare baseline.json current.json          # human-readable diff
devdoctor compare --json baseline.json current.json   # machine-readable diff
```

`compare` reports score/grade/verdict/context changes, per-check status transitions (with regressions and improvements called out), score deltas, message changes, and added/removed/changed metrics.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Healthy: the run passed the exit gate. |
| `1` | The run failed the exit gate: by default at least one check failed; with `--fail-on warn` any warning or failure; with `--min-score n` a score below `n` (or no score at all). `--fail-on never` disables the status gate, leaving only `--min-score`. |
| `2` | Invalid flags, bad arguments, or an execution error (unknown check name, conflicting flags, unreadable report, etc.). |

## Development

```sh
go test ./...            # unit tests
go test -race ./...      # race detector (needs cgo)
go vet ./...
gofmt -l .               # should print nothing
```

`internal/tui/*_test.go` includes both hand-driven model tests and end-to-end tests that run the real Bubble Tea event loop through `teatest` (keyboard input, window resizing, and cancellation of a running audit).

Or with the bundled `Makefile` (GNU make):

```sh
make build                      # build ./devdoctor (or devdoctor.exe on Windows)
make check                      # gofmt check, vet and tests
make race                       # race detector
make dist VERSION=1.0.0         # cross-compile release binaries into dist/
make clean
```

Layout:

```
cmd/devdoctor/       CLI entry point, flags, subcommands
internal/config/     profile and option resolution
internal/check/      audit engine: definitions, checks, scoring, diagnosis
internal/render/     plain-text, JSON and compare output
internal/tui/        Bubble Tea dashboard, theme and layouts
.github/workflows/   CI (Windows/macOS/Linux) and tagged release builds
```

The engine is deliberately separate from presentation: `check.Run(ctx, opts, emit)` streams `Event`s (`EventProgress`, `EventResult`, `EventDone`) so the TUI, the plain renderer and tests all consume the same run.

### Continuous integration and releases

- `.github/workflows/ci.yml` runs `gofmt`, `go vet`, `go test`, `go test -race` (Linux/macOS) and a build on Ubuntu, macOS and Windows for every push to `main` and every pull request.
- `.github/workflows/release.yml` runs on `v*` tags: it cross-compiles Windows, macOS and Linux binaries (amd64 and arm64) with the tag as the version, packages them as `.zip` / `.tar.gz` and publishes a GitHub release.

## License

MIT — see [LICENSE](LICENSE).
