Mission stop, archive and rm accept several IDs
===============================================

Issue: swade1987/agenc#25. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

`mission stop`, `mission archive` and `mission rm` all document `[mission-id...]`. `mission stop` joins every argument into one string (`strings.Join(args, " ")`, `cmd/mission_stop.go`) and validates it as a single ID, so `agenc mission stop a b` fails with "not a valid mission ID: a b". `mission archive` joins its arguments the same way before resolving them (`cmd/mission_archive.go`), and `mission rm` documents the same usage. Agents read the usage line as the contract (CLAUDE.md, "Help Text and Docs Name Only Real Flags and Keys"), and the Adjutant prompt carries a workaround ("one mission ID per call", `internal/claudeconfig/adjutant_claude.md:214-217`).

Approaches
----------

1. **Act on each argument in turn (chosen).** Each argument is resolved and acted on separately. One that fails is reported, the rest still run, and the command exits non-zero if any failed. This matches what the usage line already promises and what the fzf multi-select path already does.
2. Change the usage to a single `[mission-id]`. Rejected: it removes a capability the picker path already has, and agents stopping several missions would need several calls for no reason.

Design
------

- For each of `stop`, `archive` and `rm`, with arguments given: loop over `args`. For each one, apply the command's existing single-ID path (validation, resolution, action, success line). Collect failures, print each to stderr as the single-ID path's error would read, and return an error naming how many failed (for example `2 of 3 missions could not be stopped`).
- With no arguments: the fzf picker, unchanged.
- First confirm, with a failing E2E check per command, that each one really mishandles two IDs today. Fix only the commands that do.
- The Adjutant prompt's "one mission ID per call" workaround is replaced by a plain multi-ID example.

Tests
-----

E2E (`scripts/e2e-test.sh`): for each affected command, create two blank missions with the server running, run the command with both IDs, and check exit 0, a success line per mission, and both missions in the expected state. Also check that a valid ID plus a junk ID exits non-zero, acts on the valid one, and names the junk one.
