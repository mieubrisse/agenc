## agenc mission stop

Stop one or more mission wrapper processes

### Synopsis

Stop one or more mission wrapper processes.

Without arguments, opens an interactive fzf picker showing running missions.
With arguments, accepts one or more mission IDs (short 8-char hex or full UUID).
Every ID is stopped; one that fails is reported and the rest still run.

```
agenc mission stop [mission-id...] [flags]
```

### Options

```
  -h, --help   help for stop
```

### SEE ALSO

* [agenc mission](agenc_mission.md)	 - Manage agent missions

