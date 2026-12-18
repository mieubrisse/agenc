Finding claude reliably, and failing loudly when it can't be found: design
=========================================================================

Issue: swade1987/agenc#87. #88 shipped proposals 1 and 2: the daemon adopts the login shell's PATH, and cron plists carry it. This design covers what is left: proposals 3 to 8, and the auto-summary item.

Why
---

When the daemon can't find `claude`, every mission spawn fails. The way it fails is hard to diagnose:

- the error doesn't say which PATH was searched;
- an unattended mission's pool window hangs on "Press Enter";
- the failure is written nowhere else.

#88 removed the most common cause. These changes make the remaining causes cheap to work around (an explicit binary) and quick to diagnose (a clear error, and `agenc doctor`).

The auto-summarizer has a separate problem. It hides claude's stderr, so its failures can't be diagnosed, and it retries a failing session every cycle with no backoff.

Goals
-----

- One resolver finds `claude` for everything that runs it (mission spawn, the summarizer, token setup). It tries, in order:
  1. an explicit override;
  2. PATH;
  3. well-known install locations.
- When resolution fails, a single error names the PATH searched, the locations tried, and the fix.
- An unattended mission whose wrapper fails to start doesn't hang its window waiting for Enter, and the error is written to `wrapper.log`.
- A spawn with no claude fails fast at the server, with that one clear error, before a pool window is created.
- `agenc doctor` reports, in one command, the facts needed to diagnose this: where the daemon finds claude and how, claude's version, the daemon's PATH and its source, and whether the CLI and daemon versions match.
- The summarizer logs claude's stderr when it fails, and backs off a failing session instead of retrying every cycle.

Non-goals
---------

- Changing how #88 resolves PATH.
- A general health-check framework. `agenc doctor` checks only what this issue names.

Decisions (the builder's own calls, made unattended)
----------------------------------------------------

- **Resolution order.**
  1. The `AGENC_CLAUDE_BIN` environment variable.
  2. The `claudeBinary` key in `config.yml`.
  3. `exec.LookPath("claude")`.
  4. Fallback locations: `~/.local/bin/claude`, `/opt/homebrew/bin/claude`, `/usr/local/bin/claude`, `~/.claude/local/claude`.

  An explicit override (1 or 2) that points at a missing or non-executable file is an error. It does not fall through to the rest, because a person who set it wants to know it is wrong. The resolver returns the path and the source it came from (`env`, `config`, `PATH` or `fallback`).
- **Proposal 5 ("resolve once and cache") is met without a cache.** The resolver runs at each use, costing one PATH lookup plus at most four stats. That already gives what proposal 5 wanted: an auto-update or reinstall needs no restart. A cache would add a staleness bug to fix a cost nobody measured. This is recorded on the issue.
- **The `claudeBinary` config key** follows the repo's config-key checklist (`.claude/skills/config-key-checklist`): schema, validation, `config get/set`, docs, Adjutant docs, and round-trip tests. The key holds an absolute path. A leading `~/` is expanded.
- **The preflight** resolves claude in the server's create, attach (resume) and reload handlers before it creates or respawns a window. On failure it returns HTTP 500 with the resolver's message, which the CLI prints.
- **Unattended wrapper failure.** `runWrapperDirect` always appends the error, with a timestamp, to the mission's `wrapper.log`. It waits for Enter only when the mission was not started unattended. A mission counts as unattended when it was started by cron or with `--headless`, using whatever field the mission record already has for that. Each case is read from the code, never guessed. When the wrapper fails, the server already notices the dead wrapper through its existing pane reconciliation, so no new report endpoint is added.
- **Summarizer stderr.** Use claude's stderr from the `exec.ExitError`, trimmed to 500 bytes, with the OAuth token's value redacted if it appears.
- **Summarizer backoff.** This is an in-memory map in the server, keyed by session:
  - After each failure, the next attempt waits 1 minute, then 2, 4 and so on, up to 1 hour.
  - After 8 consecutive failures, the session is skipped until the server restarts, and one log line says so.
  - A success clears the session's entry.
- **`agenc doctor`** is a thin CLI over a new `GET /doctor` server endpoint, which does the work. It reports:
  - the CLI and server versions, and whether they match;
  - `shellPathMode`, and the daemon's PATH;
  - where claude resolves, and its source;
  - `claude --version`, with a 5-second limit.

  The output is plain text with no ANSI escapes. It exits 1 if a check fails. The command is added to the E2E command list as CLAUDE.md requires.

Failure modes designed against
-------------------------------

- **The override points at a missing file.** The error names the override and its source. Nothing falls through to PATH.
- **The override is a relative path or empty.** An empty value is treated as unset. A relative path is rejected with an error.
- **Claude is found but won't run** (a broken install). `doctor` reports the version check's failure. Spawn fails as before, and its error is now logged.
- **Summarizer stderr contains a secret.** The token's value is redacted, and the output is length-capped.
- **The server restarts mid-backoff.** The map is empty again, so each session gets fresh attempts. That is acceptable.
- **`doctor` can't reach the server.** It prints that the server is down, the CLI's own resolution as a fallback, and exits 1.

Testing
-------

- Resolver unit tests, each with a temporary HOME and PATH:
  - each source in order;
  - a missing override is an error;
  - fallback;
  - the error message content.
- Summarizer tests: stderr appears in the error, and is redacted and capped; the backoff schedule and the give-up limit, with an injected clock.
- Wrapper failure: the error reaches `wrapper.log`, and an unattended mission doesn't read stdin.
- E2E:
  - `agenc doctor` runs and prints its sections;
  - `config set claudeBinary` with a missing path makes `doctor` fail with the override named;
  - `config get` round-trips the key.
