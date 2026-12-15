make e2e sanitises its own environment
======================================

Issue: swade1987/agenc#38. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

`make e2e` inherits the caller's environment. From inside an AgenC mission or a shell with Rex installed, it reports failures unrelated to the change under test, and it can reach the developer's real Rex server.

What exists today:

- `scripts/e2e-test.sh:5` unsets only `AGENC_MISSION_UUID`. A mission also sets `AGENC_MISSION_SOURCE` (observed in this mission's environment, 2026-12-14). The issue reports 14 failures with mission variables set and 0 with `env -u AGENC_MISSION_UUID` (from PR #36's run; not re-measured here).
- The suite runs `agenc rex dispatch` and `agenc rex palette-items` (`scripts/e2e-test.sh:615-660`). With `rex` on PATH these can call the real Rex CLI. On this Mac `rex` is `/opt/homebrew/bin/rex`, the same directory as tmux, go and sqlite3, so removing that PATH entry is not an option.
- Each checkout's test environment is `/private/tmp/agenc-<hash of the checkout path>/_test-env` (`Makefile:38`), and `scripts/e2e-palette-test.sh:33-34` isolates its tmux servers by PID. So two runs collide only within one checkout.
- CI runs `make e2e` (`.github/workflows/e2e.yml:95`) with no `rex` installed.

Approaches
----------

1. **A wrapper script the `e2e` target runs everything through (chosen).** `scripts/e2e-env.sh` sanitises the environment, takes a per-checkout lock, then runs the real target. One entry point; `make e2e` callers change nothing.
2. Add `unset` lines and PATH edits at the top of each e2e script. Rejected: the Makefile's `test-env` prerequisite and any future script would still inherit the raw environment, and the lock needs to span both scripts and the teardown.
3. A `rex` shim that fails. Rejected: code that checks `exec.LookPath("rex")` (`internal/rex/install.go:430`) would see rex as installed, which is not what CI sees.

Design
------

- `scripts/e2e-env.sh <command...>`:
  - Reads `AGENC_E2E_REX_LIVE` first. Unless it is `1`, every PATH entry holding an executable `rex` is replaced by a fresh temporary directory of symlinks to everything in that entry except `rex`. Inside, `command -v rex` finds nothing, as in CI.
  - Unsets every inherited variable whose name starts with `AGENC_`, plus `TMUX` and `TMUX_PANE`.
  - Takes a lock: `mkdir "$E2E_LOCK_DIRPATH"` and write its PID inside. If the directory exists and the PID in it is alive, it exits 1 with `another make e2e is already running in this checkout (pid N); wait for it or stop it`. If the PID is dead, it takes the lock over. A trap releases the lock and removes the temporary PATH directories on exit.
  - Runs the command and exits with its status.
- `Makefile`: the current `e2e` recipe becomes `e2e-unsandboxed` (unchanged body). `e2e` becomes `@E2E_LOCK_DIRPATH=<TEST_ENV_PHYS_DIR's parent>/e2e.lock scripts/e2e-env.sh $(MAKE) --no-print-directory e2e-unsandboxed`. It first runs `scripts/e2e-env-test.sh`.
- `scripts/e2e-env-test.sh` tests the wrapper with no network, Rex or tmux:
  - an inherited `AGENC_FOO` is gone inside;
  - a fake `rex` in a PATH directory beside another tool is not found inside, and the other tool still is;
  - with `AGENC_E2E_REX_LIVE=1` the fake `rex` is found;
  - a second wrapper refuses with the message while a first holds the lock;
  - a lock left by a dead PID is taken over;
  - the wrapper passes the command's exit status through.
- `CLAUDE.md` (E2E tests section) and `docs/system-architecture.md`, if it describes the e2e entry point, get one sentence each.

Non-goals: a machine-wide lock (no cross-checkout collision is known), sanitising `go test`.
