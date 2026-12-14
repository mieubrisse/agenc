Palette Neutral Wording Implementation Plan
===========================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** No builtin palette title or description names tmux (issue #39).

**Architecture:** Reword three strings in `BuiltinPaletteCommands`; pin it with a test.

**Tech Stack:** Go.

**Spec:** `docs/superpowers/specs/2026-12-14-palette-neutral-wording-design.md`

Global Constraints
------------------

- The three new descriptions, verbatim from the spec.
- Only `Title` and `Description` change; `Command` strings are untouched.
- `make check` passes; `git commit -s`, Conventional Commits subject.

Review Focus
------------

- A future builtin with "tmux" in its title or description: the new test must fail (pinned by the test itself; positive control below).

---

### Task 1: Neutral builtin descriptions

**Files:**
- Modify: `internal/config/agenc_config.go:115,121,127`
- Test: `internal/config/agenc_config_test.go`

- [ ] **Step 1: Write the failing test** `TestBuiltinPaletteTextNamesNoTerminalBackend`: for every entry in `BuiltinPaletteCommands`, fail if `strings.ToLower` of the dereferenced `Title` or `Description` (when non-nil) contains `"tmux"`, naming the command. Positive control in the same test: assert the check function reports `"Attach a mission to this tmux session"` as a violation, so the test provably can fail.
- [ ] **Step 2: Run it to verify it fails** — `go test ./internal/config -run TestBuiltinPaletteTextNamesNoTerminalBackend -count=1`; expected FAIL naming attachMission/detachMission (and sideShell only if its text contains tmux; it does not, so it is changed for wording only).
- [ ] **Step 3: Replace the three descriptions** with the spec's text.
- [ ] **Step 4: Run tests** — the focused test, then `make check`; expected PASS.
- [ ] **Step 5: Commit** — `git commit -s -m "fix(palette): describe builtins in words true under tmux and Rex"`
