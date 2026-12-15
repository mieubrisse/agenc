Pre-commit Index Implementation Plan
====================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `git commit -a` works with the repo's pre-commit hook, and the hook's checks see what is being committed (issue #77).

**Architecture:** The hook keeps `GIT_INDEX_FILE` for its own git calls only; membership tests stop piping into `grep -q`.

**Tech Stack:** bash, git, make.

**Spec:** `docs/superpowers/specs/2026-12-15-pre-commit-index-design.md`

Global Constraints
------------------

- `go test` and `make` still run with `GIT_DIR`, `GIT_INDEX_FILE`, `GIT_WORK_TREE`, `GIT_OBJECT_DIRECTORY` and `GIT_ALTERNATE_OBJECT_DIRECTORIES` unset.
- No `cmd | grep -q` pipe anywhere in the hook.
- bash 3.2 compatible.
- The test never touches the real repo's index or hooks; it works in `mktemp -d`.

Review Focus
------------

- Plain `git commit` (no `-a`): unchanged behaviour.
- `git commit -a` with a new `internal/` directory created by a tracked-file move: the architecture check sees it.
- A relative `GIT_INDEX_FILE`: still resolves, since the hook runs at the top level.

---

### Task 1: Hook fix and test

**Files:** Modify `.githooks/pre-commit`, `Makefile`; Create `scripts/pre-commit-hook-test.sh`.

- [ ] **Step 1:** Write the test; run it against the current hook and see (a) and (c) fail.
- [ ] **Step 2:** Fix the hook per the spec.
- [ ] **Step 3:** Wire the test into `make check`; `make check` passes.
- [ ] **Step 4:** Commit `fix(hooks): let the pre-commit hook read the index git is committing`, using `git commit -s -a` itself as the final proof.
