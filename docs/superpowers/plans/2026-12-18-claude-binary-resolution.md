# Claude Binary Resolution, Unattended Failures, Summarizer and Doctor Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Finish #87:
- one resolver for the `claude` binary, with an override, fallbacks and a clear error;
- a preflight check before spawning;
- unattended wrapper failures are logged instead of hanging;
- the summarizer logs claude's stderr and backs off;
- a new `agenc doctor` command.

**Architecture:** A new package, `internal/claudebin`, owns resolution. The server, the wrapper and token setup all call it. `agenc doctor` is a thin CLI over a new `GET /doctor` endpoint.

**Tech Stack:** Go, cobra, the server's HTTP API, and the config schema in `internal/config/agenc_config.go`.

**Spec:** `docs/superpowers/specs/2026-12-18-claude-binary-resolution-design.md`

## Global Constraints

- Resolution order, exactly:
  1. `AGENC_CLAUDE_BIN`
  2. the config key `claudeBinary`
  3. `exec.LookPath("claude")`
  4. fallbacks, in this order: `~/.local/bin/claude`, `/opt/homebrew/bin/claude`, `/usr/local/bin/claude`, `~/.claude/local/claude`
- An explicit override (env or config) that is missing, not executable, or relative is an error. It never falls through. An empty value counts as unset. A leading `~/` is expanded.
- No cache. Resolve at each use.
- The resolver error names: the PATH searched, the locations tried, and the two fixes (set `claudeBinary`, or restart the server from a shell with the right PATH).
- Summarizer stderr is trimmed to 500 bytes, and the OAuth token value is redacted.
- Summarizer backoff, per session and in memory: 1m, 2m, 4m and so on, capped at 1h. After 8 consecutive failures, skip the session until the server restarts, with one log line saying so. A success clears the entry.
- `agenc doctor` output has no ANSI escapes. It exits 1 if any check fails. Add it to the e2e ANSI list with a rendered-pattern.
- New config keys follow the repo's `.claude/skills/config-key-checklist` skill. **Read that file directly; do not invoke it as a skill.**
- Help text and docs name only real flags and keys (drift tests).
- Thin CLI, thick server.
- No hardcoded `~/.agenc`.

## Review Focus

- An override pointing at a missing file must fail loudly and name the override.
- A secret in claude's stderr must not reach the log.
- An unattended mission must never block on stdin. An attended one must still pause, so a person can read the error.
- `doctor` with the server down must still print something useful and exit 1.
- The summarizer backoff must not starve a session that recovered. A success clears it.

---

### Task 1: `internal/claudebin` resolver, the `claudeBinary` config key, and the call sites

**Files:** create `internal/claudebin/claudebin.go` and its test. Modify `internal/mission/mission.go`, `internal/server/session_summarizer.go`, `internal/config/config.go`, and the config key files the checklist names. Update docs per the checklist, and `docs/system-architecture.md` (new package).

**Interfaces:**
- Produces `func Resolve(configured string) (Result, error)`, with `type Result struct { Path string; Source string }`, where Source is one of `"env"`, `"config"`, `"PATH"`, `"fallback"`.
- Callers pass the config's `claudeBinary` value. Read config where the caller already has it. Where a caller has none, the wrapper and token setup load it the way they already load config.

- [ ] **Step 1:** Write failing table tests with a temporary HOME and PATH:
  - each source, in order;
  - an override that is missing, not executable or relative is an error;
  - an empty value is ignored;
  - `~/` is expanded;
  - the error text names the PATH and every location tried.
- [ ] **Step 2:** Watch them fail.
- [ ] **Step 3:** Implement. Replace the three `exec.LookPath("claude")` calls. Add the config key per the checklist, with its round-trip tests.
- [ ] **Step 4:** Run `make check` and confirm it passes.
- [ ] **Step 5:** Commit: `feat(claude): resolve the claude binary from an override, PATH or known install locations`.

### Task 2: Preflight before spawn, and unattended wrapper failures

**Files:** `internal/server/missions.go` (the create, attach/resume and reload paths, wherever a wrapper is spawned or respawned), `cmd/mission_resume.go` (`runWrapperDirect`), and the matching tests.

- The server calls `claudebin.Resolve` before it creates or respawns a pool window. On failure it returns HTTP 500 with the resolver's message, and creates no window.
- `runWrapperDirect` always appends a timestamped error line to the mission's `wrapper.log`, using the existing path helper in `internal/config`. It waits for Enter only when the mission is attended. A mission is unattended when its `Source` is cron, or when it was started headless. Find the real field or value in the code (see `missionRecord.Source` and the cron spawn path), and record what you used.

- [ ] **Step 1:** Write failing tests:
  - the server create, with an unresolvable claude, returns a 500 carrying the resolver message, and no `CreatePoolWindow` call happens (Fake);
  - `runWrapperDirect`'s failure path writes to `wrapper.log` and does not read stdin for an unattended mission. Inject the stdin reader so you can check this.
- [ ] **Step 2:** Watch them fail.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `make check` and confirm it passes.
- [ ] **Step 5:** Commit: `fix(mission): fail fast without claude and never hang an unattended wrapper`.

### Task 3: Summarizer stderr and backoff

**Files:** `internal/server/session_summarizer.go`, `internal/server/auto_summary_loop.go`, and their tests.

- [ ] **Step 1:** Write failing tests:
  - stderr from an `*exec.ExitError` appears in the error, capped and redacted;
  - the backoff schedule follows an injected clock;
  - after 8 failures the session is skipped, with a single log line;
  - a success clears the backoff.
- [ ] **Step 2:** Watch them fail.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `make check` and confirm it passes.
- [ ] **Step 5:** Commit: `fix(server): log the summarizer's stderr and back off a failing session`.

### Task 4: `agenc doctor`

**Files:** create `internal/server/doctor.go` (handler) and `cmd/doctor.go`. Modify `internal/server/client.go`, `scripts/e2e-test.sh`, `docs/` (generated CLI docs come from `make docs`), and `internal/claudeconfig/adjutant_claude.md` (one line on when to use it).

Response: JSON with these fields:
- `server_version`
- `shell_path_mode`
- `path` (the server's PATH)
- `claude`: `{path, source, version, error}`
- `checks`: `[{name, ok, detail}]`

The CLI prints sections:
- the CLI version;
- the server version, flagged when it differs from the CLI version;
- the PATH;
- claude.

It exits 1 if any check is not ok. When the server is unreachable, it prints that, prints the CLI-side `claudebin.Resolve` result, and exits 1. `claude --version` runs with a 5-second timeout.

- [ ] **Step 1:** Write failing tests:
  - the handler returns the fields;
  - the CLI rendering contains no ANSI;
  - the exit code on a failed check;
  - E2E: `agenc doctor` runs against the test env and prints its sections;
  - E2E: with `config set claudeBinary /nonexistent`, `doctor` exits non-zero and names the override.
- [ ] **Step 2:** Watch them fail.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `make check` and `make e2e`, and confirm both pass.
- [ ] **Step 5:** Commit: `feat(doctor): report where the daemon finds claude and how it is set up`.
