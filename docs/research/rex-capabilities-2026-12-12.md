Rex capabilities for an AgenC tmux-to-Rex port
===============================================

Note: the raw probe artefacts this document refers to (the fetched docs and probe logs) were not kept; only the findings below are.

Probed 2026-12-12. Rex server 1.0.1 (commit fd6318a2, built 2026-12-03, API revision 31); Rex.app 1.0.0 (build 2275).
Method: `rex __internal skill`, `rex <cmd> --help`, `rex api list/describe`, `rex actions`, `rex -C <mac> actions`, the docs at https://www.superlogical.com/rex/docs, and live tests against throwaway sessions `agenc-probe-15315-{pool,view,solo}`. All three were killed at the end. No other session was touched.

Legend: **EXERCISED** means I ran it and saw the result. **HELP-TEXT ONLY** means I read it in help or docs and did not exercise it.


1. Background pool session and moving windows in and out (link-window / unlink-window)
----------------------------------------------------------------------------------------

**Equivalent: `rex window move WINDOW -s FROM --to SESSION [--focus] [--before W|--index N]`, which calls API `session.transfer_window`.** EXERCISED.

- I moved window `mission1` from the pool session to the view session and back. The window ID, block ID, child PID (sleep, pid 36258) and scrollback all survived both moves. `last_exit` stayed null. With `REX_BLOCK` set to the moved block, `rex whoami --json` reported the new session immediately.
- Moving the last window out of a session leaves that session alive and empty (tested with the `solo` session). This was server-side only. The Mac app has a separate "Closing last tab" setting (close the session or keep it), which applies when a tab is closed or its program exits. HELP-TEXT ONLY for that setting.
- Caveats:
  - **It moves; it does not link.** A tmux window can be linked into two sessions at once. A Rex window lives in exactly one session. "Show the mission in the user's session" therefore means moving it there and moving it back afterwards. There is no shared view.
  - **The move looks like a close plus a create on the event stream.** The source session gets `window_closed` and `block_closed`, and the destination gets `window_created` and `block_created`. On this server version `block_closed` carries only `block_id`, with no `reason` or `label`. The docs promise `reason` (request/exit/session), but this server does not send it. A watcher must not treat `block_closed` as death. Confirm by resolving the ID (`target.resolve`, `rex block inspect`) or by watching `terminal.child_exited`.
  - **There is no hidden pool.** The Mac app automatically attached to every probe session I created (`rex client inspect` listed all four session IDs), so a pool session shows in the app's session sidebar, and on the phone too. The app does have `session.collapse` and `session.collapse_others` actions. HELP-TEXT ONLY.
  - **The CLI cannot tell which session the user is viewing.** `session.select` (switch the app to a session or window) and every other `client.*` action need the app's **Remote Control** setting, which is currently OFF: `client.update.status` was refused with "Rex.app is not accepting actions. Turn on Remote Control". The skill guide also says attachment alone doesn't identify the visible session. `active_window_changed` is per session, not per client.


2. Create, split, kill and respawn
----------------------------------

| tmux | Rex | Status |
| --- | --- | --- |
| new-window -c DIR -e K=V cmd | `rex window new -s S LABEL -c DIR --env K=V --focus=false --json -- cmd...` (API `session.new_window`, which takes `window_label`, and block `options.{command,cwd,env,shell,path_prepend,initial_input,exit,size,theme}`) | EXERCISED. cwd and `AGENC_MISSION_UUID` both reached the child. |
| split-window | `rex split -b BLOCK --split=below --ratio 30 --label X -c DIR --env K=V --focus=false --json -- cmd` (API `session.new_split`) | EXERCISED |
| kill-pane | `rex block close [-s S] BLOCK` (API `block.close`) | EXERCISED |
| kill-window | `rex window close [-s S] WINDOW` (API `session.close_window`) | EXERCISED |
| kill-session | `rex kill SESSION...` | EXERCISED (cleanup) |
| respawn-pane | **No native equivalent.** No respawn or restart method exists in `rex api list` or in the block methods. | Emulation EXERCISED (below) |

- Respawn emulation that worked: `session.new_block` creates a detached block with the new command, cwd and env. `session.move_block` places it beside the old block. Then `rex block close OLD`. The window ID and window label were kept, and the new block filled the window. **The block ID changes**, so anything keyed on the pane ID must be updated.
- Other respawn-ish options:
  - Run the agent from an interactive shell in the pane and restart it with `rex send` plus `send-key enter`. The skill guide recommends this for restartable programs.
  - `com.superlogical.terminal.reset` only resets the screen; the program keeps running.
  - "Program Resume" (OSC 7577 plus built-in trust rules for `claude --resume <uuid>`, `codex resume`, and others) restarts programs after a server restart. It is not an on-demand respawn. HELP-TEXT ONLY.
- Exit behaviour, from the options schema: by default a block closes when its program exits, but stays open after a "quick failure" (under 250 ms). Use `--keep-open` or `exit.on_completion=false` to keep it. A kept-open pane accepts no input.
- A block made with a command still gets the label `shell` unless you pass `--label`.


3. Window rename, and whether the OSC title overrides it
--------------------------------------------------------

- **`rex window rename [-s S] WINDOW LABEL`** (API `session.set_window_label`, up to 128 characters). It fires the `window_label_changed` event. EXERCISED. A LABEL starting with `-` is parsed as a flag (`unknown shorthand flag: 'x' in -x title`, exit 2); putting `--` before it works (`rex window rename -s S W -- '-x title'` set the label to `-x title`). EXERCISED 2026-12-12 in a throwaway session.
- After I renamed the window to "agenc: my-mission", a program in it emitted `OSC 2;OSC-TITLE-FROM-PROGRAM`. **The window label was unchanged** in `window inspect`, `window ls` and `session.view`. The title lives separately on the terminal block: `rex block call -b B title` and the `terminal.title_changed` event. EXERCISED at the server data level.
- Not verified: **what the Mac and iOS apps draw on the tab** when a window has both an explicit label and a terminal title. The settings doc says "Prefer Generated Titles: Names tabs after the running program instead of the title a shell sets", which implies tabs show terminal titles in some cases. The precedence between an explicit window label and a title is not documented. Unlabelled windows get "Window <8 hex>". This needs a visual check in the app.
- Block labels exist separately: `rex block rename`, and `--label` on split and run.


4. Visual status per tab (colour, badge, bell, attention)
---------------------------------------------------------

- **No API sets a tab's colour or a custom badge.** Nothing in `rex api list`, the block methods, or the Mac action list does it. EXERCISED (searched).
- **The Rex-native mechanism is OSC 7501, the Program Status Protocol.** A program writes `ESC ] 7501 ; state=working|blocked|done|error|idle[:kind=permission|question|auth][:app=ID][:msg=BASE64][:progress=N] ESC \`.
  - Per the docs, the app shows a spinner on unfocused tabs while working, blocked symbols and a needs-attention dot with the message, and session-picker indicators. It also shows an Activity sidebar filter, optional macOS notifications, a Dock badge, and sounds. Each state can be configured.
  - Server side EXERCISED: the report produced a `terminal.program_status_changed` event and showed up in `rex block call -b B program_status`. The record survived a cross-session window move.
  - Lifetime caveat, EXERCISED: `working` and `blocked` records are dropped at the next shell prompt (I saw `program_status_removed` with reason=prompt) and when the process exits. `done` and `error` survive both. AgenC must emit the status from the long-running agent process itself (a wrapper or hook), not from a shell that returns to its prompt.
  - What the app draws: HELP-TEXT ONLY (docs plus Mac settings). The docs say mobile push for program status is planned, not shipped.
- **Bell:** `\a` produced a `terminal.bell` event. EXERCISED. Whether the app marks the tab on a bell is not documented and not observed.
- **OSC 9 and OSC 777:** both produced `terminal.desktop_notification` events with title and body. EXERCISED. The app has a "Terminal Notifications" setting. How the tab looks: not observed.
- **Mac client actions that touch tabs** (need Remote Control, which is OFF): `client.tab.unread block_id? window_id? unread?` (Mark as Unread) and `client.tab.mute`. HELP-TEXT ONLY.
- **Per-pane colour:** `rex block call -b B set_theme '{"background":"#3a0000"}'` was accepted with exit 0, and new blocks take `options.theme`. This colours the terminal background, not the tab. The visual result was not observed.


5. Popups (display-popup with fzf)
----------------------------------

- **Floating panes exist and can be opened from the CLI or API:** API `session.new_layer` with `{window_id, bounds:[x,y,w,h] as fractions, focus, layout:{block:{flavor:"com.superlogical.terminal.shell", label, options:{command:[...]}}}}`. EXERCISED: it created a `kind: floating` layer. The layer was **removed automatically when its program exited**, which is EXERCISED and matches display-popup -E.
  - Related methods: `close_layer`, `resize_layer`, `set_layer_state` (minimise), `raise_layer`/`lower_layer`, `float_block`.
  - There is no `rex` CLI verb for it, so use `rex api call`.
- Caveats:
  - A layer belongs to a **window**, which is shared session state. Every client viewing that window sees it, whereas tmux popups are per client.
  - If `window_id` is omitted, the session's active window is used. Opening it in "the window the user is looking at" has the same which-session-is-visible problem as item 1.
- **A native picker is an alternative to fzf:** `rex.ui.pick{title, items, multiple?, allow_other?}` and `rex.ui.input{...}` show in the app's command palette. They work only inside a config-file `rex.action`'s `run` function, invoked by a key, the palette, or `rex do ACTION`. Every connected app is asked, and the first answer wins.
  - From a `rex do -e` script it returns `nil, "unsupported"`. EXERCISED.
  - From a config action: HELP-TEXT ONLY, because I could not install config on the live server under my scope.


6. Keybindings
--------------

- **Config file:** a Lua 5.1 `init.lua` at `$XDG_CONFIG_HOME/rex/init.lua`, otherwise `~/.config/rex/init.lua`; the `REX_CONFIG` env var in the server's environment overrides it. Currently **no file exists**: `rex config check` reported "exists: no", 0 bindings, and 8 built-in resume rules. `require()` loads sibling files.
- **Bind to an action:** `rex.bind("cmd+d", "pane.split", {direction="right"})`.
- **Bind to Lua:** `rex.bind(key, function(ctx, ev) ... return true end)`. Function bindings have no name, so they are not in the palette or CLI.
- **Named actions:** `rex.action{name=, title=, run=function(ctx,args) ... end}`. They appear in the palette, can be bound, and can be run with `rex do NAME`.
- **Running shell commands:** use `rex.exec(argv, {cwd, env, timeout, stdin})` (synchronous, returns code/stdout/stderr/ok), `rex.exec.start(argv, {detach=true})`, or `rex.exec.session(argv)`, which runs in a hidden terminal on the session's host. `os.execute` and `io.popen` raise errors. `rex.exec` EXERCISED from `rex do -e`.
- **Prefix/leader:** no global "prefix" setting, but **key sequences** give tmux-style prefixes: `rex.bind("ctrl+b>c", "client.tab.new")`, plus `ctrl+b>ctrl+b` to send a literal ctrl+b. **Key modes** also exist: `rex.mode("x",{exclusive=true})`, `rex.bind("x/key", ...)`, entered with `client.mode.enter {name, once?}`.
- **Precedence:** shortcuts set in the app beat config bindings, which beat the client's defaults.
- **Programmatic write and reload:** write the file, then run `rex config reload` (API `server.config_reload`). The server does not watch the file. Reload is local-socket only and refused remotely. A failed load keeps the last good keymap.
  - `rex config check [PATH]` validates a draft without loading it. **EXERCISED** on `draft-init.lua`: 6 bindings, 1 mode, 1 action, exit 0.
  - `rex keymap [--json]` shows the merged keymap. EXERCISED; it is empty now.
- Bindings run in the Mac app's own bundled server config. On iOS, actions run from the server that owns the session. HELP-TEXT ONLY.


7. Identifying the caller
-------------------------

- Inside a block, EXERCISED, the environment has `REX_BLOCK=block:<uuid>`, `REX_SERVER=unix:///.../rex/server.sock` and `REX_BIN_DIR`. **There is no REX_SESSION or REX_WINDOW.** Rex also strips `TMUX` and other multiplexers' variables (options schema).
- Block to window to session: `rex whoami --json` (uses `REX_BLOCK`) returns `session_id`, `window_id` and `block_id`. EXERCISED, including after a move, when it returned the new session. Also available: `rex block inspect B --json` gives `.block.window_id` and `placement`. `rex session inspect [S] --json` gives `active_window_id` and windows with `focused_block_id`.
- Equivalents of list-panes and list-windows: `rex window ls [-A] --json`, `rex block ls --json`, API `session.view` (full layout) and `session.list_blocks` (includes detached blocks). `target.resolve` looks up by ID, label or position.
- Process info: `rex block call -b B process` returns child and foreground PID, name, cwd and `last_exit`. EXERCISED. Other block methods: `pwd`, `title`.


8. send-keys, paste-buffer and capture-pane
-------------------------------------------

- **send-keys (text):** `rex send -b B 'text'` (no newline added) or `printf ... | rex send -b B` (stdin). EXERCISED.
- **send-keys (keys):** `rex send-key -b B enter ctrl+c shift+left`. These are US-layout key names. EXERCISED.
- **paste-buffer:** API `block.event` with `{type:"paste", payload:{text:"..."}}`. EXERCISED; the text was delivered. Whether it gets bracketed-paste markers when the program enables mode 2004 is HELP-TEXT ONLY, because my test program (`cat -v`) had paste mode off. Block method `write` types raw text.
- **capture-pane:** `rex capture -b B [--trim] [--unwrap] [--format text|html|vt]` returns the screen plus full scrollback (about 64 MiB). EXERCISED. Block method `format` gives finer control. `modes` reports the alternate screen.


9. Event stream
---------------

- **CLI:** `rex events [-s S | --all] --json` (newline-delimited JSON). EXERCISED, with three concurrent streams.
- **Lua:** `rex.on(event, fn)` in a `rex do script.lua --all --for DUR` long-running script.
- Seen on this server:
  - Session-level: `window_created`, `window_closed`, `window_label_changed`, `active_window_changed`, `block_created`, `block_closed`, `block_owner_changed`, `session_view_changed`, `client_connected` and `client_disconnected`.
  - Block-level: `child_exited` (with exit_code), `title_changed`, `pwd_changed`, `process_changed`, `bell`, `desktop_notification`, `program_status_changed`, `program_status_removed`.
  - Server-level: `session_created`, `client_joined`, `client_left`.
- Documented but not seen: `session_destroyed`, `client_changed`, `keymap_changed`, `progress_report`, `ports_changed`, `program_resume_changed`.
- Caveats:
  - `block_closed` has no `reason` on 1.0.1, despite the docs.
  - Window moves produce close and create pairs (item 1).
  - **Focus is session-level** (`active_window_changed`). There is no event for which session or tab a given app is showing.
  - `rex wait TARGET [--for D]` blocks until a block's child exits, returning its status, or until a window or session ends. HELP-TEXT ONLY.


10. Does the iPhone app's session or tab list show window labels?
-----------------------------------------------------------------

Not testable from here. I cannot see the phone, and no iOS client was connected during the probe: `rex client ls` showed only the Mac app and a CLI.

- The docs say sessions, windows and blocks "can have a label you choose".
- The iOS settings mention "Choose how the sessions list lays out a tab's row while it shows Activity" and "Prefer Generated Titles", which names tabs after the program instead of the shell title.
- The iOS action list has `client.tab.rename`, `pane.go_to` (a tree of sessions, tabs and agents) and `pane.view_activity`.

So the sessions list includes tab rows, and tab naming draws on labels and/or titles. Whether an explicit window label set through the API wins over the terminal title is **not documented and not verified**. A one-minute visual check on the phone after `rex window rename` would settle it.


11. Version and update channel
------------------------------

- **Server:** `rex version` reports rex 1.0.1, commit fd6318a2, built 2026-12-03T16:21:45Z, API revision 31 (supports 0 to 31).
- **App:** Rex.app 1.0.0, build 2275.
- **Update channel: Stable.** The Sparkle feed is `https://blob.superlogical.com/public/rex-app/stable-arm64/appcast.xml`. Automatic checks and automatic updates are both on, with a 24 h interval. The channel can be switched to Preview or Snapshot in Settings, or with the `client.update.set_channel` action, which needs Remote Control.
- The docs tag some features "Snapshot" or "Bleeding Edge". The docs are the source for features, but the connected server's `--help` and `api describe` win when they differ. One difference was observed: the missing `block_closed.reason`.
- The skill guide says `rex resize` and `rex block new` CLI verbs are not implemented in this version; use the API.


Gaps with no direct equivalent
------------------------------

1. **Linking a window into two sessions** (link-window). Rex can only move a window, through `transfer_window`.
2. **Respawning a pane in place** (respawn-pane). Emulate it with new_block, move_block and close, but the block ID changes.
3. **Setting a tab's colour or style from outside**, the way window-status-style does. The only drivers are OSC 7501 program status (app-rendered), `client.tab.unread`/`mute` (need Remote Control), or a per-pane terminal theme.
4. **Knowing which session or tab a given client is viewing.** No CLI query or event provides it, and steering the app (`session.select`) needs Remote Control, which is currently off.
5. **A per-client popup.** Floating layers are shared window state. The native `rex.ui.pick` palette prompt goes to all connected apps and works only from a config-file action.
6. **A hidden background session.** Every session appears in the app, and presumably on the phone, though that was not verified.
7. **`block_closed.reason`** is missing on server 1.0.1, so the event alone cannot tell a close from a cross-session move.
8. **No REX_SESSION or REX_WINDOW env vars.** Resolve them from `REX_BLOCK` through `rex whoami --json`.
