Pre-commit hook reads the index git is committing
=================================================

Issue: swade1987/agenc#77. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Why
---

`.githooks/pre-commit` unsets `GIT_INDEX_FILE` (with `GIT_DIR` and others), so that the `git` calls `go test` makes in temporary repos are not pointed at this one. It then runs its own `git diff --cached`, `git add docs/cli/` and `git write-tree`. With `git commit -a`, git builds the commit in a temporary index at `.git/index.lock` and passes it to the hook in `GIT_INDEX_FILE`. With that variable gone, the hook's `git write-tree` reads the real index and tries to take `.git/index.lock`, which the commit already holds. The commit fails with `Unable to create '.git/index.lock': File exists` (reproduced with `GIT_TRACE=1`, 2026-12-15). Even when it does not fail, the hook's checks look at the real index instead of the one being committed, so the architecture check and the CLI-docs regeneration both miss `-a` changes.

A second defect in the same file: `git diff --cached --name-only | grep -q '^cmd/'` under `set -o pipefail`. `grep -q` exits on its first match, `git diff` can die of SIGPIPE, and pipefail turns the match into a miss. CLAUDE.md records this mechanism for the E2E script (KEV-77).

Approaches
----------

1. **Keep the hook's own git calls on git's index (chosen).** Save `GIT_INDEX_FILE` before the `unset`, and run the hook's own `git` calls through a small function that sets it back for that one command. `go test` and `make` still run with it unset.
2. Unset the variables only for `make check`. Rejected: the same leakage affects `make docs`, and the list of commands to wrap would grow.
3. Refuse `commit -a` with a message. Rejected: it gives up a normal workflow to keep a bug.

Design
------

- `hook_index="${GIT_INDEX_FILE:-}"` before the `unset`; `hook_git` runs `git` with `GIT_INDEX_FILE="$hook_index"` when it is non-empty, and plain `git` otherwise.
- Every `git` call the hook makes itself uses `hook_git`: both `diff --cached`, `add docs/cli/`, `ls-tree`, and `write-tree`.
- The `cmd/` and architecture-doc membership tests stop piping into `grep -q`: capture `hook_git diff --cached --name-only` once into a variable and match it with `grep -q` on a here-string (no pipe), or with a `case` loop.
- Test: `scripts/pre-commit-hook-test.sh`, run by `make check`. In a temporary repo with the hook installed via `core.hooksPath` and a stub `make` on `PATH` that records its arguments and exits 0, it checks that (a) `git commit -a` on a modified tracked file succeeds, and the commit contains the change; (b) a commit staging a file under `cmd/` runs the stub with `docs`; (c) adding a directory under `internal/` without staging `docs/system-architecture.md` is refused, including when the change reaches the commit only through `-a`. Each case is shown failing against the current hook before the fix.
