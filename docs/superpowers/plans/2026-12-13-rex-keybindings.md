Rex Keybindings and Command Palette (M4) Implementation Plan
============================================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Under `terminalBackend: rex`, the user's AgenC keys work in the Rex Mac app: the palette on Ctrl+Y, plus Ctrl+N, Ctrl+M, Ctrl+I, Ctrl+P, Ctrl+' and Ctrl+. (SC7). The palette also works on the iPhone, through Rex's own command palette. `agenc mission send-keys` sends every tmux key name Rex can express, and refuses the ones it cannot instead of typing them as words. The tmux path does not change.

**What each key does today** (`internal/config/agenc_config.go`, `BuiltinPaletteCommands` and `DefaultPaletteTmuxKeybinding`):

| Key | Builtin | tmux today | Rex in this plan |
|---|---|---|---|
| C-y | palette | `display-popup` running the fzf palette | native `rex.ui.pick` |
| C-n | `showNotifications` | popup: `agenc notification manage` | floating layer, same TUI |
| C-m | `switchMission` | popup: `agenc mission attach` | floating layer, same TUI |
| C-i | `detachMission` | `agenc mission detach $UUID` | same argv |
| C-p | `sideShell` | `split-window -h -c <mission>/agent $SHELL` | `rex split -b <caller> --split=right -c <mission>/agent` |
| C-' | `draft` | `split-window -h -d "agenc mission draft $UUID"`, then `copy-mode` on the mission | `rex split` running the same draft command; it pastes through the server |
| C-. | `renameSession` | popup: `agenc mission rename $UUID` | floating layer |

**Architecture:**
- **AgenC owns one generated file, `agenc.lua`, beside the user's `init.lua`.** `init.lua` gains one sentinel-wrapped `require("agenc")`. The file defines two named actions and the key bindings. Every value that varies at run time (the calling block, the session, the chosen command) reaches AgenC as an argv element or as JSON. The only text written into Lua source is constants known at generation time: the agenc path, PATH, AGENC_DIRPATH, Rex key names and palette command names. Each goes through one escaper, `luaString`.
  - `agenc_palette` runs `agenc rex palette-items`, which prints JSON. It shows the items with `rex.ui.pick`, then runs `agenc rex dispatch` with the chosen ID.
  - `agenc_run {command = NAME}` runs `agenc rex dispatch` directly. Every key binding names it.
- **`agenc rex dispatch` (hidden) does what tmux's `run-shell` did.** It resolves the calling mission from the calling block through the server (`GET /missions?tmux_pane=block:…`, the same lookup `tmux resolve-mission` uses). Then it runs the builtin's Rex plan: an argv, a floating layer, a split or a new tab. A user command, or a builtin the user has overridden, runs as `sh -c` with the `AGENC_CALLING_*` variables, unless it mentions `tmux`. Such commands are hidden from the Rex palette and left unbound.
- **The Rex calls live in `internal/rex`** (new `dispatch.go`), behind the injectable `run` function the backend already uses. The CLI calls them, as `cmd/tmux_palette.go` calls `tmux run-shell` today.
- **Draft paste goes through the server.** A new optional interface, `terminal.Paster`, is implemented by Rex only. The endpoint `POST /missions/{id}/paste` uses it. The tmux draft code is untouched.
- **The detach picker works under Rex.** The server filters missions to the caller's session (`ListMissionsRequest.ShownWithPane`), instead of the CLI asking tmux.

**Tech Stack:** Go 1.25.6, the `rex` CLI (server 1.0.1, API revision 31), Rex Lua 5.1 config, `make check`, `make e2e`, `scripts/rex-smoke.sh`.

**Spec:**
- Epic swade1987/agenc#1: SC7 (today's keybindings work in Rex).
- Issue #9, Rex keybindings and command palette.
- Issue #10, key-name translation for `mission send-keys`.
- Facts: `docs/research/rex-capabilities-2026-12-12.md` sections 5 to 7; Rex docs pages `customize/config`, `customize/keyboard-shortcuts`, `customize/actions`, `customize/custom-ui` and `reference/lua` (https://www.superlogical.com/rex/docs, fetched 2026-12-13); and the probes below.

Live probe results (2026-12-13, one throwaway session `agenc-plan-*`, killed afterwards, `rex ls` identical before and after)
---------------------------------------------------------------------------------------------------------------------------

1. **Rex keeps Ctrl+M and Enter apart, and Ctrl+I and Tab apart.**
   - `rex config check` on a draft that binds `ctrl+m`, `enter`, `ctrl+i` and `tab` keeps four separate bindings (read back through `rex.bindings()`).
   - `rex send-key` into a raw-mode `cat`: `enter` sends `\r` and `tab` sends `\t`, but `ctrl+m`, `ctrl+i`, `ctrl+[`, `ctrl+'`, `ctrl+.`, `ctrl+-` and `ctrl+shift+a` send **nothing**.
   - So binding Ctrl+M cannot steal Enter. It also means `internal/rex/keys.go` has a bug today: tmux `C-m` becomes `ctrl+m`, which types nothing. In tmux, `C-m` is Enter.
   - Not settled from the CLI: whether the Mac app delivers a physical Ctrl+M press as `ctrl+m`. That is a check for the user, in Task 9.
2. **What `rex send-key` sends** (raw bytes, same harness):
   - Plain keys: `space` gives a space; `home` gives `ESC[H`; `end` gives `ESC[F`; `pageup` and `pagedown` give `ESC[5~` and `ESC[6~`; `insert` gives `ESC[2~`; `delete` gives `ESC[3~`; `f1` gives `ESC OP`; `f12` gives `ESC[24~`; `shift+tab` gives `ESC[Z`; `backspace` gives 0x7f.
   - Ctrl: `ctrl+space` and `ctrl+2` give NUL; `ctrl+j` gives `\n`; `ctrl+h` gives 0x08; `ctrl+\`, `ctrl+]`, `ctrl+/` and `ctrl+6` give 0x1c, 0x1d, 0x1f and 0x1e; `ctrl+c`, `ctrl+y` and `ctrl+z` give their control bytes.
   - With modifiers: `alt+x` gives `ESC x`, but `alt+shift+x` and `alt+X` also give `ESC x` (lowercase). `ctrl+alt+x` gives `ESC ^X`. `ctrl+left` gives `ESC[1;5D`, `alt+left` gives `ESC[1;3D`, `shift+up` gives `ESC[1;2A`, and `alt+enter` gives `ESC \r`.
   - `meta+x` and `cmd+x` send nothing: in Rex, `meta` means Cmd. `[NumpadEnter]`, `[Numpad5]`, `[Insert]` and `f13`–`f24` are accepted.
   - Rejected as unknown keys: `ctrl+@`, `ctrl+_`, `ctrl+?`, `ctrl+^`, `btab` and `kp_enter`.
3. **A floating layer runs fzf interactively, but only with a PATH.**
   - `session.new_layer` running `fzf` failed with `fzf: command not found`. The Rex server's PATH is `/usr/bin:/bin:/usr/sbin:/sbin` (read from the server process with `ps eww`), and a block created through the API does not inherit the caller's PATH.
   - With `options.env.PATH` set, fzf drew its list. Typed filter text narrowed it, Enter wrote the choice, and the layer removed itself when fzf exited.
   - The `rex split` and `rex window new` CLI verbs pass the caller's PATH (M2's `RespawnPane` comment).
4. **A config action gets the caller and runs a fixed argv.**
   - `rex do <draft> --action agenc_probe -s S -b B` returned `ctx.session_id` and `ctx.block_id`.
   - `rex.exec` ran with the `env` table applied, and `REX_BLOCK` was **not** in the child's environment, so the block must be passed explicitly.
   - An argument of `x; rm -rf ~ "$(id)"` arrived as inert data.
5. **Config facts (help text and docs, not exercised):**
   - The config file is `REX_CONFIG`, else `$XDG_CONFIG_HOME/rex/init.lua`, else `~/.config/rex/init.lua`, and `require` loads files beside it.
   - Reloading is `rex config reload`, which works only on the server's machine. A failed load keeps the last good keymap.
   - `rex config check [PATH]` validates a file without loading it. `rex keymap --json` shows what the server loaded.
   - `rex do FILE --action NAME` runs an action from a file without installing it.
   - `rex.ui.pick` works only inside a named action. It is shown in every connected app (Mac and iPhone), the first answer wins, and its failure reasons are `cancelled`, `timeout`, `no_client`, `unsupported`, `busy` and `failed`.
   - Rex for iOS runs a custom action from the config of the server that owns the session, so actions defined on the Mac appear in the iPhone's command palette.
   - An action has 30 seconds; time spent waiting for a prompt does not count. An app shortcut beats a config binding.
6. **The block method `input` is not on this server.** `rex actions` lists `com.superlogical.terminal.write` but no `input`. Paste uses the API method `block.event` with `{type: "paste"}`, which the research doc exercised (section 8). Whether Rex adds bracketed-paste markers is a task-time probe (Task 6).

Global Constraints
------------------

- **tmux is unchanged.** These must not change: `internal/tmux/keybindings.go`, `cmd/tmux_palette.go`, the tmux branch of `cmd/mission_draft.go`, the tmux branch of `mission detach`, and `buildPaletteEntries`. `scripts/e2e-palette-test.sh`, `cmd/tmux_palette_golden_test.go` and `internal/tmux/keybindings_test.go` stay green without edits.
- **No user- or mission-derived text is ever interpolated into Lua source or a shell string.**
  - At run time: block, session, command name, mission UUID and paths travel as argv elements or JSON.
  - At generation time, every constant goes through `luaString`, and keys must also pass `validRexKey`.
  - User palette commands keep running as `sh -c COMMAND`, as under tmux today. That text is the user's own config, and it is not spliced into anything AgenC builds.
- **Installation is idempotent, reversible and minimal.**
  - AgenC writes its own `agenc.lua` and one sentinel block in `init.lua`. It creates `init.lua` only when absent.
  - `agenc rex uninject` removes both, and removes `init.lua` only when nothing else is left in it.
  - Under `AGENC_TEST_ENV=1`, install and uninstall refuse any path outside `$AGENC_DIRPATH`, and never run `rex config reload`.
- **Help text and docs name only real flags.** The new flags are `--block` and `--session` on the hidden `rex dispatch` and `rex palette-items`. `cmd/help_text_drift_test.go` must stay green.
- **No ANSI in command output.** `agenc rex palette-items` prints JSON, and `rex inject` and `rex uninject` print plain lines. Add all three to the hand-maintained list in `scripts/e2e-test.sh`, each with a pattern proving real output.
- **The Adjutant prompt is updated** (`internal/claudeconfig/adjutant_claude.md`, terminal backend section) in Task 8.
- **`internal/server` never runs `rex` or `tmux`.** `TestNoTmuxExecInServerPackage` stays green, and paste goes through `terminal.Paster`.
- **Every `rex` call passes `--autostart=false`.** Use `(*rex.Backend).rex` or the same prefix.
- **Commits** use `git commit -s` and a Conventional Commits subject referencing #9 or #10.
- **TDD:** each task writes its failing tests first.
- **Gates:** run `make check` after each task, and `make e2e` before the last commit. Both need `dangerouslyDisableSandbox: true`.
- **`docs/system-architecture.md`** is updated in the commits that add the `rex` command group (Task 4), the paste endpoint (Task 6) and the list filter (Task 7).

Decisions
---------

- **Palette: native `rex.ui.pick`.**
  - Why: it is the only option that is native on the iPhone. iOS runs the Mac config's actions, so the phone user opens Rex's command palette, chooses "AgenC: Command Palette", and gets a native list with no terminal keyboard. It also stays dynamic: items come from `agenc rex palette-items` at press time, so new repos and commands need no regeneration.
  - Costs: no ANSI styling. The unread-notification banner moves into the pick title. The prompt appears on every connected app; the first answer wins, and cancelling anywhere cancels it.
  - **Runner-up: fzf in a floating layer.** Probe 3 shows it works. It was rejected for the palette because a layer is shared window state (everyone viewing that tab sees it), it needs the on-screen keyboard and key bar on the phone, and it needs the window resolved first. It is still the mechanism for the popup commands below.
  - Also rejected: one `rex.action` per palette command, listed directly in Rex's palette. It is static, needs regenerating whenever a repo is added, and puts user titles into Lua.
- **Popup commands become floating layers running the same TUI** (notifications, attach, rename, new mission, remove, nuke, stash push and pop), as the issue sketches.
  - The bounds come from each tmux popup's `-w` and `-h`, centred.
  - The layer gets `env.PATH` from the dispatcher (probe 3), and `AGENC_CALLING_PANE_ID`, `AGENC_CALLING_MISSION_UUID` and `AGENC_DIRPATH` when the test env set it.
  - Runner-up: a native pick per command. That rewrites each TUI, so it is a follow-up.
- **Keys bind to the named action `agenc_run`, not to Lua functions.** This matches tmux: a mission key pressed in a pane with no mission is swallowed, and the action fails with "No AgenC mission in this pane", which Rex reports to whoever pressed it.
  - Runner-up: a function binding that returns false, so a non-mission pane keeps Ctrl+P for shell history. Rejected for now: it costs one synchronous `agenc` exec per keypress, function bindings cannot be run with `rex do` (so they are untestable), and they are hidden from the palette.
- **Only `-n` (root-table) bindings are installed under Rex.** Table bindings (`prefix + a, x`) are skipped, and `rex inject` lists them.
  - Runner-up: emit `ctrl+b>a>x` key sequences. Rejected because it makes Ctrl+B a sequence prefix in every Rex terminal.
  - The existing `tmuxKeybinding` field is reused, translated. There is no new `rexKeybinding` field (YAGNI).
- **Binding keys translate literally (`C-m` becomes `ctrl+m`). Send-keys translates by what tmux sends (`C-m` becomes `enter`).** These are two functions on purpose; probe 1 is why.
- **Send-keys:**
  - The full tmux name set Rex can express is translated. `M-<char>` is sent as the text ESC followed by the char, because `alt+shift+x` loses the shift (probe 2).
  - A tmux-shaped name that Rex cannot send is refused with an error naming it. Every key is validated before anything is sent.
  - Runner-up: keep typing unknown names as text (today's behaviour). Rejected because `C-'` would silently type nothing, and a typo such as `C-Spcae` would type words into Claude.
- **Dispatch runs in the CLI (`agenc rex dispatch`).** This follows the tmux palette precedent, where the CLI runs `tmux run-shell`. The process is started by Rex's own server, so it is not sandboxed.
  - Runner-up: a server endpoint through `terminal.Backend`. Rejected because it adds layer, split and tab methods to the interface that only Rex would implement.
- **Draft under Rex:**
  - The split takes focus, because Rex has no copy mode to leave the mission pane in.
  - It pastes with `block.event` paste through the server. Runner-up: `rex send`, as the issue sketched. Rejected because it types newlines, and every line would submit to Claude.
- **The agenc path and PATH are embedded as constants.** The server's PATH lacks Homebrew (probe 3).
  - The agenc path is `os.Executable()`: the path of the binary that ran `agenc rex inject`, which for a Homebrew install is the stable symlink, so an upgrade does not break it.
  - PATH is the caller's `$PATH` at install time.
- **Nothing rewrites `agenc.lua` in the background.**
  - `agenc rex inject` writes it. So do the five config commands that already call `tmux.RefreshKeybindings`, when AgenC's sentinel is present.
  - Runner-up: the server's 5-minute writer loop. Rejected because the server's PATH can differ from the shell's, so the file would flap and reload the user's keymap every five minutes.
  - The cost: after an upgrade that changes the template, the user re-runs `agenc rex inject`. The file's header names that command.

Not in this milestone
---------------------

- Keeping Ctrl+P and Ctrl+N for the shell in panes with no mission (the function-binding runner-up).
- Native picks for attach, notifications and rename on the phone; they use layers for now.
- `exitTmux` and the root `agenc detach` alias. Rex has no "detach the client"; under Rex the builtin is hidden from the palette.
- tmux table bindings (`prefix + a, x`) under Rex.
- A per-client popup. Rex has no per-client layer (research doc, gap 5).

Review Focus
------------

1. **A binding steals Enter or Tab, and the user cannot submit a prompt.**
   - Tests: `TestBindingKeyKeepsCtrlMAndCtrlILiteral` and `TestGeneratedLuaNeverBindsEnterOrTab` (Task 2).
   - Live: Task 9 types Enter and Tab in a mission after install.
2. **Lua injection through config-derived strings** (a custom command name, PATH, or an agenc path containing `"`, `\`, a newline, `]]` or invalid UTF-8).
   - Tests: `TestLuaStringHostileCorpus` and `TestLuaStringIsPrintableASCII` (Task 2), plus `TestLuaStringRoundTripsThroughRex`, which runs under the `rexlive` build tag via `rex do -e`.
3. **Install damages the user's config, or the test env touches the real one.**
   - Tests: `TestRexInjectRefusesPathOutsideDirpathUnderTestEnv`, `TestRexInjectIsByteIdempotent`, `TestRexInjectPreservesUserContent` and `TestRexUninjectRemovesOnlyOurs` (Task 5).
   - e2e: the inject and uninject section (Task 5).
4. **Dispatch does nothing visible.** For example: fzf is not found (probe 3), the mission resolves from the wrong block when pressed on the phone, a new builtin falls through to `sh -c tmux …`, or a long command is killed when the action returns.
   - Tests: `TestLayerArgsCarryPATHAndCallerEnv`, `TestEveryBuiltinHasARexPlanOrIsHidden` and `TestDispatchNoMissionExitsWithMessage` (Tasks 3 and 4).
   - Live: Task 9 runs each key's action through `rex do`.
5. **Send-keys half-sends, or types a key name as words.**
   - Tests: `TestSendKeysRefusesBeforeSendingAnything`, `TestTranslateSendKeyByteEquivalents` and `TestSendKeysUnsupportedKeyIs400` (Task 1).

---

### Task 1: Send-keys translation (#10)

**Files:** modify `internal/rex/keys.go`, `internal/rex/backend.go` (`SendKeys`), `internal/terminal/terminal.go`, `internal/server/missions.go` (`handleSendKeys`) and `cmd/mission_send_keys.go` (help text). Tests go in `internal/rex/keys_test.go`, `internal/rex/backend_test.go` and `internal/server/terminal_seam_test.go`.

**Interfaces:**
- `var ErrUnsupportedKey = errors.New("unsupported key")` in `internal/terminal`. A backend wraps it, and the handler maps `errors.Is` to 400.
- `type sendItem struct{ key string; text string }`, exactly one of them set.
- `func translateSendKey(tmuxName string) (sendItem, error)` replaces `translateKey`. tmux name lookup is case-insensitive, as in tmux.
  - Named keys: Enter, Escape, Tab, BTab (`shift+tab`), BSpace, Space, Up, Down, Left, Right, Home, End, IC and Insert, DC and Delete, PPage, PageUp and PgUp, NPage, PageDown and PgDn, F1–F12, KP0–KP9 (`[Numpad0]`…), KPEnter, `KP/`, `KP*`, `KP-`, `KP+` and `KP.` (the `[Numpad…]` codes).
  - Modifiers `C-`, `M-` and `S-` in any order, and `^x` meaning `C-x`.
  - `C-<letter>` gives `ctrl+<lower>`, except `C-m` gives `enter`, `C-i` gives `tab` and `C-[` gives `escape`.
  - `C-Space`, `C-@` and `C-2` give `ctrl+space`. `C-\` and `C-]` stay as they are. `C-_` and `C-/` give `ctrl+/`. `C-^` and `C-6` give `ctrl+6`. `C-?` gives `backspace`.
  - `M-<char>` gives the text `"\x1b"+char`. `M-`, `C-` or `S-` with a named key gives `alt+`, `ctrl+` or `shift+` with that key, joined in Rex's order. `C-M-<letter>` gives `ctrl+alt+<lower>`.
  - Anything else of tmux shape is an error that wraps `ErrUnsupportedKey`: modifier syntax with any other base (for example `C-'`, `C-.`, `S-a`, `M-`), `F13` and above, or an unknown `KP…`. Every other string is text.
- `SendKeys` translates every key first, and returns the first error before any `rex` call.

- [ ] Write the tests:
  - `TestTranslateSendKeyByteEquivalents`: a table covering every row above, including `C-m` to `enter`, `C-i` to `tab`, `M-X` to the text `"\x1bX"`, `C-Left` to `ctrl+left`, `enter` (lowercase) to `enter`, and `hello` to the text.
  - `TestTranslateSendKeyRefusesInexpressible`: `C-'`, `C-.`, `C--`, `S-a`, `F13`, `KPfoo` and `C-` each error with `errors.Is(err, terminal.ErrUnsupportedKey)`, and the message quotes the name.
  - `TestSendKeysRefusesBeforeSendingAnything`: keys `["hello", "C-'", "Enter"]` give zero recorded `rex` calls.
  - `TestSendKeysBatchesKeysAndSendsTextAfterDashDash`: the existing behaviour, still green.
  - `TestSendKeysUnsupportedKeyIs400` (server, on the fake returning the wrapped error).
- [ ] Update the `mission send-keys` `Long` text: Rex is supported, the names are listed, and names Rex cannot send are refused. Run `go test ./internal/rex/ ./internal/server/ ./cmd/ -run 'Key|HelpText'` and `make check`.
- [ ] Commit: `fix(rex): translate the full tmux key-name set for send-keys and refuse what Rex cannot send (#10)`.

### Task 2: Binding keys, Lua escaping and the `agenc.lua` generator

**Files:** create `internal/rex/keybindings.go` and `internal/rex/keybindings_test.go`. Pure functions; nothing runs `rex`.

**Interfaces:**
- `func BindingKey(tmuxBindArgs string) (string, error)`.
  - It accepts only `-n KEY`. Modifiers map literally (`C-` to `ctrl+`, `M-` to `alt+`, `S-` to `shift+`), and named keys use Task 1's table. Letters are lowercased, and punctuation is kept.
  - The result must pass `validRexKey`. Anything else is an error saying why, for example "table bindings are not installed under Rex".
- `func validRexKey(k string) bool`: `^((ctrl|alt|shift)\+)*([a-z0-9]|f([1-9]|1[0-2])|enter|escape|tab|space|backspace|delete|insert|home|end|pageup|pagedown|up|down|left|right|['.,;/\\\[\]=` + "`" + `-])$`.
- `func luaString(s string) string`.
  - Output is `"` plus each byte, then `"`. Bytes 0x20–0x7e other than `"` and `\` are copied as they are. `"` becomes `\"` and `\` becomes `\\`. Every other byte becomes `\ddd`, always three decimal digits.
  - The output is pure printable ASCII.
- `type LuaBinding struct{ RexKey, Command string }` (`Command` empty for the palette).
- `type LuaParams struct{ AgencPath, PATH, AgencDirpath string; Bindings []LuaBinding }`.
- `func GenerateAgencLua(p LuaParams) string`. The header reads "Generated by: agenc rex inject. Do not edit; re-run agenc rex inject after upgrading AgenC." The body:
  - local constants `agenc` and `env` (`PATH`, and `AGENC_DIRPATH` only when set);
  - a helper `argv(ctx, ...)` that appends `--block ctx.block_id` and `--session ctx.session_id` when present, followed by `--` and the arguments;
  - `rex.action{name="agenc_palette", title="AgenC: Command Palette", …}`. It execs `palette-items` with a 10-second timeout, `rex.json.decode`s the output, calls `rex.ui.pick{title=…, placeholder="Search AgenC commands", items=…}`, returns on `nil`, and otherwise runs the dispatch;
  - `rex.action{name="agenc_run", title="AgenC: Run Command", args={command="string?"}, …}`, which falls back to the palette when no command is given;
  - the dispatch is `rex.exec(argv, {env=env, timeout=25})`. On `not r.ok` it raises `error(<trimmed stderr>, 0)`;
  - one `rex.bind(luaString(key), "agenc_palette")` or `rex.bind(luaString(key), "agenc_run", {command = luaString(name)})` per binding;
  - no `rex.set`, no `rex.unbind`, and no top-level API calls.
- `func BuildLuaBindings(paletteKey string, resolved []config.ResolvedPaletteCommand, rexSupported func(config.ResolvedPaletteCommand) bool) (bindings []LuaBinding, skipped []string)`. A skip carries the command name and the reason.

- [ ] Write the tests:
  - `TestBindingKeyTranslatesTodaysDefaults`: `-n C-y`, `-n C-n`, `-n C-m`, `-n C-i`, `-n C-p`, `-n C-'` and `-n C-.` become `ctrl+y`, `ctrl+n`, `ctrl+m`, `ctrl+i`, `ctrl+p`, `ctrl+'` and `ctrl+.`.
  - `TestBindingKeyKeepsCtrlMAndCtrlILiteral`.
  - `TestBindingKeyRejectsTableAndJunk`: `f`, `-T agenc x`, `-n C-"`, `-n C-a; os.exit()`, and `-n` alone.
  - `TestLuaStringHostileCorpus`: `"`, `\`, `\n`, `\r`, NUL, `]]`, `"); os.exit() --`, an emoji, `\xff`, and `"\x001"`, which must escape as `\0001`, not `\01`. Each decodes back to its input through a test-only decoder of exactly this grammar.
  - `TestLuaStringIsPrintableASCII`: a fuzz or quick-check style test that the output matches `^"([ !#-\[\]-~]|\\\\|\\"|\\[0-9]{3})*"$`.
  - `TestGeneratedLuaGolden`: a golden file in `internal/rex/testdata/agenc.lua.golden` for today's defaults.
  - `TestGeneratedLuaNeverBindsEnterOrTab`.
  - `TestGeneratedLuaHasNoRuntimeInterpolation`: a scan of the generated source finds `ctx.` only inside the `argv` helper's table constructor, with no `..` concatenation and no `os.` or `io.` calls.
  - `TestBuildLuaBindingsSkipsTmuxOnlyAndTableKeys`.
  - `TestLuaStringRoundTripsThroughRex` (`//go:build rexlive`): `rex --autostart=false do -e 'return '..luaString(s) --json` decodes to `s` for the whole corpus.
- [ ] Implement, then run `go test ./internal/rex/` and `make check`. Run `rex --autostart=false config check <generated golden>` once, with `dangerouslyDisableSandbox`, and expect exit 0 with 7 bindings and 2 actions.
- [ ] Commit: `feat(rex): generate agenc.lua keybindings with escaped constants (#9)`.

### Task 3: Rex plans for palette commands, and the Rex calls

**Files:** create `internal/rex/dispatch.go` and `internal/rex/dispatch_test.go`.

**Interfaces:**
- `type PlanKind int`, with values `PlanArgv`, `PlanLayer`, `PlanSplitShell`, `PlanSplitArgv`, `PlanNewTab`, `PlanShell` and `PlanUnsupported`.
- `type Plan struct{ Kind PlanKind; Argv []string; W, H float64; MissionDir bool }`.
- `func PlanFor(cmd config.ResolvedPaletteCommand) Plan`.
  - A builtin whose `Command` still equals its default in `config.BuiltinPaletteCommands` uses the table in this plan's opening section. The layer bounds are 0.95/0.90, 0.68/0.63 and 0.85/0.80, as in the tmux `-w`/`-h`.
    - `quickClaude`, `talkToAgenc`, `detachMission`, `stopMission`, `reloadMission`, `sendFeedback`, `joinDiscord` and `starAgenc` use `PlanArgv`, with the `$AGENC_CALLING_MISSION_UUID` argument filled in at dispatch.
    - `shell` uses `PlanNewTab`. `copyMissionUuid` uses `PlanShell`. `exitTmux` uses `PlanUnsupported`.
  - Anything else uses `PlanShell`, unless `strings.Contains(Command, "tmux")`, which gives `PlanUnsupported`.
  - `open-repo-*` entries use `PlanArgv`.
- `type Runner struct{ run func(stdin []byte, args ...string) ([]byte, error) }`, wired by `NewRunner()` to `rex --autostart=false …`.
- `func (r Runner) OpenLayer(callerBlock string, argv []string, env map[string]string, w, h float64) error`.
  - It reads the window from `block inspect --json`, then calls `api call -s <callerBlock> session.new_layer -` with JSON on stdin.
  - The body carries `bounds [(1-w)/2, (1-h)/2, w, h]`, `focus: true`, the label `agenc` and `options {command: argv, env: env}`.
- `func (r Runner) Split(callerBlock, cwd string, argv []string, env map[string]string) error` runs `split -b <block> --split=right -c <cwd> --env K=V… [-- argv…]`.
- `func (r Runner) NewTab(session, cwd string, env map[string]string) error` runs `run -s <session> -c <cwd> --env …`.

- [ ] Write the tests:
  - `TestEveryBuiltinHasARexPlanOrIsHidden`: iterate `config.BuiltinPaletteCommandOrder()`. Each builtin gets a plan other than `PlanShell` with a `tmux` command. This is what stops a new builtin from silently falling through.
  - `TestOverriddenBuiltinUsesShellOrUnsupported`.
  - `TestCustomTmuxCommandIsUnsupported`.
  - `TestLayerArgsCarryPATHAndCallerEnv`: the recorded stdin JSON has the `env.PATH` given, `AGENC_CALLING_PANE_ID`, centred bounds, and an argv that is the exact slice passed in.
  - `TestSplitPassesArgvAfterDashDash`.
  - `TestRunnerAlwaysPassesAutostartFalse`.
- [ ] Implement, then run `go test ./internal/rex/` and `make check`.
- [ ] Commit: `feat(rex): map palette commands to Rex layers, splits and tabs (#9)`.

### Task 4: `agenc rex palette-items` and `agenc rex dispatch`

**Files:**
- Create `cmd/rex.go` (group "Manage AgenC's Rex integration"), `cmd/rex_palette_items.go`, `cmd/rex_dispatch.go` and `cmd/rex_dispatch_test.go`.
- Modify `cmd/command_str_consts.go` and `cmd/tmux_resolve_mission.go`, extracting `resolveMissionUUIDForPane(paneID string) string` with tmux behaviour unchanged.
- Modify `docs/system-architecture.md` and `scripts/e2e-test.sh`.

**Interfaces:**
- `agenc rex palette-items [--block B]` (hidden). It prints `{"title": "...", "items": [{"id", "title", "subtitle", "detail"}]}`.
  - The entries come from `buildPaletteEntries(missionUUID)`, minus `PlanUnsupported`.
  - `detail` is `BindingKey(...)` when the key translates.
  - `title` is `AgenC`, or `AgenC — N unread notifications`.
  - There is no ANSI anywhere.
- `agenc rex dispatch [--block B] [--session S] -- NAME` (hidden).
  - It finds NAME among the palette entries (unknown gives exit 1). It resolves the mission from `--block`.
  - A mission-scoped NAME with no mission exits 3 with `No AgenC mission in this pane` on stderr.
  - It builds `env` as `PATH`, `AGENC_CALLING_PANE_ID=B`, `REX_BLOCK=B` (which `getCallerTarget` reads), `AGENC_CALLING_MISSION_UUID` when scoped, and `AGENC_DIRPATH`/`AGENC_TEST_ENV` as `buildPaletteDispatchCommand` sets them. It drops `TMUX`, `TMUX_PANE` and `AGENC_CALLING_SESSION_NAME`.
  - Then it runs the plan. `PlanArgv` and `PlanShell` start the child with `Setsid` and its output appended to the palette log, and return at once. The other plans use `rex.Runner`.
- **Task-time probe:** confirm that a `Setsid` child of `agenc rex dispatch` survives the action returning. Write a scratch Lua file whose action `rex.exec`s `agenc rex dispatch -- quickClaude` against a throwaway session, run it with `rex do FILE --action`, and check that the mission appears. If Rex kills it, change the generated Lua to `rex.exec.start(..., {detach=true})` for `PlanArgv` and `PlanShell` names, which `palette-items` marks. Record the result in the commit body.

- [ ] Write the tests:
  - `TestPaletteItemsHidesMissionScopedWithoutBlock`.
  - `TestPaletteItemsOmitsUnsupported` (`exitTmux`).
  - `TestPaletteItemsJSONHasNoANSI`.
  - `TestDispatchNoMissionExitsWithMessage`.
  - `TestDispatchEnvDropsTmuxAndSetsCaller`.
  - `TestDispatchArgvFillsMissionUUID`: `detachMission` becomes `[agenc mission detach <uuid>]`, with no shell.
  - `TestResolveMissionForPaneTmuxUnchanged`.
  - e2e:
    - `agenc-test rex palette-items` passes `run_test_output_contains` for `"id":"showNotifications"`, and passes `run_test_output_lacks` for `detachMission` and for `exitTmux`.
    - `rex palette-items` joins the ANSI list.
    - `rex dispatch -- noSuchCommand` exits 1.
- [ ] Implement, then run `make check` and `make e2e`.
- [ ] Commit: `feat(rex): add palette-items and dispatch for Rex keybindings (#9)`.

### Task 5: `agenc rex inject` and `agenc rex uninject`

**Files:**
- Create `cmd/rex_inject.go`, `cmd/rex_uninject.go`, `internal/rex/install.go` and `internal/rex/install_test.go`.
- Modify the five `tmux.RefreshKeybindings` callers in `cmd/config_set.go`, `config_unset.go` and `config_palette_command_{add,update,rm}.go`, to also call `rex.RefreshIfInstalled(agencDirpath string) error` (`internal/rex/install.go`): a no-op unless AgenC's sentinel is in `init.lua`, otherwise regenerate, check, install and reload. Callers log a warning on failure, exactly like the tmux call.
- Modify `internal/terminal/terminal.go` (the package comment no longer says "handled in M4") and `scripts/e2e-test.sh`.

**Interfaces:**
- `func RexConfigFilepath(getenv func(string) string, home string) string`: `REX_CONFIG`, else `$XDG_CONFIG_HOME/rex/init.lua`, else `~/.config/rex/init.lua`.
- `const sentinelBegin = "-- >>> AgenC keybindings (agenc rex uninject removes this) >>>"` and `sentinelEnd = "-- <<< AgenC keybindings <<<"`. The block between them is `require("agenc")`.
- `func Install(initPath, luaContent string) (InstallResult, error)`.
  - It writes `agenc.lua.tmp`, then renames it to `agenc.lua` beside `initPath`.
  - It creates `init.lua` holding only the block when the file is absent. When the block is present and identical, it changes nothing. When it is absent, it appends a blank line and the block.
  - It reports `{CreatedInit, WroteLua, AddedInclude bool}`.
- `func Uninstall(initPath string) (UninstallResult, error)`. It removes the block and `agenc.lua`, and deletes `init.lua` when nothing but whitespace is left.
- `func GuardTestEnv(initPath, agencDirpath string) error`. Under `config.IsTestEnv()`, it errors unless `initPath` is inside `agencDirpath` after `filepath.Clean` and `EvalSymlinks` on the parent.
- `agenc rex inject`:
  1. Guard the test env.
  2. Build the bindings, and print each skipped key with its reason.
  3. Generate the file, and run `rex --autostart=false config check <tmp agenc.lua> --json`, aborting on any error-severity diagnostic. If the `rex` binary is missing, skip the check with a warning.
  4. Install.
  5. Outside the test env, run `rex --autostart=false config reload`, then `rex keymap --json`. Warn when no binding's source is `agenc.lua`, because that means the server reads another config, so `REX_CONFIG` should be checked in the server's environment.
  6. Print the paths it touched.
- `agenc rex uninject` does the same, in reverse.

- [ ] Write the tests (in `t.TempDir()`, with `t.Setenv`):
  - `TestRexConfigFilepathPrecedence`.
  - `TestRexInjectCreatesInitOnlyWhenAbsent`.
  - `TestRexInjectIsByteIdempotent`: run twice and compare both files' bytes.
  - `TestRexInjectPreservesUserContent`: user lines before and after the block survive inject, re-inject and uninject byte-for-byte.
  - `TestRexUninjectRemovesOnlyOurs`.
  - `TestRexUninjectDeletesInitOnlyWhenEmpty`.
  - `TestRexInjectRefusesPathOutsideDirpathUnderTestEnv`, including a symlinked parent that points outside.
  - `TestRefreshIfInstalledNoopWithoutSentinel`.
  - e2e, under the test env:
    - With `REX_CONFIG` unset, `rex inject` exits 1 and names `AGENC_TEST_ENV`.
    - With `REX_CONFIG=$test_env/rex/init.lua` and a pre-seeded user line: inject, inject again (`cmp` the bytes unchanged), uninject; the user line survives and `agenc.lua` is gone.
    - Both commands join the ANSI list.
- [ ] Implement, then run `make check` and `make e2e`.
- [ ] Commit: `feat(rex): install and remove AgenC keybindings in the Rex config (#9)`.

### Task 6: Side draft pastes under Rex

**Files:** modify `internal/terminal/terminal.go`, `internal/terminal/fake.go`, `internal/rex/backend.go`, `internal/server/server.go`, `internal/server/missions.go`, `internal/server/client.go`, `cmd/mission_draft.go` (Rex branch only) and `docs/system-architecture.md`.

**Interfaces:**
- `type Paster interface{ Paste(paneID, text string) error }` in `internal/terminal`.
- `(*rex.Backend).Paste` runs `rex --autostart=false api call -s <block> block.event -`, with stdin `{"block_id": B, "event": {"type": "paste", "payload": {"text": T}}}`, encoded with `encoding/json`.
- `func IsBlockID(paneID string) bool` in `internal/rex`.
- `POST /missions/{id}/paste {"text": "..."}`. It returns 501 when the backend is not a `Paster`, 400 for empty text, and 404 or 400 for mission-state errors as in `handleSendKeys`.
- `(*server.Client).PasteToMission(id, text string) error`.
- `mission draft`: when `rex.IsBlockID(*mission.TmuxPane)`, it sends the file's text with `PasteToMission` instead of the tmux calls.

- [ ] **Task-time probe** (throwaway `agenc-plan-*` session, killed afterwards): paste into a block running `printf '\033[?2004h'; stty raw -echo; exec cat > FILE`, and check `od -c FILE` for `ESC[200~`. If the markers are missing, wrap the text in them, and record the result.
- [ ] Write the tests:
  - `TestRexPasteSendsJSONOnStdin`: text with quotes, a newline and `--flag` arrives exactly, and the argv holds no text.
  - `TestPasteEndpointNotPasterIs501`.
  - `TestPasteEndpointRexPastesToMissionPane`.
  - `TestDraftUsesTmuxForTmuxPane`: the tmux argv is unchanged (`buildPasteBufferArgs`).
- [ ] Implement, then run `make check`.
- [ ] Commit: `feat(rex): paste side drafts into the mission's Rex block (#9)`.

### Task 7: Detach picker under Rex

**Files:** modify `internal/server/client.go` (`ListMissionsRequest.ShownWithPane string`), `internal/server/missions.go` (`handleListMissions`), `cmd/mission_detach.go` and `docs/system-architecture.md`.

**Interfaces:**
- The query parameter `shown_with_pane=<block>`. The server resolves `SessionOfPane(pane)`, then keeps missions whose pane's `linkedPaneSessions()` entry contains that session. An unresolvable pane is 400.
- `mission detach` with no args and no tmux session, but with `REX_BLOCK` set, lists with `ShownWithPane` and keeps `isMissionRunning`, then uses the existing picker. The tmux branch is unchanged.

- [ ] Write the tests:
  - `TestListMissionsShownWithPaneFiltersToCallerSession` (fake `LinkedSessions` and `SessionOfPane`).
  - `TestListMissionsShownWithPaneUnresolvableIs400`.
  - `TestDetachPickerTmuxBranchUnchanged`: `filterLinkedMissions` is still used when a session is known.
  - Remove the "the detach picker needs a tmux session" error, and grep the help text for its wording.
- [ ] Implement, then run `make check`.
- [ ] Commit: `feat(rex): make the mission detach picker work under Rex (#9)`.

### Task 8: Docs and the Adjutant prompt

**Files:** modify `internal/claudeconfig/adjutant_claude.md`, `docs/system-architecture.md` and `README` or the user docs, if they list keybindings.

**Content:**
- `agenc rex inject` installs the keys, and `agenc rex uninject` removes them. Name the files touched.
- The table of keys.
- On the iPhone, open Rex's command palette and choose "AgenC: Command Palette".
- Only `-n` keybindings are installed, and tmux-only custom commands are hidden under Rex.
- `mission send-keys` accepts tmux key names and refuses the ones Rex cannot send.
- Re-run `agenc rex inject` after upgrading AgenC.

- [ ] Run `go test ./internal/config/ ./cmd/ -run 'Drift|Roundtrip'` and `make check`.
- [ ] Commit: `docs(adjutant): explain Rex keybindings, the palette and send-keys names (#9, #10)`.

### Task 9: Live check

**Files:** modify `scripts/rex-smoke.sh`.

**New sections:** they use the existing namespace isolation, `rexc` and the `wait_until` helpers, and run `rex ls` before and after.
- **7a. Generated config.**
  - `agenc-test rex inject` with `REX_CONFIG=$test_env/rex/init.lua` exits 0.
  - `rexc config check $test_env/rex/agenc.lua --json` has no errors and reports 2 actions.
  - Positive control: a deliberately broken copy (a stray `"`) must fail the check.
- **7b. Each key's action, through `rex do`,** in the caller block of a running mission:
  - `rexc do $test_env/rex/agenc.lua --action agenc_run command=<name> -s <caller> -b <mission block>`.
  - `sideShell`: a new block exists in the mission's window, and its `pwd` is the mission's agent directory.
  - `draft`: a new block whose process is `agenc`. Then `mission send-keys`-style paste text arrives in the mission block (check with `rex capture`).
  - `showNotifications`, `switchMission` and `renameSession`: a `floating` layer exists in the caller window, and its capture shows the fzf prompt within 5 s. Send `escape`, and the layer is gone.
  - `detachMission`: the mission window leaves the caller session.
  - From a plain shell block: `agenc_run command=sideShell` exits non-zero, and stderr says "No AgenC mission in this pane".
- **7c. send-keys:**
  - `${agenc_test} mission send-keys <id> C-m` reaches the block as `\r`, captured through a raw `cat` side block.
  - `C-'` exits non-zero and sends nothing (the capture is unchanged).
- [ ] Run `bash -n scripts/rex-smoke.sh`, `make build`, then `scripts/rex-smoke.sh` with `dangerouslyDisableSandbox: true`. Every line must say PASS, with `rex ls` unchanged. Then run `make e2e`.
- [ ] Commit: `test(rex-smoke): cover Rex keybinding actions, layers and send-keys (#9, #10)`.
- [ ] **User steps.** Rex has no CLI to press a key or answer a `ui.pick` without a person, and the implementer must not touch `~/.config/rex`. Ask Steve to do the following and report each result:
  1. In a Rex tab, run `agenc rex inject`. Confirm it prints the paths, and that `rex keymap` lists `ctrl+y` from `agenc.lua`.
  2. **Mac.** In a mission tab, press Ctrl+Y, pick "Side Shell", then close it. Press Ctrl+M, Ctrl+N, Ctrl+. and Escape, Ctrl+P, Ctrl+', type, save and quit, and confirm the text is pasted. Press Ctrl+I last, which detaches. Then type a prompt and press **Enter**, and **Tab** in a shell, to confirm neither was stolen.
  3. **iPhone.** Open Rex's command palette, choose "AgenC: Command Palette", and pick "Notification Center". Confirm the native list appears, and say whether the layer is usable on the phone.
  4. If any of this is unwanted, `agenc rex uninject` undoes it.
