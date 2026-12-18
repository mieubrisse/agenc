Rex mission tab focus Implementation Plan
==========================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Under Rex, every palette command that creates a mission switches the app that ran it to the new mission's tab, and New Mission uses Rex's native picker.

**Architecture:** The server's create response gains the Rex session and window the mission landed in. Mission-creating palette commands stop starting a detached `agenc mission new`. They create the mission synchronously and print that location as JSON. The generated `agenc.lua` reads the JSON and queues `session.select` on the calling client (`rex.client.queue`), which switches the tab without Remote Control. New Mission becomes a native `rex.ui.pick` (plus `rex.ui.input` for Github Repo) flow that falls back to today's floating layer.

**Tech Stack:** Go (cobra CLI, HTTP server over a unix socket), Lua generated into Rex's config, bash E2E.

**Spec:** `docs/superpowers/specs/2026-12-17-rex-mission-tab-focus-design.md`

Global Constraints
------------------

- tmux behaviour does not change. New response fields stay empty under tmux.
- Nothing asks the person to enable Remote Control. Switch only through `rex.client.queue("session.select", {session_id = ..., window_id = ...})` inside the Lua action.
- Every `rex.exec` of a create runs with timeout 25 (seconds). Rex gives an action 30 seconds. On timeout the error reads: `The mission is still starting; it will appear in the pool. Switch to it with Attach Mission.`
- Only the builtins still carrying their default command (`quickClaude`, `talkToAgenc`, `sendFeedback`, `newMission`) and generated `open-repo-*` commands take the create-and-switch path. Overridden builtins and custom commands keep `PlanShell`.
- Command output carries no ANSI escapes (repo CLAUDE.md). New commands print JSON.
- Help text names only real flags (`cmd/help_text_drift_test.go`).
- Every commit: `git commit -s`, Conventional Commits subject, no other trailers. `make check` runs in the pre-commit hook. Build or check only through the Makefile, with the sandbox disabled.

Review Focus
------------

1. The key is pressed from `rex do` or by a client that can't take actions (`ctx.client_id` nil, or `rex.client.queue` raising). The mission must still be created, with no Lua error. This is pinned in Task 4, where the queue call is wrapped in `pcall` and skipped without a client id.
2. A create succeeds but the window couldn't be located (an inspect failure, a headless mission, or no caller session). The JSON then carries empty ids, and the Lua must skip the switch rather than send an empty `window_id`. Pinned in Task 1 (empty fields) and Task 4 (guard).
3. A Github Repo reference that is empty or not valid. `create-mission` exits 1 with `Not a valid repo reference: <input>`, Rex shows that error, and no mission is created. Pinned in Task 3.
4. The person cancels the native pick or the input. Nothing runs and no error shows. Pinned in Task 4 (generated Lua returns on `cancelled`).
5. The `newMission` builtin has been overridden in config. `new-mission-items` reports `"native": false`, and the Lua falls back to `dispatch newMission`, which runs the override as a shell command. Pinned in Task 3.

---

### Task 1: Server reports where a new mission's window landed

**Files:**
- Modify: `internal/server/missions.go`: `MissionResponse` (around line 26), `spawnWrapper` (around 882), `handleCreateMission` tail (around 605-618)
- Modify: `internal/server/client.go:378-385`
- Modify: `internal/rex/backend.go`: add `WindowLocation`
- Modify: `internal/terminal/fake.go`: add `WindowLocation` to `Fake`
- Test: `internal/server/missions_test.go`, `internal/rex/backend_test.go`

**Interfaces:**
- Produces: `MissionResponse` fields `TerminalSessionID string \`json:"terminal_session_id,omitempty"\`` and `TerminalWindowID string \`json:"terminal_window_id,omitempty"\``. These are set only by the create handler.
- Produces: `type windowLocator interface { WindowLocation(paneID string) (sessionID, windowID string, err error) }` in `internal/server`. It is optional and found by type assertion on `s.terminal`. It is not added to `terminal.Backend`, so tmux is untouched.
- Produces: `func (b *Backend) WindowLocation(paneID string) (string, string, error)` in `internal/rex/backend.go`, built on `inspectBlock`. It returns `info.SessionID`, `info.Block.WindowID`.
- Produces: `func (c *Client) CreateMissionResponse(req CreateMissionRequest) (*MissionResponse, error)`. `CreateMission` keeps its signature and calls it.
- `spawnWrapper` sets `missionRecord.TmuxPane = &paneID` after `SetTmuxPane`, so the response's `tmux_pane` is no longer null.

- [ ] **Step 1: Write failing tests.** In `missions_test.go`, add `TestCreateMission_ReportsTerminalLocation`. With a `terminal.Fake` that has `WindowLocation` returning `("session:s1", "window:w1", nil)`, POST a create with `CallingPane` set so a link session resolves. Assert the response has `terminal_session_id == "session:s1"`, `terminal_window_id == "window:w1"` and a non-nil `tmux_pane`. Add `TestCreateMission_HeadlessHasNoTerminalLocation`: with `Headless: true`, both fields are empty. Add `TestCreateMission_LocationErrorLeavesFieldsEmpty`: when `WindowLocation` returns an error, the create still returns 201 and both fields are empty. In `backend_test.go`, add `TestWindowLocation` using the existing fake rex runner pattern: the inspect JSON gives the session and window ids. Follow the file's existing tests of `inspectBlock` callers.
- [ ] **Step 2: Run the tests and confirm they fail.** Run `go test ./internal/server/ -run 'TestCreateMission_(Reports|Headless|LocationError)' ./internal/rex/ -run TestWindowLocation` (sandbox disabled). Expected: FAIL to compile or assert.
- [ ] **Step 3: Implement.** Do this inside `handleCreateMission` after `spawnWrapper`, only when `!req.Headless`, `missionRecord.TmuxPane` is set, `len(s.resolveLinkSessions(req)) > 0`, and `s.terminal` implements `windowLocator`. Put the ids on the `MissionResponse` before `writeJSON`, and log a locate error as a warning. The fake's configurable return values live on `Fake` as fields, matching how its other methods are stubbed.
- [ ] **Step 4: Run the tests and confirm they pass.** Run the same command. Expected: PASS.
- [ ] **Step 5: Commit.** Run `git commit -s -m "feat(server): report where a new mission's window landed"`.

### Task 2: Mission-creating palette commands create synchronously and print their location

**Files:**
- Modify: `internal/rex/dispatch.go`: add `PlanCreateMission` and `CreateSpec`, and change the plans for `quickClaude`, `talkToAgenc`, `sendFeedback`, and `open-repo-*` in `planFor`
- Modify: `cmd/rex_dispatch.go`: a `create` collaborator on `rexDispatcher`, a `PlanCreateMission` case in `run`, and updated `Long` help
- Create: `cmd/rex_create.go`: shared create helper and JSON type
- Test: `internal/rex/dispatch_test.go`, `cmd/rex_dispatch_test.go`

**Interfaces:**
- Consumes: `server.Client.CreateMissionResponse` (Task 1).
- Produces: in `internal/rex`, `PlanCreateMission` (a new `PlanKind`, added before `PlanUnsupported`) and `type CreateSpec struct { Repo string; Adjutant bool; Prompt string }`. `Plan` gains a field `Create CreateSpec`. The table entries become `quickClaude: {Kind: PlanCreateMission}`, `talkToAgenc: {Kind: PlanCreateMission, Create: CreateSpec{Adjutant: true}}` and `sendFeedback: {Kind: PlanCreateMission, Create: CreateSpec{Adjutant: true, Prompt: "I'd like to send feedback about AgenC"}}`. `open-repo-<name>` becomes `{Kind: PlanCreateMission, Create: CreateSpec{Repo: <name>}}`.
- Produces: in `cmd/rex_create.go`, `type rexMissionLocation struct { SessionID string \`json:"session_id"\`; WindowID string \`json:"window_id"\` }` and `func rexCreateMission(create func(server.CreateMissionRequest) (*server.MissionResponse, error), spec rex.CreateSpec, block string) (rexMissionLocation, error)`. It builds the request with `Repo`, `Adjutant`, `Prompt` and `CallingPane: block`. Source stays empty. It maps `TerminalSessionID` and `TerminalWindowID` onto the location. Also `func writeRexMissionLocation(w io.Writer, loc rexMissionLocation) error`, which writes one JSON line.
- `rexDispatcher` gains `create func(server.CreateMissionRequest) (*server.MissionResponse, error)`. `newRexDispatcher` wires it to `serverClient()` then `CreateMissionResponse`, after `ensureServerRunning()`. The `PlanCreateMission` case calls `rexCreateMission` and writes the location to `os.Stdout`.

- [ ] **Step 1: Write failing tests.**
  - In `dispatch_test.go`: `TestPlanFor_CreateMissionBuiltins` asserts that each default builtin above and an `open-repo-github.com/o/r` command plan to `PlanCreateMission` with the exact `CreateSpec`. `TestPlanFor_OverriddenQuickClaudeIsShell` asserts that a `quickClaude` whose command differs from the default plans to `PlanShell`.
  - In `rex_dispatch_test.go`: `TestDispatch_CreateMissionPrintsLocation` uses a fake `create` that returns `TerminalSessionID: "session:s"` and `TerminalWindowID: "window:w"`, and asserts stdout is `{"session_id":"session:s","window_id":"window:w"}\n`, the request has `CallingPane == block`, and `start` was never called. `TestDispatch_CreateMissionErrorFails` asserts that a create error returns a non-nil error whose root cause is the create error.
- [ ] **Step 2: Run the tests and confirm they fail.** Run `go test ./internal/rex/ ./cmd/ -run 'TestPlanFor_|TestDispatch_CreateMission'`. Expected: FAIL.
- [ ] **Step 3: Implement** the interfaces above. Make `dispatch`'s stdout injectable the way the file already injects its other collaborators, so the test can capture it. Update the `Long` help: mission-creating builtins and Open <repo> now create the mission before returning and print its Rex location as JSON.
- [ ] **Step 4: Run the tests and confirm they pass,** with the same command plus `go test ./cmd/ -run TestHelpText` for the drift test. Expected: PASS.
- [ ] **Step 5: Commit.** Run `git commit -s -m "feat(rex): create palette missions synchronously and print where they landed"`.

### Task 3: Native New Mission: items and create-mission subcommands

**Files:**
- Create: `cmd/rex_new_mission.go`, with the commands `new-mission-items` and `create-mission`
- Modify: `cmd/command_str_consts.go`: add `newMissionItemsCmdStr = "new-mission-items"` and `createMissionCmdStr = "create-mission"`
- Test: `cmd/rex_new_mission_test.go`

**Interfaces:**
- Consumes: `rexCreateMission` and `writeRexMissionLocation` (Task 2), `listRepoLibrary` and `repoLibraryEntry` (`cmd/mission_new.go`), and `repo.LooksLikeRepoReference`, `repo.ResolveAsRepoReference` and `repo.GetDefaultGitHubUser` (`internal/repo`).
- Produces: `agenc rex new-mission-items [--block B] [--session S]`. Both flags are accepted, as the Lua sends them to every subcommand. It prints one JSON object: `{"title":"New Mission","native":true,"items":[...]}`. The items reuse `rexPaletteItem`, in this order:
  1. `{"id":"adjutant","title":"Adjutant"}`
  2. `{"id":"github","title":"Github Repo","subtitle":"Type a repo reference"}`
  3. one item per library repo: `{"id":"repo:<RepoName>","title":<RepoName as shown without colour>}`
  4. `{"id":"blank","title":"Blank Mission"}`

  `native` is false, and `items` empty, when `PlanFor` of the resolved `newMission` command is not the default floating-layer plan (the builtin was overridden). Use `plainItems` or the colour-free formatter. No `ForPicker` helper may be used.
- Produces: `agenc rex create-mission [--block B] [--session S] -- <choice>`, where `choice` is one of `blank`, `adjutant`, `repo:<name>` or `github:<reference>`. It maps the choice to a `rex.CreateSpec`. For `github:`, it trims spaces, checks `repo.LooksLikeRepoReference`, then calls `repo.ResolveAsRepoReference(agencDirpath, input, repo.GetDefaultGitHubUser())` and uses `result.RepoName`. It prints the location JSON. Failures go through `failRexAction`, with these messages:
  - empty or invalid reference: `Not a valid repo reference: <input>`
  - unknown choice: `Unknown New Mission choice: <choice>`

- [ ] **Step 1: Write failing tests,** with the create function and the library listing injected through package-level vars or a struct, matching `cmd/rex_palette.go`'s `rexPalette` pattern.
  - `TestNewMissionItems_Order` builds a library of `github.com/a/x` and `github.com/b/y`. It asserts the ids, in order, are `adjutant`, `github`, `repo:github.com/a/x`, `repo:github.com/b/y`, `blank`, and that `native` is true.
  - `TestNewMissionItems_NoANSI` asserts the output contains no `\x1b`.
  - `TestNewMissionItems_OverriddenNotNative` asserts that an overridden `newMission` gives `"native":false`.
  - `TestCreateMissionChoice` is table-driven: `blank` gives `CreateSpec{}`, `adjutant` gives `{Adjutant:true}`, `repo:github.com/a/x` gives `{Repo:"github.com/a/x"}`, and `github:   ` (blanks only) gives the error `Not a valid repo reference:`. `bogus` gives `Unknown New Mission choice: bogus`.
- [ ] **Step 2: Run the tests and confirm they fail.** Run `go test ./cmd/ -run 'TestNewMissionItems|TestCreateMissionChoice'`. Expected: FAIL.
- [ ] **Step 3: Implement** both hidden commands under `rexCmd`. Their `Long` text says they are called by `agenc.lua` and are not meant to be run by hand, as the siblings' text does.
- [ ] **Step 4: Run the tests and confirm they pass,** and also run `go test ./cmd/ -run TestHelpText`. Expected: PASS.
- [ ] **Step 5: Commit.** Run `git commit -s -m "feat(rex): add native New Mission items and create-mission"`.

### Task 4: agenc.lua creates, then switches the calling app's tab

**Files:**
- Modify: `internal/rex/keybindings.go`, in `agencLuaPrelude` (lines 150-260)
- Test: `internal/rex/keybindings_test.go`, which pins the generated text; update the golden text or expectations the same way existing tests do

**Interfaces:**
- Consumes: the stdout JSON of `dispatch` (Task 2) and `create-mission` (Task 3), and the JSON of `new-mission-items` (Task 3).
- Lua functions added to the prelude:
  - `switch_to(ctx, stdout)`. It returns early when `stdout` is empty or only whitespace. It decodes with `rex.json.decode`. It returns when decoding fails, or when `session_id` or `window_id` is missing or empty, or when `ctx.client_id` is nil. Otherwise it calls `pcall(rex.client.queue, "session.select", {session_id = data.session_id, window_id = data.window_id})`.
  - `dispatch(ctx, command)` becomes: `local r = run(argv(ctx, "dispatch", {command}), 25); switch_to(ctx, r.stdout)`.
  - `new_mission(ctx)` works through these steps:
    1. `run(argv(ctx, "new-mission-items"), 10)`, then decode the result. If `native` is not true, call `dispatch(ctx, "newMission")` and return.
    2. `rex.ui.pick{title = data.title, placeholder = "Search repos", items = data.items}`.
       - `cancelled`: return.
       - `unsupported` or `no_client`: call `dispatch(ctx, "newMission")` (the floating-layer fallback) and return.
       - Any other reason: raise `"New Mission got no answer: <why>[: detail]"`, in the same shape as `palette`'s error.
       - A non-string choice: raise `"New Mission returned an unexpected answer"`.
    3. If the choice is `"github"`: `local ref, why = rex.ui.input{title = "Github Repo", placeholder = "owner/repo, or a GitHub URL"}`. If `ref` is nil, return silently on `cancelled`, and raise as in step 2 for any other reason. Set the choice to `"github:" .. ref`.
    4. Run `run(argv(ctx, "create-mission", {choice}), 25)`, then `switch_to(ctx, r.stdout)`.
  - In `palette`, after the pick, call `new_mission(ctx)` when `choice == "newMission"`, and otherwise `dispatch(ctx, choice)`.
  - `agenc_run` does the same for `args.command == "newMission"`.
  - `run` already raises stderr. For a timed-out `rex.exec`, `run` must raise the constraint's exact message, `The mission is still starting; it will appear in the pool. Switch to it with Attach Mission.`, when it is called with timeout 25. Detect a timeout from `rex.exec`'s result as the Rex reference describes it. If the result can't distinguish a timeout, raise that message whenever a 25-second run fails with empty stderr.

- [ ] **Step 1: Write failing tests** in `keybindings_test.go` that assert the generated Lua:
  - contains `rex.client.queue, "session.select"` inside a `pcall`;
  - contains `if ctx.client_id == nil then`;
  - contains `"new-mission-items"`, `"create-mission"` and `rex.ui.input{`;
  - routes `newMission` to `new_mission(ctx)` in both `palette` and `agenc_run`;
  - still contains no string concatenation of run-time values into code (the prelude's existing safety comment).

  If a live-Lua test harness exists (`keybindings_rexlive_test.go`), extend it so that running the `agenc_run` action for `quickClaude` against a stub `agenc` printing `{"session_id":"s","window_id":"w"}` completes without error under `rex do`. That is Review Focus 1.
- [ ] **Step 2: Run the tests and confirm they fail.** Run `go test ./internal/rex/ -run 'Lua|Keybind'`. Expected: FAIL.
- [ ] **Step 3: Implement** the prelude changes.
- [ ] **Step 4: Run the tests and confirm they pass,** then run `make check` (sandbox disabled). Expected: PASS.
- [ ] **Step 5: Commit.** Run `git commit -s -m "feat(rex): switch to the new mission's tab after the palette creates it"`.

### Task 5: E2E, smoke and docs

**Files:**
- Modify: `scripts/e2e-test.sh` (Rex section, and the ANSI command list)
- Modify: `scripts/rex-smoke.sh`
- Modify: `docs/system-architecture.md`, where the Rex dispatch and Lua flow is described
- Modify: `internal/claudeconfig/adjutant_claude.md` only if it describes the palette's New Mission under Rex (grep first)

- [ ] **Step 1: E2E.** Add these checks:
  - `run_test_output_contains "rex new-mission-items lists blank" '"id":"blank"' "${agenc_test}" rex new-mission-items`
  - `run_test "rex create-mission rejects an unknown choice" 1 "${agenc_test}" rex create-mission -- bogus`
  - `run_test "rex create-mission rejects an empty github ref" 1 "${agenc_test}" rex create-mission -- "github:"`
  - add `rex new-mission-items` to the ANSI-free command list, with the pattern `"title":"New Mission"`.
- [ ] **Step 2: Smoke.** In `rex-smoke.sh`'s keybinding section, add a check: run `agenc rex dispatch --block <caller block> --session <caller session> -- quickClaude`, parse `window_id` with `jq`, and assert that the window is listed by `rex window ls -s <caller session> --json`. Print PASS or FAIL in the script's style.
- [ ] **Step 3: Docs.** Describe the create-then-switch flow at filepath level in `docs/system-architecture.md`: the server returns the location, the Lua queues `session.select` on the calling client, the switch needs no Remote Control, and New Mission falls back to the layer.
- [ ] **Step 4: Verify.** Run `make e2e` (sandbox disabled). Expected: all pass. Then run `make rex-smoke`. Expected: all PASS, including the new check.
- [ ] **Step 5: Commit.** Run `git commit -s -m "test(rex): cover native New Mission and the create location"`.
