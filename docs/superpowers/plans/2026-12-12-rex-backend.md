# Rex Terminal Backend (M2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** With `terminalBackend: rex` set, AgenC missions run as native Rex tabs. No tmux is involved. Attach and detach move a mission's tab between the caller's Rex session and a parking session, and tabs carry AgenC titles.

**Architecture:**
- **New package:** `internal/rex` implements `terminal.Backend` (from M1, `internal/terminal/terminal.go`) by running the `rex` CLI through a command-runner seam. This mirrors `internal/tmux/backend.go`.
- **Backend selection:** a new config key, `terminalBackend` (`tmux` | `rex`, default `tmux`), decides which backend `NewServer` builds.
- **Caller identity:** this becomes backend-neutral. The three mission endpoints accept an optional `calling_pane`, which the server resolves to a session through a new `SessionOfPane` backend method.
- **Wrapper pane ID:** the wrapper reports `$REX_BLOCK` as its pane ID when `$TMUX_PANE` is empty.

**Tech Stack:** Go 1.25.6, the `rex` CLI (server 1.0.1, API revision 31), `make check`.

**Spec:**
- Epic swade1987/agenc#1 (SC1 native tab, SC2 titles, SC5 attach and detach keep the mission running).
- Issues #5 and #6, including the M1 review's design notes on #5.
- Rex probe findings: `rex-capabilities.md`. Copy it to `docs/research/rex-capabilities-2026-12-12.md` in Task 1, so the facts this plan cites travel with the repo.

## Global Constraints

- tmux behaviour is unchanged. `make check` and `make e2e` pass (the tmux e2e suite).
- `internal/server` never runs `rex` or `tmux` directly. `TestNoTmuxExecInServerPackage` stays green, and its scan extends to the literal `"rex"`.
- Pane IDs are stored as Rex returns them (`block:<uuid>`) in the existing `missions.tmux_pane` column. There is no schema change in M2.
- Rex sessions are named by **label**. The pool is a session labelled `config.GetPoolSessionName(agencDirpath)`, which makes it namespaced like tmux's pool. `SessionOfPane` returns the session's label, or its ID when it has no label. `EnsureSession(name)` creates `rex new <name>` only when no session has that label.
- Never use Rex Remote Control actions (`client.*`). It is off, and it is the user's setting.
- Probe facts this plan relies on, from `rex-capabilities.md`, each exercised:
  - `rex window move W -s FROM --to S [--focus]` keeps the window, block, PID and scrollback.
  - A block closes when its program exits, unless that happens within 250 ms.
  - `rex whoami --json` reports the session of `REX_BLOCK`.
  - `rex block call -b B process` gives the child PID.
  - `rex block ls --json` has no PID.
  - `rex window rename` sets a label that the program's OSC 2 title does not override in server data.
  - `rex send-key` takes US key names (`enter`, `ctrl+c`).
- Every `rex` call passes `--autostart=false`, so AgenC never starts a Rex server. This mirrors the tmux server-ownership rule.
- Commits use `git commit -s` and Conventional Commits subjects that reference #5 or #6.

## Review Focus

1. **Showing an already-shown window in another session moves it.** This is the multi-session detach case in the #5 notes. A `HideWindow` on a pane that is not in that session returns nil: the window is already where hide would put it. Task 3 test.
2. **Respawn gives a new block ID.** The window must survive the gap between the old wrapper exiting and the new one starting. Task 4 creates the replacement block before stopping the old wrapper, and the replacement waits for the old PID to exit. Test: a fake runner sees the new block created before `beforeRespawn`, and the old block is closed or gone afterwards.
3. **Rex not installed or not running.** `RequireRunning` returns an error naming Rex. Queries degrade to empty or false, the way tmux's do. Task 2 tests with a runner that fails.
4. **A user's own (non-mission) blocks** in a session must not confuse `LinkedSessions` or `ListMissionPanes`. The server only looks up mission pane IDs, so including them is harmless. A test shows an unknown block leaves attached-ness unchanged.
5. **The heartbeat overwriting a respawned block ID.** After a reload the new wrapper heartbeats its own `$REX_BLOCK`, the same ID the reload persisted. Task 5 test: the wrapper's reported pane equals `REX_BLOCK` when `TMUX_PANE` is empty.

---

### Task 1: Interface additions and Rex test fixtures

**Files:**
- Modify:
  - `internal/terminal/terminal.go`: add `SessionOfPane(paneID string) (string, error)`, and change `ListMissionPanes()` to `ListMissionPanes(withPIDs bool)`. When `withPIDs` is false, `PID` may be 0.
  - `internal/terminal/fake.go`, `internal/tmux/backend.go`. tmux's `SessionOfPane` runs `display-message -p -t %<id> '#{session_name}'`, and tmux ignores `withPIDs`.
  - The server callers. `session_scanner.go` passes `false`, and `pane_reconcile.go` passes `true`.
- Create: `docs/research/rex-capabilities-2026-12-12.md`, a copy of the probe findings.
- Create: `internal/rex/testdata/*.json`. These are real outputs captured from the local Rex server against a throwaway session labelled `agenc-fixture-<random>`, killed afterwards. Capture: `rex whoami --json`, `rex ls --json`, `rex window ls -s S --json`, `rex block ls -s S --json`, `rex window new ... --json`, `rex block inspect B --json`, `rex block call -b B process`.
- Also fix the parked M1 nits: the `PaneInfo` doc should say "a mission pane", and the `ListMissionPanes` comment wrap in `internal/tmux/backend.go`.

- [ ] Write a test: `Fake.SessionOfPane` returns the session showing the pane, or the pool name when the pane is not shown.
- [ ] Write a test: tmux `SessionOfPane` issues `display-message -p -t %42 #{session_name}` through the `run` seam.
- [ ] Implement the changes, then run `make check`. Commit: `feat(terminal): add SessionOfPane and optional PIDs for mission panes (#5)`.

### Task 2: Rex backend: lifecycle and queries

**Files:**
- Create: `internal/rex/backend.go`, `internal/rex/backend_test.go`.
- Modify: `docs/system-architecture.md` (the new `internal/rex/` package).

**Interfaces:**
- `func NewBackend(poolSessionName string, logger interface{ Printf(string, ...any) }) *Backend` with an unexported `run func(args ...string) ([]byte, error)` seam. Every `rex` invocation gets `--autostart=false`.
- Methods in this task:

| Method | Behaviour |
|---|---|
| `Name` | `"rex"` |
| `RequireRunning` | `rex whoami --json` exits 0, or an error naming Rex |
| `EnsurePool` and `EnsureSession(name)` | `rex ls --json`, and if no session has that label, `rex new <label>` |
| `CreatePoolWindow(windowName, command)` | `rex window new -s <pool> <windowName> --focus=false --json -- sh -c <command>`, returning the new block ID |
| `DestroyWindow` | close the window containing the block |
| `PaneExists` | `rex block inspect` succeeds |
| `PaneInSession` | the block's session matches by label or ID |
| `SessionOfPane` | label, or ID when there is no label |
| `ListMissionPanes(withPIDs)` | every block in every session, with PIDs from `block call process` only when `withPIDs` is set |
| `LinkedSessions` | each block shown in a non-pool session maps to that one session |

- Parsers are pure functions, tested against the Task 1 fixtures.

- [ ] Write the tests:
  - `TestCreatePoolWindowArgs`: the recorded argv equals the expected `rex --autostart=false window new ...` and the returned ID is parsed from the fixture.
  - `TestLinkedSessionsFromFixtures`: a block in the pool session is absent, and a block in session "work" maps to `["work"]`.
  - `TestQueriesDegradeWhenRexFails`: the runner always errors, so `PaneExists` is false, `LinkedSessions` is empty, `ListMissionPanes` is empty, and `RequireRunning` returns an error containing "rex".
- [ ] Implement, then run `go test ./internal/rex/` and `make check`. Commit: `feat(rex): Rex backend lifecycle and queries (#5)`.

### Task 3: Rex backend: show, hide, focus, title, keys

**Files:** `internal/rex/backend.go`, `internal/rex/backend_test.go`, `internal/rex/keys.go`, `internal/rex/keys_test.go`.

- `ShowWindow(pane, session, focus)` resolves the window, then `rex window move W --to <session> [--focus]`.
- `HideWindow(pane, session)` moves the window to the pool. It returns nil when the pane is not currently in `session` (Review Focus 1).
- `FocusWindow` is `rex window focus W` in that session.
- `SetTitle(pane, title)` uses a sole-block guard: the window holds exactly one block, then `rex window rename`. It returns `(false, nil)` when declined.
- `KillOtherPanesInWindow` closes every other block in the window.
- `SendKeys(pane, keys)` translates tmux key names with `translateKey(tmuxName string) (rexName string, literal bool)`:
  - `Enter`→`enter`, `Escape`→`escape`, `Tab`→`tab`, `BSpace`→`backspace`, `C-<x>`→`ctrl+<x>`, `Up/Down/Left/Right`→lowercase.
  - Any other string is literal text, sent with `rex send -b B <text>`.
  - Keys go in order, through `rex send-key -b B <name>`.

- [ ] Write the tests:
  - `TestTranslateKey` covers each table entry, plus `"hello"`, which is literal.
  - `TestHideWindowNotInSessionIsNoop`.
  - `TestShowWindowMovesWithFocusFlag`.
  - `TestSetTitleDeclinesWithTwoBlocks`.
- [ ] Implement, then run `make check`. Commit: `feat(rex): show, hide, focus, title and key translation (#5)`.

### Task 4: Rex backend: respawn

**Files:** `internal/rex/backend.go`, `internal/rex/backend_test.go`.

`RespawnPane(pane, command, beforeRespawn)` runs these steps in order:
1. Check the pane exists, and fail with the same "no longer exists" wording tmux uses.
2. Read the old child PID with `block call process`.
3. Create a replacement block in the same window, running `sh -c 'while kill -0 <oldpid> 2>/dev/null; do sleep 0.1; done; exec <command>'`. Use `session.new_block` and `session.move_block` beside the old block, through `rex api call`; this emulation was exercised in the probe.
4. Call `beforeRespawn`. On error, close the replacement block and return the error.
5. Close the old block if it is still present, which it normally won't be, because it exits with the wrapper.
6. Return the replacement block ID.

- [ ] Write the tests:
  - `TestRespawnCreatesReplacementBeforeStopping`: the recorded order is create, then beforeRespawn, and the new ID is returned.
  - `TestRespawnStopFailureClosesReplacement`.
- [ ] Implement, then run `make check`. Commit: `feat(rex): respawn by replacement block (#5)`.

### Task 5: Backend-neutral caller identity and backend selection

**Files:**
- `internal/config/agenc_config.go`. Add the `terminalBackend` key and follow the repo's `config-key-checklist` skill for the CLI, README and architecture-doc updates.
- `internal/server/server.go`: `NewServer` builds `rex.NewBackend` when the key is `rex`, otherwise tmux. The key is read at server start; document that changing it needs `agenc server stop`.
- `internal/server/missions.go`: the create, attach and detach request bodies gain `CallingPane string \`json:"calling_pane"\``. When `TmuxSession` is empty and `CallingPane` is set, the session is `s.terminal.SessionOfPane(CallingPane)`. The "is required" validation accepts either field.
- `cmd/mission_helpers.go` plus the attach, detach and new commands: when there's no tmux session, send `calling_pane=$REX_BLOCK`.
- `internal/wrapper/wrapper.go`: the pane ID is `TMUX_PANE` without `%`, or `REX_BLOCK` when that is empty.
- `internal/config/protected_env_vars.go`, if a new `AGENC_*` variable appears. None is planned.
- `TestNoTmuxExecInServerPackage`: also flag the literal `"rex"`.

- [ ] Write the tests:
  - `TestAttachResolvesSessionFromCallingPane`: Fake, `tmux_session` empty, `calling_pane` set, and the mission shown in the Fake's session for that pane.
  - `TestAttachRequiresSessionOrPane`.
  - `TestWrapperPaneIDPrefersTmuxThenRexBlock`, table-driven over the env.
  - `TestNewServerSelectsRexBackend`.
  - The config round-trip test, per the checklist.
- [ ] Implement, then run `make check`. Commit: `feat: select the Rex backend and resolve callers by pane (#6)`.

### Task 6: Live Rex smoke check

**Files:** create `scripts/rex-smoke.sh`. It's a manual tool, not in `make e2e`: CI has no Rex. #11 turns it into a harness.

Against the local Rex server, using the test env (`make test-env`, `terminalBackend: rex` in `_test-env/config/config.yml`) and the session labels `agenc-<ns>` and `agenc-<ns>-pool`:
1. Create a caller session with `rex new`.
2. Inside it, run `_build/agenc-test mission new --blank` via `rex run -s <caller> -- ...`.
3. Assert that a window labelled with the mission's short ID or title exists in the caller session, and that `rex block call ... process` shows the wrapper.
4. Detach. Assert the window is in the pool session and the PID is unchanged.
5. Attach again. Assert it's back in the caller session.
6. `mission reload`. Assert there's a new block ID and the mission's `tmux_pane` was updated.
7. `mission stop`. Assert the window is gone.
8. Clean up only the sessions with this namespace's labels.

- [ ] Run it. Paste its PASS/FAIL lines into the task report and the PR. Commit: `test(rex): live smoke script for the Rex backend (#5)`.
