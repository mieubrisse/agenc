Rex CLI timeout
===============

Issue: swade1987/agenc#31. Approved by Steve in chat on 2026-12-14.

Why
---

During the M4 live smoke, `agenc mission send-keys <mission> C-m` under the Rex backend blocked for over seven hours. Nothing bounds a call to the `rex` CLI, so one stuck `rex` process hangs the server request that made it, indefinitely. The cause of that stall was not reproduced; this change makes any such stall fail fast and visibly instead.

Goals
-----

- Every call AgenC makes to the `rex` binary carries a deadline.
- A call that misses the deadline returns an error naming the rex arguments, which include the operation and the block ID. It never reports success.
- A test shows a fake `rex` that never exits produces that error within the deadline, on both the stdin and no-stdin paths.

Non-goals: retrying a timed-out call; making the limit configurable.

Current state
-------------

Every `rex` invocation lives in `internal/rex` (no other package runs it):

- `backend.go:41-54`, `NewBackend`: `run` and `runStdin`.
- `dispatch.go:117-126`, `NewRunner`: one function, stdin optional.
- `install.go:427-437`, `NewConfigTool`: `Run`.

All three already share `outputWithStderr` (`backend.go:59-67`), which appends rex's stderr to a failure. Every operation is short (inspect, close, rename, focus, send, split, `ls`, `whoami`, `config check`, `config reload`, `keymap`, `api call`); none is meant to block.

Approaches
----------

1. **One shared runner in `internal/rex`, used by all call sites (chosen).** A single function builds the command with a deadline and runs it. A future fifth call site gets the deadline by using the same function.
2. A deadline added at each call site separately. Rejected: the next call site can forget it, which is how the gap arose.
3. A deadline on the caller's side (the server request context). Rejected: the CLI paths (`agenc rex inject`) do not run under a server request, and the hang is in the child process either way.

Design
------

- `runRex(stdin []byte, args ...string) ([]byte, error)` in `internal/rex` runs `rex` under `exec.CommandContext` with a package-level deadline, `rexCallTimeout`, of 30 seconds. Tests shorten it.
- `cmd.WaitDelay` is set to a short grace period, so a grandchild holding the output pipe open cannot keep `Wait` from returning after the kill.
- When the deadline passes, the error reads `rex <args> did not finish within 30s`, wrapping `context.DeadlineExceeded` so callers can test for it with `errors.Is`.
- Otherwise behaviour is unchanged: stdout on success, stderr appended on a non-zero exit.
- `NewBackend`'s `run` and `runStdin`, `NewRunner`'s function and `NewConfigTool`'s `Run` all call `runRex`.

Failure modes considered
------------------------

- A `rex` that ignores SIGTERM: `CommandContext`'s default `Cancel` is `Process.Kill`, SIGKILL on Unix (Go `os/exec` documentation), which cannot be ignored.
- A grandchild that inherits stdout and outlives `rex`: `WaitDelay` closes the pipes and `Wait` returns.
- `rex` not on PATH: unchanged, `exec` reports it before any deadline.

Test
----

A fake `rex` shell script on a temporary PATH that sleeps far longer than the shortened deadline. The test asserts the call returns within a bound, the error wraps `context.DeadlineExceeded`, and the message names the operation and block ID. It covers the stdin and no-stdin paths of the shared runner and each of the three constructors.
