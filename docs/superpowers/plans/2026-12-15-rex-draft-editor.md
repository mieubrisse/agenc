Rex Draft Editor Implementation Plan
====================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Side Draft under Rex opens the user's `$EDITOR`, proven by the Rex smoke test (issue #32).

**Architecture:** Inject captures `EDITOR` into `agenc.lua`'s env table; dispatch resolves its command word against the captured PATH and passes it to the draft split.

**Tech Stack:** Go, Lua generation, bash smoke.

**Spec:** `docs/superpowers/specs/2026-12-15-rex-draft-editor-design.md`

Global Constraints
------------------

- `EDITOR` written into agenc.lua only when non-empty, via `luaString`.
- Bare first word resolved with `exec.LookPath` against the dispatch PATH; unresolvable or absolute values pass through unchanged.
- No change under tmux; `vim` default unchanged.
- Smoke runs only through `make rex-smoke`; E2E only through `make e2e`.
- `git add` then `git commit -s` (never `-a` until #77 lands); Conventional Commits.

Review Focus
------------

- `EDITOR` containing quotes, spaces or Lua-special characters: agenc.lua still parses (`rex config check` passes in the smoke).
- `EDITOR` unset at inject: agenc.lua unchanged from today except nothing; draft falls back to `vim`.
- `EDITOR="code -w"`: resolved first word, args kept.
- Re-inject after changing `EDITOR`: the new value is used.

---

### Task 1: Editor through inject and dispatch, with the smoke check

**Files:** `internal/rex/keybindings.go`, `internal/rex/install.go`, `cmd/rex_dispatch.go`, their tests, `scripts/rex-smoke.sh`, `docs/rex.md`.

- [ ] **Step 1:** Go tests from the spec; see them fail.
- [ ] **Step 2:** Implement per the spec.
- [ ] **Step 3:** Smoke changes; `make rex-smoke` passes in full.
- [ ] **Step 4:** `make check` and `make e2e` pass.
- [ ] **Step 5:** Commit `fix(rex): open the user's EDITOR in Side Draft under Rex`.
