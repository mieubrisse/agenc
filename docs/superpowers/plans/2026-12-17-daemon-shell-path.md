Daemon PATH From the User's Shell Implementation Plan
=====================================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The AgenC daemon adopts the PATH the user's own shell would give it, however the daemon was started, and cron plists carry the user's shell PATH instead of a fixed list (issue #87, proposals 1 and 2).

**Architecture:** A new package `internal/shellpath` asks the user's shell for PATH (bounded, PATH-only, sanitised) and merges it with the inherited PATH. The server starts resolution in the background as soon as it holds its lock; mission wrapper commands, the auto-summariser and cron syncs wait for it. A new `config.yml` key, `shellPathMode` (`interactive` default, `login`, `off`), controls it.

**Tech Stack:** Go (stdlib `os/exec`, `syscall`), Cobra CLI, bash E2E suite.

**Spec:** `docs/superpowers/specs/2026-12-17-daemon-shell-path-design.md`. Read it before any task.

Global Constraints
------------------

- Shell command, exactly: `<shell> -l -i -c '/bin/echo __AGENC_PATH_BEGIN__; /usr/bin/printenv PATH; /bin/echo __AGENC_PATH_END__'` in `interactive` mode; the same without `-i` in `login` mode.
- Timeout 10 seconds (`shellpath.DefaultTimeout`). Stdin `/dev/null`, no terminal, `Setsid: true` (changed from `Setpgid` in the final review, to detach from any controlling terminal), the whole process group killed on timeout, `cmd.WaitDelay` set so a child holding the pipe cannot hang `Wait`.
- Only PATH is read. Never log the shell's stdout other than the extracted PATH. Stderr is discarded entirely (the final review removed a planned 200-byte stderr excerpt, which could leak a secret from a `set -x` startup file into the log).
- The fallback plist PATH stays exactly `/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin`.
- In the test environment (`config.IsTestEnv()`), an unset `shellPathMode` means `off`.
- Repo rules (CLAUDE.md): build and test only via `make check` / `make build` / `make e2e`; command stdout carries no ANSI escapes; help text and docs name only real flags and keys, and every `config.yml` example must parse against `AgencConfig`; never hardcode `~/.agenc`; update `docs/system-architecture.md` for the new package; commits are Conventional Commits with `git commit -s`.
- Everything lands in a public repo: no machine-specific paths, usernames or private identifiers in code, tests, docs or commit messages.

Review Focus
------------

1. **A `Server` built without `Run`** (most unit tests construct one directly): its readiness channel is nil, and waiting on it must return at once, not block forever. Pinned in Task 3.
2. **Startup files that print text before or after the markers, or a PATH entry containing spaces** (for example `.../Application Support/...`): the PATH between the markers comes through intact. Pinned in Task 1.
3. **A shell that spawns a background child and exits, or never exits:** `Resolve` returns within the timeout plus a short grace period. Pinned in Task 1.
4. **A cron-started daemon has no `$SHELL`:** the user-database lookup supplies the shell. Pinned in Task 1 (lookup unit test) and Task 4 (E2E with `$SHELL` unset is not possible portably, so the unit test owns it).
5. **Merging a PATH that already contains the shell's entries, or duplicates within either input:** no entry appears twice, and order is shell-first then inherited extras. Pinned in Task 1.

---

### Task 1: `internal/shellpath` package

**Files:**
- Create: `internal/shellpath/shellpath.go`, `internal/shellpath/usershell.go`
- Test: `internal/shellpath/shellpath_test.go`, `internal/shellpath/usershell_test.go`

**Interfaces:**
- Produces:
  - `type Mode string`; constants `ModeInteractive Mode = "interactive"`, `ModeLogin Mode = "login"`, `ModeOff Mode = "off"`.
  - `func ParseMode(s string) (Mode, error)`: accepts the three values; error otherwise (empty is an error here; callers decide the default).
  - `const DefaultTimeout = 10 * time.Second`
  - `type Options struct { Shell string; Mode Mode; Timeout time.Duration; Env []string }` (`Env` is the environment the shell runs with; nil means `os.Environ()`).
  - `func Resolve(ctx context.Context, opts Options) (string, error)`: runs the shell, returns the sanitised PATH. Errors on `ModeOff`, a non-absolute or non-executable shell, non-zero exit, timeout, missing markers, or a PATH that is empty after sanitising.
  - `func Parse(stdout []byte) (string, error)`: the text between the first `__AGENC_PATH_BEGIN__` line and the next `__AGENC_PATH_END__` line, trimmed of the trailing newline.
  - `func Sanitize(path string) string`: drops empty and non-absolute entries.
  - `func Merge(shellPATH, inheritedPATH string) string`: shell entries in order, then inherited entries not already present; no duplicates.
  - `func UserShell(getenv func(string) string) (string, error)`: `$SHELL` if absolute; otherwise the user database: on darwin, the `UserShell:` line of `dscl . -read /Users/<username> UserShell`; elsewhere field 7 of `getent passwd <username>`. Username from `os/user.Current()`.

- [ ] **Step 1: Write the failing tests**

Table tests, at least:
- `TestParse`: noise before and after markers → PATH; PATH containing `/Library/Application Support/x/bin` kept whole; no BEGIN → error; BEGIN with no END → error.
- `TestSanitize`: `"/a::/b:.:rel/bin:/c"` → `"/a:/b:/c"`.
- `TestMerge`: `Merge("/s1:/s2", "/opt/homebrew/bin:/s1:/i1:/i1")` → `"/s1:/s2:/opt/homebrew/bin:/i1"`.
- `TestParseMode`: three valid values; `""` and `"Interactive"` error.
- `TestResolve_RealZshInteractiveSeesZshrc` (skip if `/bin/zsh` absent): temp `HOME`; `$HOME/.local/bin/claude` stub (executable); `$HOME/.zshrc` = `echo rc-noise; export PATH="$HOME/.local/bin:$PATH"`; `Env` = `HOME=<tmp>`, `USER=<current>`, `PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin`, `ZDOTDIR` unset. Assert: before, `exec.LookPath`-style search of the cron PATH for `claude` finds nothing (search the dirs explicitly, not the test process's PATH); after `Resolve(ModeInteractive)`, the first `claude` found on the returned PATH is `$HOME/.local/bin/claude`.
- `TestResolve_RealZshLoginMissesZshrc`: same fixture, `ModeLogin` → returned PATH lacks `$HOME/.local/bin` (the documented trade-off).
- `TestResolve_TimeoutKillsProcessGroup`: stand-in shell script (written to a temp dir, `#!/bin/sh`) that starts `sleep 60 &` and then `sleep 60`; `Timeout: 500ms`; assert error and elapsed < 3s.
- `TestResolve_NonZeroExit` and `TestResolve_RelativeShell` → error.
- `TestUserShell`: `getenv` returning `/bin/fish` → `/bin/fish`; returning `""` → a non-empty absolute path on darwin/linux (the real database lookup for the current user).

Stand-in shells in tests: a `#!/bin/sh` script that ignores its flags and runs its last argument with `/bin/sh -c`.

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/shellpath/...` (sandbox disabled). Expected: build failure, package missing.

- [ ] **Step 3: Implement the package to the interfaces above.**

- [ ] **Step 4: Run to verify pass**

Run: `go test -race ./internal/shellpath/...`. Expected: PASS.

- [ ] **Step 5: Commit** — `feat(shellpath): resolve PATH from the user's login shell`

### Task 2: `shellPathMode` config key

**Files:**
- Modify: `internal/config/agenc_config.go` (field next to `TerminalBackend`), `cmd/config_get.go`, `cmd/config_set.go`, `README.md` (annotated `config.yml` block), `docs/configuration.md`
- Test: `internal/config/agenc_config_test.go` (or the file holding `ReadTerminalBackend` tests), `scripts/e2e-test.sh`

**Interfaces:**
- Consumes: `shellpath.Mode`, `shellpath.ParseMode`.
- Produces:
  - `AgencConfig.ShellPathMode string` with tag `yaml:"shellPathMode,omitempty"`.
  - `func ReadShellPathMode(agencDirpath string) (string, error)`: reads only that key, like `ReadTerminalBackend` (an unrelated config mistake must not switch the feature off).
  - `func EffectiveShellPathMode(raw string, isTestEnv bool) (shellpath.Mode, error)`: `""` → `ModeInteractive`, or `ModeOff` when `isTestEnv`; otherwise `ParseMode(raw)`.

Follow the repo's `config-key-checklist` skill: `supportedConfigKeys`, `getConfigValue`, `setConfigValue` (validated with `ParseMode`), both `Long` help texts, README example, architecture-doc line if warranted. `docs/configuration.md` gets a section covering: what the daemon does at start, the three modes, that the shell's entries win over the inherited PATH and `off` is the way to keep a deliberate PATH, that startup files now run unattended (Touch ID or 1Password prompts), and that the key is read at server start (`agenc server stop` to apply).

- [ ] **Step 1: Failing tests** — `TestEffectiveShellPathMode` (unset → interactive; unset + test env → off; `login`; `bogus` → error); `TestReadShellPathMode` (missing file → `""`; key present → value; unrelated invalid key elsewhere does not error if YAML parses).
- [ ] **Step 2: Run, expect failure.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: E2E** — add `--- Shell PATH mode ---` section in `scripts/e2e-test.sh` near `--- Terminal backend ---`: `config get shellPathMode` → `^unset$`; `config set shellPathMode login` succeeds; get → `^login$`; `config set shellPathMode bogus` exits 1; `config unset shellPathMode`; get → `^unset$`.
- [ ] **Step 5: Run `make check`** (sandbox disabled). Expected: PASS, including `cmd/help_text_drift_test.go` and `internal/config/docs_yaml_roundtrip_test.go`.
- [ ] **Step 6: Commit** — `feat(config): add shellPathMode`

### Task 3: Server resolves PATH at start and gates its users

**Files:**
- Create: `internal/server/shell_path.go`
- Modify: `internal/server/server.go` (field, `Run`, `loadConfigOnStartup`), `internal/server/missions.go` (`buildWrapperResumeCmd`), `internal/server/auto_summary_loop.go`, `internal/server/config_watcher.go` (cron sync calls), `internal/server/cron_syncer.go`, `docs/system-architecture.md`
- Test: `internal/server/shell_path_test.go`, `internal/server/cron_syncer_test.go`

**Interfaces:**
- Consumes: Task 1 and Task 2 interfaces.
- Produces:
  - `Server.shellPATHReady chan struct{}` (closed when resolution finishes, success or not).
  - `func (s *Server) startShellPATHResolution(ctx context.Context)`: called in `Run` right after the lock is acquired. Reads the mode with `ReadShellPathMode` + `EffectiveShellPathMode(raw, config.IsTestEnv())`; for `off` (or a mode read error, logged) closes the channel at once. Otherwise, in a goroutine: `UserShell(os.Getenv)`, `Resolve`, then `os.Setenv("PATH", Merge(resolved, os.Getenv("PATH")))`, `s.cronSyncer.SetPlistPATH(resolved)`, log, close the channel. On any failure: log the reason and that the inherited PATH is kept, leave plist PATH unset, close.
  - `func (s *Server) waitForShellPATH()`: returns immediately if the channel is nil; otherwise waits on it, bounded by `shellpath.DefaultTimeout + 5*time.Second`.
  - `func (c *CronSyncer) SetPlistPATH(path string)` (mutex-guarded); `buildCronPlistXML` uses it, or the fixed fallback list when empty.
- Log line on success (one line, no ANSI): `Shell PATH: mode=<mode> shell=<shell> PATH=<merged>; claude=<path or "not found">; set shellPathMode: off to keep the inherited PATH`. Failure: `Shell PATH: <reason>; keeping inherited PATH`.

Waiters: `buildWrapperResumeCmd` (covers spawn, resume, reload); `runAutoSummaryLoop` once before its first cycle; every cron sync. `loadConfigOnStartup` keeps storing the config synchronously but runs its cron sync in a goroutine that waits first, so start-up is never delayed.

- [ ] **Step 1: Failing tests**
  - `TestWaitForShellPATH_NilChannelReturns` (zero-value `Server`, returns within 100ms).
  - `TestWaitForShellPATH_BlocksUntilClosed`.
  - `TestBuildCronPlistXML_UsesPlistPATH` (after `SetPlistPATH("/x/bin:/usr/bin")`, plist `PATH` is that); extend `TestBuildCronPlistXML_DefaultNamespaceIncludesHomeUserPath` to assert the fixed fallback list when unset.
  - `TestStartShellPATHResolution_OffClosesImmediately` (temp agenc dir, `shellPathMode: off`).
  - `TestStartShellPATHResolution_AdoptsStandInShell`: temp agenc dir with `shellPathMode: login`; `t.Setenv("SHELL", <stand-in printing markers around /e2e/bin:/usr/bin>)`; `t.Setenv("PATH", "/usr/bin:/bin")`; after waiting, `os.Getenv("PATH") == "/e2e/bin:/usr/bin:/bin"` and the cron syncer's plist PATH is `/e2e/bin:/usr/bin`. (Uses `t.Setenv`, so not parallel.)
- [ ] **Step 2: Run, expect failure.**
- [ ] **Step 3: Implement.** Update `docs/system-architecture.md`: new `internal/shellpath` package and the start-up PATH resolution pattern.
- [ ] **Step 4: `make check`**, expect PASS.
- [ ] **Step 5: Commit** — `feat(server): adopt the user's shell PATH at start`

### Task 4: End-to-end check

**Files:**
- Modify: `scripts/e2e-test.sh`

- [ ] **Step 1: Add to the `--- Shell PATH mode ---` section:** write a stand-in shell into the test env (prints the markers around `/e2e-shell-path-marker/bin:/usr/bin:/bin`); `config set shellPathMode login`; `server stop`; start the server with `env SHELL=<stand-in> "${agenc_test}" server start`; poll `server logs` (through `command_output_matches`, never `| grep -q`) until it shows `Shell PATH: mode=login` and `/e2e-shell-path-marker/bin`; then `config unset shellPathMode` and `server stop` so later sections start from the default.
- [ ] **Step 2: Run `make e2e`**, expect all PASS. Also confirm the new assertion fails when the stand-in prints no markers (temporarily, not committed).
- [ ] **Step 3: Commit** — `test(e2e): cover shellPathMode at server start`

### Task 5: Real-world check (no commit)

Done by the coordinator, not a task subagent. With the built `_build/agenc`: a throwaway `AGENC_DIRPATH` containing `config/config.yml` with `shellPathMode: interactive`, and a throwaway `HOME` whose `.zshrc` adds `$HOME/.local/bin` (stub `claude` there, nothing in `.zprofile` or `.zshenv`). Start the daemon under `env -i HOME=<throwaway> USER=$USER AGENC_TEST_ENV=1 AGENC_DIRPATH=<throwaway> PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin` with no `SHELL`. `AGENC_TEST_ENV=1` keeps the daemon away from launchd and the real tmux server's keybindings; the explicit key turns resolution on.

- Before half: in that same environment, a `claude` lookup on the cron PATH fails.
- After half: the server log's `Shell PATH` line shows `claude=<throwaway home>/.local/bin/claude`, found through the user-database shell lookup.

Stop the daemon by its PID afterwards. Record both results in the PR description without local paths.
