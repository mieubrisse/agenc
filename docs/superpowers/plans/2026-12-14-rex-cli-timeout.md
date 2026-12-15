Rex CLI Timeout Implementation Plan
===================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every `rex` CLI call AgenC makes fails with a named error after a deadline instead of hanging (issue #31).

**Architecture:** One shared runner, `runRex`, in `internal/rex` runs `rex` under `exec.CommandContext` with a package-level deadline and a `WaitDelay`. The three constructors that exec `rex` today (`NewBackend`, `NewRunner`, `NewConfigTool`) call it instead of `exec.Command`.

**Tech Stack:** Go 1.26 standard library (`os/exec`, `context`).

**Spec:** `docs/superpowers/specs/2026-12-14-rex-cli-timeout-design.md`

Global Constraints
------------------

- Deadline: 30 seconds, in a package-level `var rexCallTimeout = 30 * time.Second` that tests may shorten.
- Timeout error text: `rex <args joined by spaces> did not finish within <rexCallTimeout>`, wrapping `context.DeadlineExceeded` (`errors.Is` must hold).
- Behaviour other than the deadline is unchanged: stdout returned on success, trimmed stderr appended on non-zero exit (the existing `outputWithStderr` contract).
- No retries, no configuration knob.
- Build and test only through `make check` (pre-commit runs it). Commits use `git commit -s` and a Conventional Commits subject.

Review Focus
------------

- A grandchild of `rex` that holds stdout open after `rex` is killed: the call must still return promptly. Covered by the fake script backgrounding a `sleep` that inherits stdout.
- A fake `rex` that traps SIGTERM: must still die (SIGKILL). Covered by the fake script trapping TERM.
- A non-timeout failure must not be reported as a timeout: a fake `rex` that exits 1 with stderr must keep today's error and must not satisfy `errors.Is(err, context.DeadlineExceeded)`.
- The stdin path (`Paste`, `OpenLayer`) must time out the same way as the no-stdin path.
- A fifth caller exec-ing `rex` directly would bypass the deadline: a test greps the package's non-test Go files and fails on any `exec.Command("rex"` or `exec.CommandContext(` naming `"rex"` outside `runRex`.

---

### Task 1: Shared deadline runner and call sites

**Files:**
- Create: `internal/rex/run.go` (holds `rexCallTimeout`, `rexWaitDelay`, `runRex`; move `outputWithStderr` here from `backend.go:59-67`)
- Modify: `internal/rex/backend.go:41-54`, `internal/rex/dispatch.go:117-126`, `internal/rex/install.go:427-437`
- Test: `internal/rex/run_test.go`

**Interfaces:**
- Produces: `func runRex(stdin []byte, args ...string) ([]byte, error)` — `stdin` nil means no stdin. `var rexCallTimeout = 30 * time.Second`; `var rexWaitDelay = 2 * time.Second`.

- [ ] **Step 1: Write the failing tests** in `internal/rex/run_test.go`. A helper `fakeRex(t, script string)` writes an executable `rex` shell script into `t.TempDir()` and `t.Setenv("PATH", dir+":"+os.Getenv("PATH"))`. Tests set `rexCallTimeout = 200 * time.Millisecond` and restore it with `t.Cleanup`. Not parallel (they mutate package state and PATH).
  - `TestRunRexTimesOutAndNamesTheCall`: script `trap '' TERM; sleep 60 & sleep 60` (ignores TERM, leaves a grandchild holding stdout). Call `runRex(nil, "--autostart=false", "send", "-b", "block:abc", "--", "x")`. Assert elapsed < 5s, `errors.Is(err, context.DeadlineExceeded)`, and `err.Error()` contains `send -b block:abc` and `did not finish within 200ms`.
  - `TestRunRexStdinTimesOut`: same script, `runRex([]byte("hi"), "api", "call", "-s", "block:def", "session.new_layer", "-")`; same three assertions with `block:def`.
  - `TestRunRexNonZeroExitKeepsStderr`: script `echo boom >&2; exit 1`; assert error contains `boom` and `!errors.Is(err, context.DeadlineExceeded)`.
  - `TestRunRexSuccessReturnsStdout`: script `cat; echo out` with stdin `in\n`; assert output `in\nout\n`, nil error.
  - `TestConstructorsUseTheDeadline`: with the hanging script, call `NewBackend("pool", nil).run("block","inspect","block:x")`, `NewBackend("pool", nil).runStdin([]byte("p"), "send","-b","block:x")`, `NewRunner().run(nil, "block","inspect","block:x")`, and `NewConfigTool().Run("config","reload")`; each must return an error satisfying `errors.Is(err, context.DeadlineExceeded)` within 5s.
  - `TestNoDirectRexExec`: read every non-`_test.go` `.go` file in the package directory; fail if any line outside `run.go` contains `exec.Command("rex"` or matches `CommandContext\([^)]*"rex"`. Positive control in the same test: assert `run.go` itself does contain `"rex"` in an `exec.CommandContext` call, so the scan provably reads files.

- [ ] **Step 2: Run tests to verify they fail**
  Run: `go test ./internal/rex -run 'RunRex|ConstructorsUse|NoDirectRexExec' -count=1` (sandbox disabled)
  Expected: compile failure, `undefined: runRex` / `rexCallTimeout`.

- [ ] **Step 3: Implement `runRex` in `internal/rex/run.go`** with `context.WithTimeout(context.Background(), rexCallTimeout)`, `exec.CommandContext(ctx, "rex", args...)`, `cmd.WaitDelay = rexWaitDelay`, stdin set when non-nil, then `outputWithStderr(cmd)`. If `ctx.Err() == context.DeadlineExceeded` after the call, return `fmt.Errorf("rex %s did not finish within %s: %w", strings.Join(args, " "), rexCallTimeout, context.DeadlineExceeded)`. Replace the three constructors' bodies with calls to `runRex` (`NewConfigTool` keeps prepending `--autostart=false`). Update the comments on `Backend.run`/`runStdin` and `Runner` to mention the deadline.

- [ ] **Step 4: Run the tests and the full check**
  Run: `go test ./internal/rex -count=1` then `make check` (both sandbox disabled)
  Expected: PASS; `make check` ends `✓ Coverage OK`.

- [ ] **Step 5: Commit**
  `git add internal/rex && git commit -s -m "fix(rex): bound every rex CLI call with a 30-second deadline"`
