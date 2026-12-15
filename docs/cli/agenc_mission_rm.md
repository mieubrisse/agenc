## agenc mission rm

Stop and permanently remove one or more missions

### Synopsis

Stop and permanently remove one or more missions.

Without arguments, opens an interactive fzf picker showing all missions.
With arguments, accepts one or more mission IDs (short 8-char hex or full UUID).
Every ID is removed; one that fails is reported and the rest still run.

```
agenc mission rm [mission-id...] [flags]
```

### Options

```
  -h, --help   help for rm
```

### SEE ALSO

* [agenc mission](agenc_mission.md)	 - Manage agent missions

