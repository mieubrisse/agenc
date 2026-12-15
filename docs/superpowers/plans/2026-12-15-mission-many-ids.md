Mission Many IDs Implementation Plan
====================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `mission stop|archive|rm a b` acts on both missions (issue #25).

**Architecture:** Per-argument loop over each command's existing single-ID path; failures collected, non-zero exit if any.

**Tech Stack:** Go, bash E2E.

**Spec:** `docs/superpowers/specs/2026-12-15-mission-many-ids-design.md`

Global Constraints
------------------

- No change to the no-argument picker path.
- Command output carries no ANSI (CLAUDE.md).
- E2E only through `make e2e`; `git commit -s`; Conventional Commits.

Review Focus
------------

- Duplicate IDs (`a a`): acting twice must not error confusingly (state the behaviour in the report).
- A full UUID and a short ID for the same mission.
- `rm` of an already-archived mission among others.

---

### Task 1: Per-argument handling

**Files:** `cmd/mission_stop.go`, `cmd/mission_archive.go`, `cmd/mission_rm.go` (those that fail), `scripts/e2e-test.sh`, `internal/claudeconfig/adjutant_claude.md`.

- [ ] **Step 1:** E2E checks per spec; run `make e2e` and record which commands fail.
- [ ] **Step 2:** Fix those commands per the spec.
- [ ] **Step 3:** Update the Adjutant prompt.
- [ ] **Step 4:** `make check` and `make e2e` pass.
- [ ] **Step 5:** Commit `fix(cli): act on every mission ID given to mission stop, archive and rm`.
