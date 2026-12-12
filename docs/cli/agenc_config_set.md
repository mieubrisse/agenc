## agenc config set

Set a config value

### Synopsis

Set a configuration key.

Supported keys:
  attachedMissionLimit                       Max missions attachable to non-pool tmux sessions concurrently (positive integer; unset = no cap)
  claudeArgs                                   Claude Code flags every mission starts with, ahead of its own (comma-separated, e.g., "--model,opus,--chrome"; empty to clear); a default model goes here
  claudeCodeOAuthToken                       Claude Code OAuth token (stored in secure token file, not config.yml); prefer 'agenc token set/clear'
  paletteTmuxKeybinding                      Raw bind-key args for the command palette (default: "-T agenc k")
  sessionTitleMaxWords                       Max words in auto-generated session titles (default: 15; range: 3-50)
  terminalBackend                            Terminal multiplexer for mission windows: "tmux" or "rex" (default: "tmux"); read at server start: before switching, stop running missions with 'agenc mission stop' (a detached mission's window still lives in the old backend), then run 'agenc server stop'
  tmuxWindowTitle.busyBackgroundColor        Background color for window tab when Claude is working (default: "colour018", empty = disable)
  tmuxWindowTitle.busyForegroundColor        Foreground color for window tab when Claude is working (default: "", empty = disable)
  tmuxWindowTitle.attentionBackgroundColor   Background color for window tab when Claude needs attention (default: "colour136", empty = disable)
  tmuxWindowTitle.attentionForegroundColor   Foreground color for window tab when Claude needs attention (default: "", empty = disable)

The paletteTmuxKeybinding value is inserted verbatim after "bind-key" in the
tmux config. By default ("-T agenc k") it lives in the agenc key table, reached
via prefix + a. To make a global keybinding that works anywhere without a prefix,
use "-n BINDING". For example:

  agenc config set paletteTmuxKeybinding "-n C-y"

This binds Ctrl-y globally so the palette opens with a single keystroke.

Window coloring examples:

  # Set background to red when Claude is busy
  agenc config set tmuxWindowTitle.busyBackgroundColor red

  # Set foreground to white when Claude is busy
  agenc config set tmuxWindowTitle.busyForegroundColor white

  # Use tmux color numbers (see 'tmux list-colors')
  agenc config set tmuxWindowTitle.attentionBackgroundColor colour220

  # Disable busy background coloring
  agenc config set tmuxWindowTitle.busyBackgroundColor ""

  # Disable attention foreground coloring
  agenc config set tmuxWindowTitle.attentionForegroundColor ""

```
agenc config set <key> <value> [flags]
```

### Options

```
  -h, --help   help for set
```

### SEE ALSO

* [agenc config](agenc_config.md)	 - Manage agenc configuration

