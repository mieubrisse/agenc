Rex inject names the keys it takes over
=======================================

Issue: swade1987/agenc#34. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

Rex config bindings apply in every Rex terminal, not only AgenC panes. After `agenc rex inject`, keys such as Ctrl+P and Ctrl+N (shell history) and Ctrl+Y (yank) stop reaching the shell everywhere. Inject prints only a count today: `Wrote <path> (7 bindings)` (`internal/rex/install.go:733`). The user cannot see what they gave up.

Today's defaults, from `internal/rex/testdata/agenc.lua.golden:110-116`: ctrl+y (palette), ctrl+n (showNotifications), ctrl+m (switchMission), ctrl+i (detachMission), ctrl+p (sideShell), ctrl+' (draft), ctrl+. (renameSession).

Approaches
----------

1. **Inject prints one line per binding after the count, plus one warning line (chosen).** Built from the bindings inject already computed (`LuaParams.Bindings`), so the list is exactly what was written.
2. A separate `agenc rex keys` command. Rejected: the user decides at inject time, and a second command is easy to never run.
3. Ask for confirmation before binding. Rejected: inject is run by scripts and agents; a prompt would hang them (see #37).

Design
------

- A pure function `describeBindings(bindings []LuaBinding) []string` in `internal/rex/install.go` returns one line per binding, in binding order: `  ctrl+y  opens the AgenC command palette` for the palette binding (empty `Command`), `  ctrl+p  runs the sideShell palette command` otherwise.
- Inject prints, after the existing `Wrote …` or `… is already up to date …` line, when there is at least one binding: the line `These keys now run AgenC in every Rex terminal, not only AgenC's, so they no longer reach the program running there (for example a shell's Ctrl+P and Ctrl+N history keys):` followed by `describeBindings`' lines. Uninject's output is unchanged.
- `docs/rex.md` lists the seven default keys and the same consequence, and says how to change a key (`tmuxKeybinding` per palette command, `paletteTmuxKeybinding` for the palette) or remove them all (`agenc rex uninject`).
- The `agenc rex inject` help text gains one sentence saying the keys apply in every Rex terminal and that inject lists them. Regenerate `docs/cli/` through the Makefile (`make build` runs gendocs).

Non-goals: per-terminal scoping of bindings (Rex has none today, unverified beyond the issue's statement), changing the default keys.
