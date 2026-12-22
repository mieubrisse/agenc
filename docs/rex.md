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

Using AgenC from another Mac
----------------------------

Rex for Mac runs every keybinding from its own Mac's Rex config, even when the tab belongs to a Rex server on another machine. So when you reach the Mac that runs AgenC from a second Mac, the keys only work after you install them on the second Mac as well:

```sh
agenc config set terminalBackend rex   # on the second Mac
agenc rex inject                       # on the second Mac
```

When a key is pressed in a tab whose session lives on another Rex server, AgenC runs its command on that server rather than locally, so the command palette and every palette command act on the missions there. The keys otherwise work as they do on the Mac that runs AgenC: you get the same pickers, starting or attaching a mission asks the app to move to its tab, and a key that fails says why. This assumes `agenc` is installed at the same path on both Macs, as Homebrew does. After upgrading AgenC, run `agenc rex inject` on the second Mac again.

Where a mission's tab lives
---------------------------

AgenC keeps a Rex session of its own, the pool (`agenc-pool` by default), where every mission's tab starts. A tab is in exactly one session at a time, so attaching and detaching move it. "Attach Mission" moves the tab into the session you pressed the key in, and "Detach Mission" moves it back to the pool, where the mission keeps running:

```mermaid
flowchart TB
    N["New mission"] --> Y["Your session"]
    N -->|"headless"| P["Pool session"]
    P -->|"Attach Mission"| Y
    Y -->|"Detach Mission"| P
```

Work in a session of your own, not in the pool: "Detach Mission" pressed in the pool has nowhere to move the tab, so it says the mission is already there.

You can rename the pool session: AgenC recognises it by its Rex session ID, not its name. If you close it, AgenC makes a new one, named `agenc-pool` again.

A mission you started yourself runs until you stop, archive or remove it. Only unattended missions (started with `--headless`, or by a cron job) are stopped by the idle timeout, after Claude has been idle for 30 minutes.
