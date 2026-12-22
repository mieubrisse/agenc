Configuration
=============

Environment Variables
---------------------

| Variable | Default | Description |
|---|---|---|
| `AGENC_DIRPATH` | `~/.agenc` | Root directory for all AgenC state (configurable) |
| `AGENC_CLAUDE_BIN` | unset | Absolute path of the claude binary; outranks `claudeBinary` and PATH. Missions run the path the server resolves (see "Finding claude" below) |

config.yml
----------

The file at `$AGENC_DIRPATH/config/config.yml` is the central configuration file. All repo values must be in canonical format: `github.com/owner/repo`. The CLI accepts shorthand — `owner/repo`, `github.com/owner/repo`, or a full GitHub URL — and normalizes it automatically.

```yaml
# Per-repo configuration (keyed by canonical repo name)
repoConfig:
  github.com/owner/repo:
    alwaysSynced: true                # server fetches every 60s (optional, default: false)
    emoji: "🔥"                       # emoji prepended to tmux window titles and shown in repo ls (optional)
    trustedMcpServers: all            # pre-approve MCP servers: "all" or list of names (optional)
    claudeArgs:                       # extra CLI flags passed to Claude Code (optional)
      - "--chrome"

# Global extra Claude CLI flags (applied to all repos, per-repo appends)
# claudeArgs:
#   - "--chrome"

# Named cron jobs
# crons:
#   my-cron:
#     schedule: "0 9 * * *"       # 5-field cron expression; each field is an integer or *
#     prompt: "Do something"      # Initial prompt sent to Claude
#     description: ""             # Human-readable description (optional)
#     repo: github.com/owner/repo # Git repo for the mission workspace (optional)
#     enabled: true               # Defaults to true if omitted

# Palette commands — customize the tmux command palette and keybindings
# (under terminalBackend: rex the same -n keys are installed with `agenc rex inject`
# and removed with `agenc rex uninject`; table bindings are not installed)
paletteCommands:
  # Override a builtin's keybinding
  showNotifications:
    tmuxKeybinding: "C-j"

  # Disable a builtin entirely (no palette entry, no keybinding)
  nukeMissions: {}

  # Custom command with keybinding (in agenc table: prefix + a, f)
  dotfiles:
    title: "Open dotfiles"
    description: "Start a dotfiles mission"
    command: "agenc mission new mieubrisse/dotfiles"
    tmuxKeybinding: "f"

  # Global keybinding (root table, no prefix needed: Ctrl-s)
  stopThisMission:
    title: "Stop Mission"
    command: "agenc mission stop $AGENC_CALLING_MISSION_UUID"
    tmuxKeybinding: "-n C-s"

  # Custom command, palette only (no keybinding)
  logs:
    title: "Server logs"
    command: "agenc server logs"

# Override the command palette keybinding (default: "-n C-y", Ctrl-y with no prefix)
# The value is inserted verbatim after "bind-key" in the tmux config.
# paletteTmuxKeybinding: "-T agenc p"    # in the agenc table: prefix + a, then p
# paletteTmuxKeybinding: "C-k"           # bind directly on prefix
# Under Rex only -n keys are installed (agenc rex inject).

# Max words in auto-generated session titles (default: 15; range: 3-50).
# Lower bound stays at 3; this configures only the upper bound.
# sessionTitleMaxWords: 10

# Absolute path of the claude binary, for when AgenC cannot find claude on PATH.
# A leading ~/ is allowed. See "Finding claude" below.
# claudeBinary: ~/.local/bin/claude

# How the server asks your shell for PATH when it starts: "interactive" (default),
# "login" or "off". See "Shell PATH" below. Read at server start.
# shellPathMode: login

# Terminal multiplexer that hosts mission windows: "tmux" (default) or "rex".
# The server reads it once at start. To switch, first stop running missions with
# `agenc mission stop` (a detached mission's window still lives in the old
# backend; stopped missions resume in the new one when attached), then run
# `agenc server stop`.
# `rex` needs Rex installed and running.
# terminalBackend: rex

# Tmux window tab coloring — visual feedback for Claude state
# tmuxWindowTitle:
#   busyBackgroundColor: "colour018"        # background when Claude is working (default: colour018; empty = disable)
#   busyForegroundColor: ""                 # foreground when Claude is working (default: ""; empty = disable)
#   attentionBackgroundColor: "colour136"   # background when Claude needs attention (default: colour136; empty = disable)
#   attentionForegroundColor: ""            # foreground when Claude needs attention (default: ""; empty = disable)

```

Shell PATH
----------

When the AgenC server starts, it asks your own shell what `PATH` it would have and adopts it. That way the server, and every mission it starts, finds `claude` and your other tools wherever the server was launched from, including a cron job or a launcher whose `PATH` is short. Only `PATH` is read: nothing else your shell exports or prints reaches the server's memory or logs. Empty and relative entries (such as `.`) are dropped, so a `PATH` entry cannot make the server run a `claude` from whatever directory it happens to be working in; an absolute entry your startup files add is kept as it is.

The shell is the one in `$SHELL`, or, when the server has no `$SHELL` (as when a cron job starts it), your login shell from the user database. It starts the way a fresh terminal does: in your home directory, with `PATH` reset to `/usr/bin:/bin:/usr/sbin:/sbin`, so the `PATH` the server happened to inherit does not shape the result.

The `shellPathMode` key chooses how the shell is started:

- **`interactive`** (the default when unset) — runs your shell as an interactive login shell. For zsh that reads `~/.zshrc` as well as the login files, so a `PATH` set in `~/.zshrc` is seen. bash is different: an interactive login bash reads only `~/.bash_profile` (or `~/.bash_login` or `~/.profile`), never `~/.bashrc` itself, so if you set `PATH` in `~/.bashrc`, make sure `~/.bash_profile` sources `~/.bashrc`, or put the `PATH` line in `~/.bash_profile`. Pick this mode unless it causes trouble.
- **`login`** — runs it as a login shell only. Faster and quieter, but it misses a `PATH` set only in `~/.zshrc`. Pick it if your interactive startup is slow or noisy and your `PATH` is set in your login files.
- **`off`** — never runs your shell. The server keeps the `PATH` it was started with, as before this setting existed.

Unset means `interactive` (and `off` in the AgenC test environment, so tests control their own `PATH`).

```
agenc config set shellPathMode login
agenc server stop    # the server reads the key only at start
```

Things to know:

- **The shell's entries win.** The server's `PATH` becomes your shell's entries first, then any entry from the `PATH` it was started with that your shell lacks. Nothing it could run before becomes unreachable, but if you start the server with a deliberately different `PATH` (your own `claude` build at the front, say), your shell's `PATH` overrides it. Set `shellPathMode: off` to keep yours.
- **Your startup files now run unattended.** They run each time the server starts, which can be from a cron job at night. Anything interactive in them (a Touch ID or 1Password sign-in, a passphrase prompt) may pop up or wait for an answer. The shell is given 10 seconds and is then killed, and the server keeps its inherited `PATH`. `shellPathMode: off` stops it from running them at all.
- **The server reads the key at start.** Run `agenc server stop` after changing it; the next command starts a new server.
- **Check the outcome in the server log.** Run `agenc server logs print --all` and look for the line starting `Shell PATH:`. On success it names the mode, the shell, the adopted `PATH` and where `claude` resolves; on failure it says why (a timeout, or the shell's exit status) and that the inherited `PATH` was kept. Nothing your shell printed appears in the log.
- **Cron jobs on macOS carry your shell's `PATH`.** Each cron's launchd plist gets the `PATH` your shell returned, not the server's merged `PATH`, so an entry the server merely inherited never spreads to your crons. When resolution fails or the mode is `off`, plists get the fixed list `/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin`. After upgrading, existing plists are rewritten on the next cron sync (the next server start, or any change to `config.yml`).

Finding claude
--------------

Everything in AgenC that runs `claude` (starting a mission, titling sessions, `agenc token setup`) finds it the same way, trying in order:

1. the `AGENC_CLAUDE_BIN` environment variable. For missions and session titles this is the server's own value, so setting it in one terminal does nothing until the server is restarted (`agenc server restart`) from that terminal. `agenc token setup` reads it from the shell you run it in;
2. the `claudeBinary` key in `config.yml`;
3. `claude` on the server's `PATH` (see "Shell PATH" above);
4. the usual install locations: `~/.local/bin/claude`, `/opt/homebrew/bin/claude`, `/usr/local/bin/claude`, `~/.claude/local/claude`.

An explicit setting (1 or 2) must be an absolute path; a leading `~/` is expanded. If it is relative, missing or not executable, AgenC reports that and stops: it does not fall back to `PATH`, because a binary you named that is not there is a mistake you want to hear about. An empty value counts as unset.

For a mission, the server resolves claude this way before it opens the mission's window and passes the exact path it found to the mission's wrapper, so a mission runs the claude the server checked, whatever `PATH` the window itself has (a tmux or Rex window does not take its environment from the server). The wrapper keeps that path to itself: Claude, and any `agenc` command run inside the mission, never sees it in `AGENC_CLAUDE_BIN`, so a server restarted from inside a mission does not inherit it as an override.

Nothing is cached. Each use looks again, so reinstalling or updating claude needs no restart. A running mission reads `claudeBinary` when it starts or is reloaded.

```
agenc config set claudeBinary ~/.local/bin/claude
agenc config get claudeBinary
agenc config unset claudeBinary
```

When nothing is found, the error lists the `PATH` searched and every location tried, and names the two fixes: set `claudeBinary`, or put claude on your shell's `PATH` and run `agenc server restart` from that shell. Unless `shellPathMode` is `off`, the server adopts the `PATH` your shell's startup files set up (see "Shell PATH" above), so that is the `PATH` that counts. The server's start-up log line beginning `Shell PATH:` also says where claude resolved and from which source, and `agenc doctor` reports the same, along with the server's `PATH` and what claude reports as its version.

repoConfig
----------

Per-repo configuration, keyed by canonical repo name (`github.com/owner/repo`). Each entry supports these optional settings:

- **alwaysSynced** — when `true`, the server keeps the repo continuously fetched and fast-forwarded (every 60 seconds). Defaults to `false`.
- **emoji** — emoji prepended to tmux window titles (with fixed-column padding) and shown in `repo ls` and the `mission new` fzf picker. When absent, no emoji prefix is applied.
- **trustedMcpServers** — pre-approves MCP servers from `.mcp.json` so missions skip the Claude Code consent prompt. Accepts `all` (trust every server) or a list of named servers (e.g., `[github, sentry]`). When absent, Claude Code prompts for consent as usual.
- **claudeArgs** — extra CLI flags passed to Claude Code when launching missions for this repo (e.g., `["--chrome"]`). This is also where a repo's default model goes: `["--model", "opus"]`. Per-repo args are appended to global `claudeArgs`, so global flags apply as a baseline and per-repo flags can extend or override them (Claude takes the last occurrence of a repeated flag). When absent, only global args (if any) are used. For a flag that should apply to one mission rather than to every mission using this repo, pass it after a `--` separator on `agenc mission new` instead; those are appended after this list, so they win for a scalar flag.

```yaml
repoConfig:
  github.com/owner/repo:
    alwaysSynced: true
  github.com/owner/other-repo:
    alwaysSynced: true
    emoji: "🔥"
    trustedMcpServers: all
    claudeArgs:
      - "--chrome"
```

Manage via the CLI:

```
agenc config repoConfig ls                                                  # list all repo configs
agenc config repoConfig set github.com/owner/repo --always-synced=true      # enable auto-sync
agenc config repoConfig set github.com/owner/repo --emoji="🔥"             # set repo emoji
agenc config repoConfig set github.com/owner/repo --trusted-mcp-servers all       # trust all servers
agenc config repoConfig set github.com/owner/repo --trusted-mcp-servers "github,sentry"  # trust specific
agenc config repoConfig set github.com/owner/repo --trusted-mcp-servers ""         # clear setting
agenc config repoConfig set github.com/owner/repo --claude-args="--chrome"         # set per-repo Claude args
agenc config repoConfig set github.com/owner/repo --claude-args="--chrome,--verbose"  # multiple args
agenc config repoConfig set github.com/owner/repo --claude-args=""                 # clear per-repo args
agenc config repoConfig rm github.com/owner/repo                            # remove config entry
agenc repo add owner/repo --always-synced                                    # clone and enable sync
agenc repo rm owner/repo                                                     # remove from disk and config
```

<!--
crons
-----

Cron jobs spawn headless missions on a schedule. Each cron needs at minimum a `schedule` (cron expression) and a `prompt` (what to tell Claude). The server syncs cron definitions to macOS launchd, which is what actually fires them — so crons are macOS-only, and every schedule field must be a single integer or `*`. Ranges (`1-5`), lists (`1,3`), step values (`*/15`), and day names (`SUN`) are rejected.

Manage crons via the CLI:

```
agenc cron new           # create a new cron job
agenc cron ls            # list all cron jobs
agenc cron enable <name> # enable a disabled cron
agenc cron run <name>    # trigger a cron immediately
agenc cron logs <name>   # view output from the latest run
```
-->

paletteCommands
---------------

Palette commands control what appears in the tmux command palette (prefix + a, k) and which tmux keybindings are generated. AgenC ships with built-in palette commands for common operations.

Each entry supports four fields:
- **title** — label shown in the palette picker (entries without a title are keybinding-only)
- **description** — context shown alongside the title
- **command** — full shell command to execute (e.g. `agenc mission new`)
- **tmuxKeybinding** — tmux keybinding. By default, a bare key like `"f"` or `"C-j"` is bound in the agenc key table (prefix + a, key). To make a global binding in the root table (no prefix needed), use `"-n C-s"` syntax — the value is passed through to tmux's `bind-key` command

**Merge rules for builtins:**
- Key absent from config: full defaults
- Key present with `{}` (all fields empty): disabled entirely
- Key present with some fields set: non-empty fields override defaults, empty fields keep defaults

The palette keybinding defaults to `-n C-y` (Ctrl-y, no prefix). The value is inserted verbatim after `bind-key` in the generated tmux config, so you control the full binding:

```
agenc config set paletteTmuxKeybinding "-T agenc p"  # in the agenc table: prefix + a, then p
agenc config set paletteTmuxKeybinding "C-k"         # bind directly on prefix (no agenc table)
agenc config get paletteTmuxKeybinding               # check current value
agenc config unset paletteTmuxKeybinding             # revert to default
```

Manage palette commands via the CLI:

```
agenc config paletteCommand ls                                    # list all (builtin + custom)
agenc config paletteCommand add myCmd --title="Test" --command="echo hello" --keybinding="t"
agenc config paletteCommand update showNotifications --keybinding="C-j"  # override builtin
agenc config paletteCommand rm myCmd                                     # remove custom
agenc config paletteCommand rm showNotifications                         # restore builtin defaults
```

Tmux Window Coloring
--------------------

When running missions inside the AgenC tmux session, window tabs change color to provide visual feedback about Claude's state. Each state supports independent foreground and background colors:

- **Busy** — displayed when Claude is actively processing
  - Background (default: `colour018`, dark blue)
  - Foreground (default: none)
- **Attention** — displayed when Claude is idle, waiting for user input, or needs permission
  - Background (default: `colour136`, orange)
  - Foreground (default: none)

Setting any color to empty string disables that color component. If both foreground and background are empty for a state, no color override is applied.

```
# Set background and foreground for busy state
agenc config set tmuxWindowTitle.busyBackgroundColor red
agenc config set tmuxWindowTitle.busyForegroundColor white

# Use tmux color numbers (see 'tmux list-colors')
agenc config set tmuxWindowTitle.attentionBackgroundColor colour220

# Disable busy background coloring
agenc config set tmuxWindowTitle.busyBackgroundColor ""

# Check current settings
agenc config get tmuxWindowTitle.busyBackgroundColor
agenc config get tmuxWindowTitle.attentionForegroundColor

# Revert to defaults
agenc config unset tmuxWindowTitle.busyBackgroundColor
```

In `config.yml`, these live under the `tmuxWindowTitle` key:

```yaml
tmuxWindowTitle:
  busyBackgroundColor: "colour018"
  busyForegroundColor: "white"
  attentionBackgroundColor: "colour136"
  attentionForegroundColor: ""
```

**Note:** Color changes take effect for new missions. Existing missions retain the colors they started with until they're stopped and resumed.

Git Protocol Preference
-----------------------

When cloning repos, AgenC determines the protocol (SSH vs HTTPS) using this priority order:

1. **gh config get git_protocol** — if the GitHub CLI is installed and `git_protocol` is set, AgenC uses that setting
2. **Existing repos** — if you have repos in your library, AgenC infers the protocol from their remotes
3. **User prompt** — if neither applies, AgenC asks you to choose

To set a persistent default:

```
gh config set git_protocol ssh     # use SSH (git@github.com:...)
gh config set git_protocol https   # use HTTPS (https://github.com/...)
```

This affects all future `agenc repo add` and `agenc mission new` operations.
Config Auto-Sync
----------------

The `$AGENC_DIRPATH/config/` directory can be a Git repository. When it is, the server automatically commits and pushes any uncommitted changes every 10 minutes, using a commit message of the form:

```
2026-02-04T15:30:00Z agenc auto-commit
```

This keeps your agenc configuration version-controlled without manual effort. Changes to `config.yml` or any other files in the config directory are captured automatically.

The push step is skipped if the repository has no `origin` remote — so a purely local Git repo (e.g. `git init` with no remote) will still get periodic commits for local history without push errors.

Each Git command in this step, including any Git hook it runs, is stopped after 10 minutes, and the server tries again in the next cycle. `agenc server logs print` shows when that happened.

### First-run setup

On the very first run, if stdin is a TTY, agenc prompts you to optionally clone an existing config repo:

```
Welcome to agenc! Setting up for the first time.

Do you have an existing agenc config repo to clone? [y/N]
```

Answering **yes** lets you provide a repo reference (`owner/repo`, `github.com/owner/repo`, or a GitHub URL), which agenc clones into `$AGENC_DIRPATH/config/`. This lets you restore your agenc configuration on a new machine or share it across machines. Answering **no** (or running non-interactively) proceeds with the default empty config.

To skip setup entirely, for scripts and agents that set up a fresh directory, set `AGENC_SKIP_SETUP=1`. Commands then run without a config repo and without prompting or checking authentication. Without a TTY and without this variable, commands fail with an error that names it. Only the exact value `1` counts. `agenc server stop` never runs setup, and on a missing `$AGENC_DIRPATH` it creates nothing and exits 0. Connecting a config repo later with `agenc config init` moves the existing `config/` directory aside, clones the repo in its place and deletes the old directory once the clone succeeds, so values set while running without a config repo are not carried over.
