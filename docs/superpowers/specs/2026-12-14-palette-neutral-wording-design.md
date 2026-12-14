Palette wording true under both backends
========================================

Issue: swade1987/agenc#39. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach below is my call, recorded here for him to check.

Why
---

Under Rex, the palette (native picker and floating-layer fallback) shows builtin descriptions written for tmux. On the iPhone, "Attach a mission to this tmux session" reads as wrong. Both backends build their rows from the same `BuiltinPaletteCommands` map (`internal/config/agenc_config.go:91`; Rex reads it through `rexPaletteEntries` in `cmd/rex_palette_items.go`).

Approaches
----------

1. **Neutral wording in the one shared map (chosen).** Three descriptions name tmux or a tmux action; reword them so they are true under either backend. No new code path.
2. Per-backend description variants chosen where Rex builds its items. Rejected: a second copy of every description to keep in step, for wording that can simply be neutral.
3. Leave the map alone and rewrite "tmux" to "Rex" at render time. Rejected: string surgery on user-visible text, and it would also rewrite a user's own palette entries.

Design
------

- "Attach a mission to this tmux session (auto-resumes stopped/archived missions)" becomes "Attach a mission to this session (auto-resumes stopped/archived missions)".
- "Unlink the focused mission from this tmux session (keeps running)" becomes "Unlink the focused mission from this session (keeps running)".
- "Split pane and open a shell in the current mission's workspace" becomes "Open a shell beside the mission, in its workspace".
- A unit test fails if any builtin palette command's title or description contains "tmux" (case-insensitive), so a new builtin cannot reintroduce it.

Non-goals: the `Command` strings (some builtins run tmux commands; Rex already plans those as unsupported or translates them), user-configured palette entries, and other tmux mentions in help text.
