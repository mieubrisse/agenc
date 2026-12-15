Rex Mission Block Label Implementation Plan
===========================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Under Rex, the mission's Claude block is labelled `Mission Claude <short-id>` (issue #30).

**Architecture:** One best-effort `rex block rename` in the Rex backend's `CreatePoolWindow`.

**Tech Stack:** Go, bash smoke.

**Spec:** `docs/superpowers/specs/2026-12-15-rex-mission-block-label-design.md`

Global Constraints
------------------

- Label exactly `Mission Claude <short-id>`, passed through `sanitizeLabel`.
- Rename failure never fails window creation; it is logged.
- No tmux change.
- Smoke only via `make rex-smoke`; E2E only via `make e2e`; `git add` then `git commit -s`; Conventional Commits.

Review Focus
------------

- The rename runs against the block just created, not the focused block. REX_BLOCK on the server must not redirect it.
- Mission resume and reload paths, which also call `CreatePoolWindow` (`internal/server/missions.go` ~892 and ~1559), get the label too.
- The window label and status emoji are unaffected.

---

### Task 1: Label the block

**Files:** `internal/rex/backend.go`, its tests, `scripts/rex-smoke.sh`, `docs/rex.md`.

- [ ] **Step 1:** Go test and smoke check from the spec. See them fail.
- [ ] **Step 2:** Implement.
- [ ] **Step 3:** `make check`, `make e2e` (0 failed) and `env -u REX_SERVER make rex-smoke` all pass.
- [ ] **Step 4:** Commit `feat(rex): label the mission's Claude block`.
