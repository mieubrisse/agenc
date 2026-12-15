E2E Sanitised Environment Implementation Plan
=============================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `make e2e` runs in a sanitised environment with a per-checkout lock (issue #38).

**Architecture:** A bash wrapper, `scripts/e2e-env.sh`, owns the sanitising and the lock; `make e2e` runs the old recipe (renamed `e2e-unsandboxed`) through it. A shell test script pins the wrapper's behaviour.

**Tech Stack:** bash 3.2 (macOS /bin/bash) and GNU make; both must work on macOS and the ubuntu CI runner.

**Spec:** `docs/superpowers/specs/2026-12-14-e2e-sanitised-env-design.md`

Global Constraints
------------------

- Refusal message verbatim from the spec: `another make e2e is already running in this checkout (pid N); wait for it or stop it`.
- Opt-in variable name: `AGENC_E2E_REX_LIVE=1`.
- Scripts must run under macOS's bash 3.2 (no `mapfile`, no `${var,,}`, no associative arrays) and under Linux bash.
- Never pipe into `grep -q` in e2e scripts (repo CLAUDE.md, SIGPIPE under pipefail).
- No `rm -rf` on any path not created by the script itself in this run; clean up with the trap only.
- `git commit -s`; Conventional Commits subject.

Review Focus
------------

- A PATH entry that is a relative path or does not exist: kept as-is, no error.
- PATH entries containing spaces.
- The wrapper killed by SIGINT/SIGTERM: lock released.
- `make e2e` invoked with a test-env from an earlier crashed run: behaviour unchanged from today (the old recipe handles it).

---

### Task 1: The wrapper, its test, and the Makefile hook

**Files:**
- Create: `scripts/e2e-env.sh`, `scripts/e2e-env-test.sh` (both executable)
- Modify: `Makefile` (e2e targets, around line 225), `CLAUDE.md` (E2E tests section, one sentence), `docs/system-architecture.md` (one sentence only if it describes `make e2e`)

- [ ] **Step 1: Write `scripts/e2e-env-test.sh`** covering the six behaviours in the spec's Design bullet list, each a named check that prints PASS/FAIL and the script exits non-zero on any FAIL. Use `mktemp -d` fixtures; the "lock held" case starts a wrapper running `sleep 5` in the background, waits until the lock dir's PID file exists, then runs a second wrapper and checks exit 1 plus the message.
- [ ] **Step 2: Run it** — `bash scripts/e2e-env-test.sh` — expect FAIL (wrapper missing).
- [ ] **Step 3: Implement `scripts/e2e-env.sh`** per the spec.
- [ ] **Step 4: Run it** — expect all PASS, on macOS bash 3.2 (`/bin/bash scripts/e2e-env-test.sh`).
- [ ] **Step 5: Hook into the Makefile** per the spec, run `make e2e` from this shell (dangerouslyDisableSandbox: true, 600000 ms timeout; it takes several minutes). The caller's shell has `AGENC_MISSION_UUID`, `AGENC_MISSION_SOURCE` and a real `rex` on PATH: that is the case under test. Expected: the suite's summary shows 0 failures. Record the summary line in the report.
- [ ] **Step 6: Docs and commit** — `git commit -s -m "test(e2e): run make e2e in a sanitised environment under a per-checkout lock"`.
