Rex: switch to a new mission's tab, and settle the palette device checks
=========================================================================

Fixes #90 and closes #40.

Intent
------

Under Rex, starting a mission from the Ctrl+Y palette opens the mission's tab but leaves the person looking at the tab they were on. They then have to hunt for the new tab, on the Mac and on the iPhone alike. Starting a mission should take you to it, as it does under tmux. #40 asked a set of questions about the palette's floating layer on real devices. Most of them were answered by testing on 2026-12-17, and this work records those answers and removes the floating layer from the path people use most.

What testing on 2026-12-17 showed
---------------------------------

Device tests run with the Rex event stream recorded (Mac app Rex 1.0.1, iPhone Rex 1.0.3, Remote Control off):

- Quick Claude, New Mission and Open <repo> from the palette on the Mac all opened the mission's tab without switching to it. The same was true for New Mission on the iPhone.
- For every one of those missions, Rex recorded `active_window_changed` to the new window in the caller's session. AgenC's existing `ShowWindow(..., focus=true)` call (`internal/server/missions.go:904`) therefore works at the session level. The Rex apps do not follow the session's active window: each app keeps its own selected tab.
- Asking the Mac app to change tabs from outside (`rex -C <client> do session.select ...`, which is what the AgenC server could do) is refused: "Rex.app is not accepting actions. Turn on Remote Control in its Settings under General."
- From inside a Lua action, `rex.client.queue("session.select", {session_id = ..., window_id = ...})` switched the Mac app's tab with Remote Control off. This held whether the action was run from Rex's command palette or from a key binding (Ctrl+G in the test). `rex.client.perform{...}` with the same arguments did not switch the tab.
- New Mission's repo list opens as a second floating layer. On the Mac it had keyboard focus straight away. On the iPhone, the palette and New Mission worked without trouble.

Rex docs relied on (https://www.superlogical.com/rex/docs/customize/actions.md, .../customize/custom-ui.md, .../reference/lua.md):

- `ctx` in an action has `client_id`, the app that asked.
- `rex.client.queue` asks that same app to perform one of its actions. Queued actions run after `run` returns, and are discarded if `run` fails.
- `rex.ui.pick` and `rex.ui.input` (a line of free text) work inside an action's `run`.
- An action has 30 seconds to finish.

Approaches considered
---------------------

1. **Chosen: do the whole New Mission flow inside the Lua action.** Use Rex's native pickers, create the mission synchronously, then queue `session.select` to the app that pressed the key. No Remote Control is needed, and the floating layer leaves the New Mission path. The cost is that the repo list becomes a Rex menu rather than fzf, so its look and search behaviour change.
2. Have the AgenC server ask the app to switch after creating the mission. This covers every path, floating layers included, but needs Remote Control turned on in every Rex app. That setting lets any local program drive the app.
3. Fix only Quick Claude and Open <repo>. This is the smallest change, but New Mission, the most-used path, stays broken.

The person chose approach 1.

Goals
-----

- Every palette command that creates a mission switches the app that ran it to the new mission's tab. Those commands are Quick Claude, Talk to AgenC, Send Feedback, Open <repo> and New Mission. This holds on the Mac and on the iPhone, with Remote Control off.
- New Mission under Rex uses Rex's native picker, with no floating layer. Its choices are the same as today: Adjutant, Github Repo (then a typed repo reference), every repo in the library, and Blank Mission (`cmd/mission_new.go:449-466`, `cmd/mission_new.go:589`).
- #40 is closed with each of its six questions answered, by a device test or by a stated reason.

Non-goals
---------

- Attach Mission (switchMission) and the other floating-layer commands stay as they are. Attach's list searches the server on every keystroke, and Rex's picker cannot do that. Switching tabs after an attach is a separate follow-up issue, filed as part of this work.
- tmux behaviour does not change.
- Nothing asks the person to turn on Remote Control.

Anti-goals
----------

- A palette key press that blocks for long or times out. Mission creation must finish well inside Rex's 30-second action limit, or the action fails and the queued switch is discarded.
- Switching a different device from the one the key was pressed on. Only the calling client is switched.
- Losing what the fzf list gives New Mission today (`cmd/mission_new.go:449-466`): the same entries, each repo recognisable at a glance.

Design
------

**Server: return where the mission landed.** The create handler (`internal/server/missions.go`) stores the pool pane id but does not put it in its response. The response should carry it, plus, when the mission was shown in a caller session, the terminal's own ids for the window and session it is now in. Under Rex those are the Rex window id and session id the Lua needs for `session.select`. Following "thin CLI, thick server", the server resolves them through the terminal backend (`internal/rex/backend.go` already inspects blocks), so the CLI never queries Rex itself. Under tmux the fields stay empty and nothing changes.

**CLI: a synchronous create the Lua can read.** The Lua needs one call that creates the mission, waits for the server, and prints machine-readable JSON with at least the Rex session id and window id. It can be a new hidden `agenc rex` subcommand, in the same family as `agenc rex palette-items` and `agenc rex dispatch`, that covers repo, blank, adjutant and prompt variants. It takes the caller's block and session as the existing `agenc rex` subcommands do (`internal/rex/keybindings.go:158`). (The builder may instead add `--json` to `agenc mission new`. Either way, the help-text drift test must stay green.)

**Lua: create, then switch.** In the generated `agenc.lua` (`internal/rex/keybindings.go`):

- The mission-creating builtins and the `open-repo-*` commands stop going through `agenc rex dispatch`, which starts them detached and returns before the mission exists (`cmd/rex_dispatch.go:204-205`, `cmd/rex_dispatch.go:433`). The Lua instead runs the synchronous create with `rex.exec` and a timeout well under 30 seconds. On success it calls `rex.client.queue("session.select", {session_id = ..., window_id = ...})`. On failure it raises the error, as the Lua `run` helper already does (`internal/rex/keybindings.go:180`), so the person sees why.
- New Mission becomes a native flow. The Lua gets the entries from a new items subcommand, the counterpart of `palette-items` for the repo library, and shows them with `rex.ui.pick`. If the person chooses Github Repo, the Lua asks for the reference with `rex.ui.input`, and the CLI validates it as `promptForRepoLocator` does today (`cmd/mission_new.go:589`). Then the Lua creates the mission and queues the switch.
- When `rex.ui.pick` returns `unsupported` or `no_client`, New Mission falls back to today's floating layer. This is the same rule the palette already uses (`internal/rex/keybindings.go:218`), and in that case there is no tab switch.
- These must also run when the command is bound to its own key through `agenc_run`, not only when it is chosen from the palette.

**Talk to AgenC and Send Feedback** already create missions through argv plans (`internal/rex/dispatch.go:51`, `internal/rex/dispatch.go:55`), so they take the synchronous create path with the adjutant variant.

#40: answers to record
----------------------

1. Can Escape on the iPhone close the fzf layer? Not tested. The iPhone showed the native picker and New Mission worked without trouble. After this work the main path has no layer. Record this as moot for New Mission, and as still open for Attach and the other layer commands, which go to the follow-up issue.
2. Does a forced error keep the layer open until Enter? This needs a device. Cover it with the existing unit tests of `inLayer` (`cmd/rex_palette_test.go:101-143`), and say so.
3. Does New Mission opened from the layer open a second layer that keeps focus? Yes on the Mac (2026-12-17). After this work, New Mission no longer opens a layer.
4. Do background commands survive the layer closing? Yes: Quick Claude's mission started from the palette on the Mac and the iPhone.
5. Does `no_client` open a layer nobody can see? Answer from the code: a fallback layer opens over the caller's block, which only someone at that block can see. The person decided this is acceptable: record it in #40 as a known limit, with no code change.
6. Could the native picker appear on the Mac while the person pressed the key on the iPhone? Not seen: on the iPhone the picker appeared there, with the Mac app open. Record this, and note that Rex asks every connected app and takes the first answer (custom-ui docs), so it remains possible.

Testing
-------

- Unit tests: the server response carries the ids under Rex and leaves them empty under tmux. The new subcommands' JSON. The generated Lua (`internal/rex/keybindings_test.go` pins generated text).
- E2E (`scripts/e2e-test.sh`): the new subcommands run against the test env, where that is possible without Rex.
- `make rex-smoke`: extend it to assert that a synchronous create returns a window id that exists in the caller session. The smoke runs actions through `rex do`, where `rex.ui.*` returns `unsupported` and there is no app client, so it cannot exercise the pick or the switch.
- Manual check on a real Mac and iPhone, after merging: Ctrl+Y, then Quick Claude, New Mission (repo, Github Repo, Blank, Adjutant) and Open <repo>. Each must land you on the new tab.

Left to the builder
-------------------

- Names and exact shapes of the new subcommands and JSON fields.
- The `rex.exec` timeout value.
- How repo entries look in `rex.ui.pick`. The docs only allow a fixed set of icon names, and do not say whether emoji show in titles.
- Whether the Github Repo input is a second prompt, or `allow_other` on the first pick.

Decisions after the builder check
---------------------------------

- **Creates that overrun Rex's 30-second action limit.** These can happen: a stale library repo is force-pulled before the copy (`internal/server/missions.go:587-593`), a git operation may take up to 30 seconds (`internal/mission/repo.go:23`), and the server client times out at 30 seconds (`internal/server/client.go:36`). Measured from this machine's request log on 2026-12-17: across 3,042 successful `POST /missions`, the 95th percentile was 3.7 seconds and the slowest was 10.5 seconds. Decision (confirmed by the person): keep creation order as it is, give `rex.exec` a timeout of about 25 seconds, and if it runs out, show an error that names the mission as still starting, with no tab switch. The create itself carries on in the server. Reordering creation so the window appears before the pull and copy is out of scope, because it would change tmux behaviour too.
- **Which commands switch tabs (builder's call, recorded).** Only the builtins still carrying their default command (Quick Claude, Talk to AgenC, Send Feedback, New Mission) and the generated `open-repo-*` commands. This mirrors how `planFor` already recognises them (`internal/rex/dispatch.go:86-104`). Overridden builtins and custom commands keep the shell plan and do not switch, because a shell command cannot hand window ids back to the Lua.
- **#40 question 5 (decided by the person).** A fallback layer that only someone at the caller's block can see is acceptable. #40 records it and closes with this work.
