Rex Background Failures Implementation Plan
===========================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A background palette command that fails within 3 seconds under Rex raises its error in Rex (issue #33).

**Architecture:** `startDetachedToLog` waits a grace period for the child before detaching, and turns an early non-zero exit into an error, which the existing `agenc.lua` path raises.

**Tech Stack:** Go, bash E2E.

**Spec:** `docs/superpowers/specs/2026-12-15-rex-surface-background-failures-design.md`

Global Constraints
------------------

- Grace 3 seconds; message `<command name> failed: <text>`; stack-frame lines (` --- at `) removed; joined with `; `; capped at 300 characters; fallback `exit status N; see <palette log path>`.
- A command still running at the end of the grace period is detached exactly as today.
- No change under tmux.
- E2E only through `make e2e`; `git commit -s` after `git add`, never `commit -a` (#77).

Review Focus
------------

- A command that writes a lot then fails: only its own appended text is quoted, capped.
- Two dispatches writing to the palette log at once: a message may include the other's lines; acceptable, but must not crash or block.
- The child exits between the grace timer and the detach: no zombie, no double wait.
- The command name, not argv, appears in the message, so no mission UUID-shaped noise is required to read it.

---

### Task 1: Wait-then-detach in Rex dispatch

**Files:** Modify `cmd/rex_dispatch.go`; tests in `cmd/rex_dispatch_test.go`; `scripts/e2e-test.sh` if dispatch runs there; `docs/rex.md` if it describes background commands.

- [ ] **Step 1:** Write the Go tests from the spec; see them fail.
- [ ] **Step 2:** Implement per the spec; thread the command name into the start function.
- [ ] **Step 3:** E2E check per the spec, or a recorded reason it cannot run.
- [ ] **Step 4:** `make check` and `make e2e` pass.
- [ ] **Step 5:** Commit `fix(rex): raise a background palette command's early failure in Rex`.
