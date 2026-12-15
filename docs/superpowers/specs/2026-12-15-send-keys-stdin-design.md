send-keys reads stdin only when asked
=====================================

Issue: swade1987/agenc#67. Steve chose this approach on 2026-12-15: "option 1, plus an explicit `-` for stdin".

Why
---

`agenc mission send-keys` reads all of stdin whenever stdin is not a terminal (`cmd/mission_send_keys.go`), before it contacts the server. A caller whose stdin is a pipe that never closes, such as an agent's shell, hangs forever, even when every key is passed as an argument. The reproduction is on the issue: `(sleep 8) | agenc mission send-keys nosuchmission C-m` waits the full 8 seconds.

Approaches
----------

1. **Read stdin only when no keys are given, or at an explicit `-` argument (chosen).**
2. Read stdin with a timeout. Rejected: a slow producer gets cut off, and an idle pipe still costs the full wait on every call.
3. Read stdin only with `-` or `--stdin`. Rejected: it breaks every plain pipe user for a hang that only hits callers who already pass keys.

Design
------

- **Keys given and none is `-`:** stdin is never read.
- **No keys given:** stdin is read as today, when it is not a terminal. With no keys and a terminal for stdin, the existing "no keys provided" error stands.
- **A key that is exactly `-`:** stdin is read once, after trimming trailing newlines as today, and its text takes that key's position. So `echo text | send-keys <id> - Enter` sends the text and then Enter. If stdin is a terminal, error: "`-` reads keys from stdin, but stdin is a terminal". More than one `-` is an error. If stdin is empty, the `-` contributes nothing.
- Keep the 1 MiB limit.
- A literal `-` can no longer be typed as a key. That cost is accepted and documented in the help text.
- Help text: the examples become `echo "fix the bug" | agenc mission send-keys abc123` and `echo "fix the bug" | agenc mission send-keys abc123 - Enter`. Add one sentence saying stdin is read only when no keys are given or at `-`. Update the no-keys error's examples to match.
- The Adjutant prompt line on send-keys: add the `-` rule in one clause.

Tests
-----

- Go unit tests on a pure helper. It takes the positional keys, a stdin reader, and whether stdin is a terminal, and returns the key list or an error. Cases: keys without `-` never touch the reader (use a reader that fails the test if it is read); no keys reads the reader; `-` is replaced in place; two `-` is an error; `-` with a terminal is an error; empty stdin at `-` is dropped.
- E2E (`scripts/e2e-test.sh`): `(sleep 20) | agenc-test mission send-keys nosuchmission C-m` must finish in under 5 seconds with a non-zero exit. The time is measured, and the check must fail on the old code. Also `echo hi | agenc-test mission send-keys nosuchmission - - ` must exit non-zero and name the double `-`.
