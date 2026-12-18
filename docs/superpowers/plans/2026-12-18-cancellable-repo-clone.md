# Cancellable, Atomic Repo Clones Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Github Repo clone in Rex New Mission that takes too long fails with its own message, never leaves a partial clone at the library path, and never writes to stdout.

**Architecture:** `mission.EnsureRepoClone` and `repo.ResolveAsRepoReference` take a `context.Context`. The clone runs `git clone` into a temporary sibling directory, in its own process group that is killed on cancel, and renames it into place on success. `agenc rex create-mission` bounds the resolve with a context instead of an abandoned goroutine.

**Tech Stack:** Go, `os/exec`, `syscall` (Setpgid), the repo's Makefile.

**Spec:** `docs/superpowers/specs/2026-12-18-cancellable-repo-clone-design.md`

## Global Constraints

- Every caller passes a context: the one it already has, or `context.Background()`. The server's repo-add handler passes the request context.
- Temporary clone directories sit in the same parent as the final path, and are named `.<leaf>.clone-<random>` (a leading dot and the `.clone-` marker).
- git's stdout goes to the process's stderr, and git's stderr stays on stderr.
- On cancel, SIGKILL goes to the clone's whole process group, and `WaitDelay` is set so `Run` returns.
- The create-mission timeout message stays exactly `Fetching <ref> took too long; try again.`
- Build and test only through the Makefile (`make check`, `make e2e`), with the sandbox disabled.

## Review Focus

- Concurrent clones of the same repo: the second rename finds the final path present; it must delete its temporary directory and succeed.
- A grandchild that holds git's stdout (git-remote-https) must die on cancel, or the caller still waits.
- A clone failure must leave no temporary directory behind.
- Existing callers that stat the final path before calling `EnsureRepoClone` keep working unchanged.
- Nothing else in the repo calls `ResolveAsRepoReference` or `EnsureRepoClone` with the old signature (compile-checked).

---

### Task 1: Cancellable, atomic `EnsureRepoClone` and context through resolution

**Files:**
- Modify: `internal/mission/repo.go` (`EnsureRepoClone`)
- Modify: `internal/repo/resolution.go` (`ResolveAsRepoReference`, `resolveLocalPathRepo`, `resolveRemoteRepoReference`)
- Modify the callers: `cmd/mission_new.go`, `cmd/repo_resolution.go`, `cmd/rex_new_mission.go`, `internal/server/repos.go`
- Test: `internal/mission/repo_clone_test.go` (new), `cmd/rex_new_mission_test.go`

**Interfaces:**
- Produces: `func EnsureRepoClone(ctx context.Context, agencDirpath, repoName, cloneURL string) (string, error)`
- Produces: `func ResolveAsRepoReference(ctx context.Context, agencDirpath, input, defaultGitHubUser string) (*RepoResolutionResult, error)`
- `rexNewMission.resolveReference` takes `(ctx context.Context, input string)`. `resolveWithinTimeout` becomes a `context.WithTimeout(n.resolveTimeout)` around it. The goroutine and timer go away. A `context.DeadlineExceeded` (directly or wrapped) maps to the existing message.

- [ ] **Step 1: Write failing tests** in `internal/mission/repo_clone_test.go`, against a local bare repo made in `t.TempDir()` with real git and a `file://` clone URL:
  - `TestEnsureRepoClone_ClonesAtomically`: the final path has `.git`, and the parent holds no `.clone-` entries.
  - `TestEnsureRepoClone_ExistingPathIsKept`: a pre-made final directory is returned untouched, and git is not run.
  - `TestEnsureRepoClone_CancelLeavesNothing`: put a fake `git` script first on PATH (`t.Setenv`). It starts `sleep 60 &` holding stdout, then sleeps. Cancel after 200ms. The call must return within 3s with an error, and leave neither the final path nor a `.clone-` entry.
  - `TestEnsureRepoClone_LosesRaceCleanly`: a fake `git` creates the final path itself (simulating a concurrent winner) and its own target. The call returns the final path with no error, and no `.clone-` entry remains.
- [ ] **Step 2:** Run `go test ./internal/mission/ -run EnsureRepoClone` (sandbox disabled). Expected: compile failure, or FAIL.
- [ ] **Step 3: Implement** `EnsureRepoClone` per the Global Constraints. Use `os.MkdirTemp(parent, "."+leaf+".clone-")` and clone into it. git accepts an existing empty target directory.
- [ ] **Step 4:** Thread `ctx` through resolution and every caller. Replace the goroutine in `resolveWithinTimeout`. Keep `TestCreateMission_SlowResolveTimesOut` passing, adapting its fake resolver to honour `ctx`.
- [ ] **Step 5:** Run `make check` (sandbox disabled). Expected: pass.
- [ ] **Step 6:** Commit `fix(repo): clone repos atomically and stop a clone when its caller gives up` with `git commit -s`.
- [ ] **Step 7:** Run `make e2e`. Expected: 0 failed.
