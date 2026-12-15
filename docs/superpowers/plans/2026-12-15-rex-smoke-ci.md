Rex Smoke CI Implementation Plan
================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** CI runs `make rex-smoke` on every pull request (issue #11).

**Architecture:** A second job in `.github/workflows/e2e.yml`.

**Tech Stack:** GitHub Actions, Homebrew cask `rex-app`.

**Spec:** `docs/superpowers/specs/2026-12-15-rex-smoke-ci-design.md`

Global Constraints
------------------

- Every `uses:` pinned to the full SHA already used in the file, with its version comment.
- No secrets, no Claude install.
- Conventional Commits, `git commit -s`.

Review Focus
------------

- The cask install fails or needs interaction on the runner: the step must fail visibly, not hang.
- `actionlint` passes on the workflow.

---

### Task 1: rex-smoke job

**Files:** Modify `.github/workflows/e2e.yml`.

- [ ] **Step 1:** Add the job and header paragraph per the spec.
- [ ] **Step 2:** `actionlint .github/workflows/e2e.yml` passes (install with brew if missing).
- [ ] **Step 3:** Commit `ci: run the Rex smoke test against a private Rex server on pull requests`. The first CI run on the pull request is the verification.
