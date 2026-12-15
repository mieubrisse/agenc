Non-interactive Setup Implementation Plan
=========================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** First-run setup can be skipped without a prompt, and `server stop` never triggers it on a missing directory (issue #37).

**Architecture:** One env-var check in `ensureConfigured`; `runServerStop` branches on the directory's existence before calling it.

**Tech Stack:** Go, Cobra, bash e2e.

**Spec:** `docs/superpowers/specs/2026-12-14-non-interactive-setup-design.md`

Global Constraints
------------------

- Variable name `AGENC_SKIP_SETUP`, honoured only when exactly `1`. Define it as a constant in `internal/config/config.go` beside the other env var names and add it to `ProtectedEnvVars`.
- Messages verbatim from the spec: the extended non-TTY error, and `No AgenC directory at <path>; nothing else to stop.`
- Never hardcode `~/.agenc`; use `config.GetAgencDirpath()` (repo CLAUDE.md).
- Behavioural change ⇒ E2E tests in `scripts/e2e-test.sh` (repo CLAUDE.md), using the helpers it documents; never pipe into `grep -q`.
- `make check` passes; `git commit -s`; Conventional Commits.

Review Focus
------------

- `server stop` with a missing directory must not create it (assert the path still does not exist afterwards).
- `AGENC_SKIP_SETUP=0` or empty: behaves as unset.
- A missing directory plus `AGENC_SKIP_SETUP=1` on a normal command (`config set`): the directory structure is created and the command succeeds without a git repo.

---

### Task 1: Skip setup by env var; server stop on a missing directory

**Files:**
- Modify: `cmd/config_init.go` (`ensureConfigured`), `cmd/server_stop.go`, `internal/config/config.go`, `internal/config/protected_env_vars.go`, docs per the spec
- Test: a Go unit test for the decision (extract `shouldSkipSetup(getenv func(string) string) bool` into `cmd/config_init.go` if that keeps the test free of TTY handling), and E2E tests in `scripts/e2e-test.sh`

- [ ] **Step 1: Failing tests.** Unit: `shouldSkipSetup` true only for `"1"`. E2E (new `--- Non-interactive setup ---` section), each against a fresh directory under the suite's temp area run with `AGENC_TEST_ENV=1 AGENC_DIRPATH=<fresh> ./_build/agenc ... </dev/null` (read how the suite already runs the binary against another directory near `guard_test_home`, around line 1835, and copy that pattern):
  - `server stop` on a missing directory exits 0, prints `No AgenC directory at`, and the directory still does not exist.
  - `config set terminalBackend tmux` (or another harmless key the suite already sets) on a fresh directory without `AGENC_SKIP_SETUP` exits 1 with `AGENC_SKIP_SETUP=1` named in the error.
  - The same with `AGENC_SKIP_SETUP=1` exits 0, and `config get` reads the value back.
  - Stop any server those commands auto-started (`server stop` with the same env) and leave nothing running.
- [ ] **Step 2: Run** the unit test (expect FAIL) — `go test ./cmd -run ShouldSkipSetup -count=1`.
- [ ] **Step 3: Implement** per the spec.
- [ ] **Step 4: Verify** — `make check`, then `make e2e` through the sanitised wrapper if this branch has it, otherwise run `make e2e` only via `env -u AGENC_MISSION_UUID -u AGENC_MISSION_SOURCE` with a PATH that has no `rex` (see the dispatch brief). Expect 0 failures.
- [ ] **Step 5: Commit** — `git commit -s -m "fix(cli): let setup be skipped with AGENC_SKIP_SETUP and keep server stop from running it"`
