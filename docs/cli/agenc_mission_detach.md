## agenc mission detach

Detach a mission from the current session

### Synopsis

Detach a mission from the current session.

Unlinks the mission's terminal window from your session. The mission keeps
running in the pool and can be re-attached later with 'agenc mission attach'.

Run from the pool session itself, on a mission no other session shows, it fails
and says so, because the window is already where detaching would put it.
It also fails when your terminal is running but cannot say which sessions show
the mission, or, without arguments, which missions your session shows.

Without arguments, opens an interactive fzf picker showing missions
shown in the current session.
With arguments, accepts a mission ID (short 8-char hex or full UUID).

```
agenc mission detach [mission-id] [flags]
```

### Options

```
  -h, --help   help for detach
```

### SEE ALSO

* [agenc mission](agenc_mission.md)	 - Manage agent missions

