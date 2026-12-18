Slow Github Repo clone in Rex New Mission: design
=================================================

Issue: swade1987/agenc#93. Follows #91, which added Rex's native New Mission.

Why
---

Picking "Github Repo" in New Mission for a repo not yet in the library runs `agenc rex create-mission -- github:<ref>`. That command clones the repo before it asks the server for a mission. #91 gives up on the resolve after about 20 seconds, so the command fails before Rex's 25-second exec limit. Two problems remain:

1. **Wrong message.** The resolve runs in a goroutine that is abandoned when the 20 seconds run out. `git clone` keeps running, and it inherited the command's stdout and stderr (`internal/mission/repo.go`, `EnsureRepoClone`). If `rex.exec` reads until end of file, the still-open pipes keep it waiting until its own limit. The Lua then says "The mission is still starting…", but no mission was ever requested. This has not been observed; it is reasoned from how pipes work.
2. **Partial clone.** The abandoned clone writes straight into the library path. A retry, or anything else that checks that path while git is still cloning, sees a directory that exists but is incomplete. Every caller treats "the directory exists" as "the clone is done".

Git's own stdout also goes to the command's stdout. That is the stream create-mission uses for its location JSON.

Goals
-----

- A Github Repo clone that takes too long ends with "Fetching <ref> took too long; try again." It never says a mission is starting.
- The library path holds only complete clones. A retry never builds a mission from a partial clone.
- Clone output never reaches stdout, so machine-readable output stays clean.

Non-goals
---------

- Making clones faster.
- Changing the 30-second limit on clones in general (`gitOperationTimeout`).
- Cleaning up partial clones left by older versions. They predate this change. If one exists, it shows up as the error it already gives.

Approaches
----------

1. **Cancel the clone, and clone atomically (chosen).** `ResolveAsRepoReference` and `EnsureRepoClone` take a `context.Context`. The clone runs in its own process group, and cancelling the context kills that whole group, so git's helpers die too. git clones into a temporary sibling directory, which is renamed into place only after a successful clone. create-mission passes a context with its 20-second limit, and the goroutine goes.
2. **Keep the goroutine and only detach git's output.** Send git's output to `/dev/null` under create-mission. This fixes the message but not the partial clone, and it hides clone errors.
3. **A lock file around clones.** This stops two clones from colliding. But a lock left by a killed process needs stale-lock handling, and the rename in approach 1 already makes a partial clone impossible to see.

Approach 1 fixes both problems at their cause. The context parameter is the standard Go way to make blocking work cancellable. It changes one function signature per package, and every caller passes the context it already has, or `context.Background()`.

Decisions (the builder's own calls, made unattended)
----------------------------------------------------

- **Clone into a temporary sibling** in the same parent directory, then `os.Rename` it to the final path. A rename within one directory is atomic. If the final path appears in the meantime, because a concurrent clone won, delete the temporary directory and use the existing clone. On any clone failure, delete the temporary directory.
- **git's stdout goes to the process's stderr**, and git's stderr stays on stderr. A person at a terminal still sees clone progress.
- **The clone runs in its own process group** (`Setpgid`). Cancelling sends SIGKILL to the group (`cmd.Cancel`), and `WaitDelay` makes sure `Run` returns.
- **The server's repo-add endpoint passes the request's context.** A client that disconnects therefore cancels its clone. *Builder's call:* `context.Background()` would keep today's behaviour exactly. The request context is the more correct choice, and nothing relies on a clone outliving its request.
- `cmd/repo_resolution.go` and `cmd/mission_new.go` pass `context.Background()`, and the bounded clone timeout inside `EnsureRepoClone` stays as it is.

Failure modes designed against
-------------------------------

- Killed mid-clone: the temporary directory is deleted, the final path is untouched, and the next try clones from scratch.
- Two concurrent clones of the same repo: each clones into its own temporary directory. The first rename wins, and the second sees the final path, deletes its copy and succeeds.
- The process is killed so hard it cannot clean up (SIGKILL of agenc itself): a temporary directory is left behind, but the final path is still clean. Temporary names carry a recognisable prefix so they can be cleaned up by hand. Automatic cleanup is out of scope.
- A clone fails for a real reason, such as a bad URL or auth: the error is propagated as before, and the temporary directory is removed.

Testing
-------

- A unit test for `EnsureRepoClone` against a local bare repo:
  - A successful clone lands at the final path and leaves no temporary directory.
  - A cancelled context leaves no final path and no temporary directory.
  - With the final path already present, nothing is cloned.
- A unit test that a cancelled clone kills a grandchild. Use a fake git on PATH that starts a background `sleep` holding stdout, and check that the call returns promptly after cancel.
- create-mission's test of a slow resolve keeps passing with the context-based resolver.
