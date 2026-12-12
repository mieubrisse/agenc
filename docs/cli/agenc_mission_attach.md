## agenc mission attach

Attach a mission to your current session

### Synopsis

Attach a mission to your current session (tmux, or Rex when terminalBackend is rex).

Shows the mission's window in your session and focuses it.
If the mission is already linked, just focuses the window.
Stopped missions are automatically resumed; archived missions are unarchived first.

Without arguments, opens an interactive search picker showing all missions.
Type to search by conversation content; results update live.
With arguments, accepts a mission ID (short 8-char hex or full UUID).

```
agenc mission attach [mission-id] [flags]
```

### Options

```
  -h, --help       help for attach
      --no-focus   don't focus the mission's window after attaching
```

### SEE ALSO

* [agenc mission](agenc_mission.md)	 - Manage agent missions

