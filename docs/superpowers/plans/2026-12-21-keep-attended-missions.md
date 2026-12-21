Keep Attended Missions Running: Implementation Plan
==================================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The idle-timeout loop never stops a mission a person started; it keeps stopping unattended (headless or cron) missions exactly as today.

**Architecture:** Store "unattended" on the mission row at creation (it is already computed at spawn and thrown away), classify pre-existing rows from their source, and make `shouldReapMission` refuse to reap anything attended before any other check.

**Tech Stack:** Go, SQLite (`internal/database`), bash E2E (`scripts/e2e-test.sh`).

**Spec:** `docs/superpowers/specs/2026-12-21-keep-attended-missions-design.md`

Global Constraints
------------------

- Build and test only through the Makefile (`make check`, `make build`, `make e2e`), with the sandbox disabled; never `go build`.
- Commits: Conventional Commits, `git commit -s`, never `--no-verify`.
- Unattended missions keep today's policy unchanged: `defaultIdleTimeout` (30m), the wrapper-state veto, `idleTimeoutHardCeiling` (6h).
- An attended mission is never reaped, the hard ceiling included.
- A row with NULL `unattended` is unattended exactly when its `source` is `cron`.
- `docs/system-architecture.md` is updated in the same commit as the schema change and the policy change (repo CLAUDE.md rule).

Review Focus
------------

- A cron-spawned mission (source `cron`, also headless) must be recorded unattended: pinned in Task 2's create test.
- A clone (`CloneFrom` set) must be recorded the same way as a new mission: pinned in Task 2's create test.
- A pre-change row with NULL `unattended` and source `mission` or NULL must count as attended: pinned in Task 1's classification test.
- An attended mission past the 6-hour ceiling must still be spared: pinned in Task 2's policy table.
- The existing E2E "idle timeout still reaps an idle mission" uses a `--headless` mission and must keep passing unchanged: checked in Task 3.

---

### Task 1: Store and classify `unattended` in the database

**Files:**
- Modify: `internal/database/migrations.go` (new column SQL constant and `migrateAddUnattended`)
- Modify: `internal/database/database.go` (register the migration after `migrateAddClaudeEnv`)
- Modify: `internal/database/missions.go` (`Mission.Unattended`, `CreateMissionParams.Unattended`, insert, `IsUnattended`)
- Modify: `internal/database/queries.go` (`missionColumnsSQL` gains `unattended`)
- Modify: `internal/database/scanners.go` (both mission scanners read it)
- Modify: `docs/system-architecture.md` (schema section lists the column)
- Test: `internal/database/missions_test.go` (or the existing test file covering `CreateMission`)

**Interfaces:**
- Produces: `Mission.Unattended *bool` (nil for rows created before the migration); `CreateMissionParams.Unattended bool`; `func (m *Mission) IsUnattended() bool`.

- [ ] **Step 1: Write the failing tests**
  - `TestCreateMissionRecordsUnattended`: create with `Unattended: true` and with `false`; read each back with `GetMission`; assert `*m.Unattended` matches and `IsUnattended()` matches.
  - `TestIsUnattendedFallsBackToSource`: for rows whose `unattended` column is NULL (set it with a raw `UPDATE missions SET unattended = NULL`), assert `IsUnattended()` is true for source `cron` and false for source `mission` and for NULL source.
  - `TestMigrateAddUnattendedIsIdempotent`: running the migration twice on one database returns no error.
- [ ] **Step 2: Run** `make check` (sandbox disabled). Expected: the new tests fail to compile or fail.
- [ ] **Step 3: Implement.** Column is `unattended INTEGER` (nullable), added only if absent, following `migrateAddCronColumns`. Insert writes 0 or 1. Scanner maps NULL to nil. `IsUnattended` returns the stored value when non-nil, else `Source != nil && *Source == "cron"`; the literal carries a comment naming `server.CronMissionSource` as the value it must match (the database package cannot import server).
- [ ] **Step 4: Run** `make check`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(database): record whether a mission is unattended`.

### Task 2: Record it at creation and never reap attended missions

**Files:**
- Modify: `internal/server/missions.go` (`handleCreateMission`, where `createParams` is built: set `Unattended` from the request, so the clone path inherits it)
- Modify: `internal/server/idle_timeout.go` (`shouldReapMission` signature, loop fast path, comments)
- Modify: `docs/system-architecture.md` (idle-timeout section states the rule)
- Test: `internal/server/idle_timeout_test.go`, and the existing create-mission tests in `internal/server` (`claude_preflight_test.go` shows how headless and cron spawns are driven through the fake terminal)

**Interfaces:**
- Consumes: `CreateMissionParams.Unattended`, `Mission.IsUnattended()` from Task 1.
- Produces: `shouldReapMission(idleDuration, timeout, ceiling time.Duration, isUnattended, isAttached bool, claudeState string, wrapperUnresponsive bool) bool`.

- [ ] **Step 1: Write the failing tests**
  - Policy table in `TestShouldReapMission`: add field `isUnattended`; set it true on every existing row (their expectations are unchanged); add rows "attended and idle past the timeout: spared" (2h, state idle, expected false) and "attended and past the ceiling: spared" (ceiling + 1h, state busy, expected false).
  - Create test: a request with `Headless: true` stores unattended true; `Source: CronMissionSource` stores true; neither stores false; a `CloneFrom` request without `Headless` stores false.
  - Cycle test using `newIdleTimeoutTestServer` and `startFakeWrapper`: an attended mission backdated 40 minutes with wrapper state idle survives `runIdleTimeoutCycle` (its child has not exited); an unattended one with the same setup is reaped.
- [ ] **Step 2: Run** `make check`. Expected: FAIL.
- [ ] **Step 3: Implement.** `unattended := req.Headless || req.Source == CronMissionSource` is computed once and fed to both `createParams.Unattended` and `spawnWrapper` (no second copy of the rule). `shouldReapMission` returns false for `!isUnattended` before every other check. The loop's fast path also skips `!m.IsUnattended()` before the wrapper probe.
- [ ] **Step 4: Run** `make check`. Expected: PASS.
- [ ] **Step 5: Commit** `fix(server): never idle-stop a mission a person started`.

### Task 3: End-to-end proof

**Files:**
- Modify: `scripts/e2e-test.sh` (idle-timeout section, after the existing two assertions)

- [ ] **Step 1: Write the test.** In the same section, create a mission without `--headless` (`--blank --no-focus`), wait until its wrapper reports a state as the existing section does, backdate `created_at` 40 minutes, wait at least two 10-second scans, then assert with the script's helpers that `mission inspect` does not show `STOPPED` and the server log has no "Idle timeout: stopping mission <short id>" line. Skip on the same no-wrapper-state condition the section already uses.
  Every existing E2E mission is created `--headless`. If a non-headless mission cannot be created or reach a wrapper state in the test environment, do not fake one (for example by flipping the column on a headless mission and calling it attended): stop and report what blocked it, so the gap is named rather than papered over.
- [ ] **Step 2: Confirm it fails without the fix.** Stash Tasks 1 and 2's code (`git stash` of the non-test files, or check out `origin/main`'s `internal/` over the branch temporarily), run `make e2e`, see the new assertion fail; restore.
- [ ] **Step 3: Run** `make e2e` on the branch. Expected: all pass, including "idle timeout still reaps an idle mission".
- [ ] **Step 4: Commit** `test(e2e): an attended mission survives the idle timeout`.
