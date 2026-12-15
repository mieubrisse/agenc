Rex Inject Lists Keys Implementation Plan
=========================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `agenc rex inject` names every key it binds and warns that the keys apply in every Rex terminal (issue #34).

**Architecture:** A pure formatter over the `[]LuaBinding` inject already builds; Inject prints it; docs and help text say the same.

**Tech Stack:** Go, Cobra.

**Spec:** `docs/superpowers/specs/2026-12-14-rex-inject-lists-keys-design.md`

Global Constraints
------------------

- Line formats and the warning sentence exactly as in the spec's Design section.
- Output carries no ANSI escapes (repo CLAUDE.md).
- Every `--flag` and config key named in help text or docs must be real (`cmd/help_text_drift_test.go` enforces flags; config keys named: `tmuxKeybinding`, `paletteTmuxKeybinding`).
- `make check` passes; `git commit -s`; Conventional Commits subject.

Review Focus
------------

- Zero bindings (every key skipped): no warning header, no list.
- The `already up to date` path must list the keys too, so re-running inject shows them.

---

### Task 1: List the keys inject binds

**Files:**
- Modify: `internal/rex/install.go` (add `describeBindings`; print in `Inject` after line 735's branch)
- Modify: `cmd/rex_inject.go` (Long text), `docs/rex.md` (Using it section), regenerated `docs/cli/agenc_rex_inject.md`
- Test: `internal/rex/install_test.go`

**Interfaces:**
- Produces: `func describeBindings(bindings []LuaBinding) []string`

- [ ] **Step 1: Write failing tests**
  - `TestDescribeBindings`: input `[]LuaBinding{{RexKey: "ctrl+y"}, {RexKey: "ctrl+p", Command: "sideShell"}}`; want exactly `[]string{"  ctrl+y  opens the AgenC command palette", "  ctrl+p  runs the sideShell palette command"}`. Nil input returns an empty (len 0) slice.
  - Extend or add an Inject output test using the existing Inject test harness in `install_test.go` (read how `TestRexInjectCreatesInitOnlyWhenAbsent` drives `Inject` and captures `w`): output contains the warning sentence and a line for every binding in the generated params, on the first run and on a second, already-up-to-date run.
- [ ] **Step 2: Run** `go test ./internal/rex -run 'DescribeBindings|<your inject test>' -count=1` — expect FAIL (undefined / missing output).
- [ ] **Step 3: Implement** `describeBindings` and the print in `Inject`.
- [ ] **Step 4: Update docs** — `cmd/rex_inject.go` Long text sentence, `docs/rex.md` key list; then `make build` (regenerates docs/cli) and `make check`. Expect PASS.
- [ ] **Step 5: Commit** — `git commit -s -m "feat(rex): have agenc rex inject list the keys it takes over"`
