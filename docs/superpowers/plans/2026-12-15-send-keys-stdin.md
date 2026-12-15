send-keys stdin Implementation Plan
===================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `mission send-keys` never blocks on stdin when keys are passed (issue #67).

**Architecture:** A pure helper decides the key list from positional keys and stdin. The command calls it.

**Tech Stack:** Go, bash E2E.

**Spec:** `docs/superpowers/specs/2026-12-15-send-keys-stdin-design.md`

Global Constraints
------------------

- Stdin is read only when no keys are given, or at a key that is exactly `-`.
- 1 MiB limit kept; trailing newlines trimmed as today.
- Help text names only real flags, and examples match the behaviour (`cmd/help_text_drift_test.go`).
- E2E only via `make e2e`; `git add` then `git commit -s`; Conventional Commits; never `--no-verify`.

Review Focus
------------

- Keys given with a never-closing stdin: no read at all.
- `-` with an empty pipe.
- `-` when stdin is a terminal.
- The `rex-smoke` send-keys checks (`scripts/rex-smoke.sh` 7c) still pass. They pass keys, so they no longer read stdin.

---

### Task 1: Stdin only when asked

**Files:** `cmd/mission_send_keys.go`, a new `cmd/mission_send_keys_test.go` (or the existing one), `scripts/e2e-test.sh`, `internal/claudeconfig/adjutant_claude.md`, and the regenerated docs/cli.

- [ ] **Step 1:** Go tests and E2E checks from the spec. See them fail on the current code.
- [ ] **Step 2:** Implement the helper and wire it in. Update the help text and the Adjutant line.
- [ ] **Step 3:** `make check`, `make e2e` (0 failed) and `env -u REX_SERVER make rex-smoke` all pass.
- [ ] **Step 4:** Commit `fix(cli)!: read send-keys stdin only with no keys or at -`.
