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

A Rex tab's title starts with the mission's state:

- 🔴 Claude needs you
- 🟡 working, or waiting out a usage limit
- 🟢 finished its turn and waiting for you

`agenc rex uninject` removes the keybindings again. The [configuration reference](configuration.md) covers the setting in full.
