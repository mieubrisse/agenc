Show early failures of background palette commands under Rex
============================================================

Issue: swade1987/agenc#33. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

Under Rex, a key bound to a background palette command (Detach, Stop, Reload, Quick Claude and other `PlanArgv` and `PlanShell` commands, `internal/rex/dispatch.go:19-31,50-53`) runs `agenc rex dispatch`, which starts the command detached with its output appended to the palette log and returns at once (`startDetachedToLog`, `cmd/rex_dispatch.go:348-372`). The Rex action therefore always succeeds. When the command fails, nothing says so. On the iPhone there is no terminal and no way to read the log, so the failure is invisible.

What already works: when `agenc rex dispatch` itself exits non-zero, the generated `agenc.lua` raises its trimmed stderr as a Rex error, which is what the person who pressed the key sees (`internal/rex/keybindings.go:174-191`, `cmd/rex_dispatch.go:110-121`). That action allows dispatch 25 seconds (`keybindings.go:193`).

Approaches
----------

1. **Wait briefly, then detach (chosen).** Dispatch starts the command as now, then waits up to a grace period for it to exit. If it exits non-zero within that time, dispatch fails with the command's own error text, and Rex raises it. If it exits zero, dispatch succeeds. If it is still running at the end of the grace period, dispatch detaches it exactly as today. Failures that happen later stay in the palette log only, as today.
2. Run every background command in the foreground of the action. Rejected: commands such as Quick Claude can take longer than the action's 25-second limit, and the key would feel stuck.
3. Report failures later through AgenC notifications. Rejected for now: it is a larger change, and a notification arriving seconds later is harder to connect to the key press than an error raised at once.

Design
------

- Grace period: 3 seconds (`rexBackgroundGrace`). Detach, Stop and Reload usually fail fast on a bad mission or a server error, and 3 seconds sits well inside the action's 25. It is a variable so tests can shorten it.
- `startDetachedToLog` records the palette log's size before starting the child. If the child exits non-zero within the grace period, it reads what the child appended to the log and returns an error. The message is `<command name> failed: <text>`, where text is the appended lines with stack-frame lines (those starting ` --- at `) removed, joined with `; `, and capped at 300 characters. If nothing usable was appended, text is `exit status N; see <palette log path>`.
- The child is still started in its own session and keeps the palette log as its stdout and stderr, so a command that outlives the grace period behaves exactly as today.
- A command that exits zero, or is still running, returns nil, as today.
- Scope: Rex dispatch only. Under tmux nothing changes.

Tests
-----

- Go tests on `startDetachedToLog` with a short grace: `sh -c 'echo "Error: boom" >&2; echo " --- at x.go:1 (f) ---" >&2; exit 2'` returns an error containing `boom` and not `--- at`; `sh -c 'exit 0'` returns nil; `sh -c 'exit 4'` with no output returns an error naming `exit status 4` and the log path; `sleep 5` returns nil within grace plus one second, and the process is still alive (killed in cleanup). Output from an earlier run already in the log is not quoted.
- An E2E check, if `agenc rex dispatch` can run a `PlanShell` custom palette command in the test environment with Rex hidden: a command that prints to stderr and exits 3 makes dispatch exit non-zero with that text on stderr. If dispatch cannot run there without Rex, the Go tests stand alone and the reason is recorded.

Device check owed (#40): press a key bound to Stop on a mission that cannot be stopped, on the Mac and on the iPhone, and see the error.
