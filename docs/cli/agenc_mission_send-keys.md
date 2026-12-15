## agenc mission send-keys

Send keystrokes to a running mission's terminal pane

### Synopsis

Send keystrokes to a running mission's terminal pane (tmux or Rex).

Use tmux key names for special keys, under either backend. Names are matched
case-insensitively:
  Enter, Escape, Tab, BTab, BSpace, Space, Up, Down, Left, Right, Home, End,
  IC/Insert, DC/Delete, PPage/PageUp/PgUp, NPage/PageDown/PgDn, F1-F12,
  KP0-KP9, KPEnter, KP/, KP*, KP-, KP+, KP.
Modifiers C-, M- and S- combine in any order (C-c, M-x, C-Left, C-M-x), and ^x
means C-x. Any other argument, including words such as C-style or KPI, is
typed as text.

Under tmux the keys go to tmux verbatim. Under Rex each name is translated to
the bytes tmux would send, so C-m is Enter and C-i is Tab. A key name that
Rex cannot send (for example C-', C-., S-a or F13) is refused before anything
is sent.

Examples:
  agenc mission send-keys abc123 "hello world" Enter
  agenc mission send-keys abc123 C-c
  echo "fix the bug" | agenc mission send-keys abc123
  echo "fix the bug" | agenc mission send-keys abc123 - Enter

Stdin is read only when no keys are given or at a key that is exactly "-",
where the piped text takes that key's place. A literal "-" therefore cannot be
typed as a key.

```
agenc mission send-keys <mission-id> [keys...] [flags]
```

### Options

```
  -h, --help   help for send-keys
```

### SEE ALSO

* [agenc mission](agenc_mission.md)	 - Manage agent missions

