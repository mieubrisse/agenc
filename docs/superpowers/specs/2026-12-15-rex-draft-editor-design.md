Side Draft under Rex uses the user's editor
===========================================

Issue: swade1987/agenc#32. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

Side Draft runs `agenc mission draft`, which opens `$EDITOR` (default `vim`; `cmd/mission_draft.go:63-70`). Under tmux the popup inherits the tmux server's environment, so it uses the user's `EDITOR`. Under Rex, the draft is a split created through the Rex CLI. Its environment is Rex's login environment plus what AgenC passes, and AgenC passes no `EDITOR`. `rexDispatchEnv` (`cmd/rex_dispatch.go:284-303`) carries only PATH and AgenC's own variables, and the dispatcher's own environment is the table baked into `agenc.lua` at inject time (`internal/rex/keybindings.go:258-275`), which holds PATH and the AgenC variables only. In the split, the login PATH also comes before the PATH AgenC passes (measured: issue #32, and the PATH probe on 2026-12-15). So a bare editor name resolves against the login PATH, not the user's. The smoke test records this: its draft check drives the real `vim`, because "no EDITOR reaches it" (`scripts/rex-smoke.sh:597-601`).

Approaches
----------

1. **Capture `EDITOR` at inject and resolve it at dispatch (chosen).** `agenc rex inject` runs in the user's own shell, which is the environment Side Draft has under tmux. It already captures `PATH` there for `agenc.lua`; it captures `EDITOR` the same way when it is set. At dispatch, `rexDispatchEnv` passes `EDITOR` on. If its first word has no `/`, that word is first resolved against the dispatch PATH (the user's PATH captured at inject), so login-PATH order cannot choose a different binary. The remaining words are kept.
2. Read `EDITOR` from the user's login shell at dispatch time. Rejected: Rex already does that for the split. It does not pick up `EDITOR` exported from an interactive shell's rc file, which is where people usually set it.
3. A new AgenC config key for the editor. Rejected: it duplicates a setting the user already has, and the `--flag`/`config.yml` drift tests would need a new documented key for something `$EDITOR` already expresses.

Design
------

- `LuaParams` gains `Editor string`, filled from `os.Getenv("EDITOR")` at inject. `GenerateAgencLua` writes `EDITOR = <luaString>` into the `env` table only when it is non-empty. The value goes through `luaString` like every other constant.
- `rexDispatchEnv` takes the dispatcher's `EDITOR` (from `d.environ`) and, when it is non-empty, sets `env["EDITOR"]` to it, with the first word replaced by its absolute path if `exec.LookPath`, run against the dispatch PATH, finds it. If the lookup fails, the value passes through unchanged.
- `EDITOR` must reach the draft split. Check which env the `PlanSplitArgv` path passes (`rexChildEnviron`, `rexInteractiveEnv`), and make sure `EDITOR` is in it for the draft. Interactive shells (Side Shell, new tab) may receive it too, which is harmless.
- `docs/rex.md`: one sentence. Side Draft uses the `EDITOR` set when `agenc rex inject` last ran; re-run inject after changing it.
- Unchanged: tmux behaviour, and the `vim` default when `EDITOR` is empty.

Tests
-----

- Go: `GenerateAgencLua` writes `EDITOR` only when it is set, quoted; `rexDispatchEnv` resolves a bare first word against the given PATH and keeps the rest (`"ed -s"` → `"/abs/ed -s"`); it passes an absolute path or an unresolvable name through unchanged; it sets no `EDITOR` when none was given.
- Rex smoke (`make rex-smoke`, private server): section 7a runs inject with `EDITOR` set to a stand-in editor script in the smoke's work dir. The script records its arguments, writes the draft text into its file argument, and exits. Section 7b's draft check then asserts that the stand-in ran on this mission's draft file and that the text arrived in the mission's block, replacing the vim-driving steps and the comment that says no EDITOR reaches the split.
