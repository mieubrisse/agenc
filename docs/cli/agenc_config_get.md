## agenc config get

Get a config value

### Synopsis

Get the current value of a configuration key.

Prints "unset" if the key has not been explicitly set.

Supported keys:
  attachedMissionLimit                       Max missions attachable to non-pool tmux sessions concurrently (positive integer; unset = no cap)
  claudeArgs                                   Claude Code flags every mission starts with, ahead of its own (comma-separated, e.g., "--model,opus,--chrome"); a default model goes here
  claudeBinary                               Absolute path of the claude binary, for when the server cannot find claude on PATH (a leading ~/ is allowed; unset = search PATH, then known install locations)
  claudeCodeOAuthToken                       Claude Code OAuth token (stored in secure token file, not config.yml); prefer 'agenc token set/clear'
  paletteTmuxKeybinding                      Raw bind-key args for the command palette (default: "-n C-y")
  sessionTitleMaxWords                       Max words in auto-generated session titles (default: 15; range: 3-50)
  shellPathMode                              How the server asks your shell for PATH at start: "interactive" (default), "login" or "off"; read at server start: run 'agenc server stop' to apply
  terminalBackend                            Terminal multiplexer for mission windows: "tmux" or "rex" (default: "tmux"); read at server start: before switching, stop running missions with 'agenc mission stop' (a detached mission's window still lives in the old backend), then run 'agenc server stop'
  tmuxWindowTitle.busyBackgroundColor        Background color for window tab when Claude is working (default: "colour018", empty = disable)
  tmuxWindowTitle.busyForegroundColor        Foreground color for window tab when Claude is working (default: "", empty = disable)
  tmuxWindowTitle.attentionBackgroundColor   Background color for window tab when Claude needs attention (default: "colour136", empty = disable)
  tmuxWindowTitle.attentionForegroundColor   Foreground color for window tab when Claude needs attention (default: "", empty = disable)

```
agenc config get <key> [flags]
```

### Options

```
  -h, --help   help for get
```

### SEE ALSO

* [agenc config](agenc_config.md)	 - Manage agenc configuration

