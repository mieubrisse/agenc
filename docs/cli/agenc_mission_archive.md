## agenc mission archive

Stop and archive one or more missions

### Synopsis

Stop and archive one or more missions.

Without arguments, opens an interactive fzf picker showing active missions.
With arguments, accepts one or more mission IDs (short 8-char hex or full UUID).
Every ID is archived; one that fails is reported and the rest still run.

```
agenc mission archive [mission-id...] [flags]
```

### Options

```
  -h, --help   help for archive
```

### SEE ALSO

* [agenc mission](agenc_mission.md)	 - Manage agent missions

