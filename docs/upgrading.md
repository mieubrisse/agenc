Upgrading
=========

This page lists every release change that can break an existing setup, newest first, each with what to do when you upgrade. Read it before `brew upgrade agenc`. The full list of changes in each release is in [`CHANGELOG.md`](https://github.com/swade1987/agenc/blob/main/CHANGELOG.md).

An entry is written in the pull request that makes the change, marked *Not yet released.* until a release ships it. [What 1.0 promises](compatibility.md) says which changes count as breaking.

Breaking Changes
----------------

### Moving to a new mission's tab from a second Mac needs `agenc rex inject` once more

*Shipped in v1.1.1.*

In v1.1.0, starting or attaching a mission with a key on a second Mac opened the mission's tab on the Mac that runs AgenC, but the app stayed where it was and said "Go to Session could not be completed". The app now goes to the tab. Until you have done both steps below, it stays where it is.

**Migration:** after `brew upgrade agenc` on both Macs, restart the server on the Mac that runs AgenC, then rewrite the keys on the second Mac:

```
agenc server restart   # on the Mac that runs AgenC
agenc rex inject       # on the second Mac
```

Coming from a version before v1.1.0, running `agenc rex inject` once covers this entry and the next. If you use Rex on one Mac only, no step is needed.

### Keys pressed on a second Mac need `agenc rex inject` run there again

*Shipped in v1.1.0.*

If you reach the Mac that runs AgenC from a second Mac in Rex, the keys on the second Mac now behave as they do on the first: they open the same pickers, ask the app to move to a new or attached mission's tab, and say why when they fail. The second Mac runs those keys from its own copy of `agenc.lua`, which an upgrade does not rewrite. Until you rewrite it, its keys keep the old behaviour: the app stays on the tab you were on and errors are not shown.

**Migration:** after `brew upgrade agenc` on both Macs, run this on the second one:

```
agenc rex inject
```

If you use Rex on one Mac only, no step is needed.

### `agenc mission detach` fails when run from the pool session on a mission only the pool shows

*Shipped in v1.1.0.*

Detaching moves a mission's window out of your session and leaves it running in AgenC's pool session. Run from inside the pool session, on a mission no other session shows, there is nothing to move. That used to print `Detaching mission` and exit 0, as if it had worked; it now says the mission is already in the pool and exits 1. A mission that detaches itself while only the pool shows it gets the same answer. From any other session, detaching a mission that is already detached still exits 0.

**Migration:** restart the server with `agenc server restart`, as after any upgrade. If a script runs `agenc mission detach` from the pool session and stops on a failure, let it carry on after this one: the mission is already where detaching would put it.

### `agenc doctor` exits 1 on a problem, and a mission without claude is refused

*Shipped in v0.19.0.*

`agenc doctor` used to print its checks and always exit 0. It now asks the running server where it finds claude and exits 1 when the server is not running or is too old to answer, when claude does not resolve or does not run, or when the CLI and server versions differ. The "All checks passed." line is gone; each check prints one `OK` or `--` line under `Checks`. The tmux keybinding, OAuth token, wrapper socket and Claude overlay checks still print, under "Local configuration", and do not affect the exit code. A script that ran `agenc doctor` and ignored its exit code, or looked for "All checks passed.", needs updating.

`agenc mission new` now fails when the server cannot find claude: the server answers 500 with the error that says what it searched and how to fix it, and creates no mission. Cron runs create missions the same way, so a cron fires and fails in the same case. Before, the mission was created and its window failed to start claude.

**Migration:** after `brew upgrade agenc`, restart the server. Both the check before a mission starts and the server's half of `agenc doctor` live in the server, so an old server keeps the old behaviour, and `agenc doctor` reports it as outdated:

```
agenc server restart
agenc doctor
```

If `agenc doctor` reports that claude does not resolve, follow the fix it prints: set `claudeBinary` with `agenc config set claudeBinary <path>`, or put claude on your shell's `PATH` and run `agenc server restart`. See "Finding claude" in [docs/configuration.md](configuration.md).

### Under Rex, the palette switches to a mission's tab only after a server restart and `agenc rex inject`

*Shipped in v0.19.0.*

Under Rex, a palette command that creates a mission (Quick Claude, Talk to AgenC, Send Feedback, Open <repo> and New Mission) now creates it before returning and switches the app to the new mission's tab, and New Mission opens Rex's own picker instead of a floating fzf layer. Attach Mission does the same for an existing mission: it opens Rex's own picker, where typed text runs a full-text search, attaches the chosen mission and switches the app to its tab. Two pieces make that work, and neither updates itself when the binary does: the running AgenC server, which reports where the new or attached window landed, and the `agenc.lua` that `agenc rex inject` wrote into your Rex config, which reads that report and asks Rex to switch. Until `agenc rex inject` rewrites `agenc.lua`, New Mission and Attach Mission stay in the floating layer and nothing switches tabs. Until the server restarts, the native pickers work but the app does not switch to the mission's tab.

**Migration:** after `brew upgrade agenc`, restart the server and rewrite `agenc.lua`:

```
agenc server restart
agenc rex inject
```

If you do not use Rex, nothing changes and no step is needed.

### `agenc discord` and the "Join the Discord" palette entry are gone

*Shipped in v0.17.0.*

Both opened the upstream project's Discord server, which this fork has no presence in, and `agenc discord` only worked with Google Chrome installed. For help, see [docs/troubleshooting.md](troubleshooting.md) or open an issue.

**Migration:** none needed. A `config.yml` that still overrides `joinDiscord` under `paletteCommands`, for example to give it a keybinding, keeps loading: AgenC ignores that entry. Delete it when convenient. Scripts that call `agenc discord` now fail with `unknown command`.

### `--model`, `--effort` and `defaultModel` are gone; Claude flags go after `--`

*Shipped in v0.16.0.*

A mission used to carry its Claude flags in two places: `agenc mission new --model` and `--effort`, stored separately, and the ordered list given after `--`. They are now one list. Retired with it: the `--model` and `--effort` flags on `agenc mission new`, the `--default-model` flag on `agenc config repoConfig set`, the `defaultModel` key in `agenc config set`, `get` and `unset`, and the `defaultModel` keys in `config.yml`, top-level and per repo. A default model is an ordinary `claudeArgs` entry. Precedence is one rule: the top-level `claudeArgs`, then the repo's, then the mission's own list, and Claude takes the last value of a repeated flag.

Existing missions keep their model and effort: the database migration moves each one into that mission's list.

**Migration:**

Write Claude flags after `--`:

```
# Before
agenc mission new owner/repo --model opus --effort high

# After
agenc mission new owner/repo -- --model opus --effort high
```

Move `defaultModel` into `claudeArgs` **before** you run `agenc server restart` on the new version. AgenC refuses to load a `config.yml` that still sets it, and until it loads no mission starts. The error names the exact replacement for each key:

```yaml
# Before
defaultModel: opus

# After
claudeArgs:
  - --model
  - opus
```

### AgenC now installs from `swade1987/tap`

*Shipped in v0.16.0.*

From v0.16.0 AgenC is released from [swade1987/agenc](https://github.com/swade1987/agenc), and Homebrew installs it from [swade1987/homebrew-tap](https://github.com/swade1987/homebrew-tap), which builds it from the release's source. `mieubrisse/agenc` stays at 0.15.0, and the Debian package on `apt.fury.io/mieubrisse` is no longer updated.

**Migration:**

```
brew uninstall agenc
brew untap mieubrisse/agenc
brew install swade1987/tap/agenc
agenc server restart
```

Until `agenc server restart` runs, AgenC warns `Server is running <old> but CLI is <new>`. On Linux, download the archive for your architecture from the [latest release](https://github.com/swade1987/agenc/releases/latest).

### AgenC no longer creates the tmux server, and tmux 3.2 is the minimum

*Shipped in v0.15.0.*

`tmux new-session` starts the tmux server when none is running, and the invoking process *becomes* that server. AgenC called it on startup, so whenever it won that race it took ownership of a resource outliving every AgenC process. On macOS that ownership is a privacy identity: the kernel pins the TCC "responsible process" for every pane in the server, including your own shells in sessions AgenC knows nothing about. The `agenc` binary is ad-hoc signed and cannot hold a lasting grant, so the symptom surfaces weeks later as `ls ~/Downloads` failing with `Operation not permitted` in your own terminal.

AgenC now refuses to create the server and explains why. Starting it is the terminal's job.

The minimum tmux version moves from 3.0 to 3.2, because the refusal uses tmux's `-N` flag ("never start the server even if the command would normally do so"), which landed in 3.2.

**Migration:**

With no tmux server running, `agenc` returns a refusal where it previously gave you a session. Run `tmux` in a terminal window first, then either run `agenc` from a second window that is not itself inside a tmux session, or use the AgenC command palette from inside tmux.

If you are below tmux 3.2, upgrade it (`brew upgrade tmux` on Homebrew).

Upgrading does **not** fix a machine whose tmux server AgenC already created: that server keeps the privacy identity it was born with for as long as it lives. To hand the slot back to your terminal:

1. `agenc stash push` — snapshots every running mission and stops it.
2. From a shell **outside** tmux, `tmux kill-server`. Run from inside a pane it kills the shell issuing it, and either way it closes every attached terminal window.
3. Open a terminal window and run `tmux`. This is the step that puts the terminal in the responsible-process slot.
4. `agenc stash pop`.

Nothing creates the server for you after a reboot, so until you open a terminal and run `tmux`, crons refuse and write a `tmux.no-server` notification. If you run crons unattended, consider a terminal startup command or a login item.

### Remove `agenc cron health`

*Shipped in v0.15.0.*

The `agenc cron health` command has been removed. Cron health monitoring now runs inside the agenc server, which compares each enabled cron's schedule against whether it has actually produced a mission and posts a notification naming every cron that has gone quiet.

**Migration:**

Remove any scripts or aliases invoking `agenc cron health`. There is no replacement command to call: a cron that stops firing is reported to you without being asked. "Quiet" means the cron has skipped two of its own cycles, so a daily cron is noticed within two days and a weekly one within two weeks.

### Rename openShell to sideShell

The builtin palette command "openShell" has been renamed to "sideShell" to better reflect its behavior of opening a shell in a side pane.

**Migration:**

If you have customized `paletteCommands.openShell` in your config.yml, rename the key to `sideShell`:

```yaml
# Before
paletteCommands:
  openShell:
    title: "My Custom Shell"

# After
paletteCommands:
  sideShell:
    title: "My Custom Shell"
```

The display title has also changed from "🐚  Open Shell" to "🐚  Side Shell". The keybinding (`ctrl-p`) remains unchanged.
