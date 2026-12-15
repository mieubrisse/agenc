Server stop sweeps only its own directory's servers
===================================================

Issue: swade1987/agenc#73. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

`agenc server stop` stops the server in its directory's PID file, then sweeps "orphaned" servers: every process whose command line starts `<this executable> server run` (`internal/server/process.go:149-171`, `:202-229`). That is keyed to the binary. Reproduced on 2026-12-15 at 54adb75: with servers for directories A and B started from one binary, `AGENC_DIRPATH=B agenc server stop` stopped B's server and killed A's. Under a Homebrew install every directory shares `/opt/homebrew/bin/agenc`, so a stop aimed at a scratch directory kills the user's real server. As Steve moves to Rex, agents create throwaway AgenC directories more often (tests, smoke runs), which makes this more likely to bite.

What the sweep exists for: a server of this directory that the PID file does not name. That can happen when `ForkServer` overwrites the PID file with a child that then loses the singleton lock (`ErrServerLocked`) while the real server keeps running.

Measured: each server holds an exclusive `flock` on `<dir>/server/server.lock` for its whole life (`internal/server/server.go:209-217`; nothing else opens the file). `lsof -t -- <lock file>` printed exactly the running server's PID, matching its PID file, and printed nothing once it had stopped (macOS lsof 4.91).

Approaches
----------

1. **Holders of the directory's lock file (chosen).** The sweep's candidates are the processes that have `<dir>/server/server.lock` open (`lsof -t`), minus PIDs already stopped, kept only if their command line contains ` server run`. The lock is already the server's identity, so this matches the definition exactly, and it still finds this directory's server after a binary upgrade changes the executable path (the old sweep missed those).
2. Put the directory on the server's command line (`server run --dirpath <dir>`) and match it with `pgrep`. Rejected: changes how the server is launched, adds a flag whose only job is to be a label, and misses servers started before the upgrade.
3. Read each candidate's `AGENC_DIRPATH` from its environment. Rejected: unset for the default directory, platform-specific (`ps -E` / `/proc/<pid>/environ`), and depends on inheritance.

Design
------

- `findOrphanServerPIDs` takes the directory's lock file path instead of the executable path. It runs `lsof -t -- <lock>`; for each PID not in the exclude set, it keeps the PID only if `ps -o command= -p <pid>` contains ` server run`. If `lsof` is missing, fails, or prints nothing, it returns nil: no sweep is always safe; a wrong sweep is the bug.
- `StopServer` gets the lock file path from its caller. Find every caller (`cmd/server_stop.go` and any others, including tests and `make test-env-clean` paths) and pass `config.GetServerLockFilepath(agencDirpath)`.
- Comments that say the sweep is scoped by executable path, and docs that describe it (`docs/system-architecture.md` if it does), are corrected in the same commit.

Accepted edge: a server whose directory was deleted while it ran holds a lock on a file no path names any more, so a later stop cannot find it. It is a leak, not data loss, and `make test-env-clean` stops the server before deleting the directory.

Tests
-----

- Go unit test: a helper process (the test binary re-executed with an env flag, argv ending `server run`) holds a flock on a temp lock file A; a second holds lock B. `findOrphanServerPIDs(A, nil)` returns only the first. A process holding A whose command line lacks ` server run` is not returned. Skips when `lsof` is absent.
- E2E (`scripts/e2e-test.sh`): start the test environment's server, start a second server for a scratch directory with the same binary (`AGENC_SKIP_SETUP=1`), stop the scratch directory's server, and check the test environment's server is still running (positive control: the scratch server did stop). This is the reproduction above, which fails on main.

Non-goals: changing how servers start, or the PID file.

Decisions made during implementation
------------------------------------

- `stopStaleDaemon` (`cmd/server_version_check.go`) passes an empty lock path, so it sweeps nothing. It runs while the directory's server is up, so sweeping that lock there would kill the live server. The legacy daemon never holds the server lock anyway.
- `server stop` on a directory that does not exist now prints `No AgenC directory at <dir>; nothing to stop.` The earlier wording said it stopped other servers started from the same binary, which is no longer true.
