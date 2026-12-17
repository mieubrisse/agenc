Daemon PATH From the User's Shell: Design
=========================================

Issue: #87, "Daemon can't find claude when a cron job started it (inherits a fixed PATH)".

Intent
------

Whether the AgenC daemon can find `claude` (and every other tool a mission needs) must not depend on which process happened to start it.

Today the daemon inherits the environment of whatever forked it: `ForkServer` in `internal/server/process.go` starts `agenc server run` without setting the child's environment. After a reboot that is often a cron job, and the cron syncer gives every cron plist a fixed PATH (`/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin`). Claude Code's native installer puts `claude` in `~/.local/bin`, which is not on that list, so every mission spawn and resume fails until someone restarts the daemon from a terminal.

The daemon's PATH reaches missions as well as the daemon's own lookups. A mission's wrapper runs in a tmux window the daemon opens with `tmux new-window`, and tmux gives a window opened by a command client that client's PATH, not the tmux server's (checked with tmux 3.8a: a window opened by a client with `PATH=/usr/bin:/bin:/client-marker` saw exactly that PATH, though the server was started with a different one). So a daemon with the cron PATH breaks not only the `claude` lookup but a mission's hooks and MCP servers that need `npx`, `uvx` or Homebrew tools.

Goals
-----

- A daemon started by a cron job, a terminal, or anything else, ends up with the PATH the user's own shell would give it.
- Cron plists carry that PATH instead of the fixed list, so a cron-fired command, and a daemon it forks, start from the user's PATH.
- It works for users who configure PATH where Claude Code's install docs tell them to: `~/.zshrc`, or for bash, `~/.bashrc` when `~/.bash_profile` sources it. Verified with macOS `/bin/bash` 3.2: `bash -l -i -c` reads `~/.bash_profile` but not `~/.bashrc`, so a PATH line only in `~/.bashrc` is seen only when `~/.bash_profile` sources that file. The user docs tell bash users so.
- Running the user's shell is visible, bounded, and can be turned off.

Non-goals
---------

These are proposals 3 to 8 of #87 and stay out of this change: a configurable `claude` binary, fallback discovery of well-known install locations, caching the resolved binary, a richer "not found" error, `agenc doctor`, and a spawn preflight. The silent auto-summary failures in the same issue are also out.

Anti-goals
----------

- Reading the user's whole environment into the daemon. Shell startup files often export tokens; only PATH is read.
- A PATH that makes things worse: one that loses an entry the daemon could already use, or adds an entry that resolves commands relative to the current directory.
- Slowing daemon start-up past the CLI's 5-second readiness wait.
- Interactive prompts (Touch ID, a 1Password sign-in, a pinentry) blocking the daemon forever.

Approaches considered
---------------------

1. **Ask the user's shell for its PATH when the daemon starts (chosen).** Run the user's shell as an interactive login shell, read PATH, and adopt it. This is what VS Code does when it is launched from the Dock ("resolving shell environment"; see https://code.visualstudio.com/docs/supporting/troubleshoot-terminal-launch). It fixes the whole environment a mission inherits, not just the `claude` lookup. Costs: it runs the user's startup files unattended, and slow startup files take time.
2. **Look for `claude` in well-known install locations** (`~/.local/bin`, `/opt/homebrew/bin`, ...). Deterministic and runs no user code, but finds only `claude`: hooks and MCP servers in the mission still get the cron PATH. Kept as a candidate follow-up (proposal 4 in #87), not instead of this.
3. **Only fix the cron plist PATH.** Fixes the cron route but not a daemon started any other way with a thin PATH (a launcher, a GUI app, a remote shell), and goes stale when the user changes their PATH. Kept as the second layer below.

Login-only (`-l`) versus interactive login (`-l -i`): Claude Code's install docs (https://code.claude.com/docs/en/troubleshoot-install) tell users to add `~/.local/bin` to `~/.zshrc` or `~/.bashrc`, which only interactive shells read. Tested with zsh: with the PATH line in `~/.zshrc`, `zsh -l -c` did not see it and `zsh -l -i -c` did. Interactive login is therefore the default; login-only is offered for users whose interactive startup is slow or noisy.

Design
------

### The setting

A new `config.yml` key, `shellPathMode`:

- `interactive` (the default when unset): run the user's shell as an interactive login shell.
- `login`: run it as a login shell only. Faster and quieter, but misses PATH set only in `~/.zshrc` or `~/.bashrc`.
- `off`: never run the user's shell. The daemon keeps the PATH it was started with, as before this change.

The daemon reads it once, at start. In the test environment (`AGENC_TEST_ENV=1`) an unset key means `off`, so the E2E suite's control of PATH (for example hiding `rex`) is not undone by the developer's own shell; a test that sets the key explicitly still exercises the feature.

### Which shell

`$SHELL` when set. A daemon started by a cron job has no `$SHELL` (the plist sets only HOME, USER and PATH), so the daemon then reads the user's login shell from the user database (`dscl` on macOS, the passwd database elsewhere). If neither gives an absolute path to an executable, resolution is skipped and logged.

### Running it

- Command: `<shell> -l -i -c '<marker>; /usr/bin/printenv PATH; <marker>'` (no `-i` in `login` mode). Absolute `/usr/bin/printenv` so the shell's own builtins and aliases play no part, and so shells whose `env` is not the POSIX one still print `PATH=...` text. Only PATH is printed. The markers let the daemon find PATH among anything the startup files print.
- No terminal, stdin from `/dev/null`, a new session (`setsid`, so a new process group with no controlling terminal), and a 10-second timeout (VS Code's default). On timeout the whole process group is killed, so a startup file that leaves a background child holding the output pipe cannot hang the daemon.
- The environment is the daemon's own with PATH replaced by `/usr/bin:/bin:/usr/sbin:/sbin` (the default login(1) gives a fresh terminal), and the working directory is `$HOME`. Login shells keep inherited PATH entries (macOS path_helper appends them; checked with zsh and bash: an inherited `/stale/entry` came out at the end of PATH), so starting from the daemon's PATH would carry what the daemon inherited into the result, and from there into the plists. Starting in `$HOME` keeps a directory-triggered tool (direnv, mise) from adding the daemon's working directory's entries.
- The shell's stderr is discarded entirely, and errors name only the failure kind and exit status: a startup file running `set -x` can print an exported token to stderr, and errors reach the log. Nothing from the shell's output except PATH is used or logged.

### Using the result

- **Sanitise:** drop empty entries and any entry that is not an absolute path. An empty entry or `.` means "the current directory", and the daemon runs commands from inside cloned repositories, so such an entry would let a file named `git` or `claude` in a repo be run.
- **Merge:** the shell's entries first, in order, then any entry from the inherited PATH that the shell's PATH lacks. Nothing the daemon could run before becomes unreachable, but the shell's entries win. The daemon therefore behaves like a fresh terminal however it was started, and a stale `claude` earlier on an inherited PATH (an old npm install in `/usr/local/bin`, say, which Claude Code's install docs warn about) cannot shadow the one the user's terminal runs. The cost: a developer who starts the daemon with a deliberate entry at the front of PATH (their own `claude` build, a pinned tool) is overridden. Their way out is `shellPathMode: off`, which the user docs and the start-up log line both name. Considered and rejected: inherited entries first (a cron-started daemon would put `/opt/homebrew/bin` and `/usr/local/bin` ahead of `~/.local/bin`, so missions could quietly run a different `claude` from the user's terminal), and choosing the order by how the daemon was started (more code and more to explain, for a case `off` already covers).
- **Adopt:** set the daemon's own PATH to the result. Every later lookup and every child process (tmux, and through it every mission) sees it.
- **Log** one line: the mode, the shell used, the adopted PATH, where `claude` now resolves (or that it does not), and that `shellPathMode: off` keeps the inherited PATH instead. On failure, log why and that the inherited PATH is kept.

### Not slowing start-up

Resolution starts in the background as soon as the daemon holds its lock. The daemon starts serving requests without waiting. The things that need the resolved PATH wait for resolution to finish, which takes at most the timeout plus a moment to kill the process group:

- building a mission wrapper command (spawn, resume, reload), since the tmux client it runs passes the daemon's PATH to the mission;
- the session auto-summariser, which runs `claude`;
- the cron sync, so plists are written with the resolved PATH.

The CLI's 5-second readiness wait is therefore unaffected. A mission created in the first seconds after a daemon start waits for resolution instead of starting with the wrong PATH.

### Cron plists

The cron syncer writes the PATH the user's shell returned (sanitised, but not merged with what the daemon inherited) into each plist's environment instead of the fixed list. When resolution failed or `shellPathMode` is `off`, it writes the old fixed list.

Not the merged PATH, for two reasons. A cron-forked daemon inherits the plist's PATH and would merge it back in, so an entry, once written, would never leave the plists even after the user removed it from their shell. And a daemon started on demand from a project directory where direnv or mise put `<repo>/bin` first would copy that project's directory into every cron, and from there into every future daemon and mission. Plists are rewritten only when their content changes (`syncCronJob` in `internal/server/cron_syncer.go` compares the generated XML with the file on disk), so existing plists pick up the new PATH on the next sync, and again whenever the user's PATH changes and the daemon restarts.

This is a second layer, not the main fix: a cron job runs only the AgenC CLI, which does not run `claude`, and a daemon it forks resolves its own PATH. Its value is that a cron-forked daemon whose shell lookup fails or is turned off still inherits the user's PATH rather than the fixed list.

Security
--------

- Running the user's shell startup files is not a privilege change: the daemon runs as the user, and these are the files the user's own terminal runs. What changes is that they now run unattended, possibly at night from a cron job. Anything interactive in them (a Touch ID or 1Password prompt, a pinentry) may pop up or block; the timeout bounds the block, and `shellPathMode: off` turns the behaviour off.
- Only PATH is read. Secrets exported by startup files never enter the daemon's memory or logs.
- Non-absolute PATH entries are dropped, closing the "current directory on PATH" hijack.
- PATH is written into cron plists under `~/Library/LaunchAgents`, which already hold the cron's prompt in their arguments (`buildCronPlistXML`); PATH adds no secret.

Failure modes and what happens
------------------------------

| Situation | Result |
|---|---|
| No `$SHELL` and no user-database entry | Skipped, logged, inherited PATH kept. |
| Shell rejects `-l` or `-i` (some non-POSIX shells; not tested) | Non-zero exit, logged, inherited PATH kept. |
| Startup files take longer than 10 s, or wait for input | Process group killed, logged, inherited PATH kept. |
| Startup files print text | Ignored; PATH is read between the markers. |
| Startup files print nothing between the markers, or an empty PATH | Treated as failure, inherited PATH kept. |
| A PATH entry is empty or relative | Dropped. |
| `claude` still not found after resolution | Logged at start; spawn fails as before (a better error is a non-goal here). |

Testing
-------

- Unit tests for parsing (markers, surrounding noise, missing markers), sanitising, and merging.
- A test using the real `/bin/zsh` with a throwaway home directory, where `~/.local/bin` is added only in `.zshrc` and a stub `claude` lives only there, starting from the cron PATH with no `$SHELL`-derived help: before resolution `claude` is not found, after it `claude` resolves. A companion case shows `login` mode does not see a `.zshrc`-only entry, which is the documented trade-off.
- A timeout test with a startup file that sleeps, showing the daemon gives up within the bound and keeps its PATH.
- A cron syncer test that the generated plist carries the daemon's PATH, and the fixed list only when PATH is empty.
- An E2E test that sets `shellPathMode` with a stand-in shell and checks the daemon logs the adopted PATH.

Left to the builder
-------------------

User-facing documentation of `shellPathMode` in `docs/configuration.md` and the `config.yml` example in `README.md`, including the precedence trade-off and when to choose `login` or `off`. The package layout, the exact log wording, and how the waiting is wired (a channel closed when resolution finishes is the obvious shape).
