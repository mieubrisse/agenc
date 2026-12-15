Stop Sweep by Directory Implementation Plan
===========================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `agenc server stop` stops only servers that belong to its own AgenC directory (issue #73).

**Architecture:** The orphan sweep identifies a directory's servers as the holders of that directory's `server.lock`, found with `lsof`, instead of every process run from the same binary.

**Tech Stack:** Go, lsof, bash E2E.

**Spec:** `docs/superpowers/specs/2026-12-15-stop-sweep-by-directory-design.md`

Global Constraints
------------------

- The sweep never kills a process that does not hold this directory's lock file and whose command line lacks ` server run`.
- Any failure to enumerate (no lsof, error, empty) means no sweep, never a broader one.
- E2E runs only through `scripts/e2e-env.sh` (`make e2e` on a main that has it).
- `git commit -s`; Conventional Commits.

Review Focus
------------

- Two directories, one binary: stopping one leaves the other running (the reproduction).
- PID file names a dead process while this directory's server runs: the sweep still stops it.
- `lsof` unavailable: stop still stops the PID-file server and sweeps nothing.
- Lock file path containing spaces.

---

### Task 1: Directory-scoped sweep

**Files:**
- Modify: `internal/server/process.go`, every caller of `StopServer`
- Test: `internal/server/process_test.go` (or the existing test file for process.go), `scripts/e2e-test.sh`
- Docs: `docs/system-architecture.md` if it describes the sweep

- [ ] **Step 1:** Write the Go test from the spec's Tests section; run it and see it fail.
- [ ] **Step 2:** Write the E2E section; run `make e2e` and see that check fail on the current code.
- [ ] **Step 3:** Change `findOrphanServerPIDs(lockFilepath string, excludePIDs map[int]bool) []int` and `StopServer(pidFilepath, lockFilepath string) error` per the spec; update callers.
- [ ] **Step 4:** `make check` and `make e2e` pass.
- [ ] **Step 5:** Commit `fix(server): sweep only servers that hold this directory's lock on server stop`.
