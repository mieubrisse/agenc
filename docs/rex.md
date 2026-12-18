Running missions in Rex
=======================

By default each mission runs in a tmux window. Set `terminalBackend: rex` and each mission opens as a [Rex](https://www.superlogical.com/rex) tab instead, which the Rex apps on the Mac and the iPhone show like any other tab. Rex must be installed and running.

Switching to Rex
----------------

The server reads the setting once, when it starts. To switch, stop your running missions, set the backend, then stop the server so the next command starts it on Rex:

```bash
agenc mission stop <mission-id>... # every running mission
agenc config set terminalBackend rex
agenc server stop
agenc rex inject                   # installs AgenC's keybindings into Rex
```

Using it
--------

`ctrl-y` opens the command palette, as it does in tmux. On the iPhone, open Rex's own command palette and choose "AgenC: Command Palette".

Rex applies these keys in every Rex terminal, not only AgenC's, so they stop reaching the program running there. `agenc rex inject` lists each key it binds. The defaults are:

- `ctrl-y` opens the command palette
- `ctrl-n` shows notifications
- `ctrl-m` attaches a mission
- `ctrl-i` detaches the mission
- `ctrl-p` opens a side shell
- `ctrl-'` opens a draft
- `ctrl-.` renames the session

This takes over a shell's `ctrl-p` and `ctrl-n` history keys and `ctrl-y` (yank). To change a key, set `tmuxKeybinding` on that palette command, or `paletteTmuxKeybinding` for the palette; to give them all back, run `agenc rex uninject`.

The draft opens the `EDITOR` that was set when `agenc rex inject` last ran, because a Rex split does not carry your shell's environment. After changing `EDITOR`, run `agenc rex inject` again.

A Rex tab's title starts with the mission's state:

- 🔴 Claude needs you
- 🟡 working, or waiting out a usage limit
- 🟢 finished its turn and waiting for you

Claude Code also reports its state to Rex itself, with Rex's program-status sequence (OSC 7501), so an unfocused mission tab shows Rex's own working spinner or blocked symbol as well. AgenC passes this through unchanged.

The mission's own Claude pane is labelled `Mission Claude <id>`, so on a phone you can tell it from a shell you opened yourself.

`agenc rex uninject` removes the keybindings again. The [configuration reference](configuration.md) covers the setting in full.
