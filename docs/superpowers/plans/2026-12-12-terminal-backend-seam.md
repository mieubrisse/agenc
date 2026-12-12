# Terminal Backend Seam (M1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every tmux operation the AgenC *server* performs goes through one `terminal.Backend` interface, with today's behaviour as its tmux implementation. Nothing a user sees changes.

**Architecture:** Add a new package, `internal/terminal`, that holds only the interface and its types. The tmux implementation lives in the existing `internal/tmux` package as `Backend`, which takes the pool session name and a logger. `Server` gets a `terminal terminal.Backend` field, set in `NewServer`. Every server file that runs `exec.Command("tmux", ...)` today calls that field instead. Mission logic stays in `internal/server`: unlink-target resolution, attached-mission counting, and title choice. Only terminal I/O moves.

**Tech Stack:** Go 1.25.6 (`go.mod`), the tmux CLI, and the repo's `make check` and `make e2e`.

**Spec:** Epic swade1987/agenc#1 ("Design" section) and issue #4. This plan narrows #4 to the server. The wrapper's tab colours (`internal/wrapper/tmux.go`) and the CLI's caller resolution and keybindings (`cmd/`, `internal/tmux/keybindings.go`) get their own seams in M3 and M4. Rex handles both of those in a completely different way (the program emits its own status, and keys live in a Lua config), so an interface designed now would be guesswork.

## Global Constraints

- No behaviour change. `make check` and `make e2e` pass with the same results as on `main`.
- Pane IDs are stored without `%` (tmux `%42` is stored as `"42"`). The tmux backend adds and strips the `%`. Callers pass and receive stored-form IDs.
- AgenC never creates the tmux server. Session creation goes through `tmux.NewSessionCommand` (the AST guard `TestOnlyServerOwnershipBuildsServerCreatingCommands` must stay green).
- Exact-match session targets (`"="+name`) are kept everywhere they are used today.
- A new `internal/` package means `docs/system-architecture.md` is updated in the same commit, at file-path level only (enforced by the pre-commit hook).
- Commits: `git commit -s`, Conventional Commits subjects that reference `#4`.

## Review Focus

1. **Reload must keep the mission's pane ID valid.** tmux respawns in place, so `RespawnPane` returns the same ID. The server must still persist whatever ID comes back, because the Rex backend will return a new one. Task 3 test: a fake backend returning a different ID leaves the DB holding the new ID.
2. **The tmux server is not running.** Every query that returned an empty result on failure (`getLinkedPaneIDs`, `getLinkedPaneSessions`, `listPoolPaneIDs`, `isPaneInSession`) must still degrade to empty or false, not to an error that blocks list, search or idle-timeout. Task 2 tests run each parser on empty output. Task 3 tests a fake backend that returns errors.
3. **Popup and placeholder panes in `list-panes -a` output.** Lines that don't have exactly two fields are skipped today and must still be skipped. Task 2 parser tests include a malformed line.
4. **`RespawnPane` must restore `remain-on-exit off` even when the stop callback fails.** Today a `defer` does this. Task 2 keeps it, and the test asserts that the restore command is issued on the error path, using the command-runner seam.
5. **The ownership AST guard must still find every server-creating command.** Moving code into `internal/tmux` must not hide a `new-session` string from `TestOnlyServerOwnershipBuildsServerCreatingCommands`. Task 2 runs that test explicitly.

---

### Task 1: The `terminal.Backend` interface

**Files:**
- Create: `internal/terminal/terminal.go`
- Create: `internal/terminal/fake.go` (an in-memory `Fake` for server unit tests. It goes in the non-test file so other packages' tests can import it.)
- Test: `internal/terminal/fake_test.go`
- Modify: `docs/system-architecture.md` (new `internal/terminal/` package entry, plus the directory tree)

**Interfaces:**
- Produces:

```go
package terminal

// PaneInfo is a pane in the pool session and the PID of its root process.
type PaneInfo struct {
	PaneID string // stored form (tmux: "42", no "%")
	PID    int
}

// Backend is every terminal operation the AgenC server performs.
type Backend interface {
	Name() string                                   // "tmux"
	RequireRunning() error                          // server precondition (tmux.RequireRunningServer)
	EnsurePool() error                              // create the pool session if missing
	EnsureSession(name string) error                // create a detached user session if missing (stash pop)
	CreatePoolWindow(windowName, command string) (paneID string, err error)
	DestroyWindow(paneID string) error              // window containing paneID
	KillOtherPanesInWindow(keepPaneID string)       // best-effort side-pane cleanup, logs failures
	PaneInSession(paneID, session string) bool      // false on any failure
	ListPoolPanes() ([]PaneInfo, error)
	LinkedSessions() (map[string][]string, error)   // paneID -> sorted non-pool sessions showing it
	ShowWindow(paneID, session string, focus bool) error // tmux: link-window (+ select-window when focus)
	HideWindow(paneID, session string) error             // tmux: unlink-window
	SetTitle(paneID, title string) (applied bool, err error) // applied=false when pane is not sole pane
	SendKeys(paneID string, keys []string) error         // tmux key names
	RespawnPane(paneID, command string, beforeRespawn func() error) (newPaneID string, err error)
}
```

- `Fake` implements `Backend` in memory: sessions map to windows, windows map to panes. It records calls (`Calls []string`), and has settable `Err map[string]error` keyed by method name and `RespawnNewID string`.

- [ ] **Step 1: Write `TestFakeShowHideRoundTrip` and `TestFakeLinkedSessionsExcludesPool`.**
  - The first test asserts that after `CreatePoolWindow("abc","cmd")` and `ShowWindow(id,"agenc",true)`, `LinkedSessions()[id] == []string{"agenc"}`, and that after `HideWindow(id,"agenc")` the map has no key `id`.
  - The second asserts that a pane only in the pool is absent from `LinkedSessions()`.
- [ ] **Step 2: Run `go test ./internal/terminal/`.** Expected: FAIL (package or types undefined).
- [ ] **Step 3: Implement the interface and `Fake`.**
- [ ] **Step 4: Run `go test ./internal/terminal/`.** Expected: PASS.
- [ ] **Step 5: Update `docs/system-architecture.md`, then run `make check` (sandbox disabled) and commit.** Expected output: `✓ Tests passed`. Commit message: `feat(terminal): add the terminal backend interface (#4)`.

### Task 2: tmux implementation of `Backend`

**Files:**
- Create: `internal/tmux/backend.go`
- Test: `internal/tmux/backend_test.go`
- Modify: `docs/system-architecture.md` (`internal/tmux/` entry: now also the server's tmux backend)

**Interfaces:**
- Consumes: `terminal.Backend` and `terminal.PaneInfo` (Task 1).
- Produces: `func NewBackend(poolSessionName string, logger interface{ Printf(string, ...any) }) *Backend`, which satisfies `terminal.Backend`.
  - It uses an unexported `run func(args ...string) ([]byte, error)` field, defaulting to `exec.Command("tmux", args...).CombinedOutput` or `.Output` to match each current call. This field is the seam tests replace.
  - Pure parsers, unit-tested:
    - `parsePaneSessions(output, poolSessionName string) map[string][]string`
    - `parsePanePIDs(output string) []terminal.PaneInfo`
    - `findWindowIndex(output, paneID string) string` (`""` when the pane is absent)

Each method body is moved, not rewritten, from the current server function. Keep their comments, especially the reasons:

| Backend method | Moved from |
|---|---|
| `EnsurePool` | `pool.go` `ensurePoolSession` + `tmuxSessionExists` (args `-d -s <pool> -x 200 -y 50`) |
| `EnsureSession` | `handle_stash.go` `ensureTmuxSessionsForRestore` loop body (args `-d -s <name>`) |
| `CreatePoolWindow` | `pool.go` `createPoolWindow` (keep the `allow-rename off` chained command and the comment about GitHub issue #5) |
| `DestroyWindow` | `destroyPoolWindow` |
| `KillOtherPanesInWindow` | `killExtraPanesInWindow` |
| `PaneInSession` | `isPaneInSession` |
| `ListPoolPanes` | `listPoolPanesWithPIDs` (`pane_reconcile.go`). `listPoolPaneIDs` becomes the IDs of this. |
| `LinkedSessions` | `getLinkedPaneSessions` |
| `ShowWindow` | `linkPoolWindowByPane`, then `focusPaneInSession` when `focus` |
| `HideWindow` | `unlinkPoolWindowByPane` |
| `SetTitle` | `server/tmux.go` `isSolePaneInTmuxWindow` + the `rename-window` call in `applyTmuxTitle` |
| `SendKeys` | `sendKeysToPane` |
| `RespawnPane` | `missions.go` `reloadMissionInTmux` tmux steps: check the pane exists, resolve the window, `remain-on-exit on`, deferred `off`, call `beforeRespawn` (stop wrapper), `respawn-pane -k`. Returns the same `paneID`. |

- [ ] **Step 1: Write parser tests with canned tmux output.**
  - `TestParsePaneSessions`:
    - input `"agenc-pool %1\nagenc %1\nwork %1\nagenc-pool %2\nbadline\n"` with pool `"agenc-pool"`
    - expects `{"1": ["agenc","work"]}`
    - `"2"` and the malformed line are absent
  - `TestParsePaneSessionsEmpty`: `""` gives an empty non-nil map.
  - `TestParsePanePIDs`: `"%3 123\n%4 x\n"` gives `[{3 123}]` (PID-parse failure dropped).
  - `TestFindWindowIndex`: `"%7 2\n%8 5\n"`, `"8"` gives `"5"`; with `"9"` gives `""`.
- [ ] **Step 2: Write `TestRespawnPaneRestoresRemainOnExitWhenStopFails`.**
  - The fake `run` returns `"%5"` for the pane check and `"@2"` for the window.
  - `beforeRespawn` returns an error.
  - Assert that the error is returned, the recorded calls include `set-option -w -t @2 remain-on-exit off`, and there is no `respawn-pane` call.
- [ ] **Step 3: Run `go test ./internal/tmux/ -run 'Parse|FindWindow|Respawn'`.** Expected: FAIL (undefined).
- [ ] **Step 4: Implement `Backend` by moving the bodies listed in the table, and add `var _ terminal.Backend = (*Backend)(nil)`.**
- [ ] **Step 5: Run `go test ./internal/tmux/`.** Expected: PASS. Include `TestOnlyServerOwnershipBuildsServerCreatingCommands`.
- [ ] **Step 6: Run `make check`, then commit.** Commit message: `feat(tmux): implement the terminal backend for tmux (#4)`.

### Task 3: Route the server through `s.terminal`

**Files:**
- Modify:
  - `internal/server/server.go` (field `terminal terminal.Backend`, set in `NewServer` to `tmux.NewBackend(config.GetPoolSessionName(agencDirpath), logger)`)
  - `internal/server/pool.go`: delete the moved functions. Keep:
    - `getPoolSessionName`
    - `resolveUnlinkTargets`
    - `computeMissionAttached`
    - `countAttachedToNonPool`
    - `isMissionAttachedToNonPool`
    - a server-side `linkedPaneIDs() map[string]bool`, derived from `s.terminal.LinkedSessions()` keys, empty on error
  - `internal/server/missions.go`:
    - create, attach, detach, stop, delete, archive and send-keys call `s.terminal`
    - `reloadMissionInTmux` becomes `reloadMissionInPlace`, which calls `s.terminal.RespawnPane(paneID, resumeCmd, func() error { return s.stopWrapper(id) })` and then `s.db.SetTmuxPane(id, newPaneID)` when `newPaneID != paneID`
  - `internal/server/tmux.go` (`applyTmuxTitle` calls `s.terminal.SetTitle`, logs skip or failure exactly as today)
  - `internal/server/handle_stash.go`, `idle_timeout.go`, `search.go`, `session_scanner.go`, `pane_reconcile.go`, `tmux_server_precondition.go` (`s.terminal.RequireRunning()`)
- Test: `internal/server/terminal_seam_test.go`

**Interfaces:**
- Consumes: `terminal.Backend`, `terminal.Fake` (Task 1), `tmux.NewBackend` (Task 2).

- [ ] **Step 1: Write the failing tests.**
  - `TestReloadPersistsNewPaneID`:
    - setup: a server with an in-memory DB (reuse the existing server test helpers in `internal/server/*_test.go`), `s.terminal = &terminal.Fake{RespawnNewID: "block:new"}`, and a mission with `tmux_pane "42"`
    - after reload, the mission's `TmuxPane` is `"block:new"`
  - `TestLinkedPaneIDsDegradesToEmptyOnError`: with `Fake.Err["LinkedSessions"]` set, `s.linkedPaneIDs()` is empty and `countAttachedToNonPool()` returns 0.
  - `TestNoTmuxExecInServerPackage`:
    - parse every non-test `.go` file in `internal/server` with `go/parser`
    - fail on any call `exec.Command` or `exec.CommandContext` whose first argument is the string literal `"tmux"`
    - include a positive control: run the same scanner over an in-memory snippet `exec.Command("tmux","ls")` and assert that it is caught
- [ ] **Step 2: Run `go test ./internal/server/ -run 'Reload|LinkedPaneIDs|NoTmuxExec'`.** Expected: FAIL. The guard reports the current call sites.
- [ ] **Step 3: Route every call site through `s.terminal` and delete the moved functions.** `tmuxEnvPrefix` and `buildWrapperResumeCmd` stay; they build a command string, they don't run tmux.
- [ ] **Step 4: Run `go test ./internal/server/`.** Expected: PASS.
- [ ] **Step 5: Update `docs/system-architecture.md`.** In the server section, name `internal/server/pool.go` as mission-level pool logic over the backend, and name the reload path.
- [ ] **Step 6: Run `make check`, then commit.** Commit message: `refactor(server): route all tmux operations through the terminal backend (#4)`.

### Task 4: Prove no behaviour change

- [ ] **Step 1: Run `make e2e` (sandbox disabled).** Expected: the summary line reports 0 failures. The run uses the developer's tmux server with namespaced sessions only.
- [ ] **Step 2: Run `git grep -n 'exec.Command("tmux"' -- 'internal/server/*.go' ':!*_test.go'`.** Expected: no lines. Run the same grep on `main` first, to show it finds the existing sites.
- [ ] **Step 3: Open the PR closing #4.** It's stacked on #16 if that hasn't merged. Paste the e2e summary and the grep before and after.
