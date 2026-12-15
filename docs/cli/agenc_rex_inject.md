## agenc rex inject

Install AgenC keybindings into the Rex config

### Synopsis

Install AgenC's keybindings and command palette into Rex.

Writes agenc.lua beside Rex's init.lua and adds one marked block to init.lua
that loads it with require("agenc"). init.lua is created only if it does not
exist; anything else in it is left exactly as it is. Rex's init.lua is
REX_CONFIG when set, otherwise $XDG_CONFIG_HOME/rex/init.lua, otherwise
~/.config/rex/init.lua.

The keys come from paletteTmuxKeybinding and each palette command's
tmuxKeybinding, translated to Rex key names. A key Rex cannot bind, or a
command that cannot run under Rex, is skipped and the reason printed.
Rex bindings apply in every Rex terminal, not only AgenC's, so inject lists
each key it binds and those keys stop reaching the program running there.

After writing, inject runs "rex config check" on init.lua. If the check
reports an error, both files are put back as they were and Rex is not
reloaded. Otherwise inject reloads the Rex config and confirms through
"rex keymap" that the server picked up the bindings. Running inject again
changes nothing unless the keybindings changed.

inject refuses to overwrite an agenc.lua it did not write, and never writes
through a symlinked init.lua: if init.lua is a symlink, add the block it
prints to the file the link points to, then run inject again.

inject refuses unless terminalBackend is rex: Rex applies its bindings before
tmux sees the key, so under the tmux backend they would take Ctrl+Y and the
others away from tmux running inside Rex. Switching terminalBackend away from
rex while the keybindings are installed prints a reminder to run uninject.

Under AGENC_TEST_ENV, inject refuses any init.lua outside the AgenC
directory and never reloads Rex.

agenc.lua pins the path of the agenc binary that ran inject and its PATH,
because the Rex server runs actions with a minimal PATH. Config commands
that change keybindings regenerate only the bindings and keep those pinned
values; run inject again to re-pin them, for example after moving agenc.
REX_CONFIG must be an absolute path.

Remove everything inject added with "agenc rex uninject".

```
agenc rex inject [flags]
```

### Options

```
  -h, --help   help for inject
```

### SEE ALSO

* [agenc rex](agenc_rex.md)	 - Manage AgenC's Rex integration

