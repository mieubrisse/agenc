Rex Mission Status and Stash (M3) Implementation Plan
====================================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Under `terminalBackend: rex`, a phone user can see at a glance which mission needs them: the Rex tab name starts with a status emoji that follows the same Claude state transitions that colour tmux tabs. Stash push and pop are proven to work under Rex, and any gap found is fixed. tmux behaviour does not change.

**Architecture:**
- **One owner of the title string: the server.** `reconcileTmuxWindowTitle` (`internal/server/tmux.go`) stays the only code that composes and applies a window title. Under a backend whose titles carry status, it reads the mission's live Claude state from the wrapper (`queryWrapperStatus`, the same socket call `mission ls` uses) and prepends a status emoji. A per-mission lock serialises compose and apply, so a status change and a summary or `/rename` reconcile cannot overwrite each other with stale state.
- **The wrapper only says "my state changed".** It posts a body-less `POST /missions/{id}/status-changed` from a single coalescing goroutine. The server ignores it under tmux and reconciles the title under Rex. The wrapper sets no title and runs no `rex` command.
  - Why not let the wrapper rename the tab directly: two writers of one label would race (the server's summary and custom-title loops rename the same window), the wrapper would need the title priority chain, the config and the database, and it would have to shell out to `rex`. The repo rule is thin CLI, thick server, and the wrapper already has a server client (`Heartbeat`, `RecordPrompt`, `NotifyClaudeIdle` in `internal/server/client.go`).
  - Why the server pulls state rather than the wrapper pushing it: the wrapper stays the single source of truth for Claude state. A reconcile always reads the current state, so out-of-order notifications cannot leave a stale emoji, and there is no server-side cache to go stale across a server restart or a reload.
- **tmux keeps its tab colours.** `setWindowBusy`, `setWindowNeedsAttention` and `resetWindowTabStyle` in `internal/wrapper/tmux.go` are untouched. Under tmux the new endpoint returns 204 and does nothing, so tmux titles stay byte-identical.
- **Stash and pop** already go through the `terminal.Backend` interface (`internal/server/handle_stash.go`). This milestone pins their Rex behaviour with tests, fixes the gaps listed in Task 5, and proves them live in Task 7.

**Tech Stack:** Go 1.25.6, the `rex` CLI (server 1.0.1, API revision 31), `make check`, `make e2e`, `scripts/rex-smoke.sh`.

**Spec:**
- Epic swade1987/agenc#1: SC4 (a mission that needs attention is visible from the phone) and SC6 (reload and stash/pop work under Rex; the tmux path keeps working with its tests green).
- Issue #7, Rex mission status: OSC 7501 program status and title emoji. This plan delivers the title emoji and defers OSC 7501 (see "Not in this milestone").
- Issue #8, Rex reload and stash/pop. Reload was delivered and live-tested in M2 (`RespawnPane` via `rex split`, `scripts/rex-smoke.sh` section 6). This plan covers stash and pop.
- Probe facts: `docs/research/rex-capabilities-2026-12-12.md` sections 3 and 4, plus the live probes below.

Live probe results (2026-12-12, throwaway sessions `agenc-plan-*`, killed afterwards, `rex ls` identical before and after)
------------------------------------------------------------------------------------------------------------------------

1. **A rename survives a block respawn.** I renamed a window to `🔴  🦀  probe title`, split a second block beside the first, and closed the first. The window label was unchanged and the window survived, which is the shape of M2's `RespawnPane`. A second rename to `🟢  🦀  probe title` applied normally.
2. **A program's OSC 2 title does not replace the label.** The split block printed `OSC 2;OSC-PROGRAM-TITLE`, and the window label was unchanged. This matches the research doc, section 3.
3. **A session survives losing its last window.** I moved the only window of session A into session B. A was still listed, and B had two windows. So a stash that moves a mission out of the user's session does not delete that session, and pop can move the mission back into it by label or by ID.
4. **Rex has no API to set program status from outside the terminal.** `rex api list` offers `com.superlogical.terminal.program_status`, which is read-only, and `com.superlogical.terminal.write`, which types input into the program. Program status can only come from the block's own output stream.

Global Constraints
------------------

- **tmux is unchanged.** Under tmux, every title string, every tab colour call and every `tmux` argv stays byte-identical. Task 2 has a golden test for this.
- **No ANSI in command output.** Nothing in this milestone adds command output. Status emoji go only into Rex window labels, never into `mission ls` or any other stdout.
- **Help text and docs name only real flags.** No new flag is added. Task 5 rewords the stash help text, and `cmd/help_text_drift_test.go` must stay green.
- **The Adjutant prompt is updated** (`internal/claudeconfig/adjutant_claude.md`, the terminal backend section) for the status emoji and for stash under Rex. This happens in Task 6.
- **`internal/server` never runs `rex` or `tmux`.** `TestNoTmuxExecInServerPackage` (`internal/server/terminal_seam_test.go`) stays green.
- **Title text is never interpreted.** It reaches Rex only as one argv element after `--` (`internal/rex/backend.go` `SetTitle`). Task 1 also strips control characters from Rex labels. The status endpoint takes no body, so it cannot carry text.
- **Commits** use `git commit -s` and a Conventional Commits subject that references #7 or #8.
- **TDD:** each task writes its failing tests first.
- **Gates:** `make check` after each task, and `make e2e` before the last commit. Both need `dangerouslyDisableSandbox: true`. `make e2e` has no terminal, so it guards the tmux path's CLI behaviour only. The live Rex check is Task 7.
- `docs/system-architecture.md` is updated in the commit that adds the endpoint and the wrapper reporter (Task 3 and Task 4), because they change how the wrapper and the server talk.

Decisions
---------

- **Emoji vocabulary.** The repo already uses emoji as a title prefix: `resolveEmojiForMission` gives 🤖 for the Adjutant, 🦀 for blank missions, and the repo's configured `emoji`. `prependEmoji` joins them with two spaces. There is no existing status emoji, so this plan adds three, all single code points with no variation selector:

  | Wrapper state (`getClaudeStateString`) | tmux today | Rex title prefix |
  |---|---|---|
  | `needs_attention` | attention colours | 🔴 |
  | `busy` | busy colours | 🟡 |
  | `quota_blocked` | colour left as it was (busy) | 🟡 |
  | `idle` | colour reset | 🟢 |
  | no wrapper, or unreachable | not applicable | none |

  - The colours match what Steve verified on the iPhone ("🔴 …", "🟡 …").
  - Idle gets 🟢 rather than nothing. On the phone, "finished, your move" is the state a user scans for most, and a blank prefix would look the same as a stopped mission or an unknown state. The runner-up was a blank prefix on idle, which mirrors tmux's colour reset. I rejected it because it makes those two cases look the same. It is a close call, and the choice is one constant, so it is easy to reverse.
- **Title shape:** `<status>  <repo emoji>  <title>`. The status prefix is added after the existing 30-rune truncation, so a long title can never push it off the tab. For example: `🔴  🦀 fix the login bug`.
- **Which backends show status:** a new `Backend` method, `TitleCarriesStatus() bool`. It returns false for tmux and true for Rex, and the `Fake` lets tests choose. This is preferred over comparing `Name()` with `"rex"` because the fake can exercise both paths.

Not in this milestone
---------------------

- **OSC 7501 program status.** The wrapper starts Claude with `cmd.Stdout = os.Stdout` (`internal/mission/mission.go`, `SpawnClaudeWithPrompt` and `SpawnClaudeResumeWithSession`). Claude therefore shares the wrapper's pty and owns the screen. A wrapper write of `ESC ] 7501 ; … ESC \` would land at an arbitrary byte position in Claude's output stream. Node may split one large Ink frame across several `write()` calls, so the OSC could fall inside one of Claude's CSI sequences and corrupt the screen. Nothing guarantees otherwise, and Rex has no out-of-band way to set program status (probe 4). Two routes stay open, each needing its own design: the wrapper owning a pty between Claude and the block (a large change), or Claude Code hooks emitting OSC 7501 themselves, which needs proof that a hook's stdout reaches the terminal. #7 stays open for this part, with a comment linking this note.
- Mobile push for program status, which Rex has not shipped (research doc, section 4).

Review Focus
------------

These are the five failure modes most likely to bite a phone user.

1. **A stale emoji.** If a notification arrives late, or two reconciles interleave, the tab could say 🟡 while Claude waits on a permission prompt, and the user would never look. Guarded by the per-mission title lock and by reading live state inside the lock. Test: `TestReconcileTitleUsesLiveStateUnderConcurrency` (Task 2).
2. **The status prefix clobbers the real title, or the title loop clobbers the prefix.** Either way the phone loses one of the two things it needs. Test: `TestReconcileTitleRexComposesStatusRepoEmojiAndTitle`, plus `TestCustomTitleReconcileKeepsStatusPrefix` (Task 2).
3. **A server restart or outage loses the transition.** If the wrapper's notification fails while the server is down, the tab keeps the old state indefinitely. Guarded by the reporter's retry on each heartbeat tick. Test: `TestStatusReporterRetriesAfterFailure` (Task 4). Live check: Task 7 restarts the server mid-run.
4. **The tab never comes back after a stash pop,** or comes back in the wrong session (for example, a stash made under tmux and popped under Rex, or a session the user never labelled). The phone user then cannot find the mission. Tests: `TestPopStashRexRestoresIntoLabelledSession`, `TestPopStashRexIntoUnlabelledSessionByID`, `TestPopStashCrossBackendCreatesLabelledSession` (Task 5). Live check: Task 7.
5. **Title text breaking the rename.** A session title from `/rename` or an auto-summary that starts with `-`, or contains a newline or an ESC, could fail the rename or render garbage on the phone. Tests: `TestSetTitleStripsControlCharacters` and the existing `TestSetTitleArgvEndsOptions` (Task 1).

---

### Task 1: Backend capability and safe Rex labels

**Files:**
- Modify: `internal/terminal/terminal.go`, `internal/terminal/fake.go`, `internal/tmux/backend.go`, `internal/rex/backend.go`.
- Tests: `internal/terminal/fake_test.go`, `internal/tmux/backend_test.go`, `internal/rex/backend_test.go`.

**Interfaces:**
- Produces: `TitleCarriesStatus() bool` on `terminal.Backend`. It returns false for tmux and true for Rex, and on `*terminal.Fake` it returns the new exported field `CarriesStatus bool`.
- Produces: `func sanitizeLabel(title string) string` in `internal/rex`. It drops every rune for which `unicode.IsControl` is true and caps the result at 128 runes, the Rex label limit (research doc, section 3). `SetTitle` passes its title through it.
- Consumes: `(*rex.Backend).SetTitle(paneID, title string) (bool, error)`, which is unchanged apart from the sanitising.

- [ ] Write the tests:
  - `TestTmuxTitleCarriesStatusIsFalse` and `TestRexTitleCarriesStatusIsTrue`.
  - `TestFakeTitleCarriesStatusFollowsField`.
  - `TestSetTitleStripsControlCharacters`: a title of `"a\x1b[31mb\nc\x07"` produces a recorded argv whose last element is `"a[31mbc"`, and `--` is still the element before it.
  - `TestSetTitleCapsAt128Runes`: 200 `x` runes go in, and 128 runes are passed to Rex.
  - The existing `TestSetTitleArgvEndsOptions` (`internal/rex/backend_fixes_test.go`) stays green. The sanitiser follows the shape of `sanitizeNotificationTitle` in `internal/server`, without importing it.
- [ ] Implement, then run `go test ./internal/terminal/ ./internal/tmux/ ./internal/rex/` and `make check`.
- [ ] Commit: `feat(terminal): say whether a backend's titles carry status, and sanitise Rex labels (#7)`.

### Task 2: Server composes the status emoji under one lock

**Files:**
- Modify: `internal/server/tmux.go`, `internal/server/server.go` (the lock map field).
- Tests: `internal/server/tmux_test.go` (new), and `internal/server/custom_title_loop_test.go` for the custom-title case.

**Interfaces:**
- Produces:
  - `func statusEmoji(claudeState string) string`: `needs_attention` maps to 🔴, `busy` and `quota_blocked` to 🟡, `idle` to 🟢, and anything else, including `""`, to `""`.
  - `func composeWindowTitle(repoEmoji, title, statusEmoji string) string`, which returns `prependEmoji(statusEmoji, truncateTitle(prependEmoji(repoEmoji, title), maxTmuxWindowTitleLen))`. When `statusEmoji` is empty, the result is byte-identical to today's `applyTmuxTitle` string.
  - `func (s *Server) lockMissionTitle(missionID string) (unlock func())`, a per-mission mutex held in a `sync.Map` field `titleLocks` on `Server`.
- Changes: `reconcileTmuxWindowTitle(missionID string)` takes the mission's title lock for its whole body. When `s.terminal.TitleCarriesStatus()` is true, it reads state with `s.queryWrapperClaudeState(missionID)` (nil gives an empty state) inside the lock. `applyTmuxTitle` gains the status argument: `applyTmuxTitle(mission *database.Mission, title, statusEmoji string)`.
- Consumes: `queryWrapperClaudeState` (`internal/server/missions.go`) and `terminal.Fake` with `CarriesStatus`.

- [ ] Write the tests:
  - `TestStatusEmojiVocabulary`: a table covering all five rows of the Decisions table.
  - `TestComposeWindowTitleWithoutStatusIsUnchanged`: for a table of titles (short, exactly 30 runes, 31 runes, with a repo emoji, without one), `composeWindowTitle(e, t, "")` equals `truncateTitle(prependEmoji(e, t), 30)`. This is the tmux golden.
  - `TestComposeWindowTitleKeepsStatusOnLongTitles`: a 60-rune title with status 🔴 starts with `"🔴  "` and has 33 runes.
  - `TestReconcileTitleTmuxNeverQueriesWrapper`: the fake has `CarriesStatus=false`, and a stub wrapper socket reports `needs_attention`. The recorded `SetTitle` argument equals today's string, and the stub saw zero requests.
  - `TestReconcileTitleRexComposesStatusRepoEmojiAndTitle`: the fake has `CarriesStatus=true` and the stub reports `needs_attention`, so `SetTitle` gets `"🔴  🦀  <title>"` for a blank mission.
  - `TestReconcileTitleRexNoWrapperHasNoStatus`: no PID file gives `"🦀  <title>"`.
  - `TestReconcileTitleUsesLiveStateUnderConcurrency`: the stub's state is flipped from `busy` to `needs_attention`, then two reconciles run concurrently 50 times under `-race`. The last `SetTitle` call always carries 🔴.
  - `TestCustomTitleReconcileKeepsStatusPrefix`: a `runCustomTitleCycle` that finds a new `/rename` title, with the stub reporting `busy`, applies `"🟡  🦀  <new title>"`.
- [ ] Implement, then run `go test -race ./internal/server/ -run 'Title|Status'` and `make check`.
- [ ] Commit: `feat(server): prefix Rex tab titles with the mission's Claude status (#7)`.

### Task 3: Status-changed endpoint and client

**Files:**
- Modify: `internal/server/server.go` (the route), `internal/server/missions.go` (the handler beside `handleClaudeIdle`), `internal/server/client.go`, and `docs/system-architecture.md` (the wrapper-to-server calls).
- Tests: `internal/server/missions_test.go`, or the file that tests `handleClaudeIdle`.

**Interfaces:**
- Produces:
  - Route `POST /missions/{id}/status-changed`, handler `func (s *Server) handleStatusChanged(w http.ResponseWriter, r *http.Request) error`. It resolves the ID (404 when unknown) and ignores any body. When `TitleCarriesStatus()` is true it runs `go s.reconcileTmuxWindowTitle(id)`. It returns 204 either way.
  - `func (c *Client) NotifyStatusChanged(id string) error`.

- [ ] Write the tests:
  - `TestStatusChangedUnknownMissionIs404`.
  - `TestStatusChangedTmuxDoesNothing`: the fake has `CarriesStatus=false`. The response is 204, and after 200 ms the fake recorded no `SetTitle` and no other call.
  - `TestStatusChangedRexReconciles`: the fake has `CarriesStatus=true`, and `SetTitle` is eventually called once for the mission's pane.
  - `TestStatusChangedIgnoresBody`: a body of `{"title":"--evil"}` changes nothing in the applied title.
- [ ] Implement, then run `make check`.
- [ ] Commit: `feat(server): add a status-changed endpoint for wrapper state transitions (#7)`.

### Task 4: Wrapper reports state transitions

**Files:**
- Create: `internal/wrapper/status_reporter.go` and `internal/wrapper/status_reporter_test.go`.
- Modify: `internal/wrapper/wrapper.go`, specifically `setupRun`, `handleClaudeUpdate`, `writeHeartbeat`, the `Wrapper` struct, and `docs/system-architecture.md`.

**Interfaces:**
- Produces:
  - `type statusReporter struct`, built by `func newStatusReporter(notify func() error, logger *slog.Logger) *statusReporter`.
  - `func (r *statusReporter) Report(state string)`: non-blocking and safe to call with `stateMu` held. It drops a state equal to the last one delivered. It coalesces, so only the latest pending state is sent. One goroutine sends, in order.
  - `func (r *statusReporter) RetryIfPending()`: called on each heartbeat tick. It re-sends when the last send failed.
  - `func (r *statusReporter) Run(ctx context.Context)`.
- Changes:
  - `setupRun` starts the reporter after the socket server is live, and reports the initial state once.
  - `handleClaudeUpdate` calls `w.statusReporter.Report(w.getClaudeStateString())` once, at the end, with the lock still held, so every arm, including the quota arms, is covered by one line.
  - `writeHeartbeat` calls `RetryIfPending`.
  - The tmux colour calls are unchanged.
  - The wrapper never reports on exit, so a reload's old wrapper cannot wipe the new one's state.
- Consumes: `(*server.Client).NotifyStatusChanged`, from Task 3.
- `RunHeadless` does not start a reporter, because a headless mission has no pane.

- [ ] Write the tests, with `notify` a counting stub:
  - `TestStatusReporterDedupesRepeatedState`: busy is reported 20 times (a PostToolUse storm), and notify is called once.
  - `TestStatusReporterCoalescesToLatest`: notify is blocked while busy, attention and idle are reported. After it is released, notify runs at most twice, and the last send happens after the idle report.
  - `TestStatusReporterRetriesAfterFailure`: the first notify fails. `RetryIfPending` re-sends it, and a later `RetryIfPending` with nothing pending sends nothing.
  - `TestStatusReporterReportDoesNotBlock`: with notify blocked forever, 1000 `Report` calls return within 100 ms.
  - `TestHandleClaudeUpdateReportsEveryTransition`: a table of `Command` values (UserPromptSubmit, Notification with `permission_prompt`, PostToolUse, Stop, StopFailure with a quota error, and quota resumed). After each, the reporter's last state equals `getClaudeStateString()`. This test reuses the pattern in `stop_failure_test.go`.
  - `TestWrapperTmuxColourCallsUnchanged`: if the existing tests already pin the `setWindowBusy` and `setWindowNeedsAttention` call sites, cite them. If not, add one that asserts the same calls happen in the same arms as at 6a9a86a.
- [ ] Implement, then run `go test -race ./internal/wrapper/` and `make check`.
- [ ] Commit: `feat(wrapper): report Claude state transitions to the server (#7)`.

### Task 5: Stash and pop under Rex

**Files:**
- Tests: `internal/server/handle_stash_test.go` (extend), and `internal/rex/backend_test.go`.
- Modify, only where a test below fails: `internal/server/handle_stash.go`, `internal/rex/backend.go`.
- Modify: the `Long` text of `cmd/stash_push.go` and `cmd/stash_pop.go`, which says "tmux sessions" and should say "terminal sessions (tmux or Rex)".

**Interfaces:**
- Consumes these, unchanged: `LinkedSessions`, `HideWindow`, `DestroyWindow`, `EnsureSession`, `ShowWindow` and `RequireRunning` on `terminal.Backend`, and `StashFile` and `StashMission` (`LinkedSessions []string`).
- Produces: no new interface unless a test forces one. If one does, record the signature in the commit body.

**Candidate gaps, each decided by its test:**

| Test | Asserts | Expected today |
|---|---|---|
| `TestPushStashRexRecordsSessionLabel` | The fake's `LinkedSessions` maps a block to `["agenc-work"]`, and the stash file records exactly that list | pass |
| `TestPushStashRexHidesThenStops` | The call order for one mission is `HideWindow(block, "agenc-work")`, then the wrapper stop, then `DestroyWindow(block)` | pass |
| `TestPopStashRexRestoresIntoLabelledSession` | `EnsureSession("agenc-work")` happens before `ShowWindow(<new block>, "agenc-work", false)`, and the title is reconciled once per mission | pass |
| `TestPopStashRexIntoUnlabelledSessionByID` | A recorded `session:<uuid>` is passed to `ShowWindow` unchanged, and the Rex `EnsureSession` creates nothing for an ID (existing `internal/rex` test) | pass |
| `TestPopStashCrossBackendCreatesLabelledSession` | A stash written under tmux (`["main"]`) and popped on the Rex fake leads to `EnsureSession("main")`, then `ShowWindow(..., "main", false)` | pass; documents the tmux-to-Rex hand-over |
| `TestPopStashRexNotRunningKeepsStash` | `RequireRunning` errors, so the response is 503, the stash file still exists, and the message names the backend error, not "tmux" | check the wording |
| `TestPopStashCountsOnlyShownMissions` | When `ShowWindow` fails, that mission is counted as restored only if it is still reachable (it stays in the pool) | decide; today it counts as restored |

- [ ] Write all the tests in the table and run them. Fix each one that fails. For `TestPopStashCountsOnlyShownMissions`, keep today's count, because the mission is running and reachable in the pool session, which the phone shows. Make the log line say which session it could not reach. Record the decision in the commit body.
- [ ] Reword the stash help text, then run `go test ./cmd/ -run HelpText` and `make check`.
- [ ] Commit: `test(stash): pin stash push and pop under the Rex backend (#8)`. Use `fix(stash): …` if a code fix landed.

### Task 6: Docs and the Adjutant prompt

**Files:**
- Modify: `internal/claudeconfig/adjutant_claude.md`, in the section that describes `terminalBackend`.
- Modify: `docs/system-architecture.md`, for anything Tasks 3 and 4 did not already cover.

**Content (user-visible behaviour only):**
- Under Rex, each mission tab name starts with 🔴 (Claude needs you: a permission prompt or a question), 🟡 (working), or 🟢 (finished its turn, waiting for a prompt). No prefix means the mission is not running. The prefix appears in the Rex Mac and iPhone apps. tmux keeps its tab colours.
- `agenc stash push` and `agenc stash pop` work under Rex and put each tab back in the Rex session it came from. A stash made under tmux and popped under Rex recreates the tmux session names as Rex sessions.
- Do not mention OSC 7501 as a feature.

- [ ] Run `go test ./internal/config/ ./cmd/ -run 'Drift|Roundtrip'` and `make check`.
- [ ] Commit: `docs(adjutant): explain Rex status emoji and stash under Rex (#7, #8)`.

### Task 7: Live Rex smoke for status and stash

**Files:**
- Modify: `scripts/rex-smoke.sh`.

**Constraints:**
- Namespace isolation stays exactly as it is. The script touches only `agenc-<ns>` and `agenc-<ns>-pool`, refuses a malformed namespace, and cleans up by ID.
- Every `rex` call goes through `rexc`, so it passes `--autostart=false`.
- `rex ls` runs before and after.
- Hook events are driven with the real CLI, `${agenc_test} mission send claude-update <uuid> <event>`, because the wrapper's socket is what Claude's hooks call. Notification payloads are piped on stdin as `{"notification_type":"permission_prompt"}`.
- A new helper, `status_prefix SESSION WINDOW`, prints the first rune of `window_label`. The waits use `wait_until`, because the title is applied asynchronously.

**New sections** (insert 5b after attach and before reload; insert 6c after the server restart; insert 6d before stop):
- **5b. Status emoji.** The checks run in this order:
  - After attach, the label starts with 🟢 (a blank mission with no prompt is idle).
  - `UserPromptSubmit` gives 🟡.
  - `Notification` with `permission_prompt` gives 🔴.
  - `PostToolUse` gives 🟡.
  - `Stop` gives 🟢.
  - After each change, the label still contains `${short_id}` or the mission's title. This proves the prefix did not replace the title.
  - Positive control: before the first event, check that `status_prefix` prints 🟢, so a reader that always prints nothing cannot pass the 🟡 and 🔴 checks by accident.
- **6c. Status survives a server restart.** With the server stopped, send `UserPromptSubmit` (the wrapper's notify fails). Start the server with `mission ls`, then wait for 🟡 within 25 s, which is two heartbeat ticks.
- **6d. Stash and pop.**
  - `stash push --force` exits 0. The mission block is gone, the window is in neither session, and the wrapper PID is dead.
  - `stash ls` lists the stash.
  - `stash pop` exits 0. The mission has a new `block:` pane, and its block is in the caller session (`block_session` equals `caller_id`). The block's child PID is the new wrapper PID, the label carries `${short_id}`, and its prefix is a status emoji.
  - The caller session still exists after the push (live probe 3).
- The summary line and the exit status are unchanged.

- [ ] Extend the script, run `bash -n scripts/rex-smoke.sh`, then `make build` and `scripts/rex-smoke.sh` with `dangerouslyDisableSandbox: true` and Rex running. Every line must say PASS, and the `rex ls` after the run must match the one before.
- [ ] Run `make e2e` with `dangerouslyDisableSandbox: true`.
- [ ] Commit: `test(rex-smoke): cover status emoji, server restart and stash pop under Rex (#7, #8)`.
- [ ] Ask Steve to confirm SC4 on the iPhone, so the result is recorded rather than claimed: start a mission, trigger a permission prompt, and check that the tab shows 🔴 in the phone's tab list.
