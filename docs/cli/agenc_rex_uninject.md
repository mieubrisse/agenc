## agenc rex uninject

Remove AgenC keybindings from the Rex config

### Synopsis

Remove what "agenc rex inject" added to the Rex config, and nothing else.

Takes AgenC's marked block out of init.lua, restoring the rest of the file
byte for byte, and deletes agenc.lua. The Rex config directory is removed too
when that leaves it empty; a directory holding anything else stays. init.lua is deleted only when inject
created it and it still holds nothing but the block. An agenc.lua that AgenC
did not write is left in place. If init.lua is a symlink that still holds
the block, uninject changes nothing and prints the lines to remove from the
file the link points to.

Afterwards the Rex config is reloaded, except under AGENC_TEST_ENV, where
uninject also refuses any init.lua outside the AgenC directory.

```
agenc rex uninject [flags]
```

### Options

```
  -h, --help   help for uninject
```

### SEE ALSO

* [agenc rex](agenc_rex.md)	 - Manage AgenC's Rex integration

