## agenc config unset

Unset a config value

### Synopsis

Unset a configuration key in config.yml, reverting it to the default value.

Supported keys:
  attachedMissionLimit                       Max missions attachable to non-pool tmux sessions concurrently (unset removes the cap)
  paletteTmuxKeybinding                      Raw bind-key args for the command palette (default: "-T agenc k")
  terminalBackend                            Terminal multiplexer for mission windows: "tmux" or "rex" (default: "tmux"); read at server start: before switching, stop running missions with 'agenc mission stop' (a detached mission's window still lives in the old backend), then run 'agenc server stop'
  tmuxWindowTitle.busyBackgroundColor        Background color for window tab when Claude is working (default: "colour018", empty = disable)
  tmuxWindowTitle.busyForegroundColor        Foreground color for window tab when Claude is working (default: "", empty = disable)
  tmuxWindowTitle.attentionBackgroundColor   Background color for window tab when Claude needs attention (default: "colour136", empty = disable)
  tmuxWindowTitle.attentionForegroundColor   Foreground color for window tab when Claude needs attention (default: "", empty = disable)

```
agenc config unset <key> [flags]
```

### Options

```
  -h, --help   help for unset
```

### SEE ALSO

* [agenc config](agenc_config.md)	 - Manage agenc configuration

