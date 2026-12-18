Rex Attach Mission switches to the mission's tab: design
========================================================

Issue: swade1987/agenc#92. Follows #91, which made New Mission, Quick Claude and Open <repo> switch tabs under Rex.

Why
---

Under Rex, Attach Mission (the palette's `switchMission`, also bound to Ctrl+M) moves the mission's window into your session. Your Rex app then stays on the tab you were on, so you have to find the mission tab yourself. #91 fixed this for mission creation. The generated `agenc.lua` asks the server where the window landed and queues `session.select` on the app that pressed the key, using `rex.client.queue`. Attach can't use that path today, for two reasons:

- It runs in a floating fzf layer (`PlanLayer`, `agenc mission attach`).
- The layer process finishes only after the Lua action has already returned.

Goals
-----

- Attaching a mission from the palette or its key, on the Mac or the iPhone, leaves the person on that mission's tab, with Remote Control off.
- Finding a mission stays as easy as it is today: by title, repo or short ID, and by the full-text search over session content that `mission search-fzf` gives.

Anti-goals
----------

- A slower or clumsier picker than the fzf one.
- Losing the ability to attach an archived or stopped mission (attach auto-resumes those today).

Approaches
----------

1. **Native picker, with typed text falling through to full-text search (chosen).** `rex.ui.pick` shows the person's missions, most recent first. Each item carries:
   - title: the session name, or the prompt;
   - subtitle: the repo;
   - detail: the status and short ID.

   The picker filters as you type. With `allow_other = true`, the person can submit what they typed instead, and Rex returns `{text = ...}`. AgenC then runs its existing full-text search and shows the results in a second native pick. After a choice, `agenc rex attach-mission -- <id>` attaches the mission into the caller's session. It prints the location the server reports, and the Lua queues the tab switch, exactly as creation does.
2. **Native list of recent missions, plus a "Search all missions…" item that opens the old fzf layer.** Simpler, but the search path, the one used for older missions, still doesn't switch tabs.
3. **Let the layer process ask the app to switch.** This needs Remote Control, which is off by default and which the person has not turned on.

Approach 1 is the only one that meets the first goal on every path. Rex's docs (customize/custom-ui) confirm the pieces it uses:

- `rex.ui.pick` filters its list as you type;
- it takes up to 2,000 items;
- `allow_other` returns typed text as `{ text = "..." }`;
- time spent answering doesn't count toward the action's limit.

Decisions (the builder's own calls, made unattended)
----------------------------------------------------

- **Which missions are listed.** The same set and order the fzf picker starts with (`cmd/mission_attach.go`, `runMissionSearchPicker`): every mission, archived included, in `sortMissionsForPicker` order, capped at Rex's 2,000 items. Anything past the cap is still reachable through full-text search.
- **The full-text search** uses the same search `mission search-fzf` uses, through a hidden `agenc rex attach-mission-items [--query <text>]` that prints the picker items as JSON, the way `new-mission-items` does. An empty result shows a one-line message ("No missions match <text>"). It doesn't show an empty picker.
- **The server's attach response gains `terminal_session_id` and `terminal_window_id`.** They are filled only when the window was shown in a caller session, the same rule #91 uses for creation (`fillTerminalLocation`). The tmux path is unchanged: those fields are `omitempty` and tmux reports nothing.
- **Fallback.** When no app can show prompts (`no_client`, `unsupported`, `busy`), or when the person has overridden `switchMission`, the old fzf layer runs as before. New Mission works the same way.
- **The Ctrl+M key** goes through the same palette entry, so it gets the same behaviour.
- **Item text uses the plain formatters**, never a `...ForPicker` helper, so no ANSI escapes reach Rex.

Failure modes designed against
-------------------------------

- **The mission is already in the caller's session.** The attach is a no-op, the location is still reported, and the app switches to it. That is what a person expects.
- **The mission is stopped or archived.** Attach resumes it as it does today. A resume can be slow, so the attach call gets the same 25-second create timeout and the "still starting" message, keyed on create-like commands.
- **The person cancels either picker.** Nothing happens, and there is no error.
- **The search finds nothing.** A short message, and no switch.
- **The person has more than 2,000 missions.** The list is truncated to the newest 2,000, and search still reaches the rest.
- **The attach fails** (mission gone, server error). The error message is shown and nothing is queued.

Testing
-------

- Server: the attach response carries the location when shown, and empty fields when `ShowWindow` fails or under headless/tmux.
- CLI: the JSON from `attach-mission-items`, both with and without `--query`, carries no ANSI escapes. `attach-mission` prints the location.
- Lua, through rexlive tests with a stubbed client and UI:
  - pick, then queue `session.select`;
  - typed text, then search, then a second pick, then the switch;
  - a cancel;
  - the fallback;
  - no client id.
- E2E: the hidden commands' error paths.
- The real tab switch on the Mac and the iPhone is a device check owed to the person.
