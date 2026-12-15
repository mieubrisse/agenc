Non-interactive first-run setup
===============================

Issue: swade1987/agenc#37. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

Scripted and agent-driven setups of a fresh `AGENC_DIRPATH` cannot get past first-run setup. In the Rex trial on 2026-12-13 this broke twice (issue #37): the config-repo prompt failed the trial's `config set`, and `agenc server stop` against a just-deleted directory re-ran setup and swallowed the next pasted line as its answer.

Current behaviour (`cmd/config_init.go:62-113`): `ensureConfigured`, called by 15 commands, creates the directory structure, then returns at once if `config/` is a git repo. Otherwise it errors without a TTY (`configuration is incomplete; run 'agenc config init' interactively`), and with a TTY it runs the config-repo prompts and an auth check. `agenc server stop` calls `ensureConfigured` (`cmd/server_stop.go:25`), so on a missing directory it creates the directory and can prompt. `server.StopServer` (`internal/server/process.go:149-171`) copes with a missing PID file and then sweeps orphaned servers started from the same binary.

Approaches
----------

1. **An environment variable, `AGENC_SKIP_SETUP=1`, that skips the config-repo setup in `ensureConfigured` (chosen).** One check in the one function every command shares; works for scripts and for agents without changing any command line.
2. A global `--no-setup` flag. Rejected: it must be threaded through 15 commands' flag sets or a persistent root flag, and a script that runs several commands has to repeat it.
3. Without a TTY, quietly `git init` the config directory. Rejected: it changes what a config directory being a git repo means, and the wizard would never offer to connect a real repo later.

Design
------

- `ensureConfigured`: when the config directory is not a git repo and `AGENC_SKIP_SETUP` is `1`, return the directory without prompting, without the auth check, and without making `config/` a git repo. Unset later, the existing behaviour returns.
- The non-TTY error message gains the escape hatch: `configuration is incomplete; run 'agenc config init' interactively, or set AGENC_SKIP_SETUP=1 to continue without a config repo`.
- `agenc server stop`: if the AgenC directory does not exist, it does not call `ensureConfigured` and never creates the directory or prompts. It still calls `server.StopServer` on the would-be PID path, so a server whose directory was deleted under it is still swept. It then prints `No AgenC directory at <path>; nothing else to stop.` and exits 0. With an existing directory, behaviour is unchanged.
- `AGENC_SKIP_SETUP` is added to the protected environment variables (a mission cannot set it through `--env`), as `TestProtectedEnvVarsCoversEveryAgencEnvVar` requires of every `AGENC_*` name.
- Docs: `docs/getting-started.md` or `docs/configuration.md` (whichever describes first-run setup) gets one paragraph; the Adjutant prompt (`internal/claudeconfig/adjutant_claude.md`) gets one line if it describes setup.

Failure modes considered
------------------------

- `AGENC_SKIP_SETUP` set to anything other than `1`: treated as unset.
- `server stop` with an AgenC directory that exists but is empty: unchanged path (`ensureConfigured`); with no TTY and no git repo it errors as before unless `AGENC_SKIP_SETUP=1`. Recorded as acceptable: the issue's case is a missing directory.
- `server stop` cannot stat the directory (permissions): fall back to today's path.
