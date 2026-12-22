How AgenC works
===============

![Diagram: a daemon syncs the repo library from remotes and copies your global Claude config into a tracking repo. Each mission, shown in its own tmux window, runs Claude inside a wrapper, working in its own repo copy cloned from the library and a pinned copy of the global Claude config.](images/architecture.png)

AgenC is a few cooperating parts: missions, a wrapper for each mission, a background server and a shared repo library. This page describes what each does for you. The [system architecture](system-architecture.md) describes the code.

Missions
--------

A **mission** is AgenC's core primitive: an isolated workspace where one Claude works on one task.

When you create a mission, AgenC:

1. **Copies a full clone of your Git repository** into `$AGENC_DIRPATH/missions/<uuid>/agent/`, from the repo library. It is not a Git worktree but a complete, independent clone, so there is no merge queue, no conflict with other missions and no shared state.
2. **Starts Claude with your own configuration.** Claude reads your `~/.claude` directly. AgenC adds its own hooks and permissions through a settings file it passes to Claude, which Claude merges with your `settings.json`.
3. **Starts a wrapper process** that supervises the Claude session.

Missions are disposable. You can stop them, resume them or archive them. Work persists because each mission is a real Git repository: commit and push as usual.

Stopping a mission ends its wrapper and Claude but keeps its folder, and archiving also hides it from `agenc mission ls`. Attaching to a stopped or archived mission starts it again where it left off:

```mermaid
stateDiagram-v2
    direction TB
    [*] --> Live : mission new
    Live --> STOPPED : stop, idle timeout<br/>(headless or cron only)<br/>or Claude exits
    STOPPED --> Live : attach
    Live --> ARCHIVED : archive
    STOPPED --> ARCHIVED : archive
    ARCHIVED --> Live : attach
```

"Live" is not a status itself. It covers every status a running mission can show (`IDLE`, `BUSY`, `WAITING`, `QUOTA` or `RUNNING`), and the diagram under "Monitoring it" below breaks them down.

Missions working together
-------------------------

Missions can start, monitor and read each other, so one Claude can hand subtasks to others, wait for the results and use them.

**Starting a child mission.** From inside a running mission, Claude can launch another mission on any repo in the library:

```bash
agenc mission new <repo> --prompt "Description of the work to do"
```

`--headless` runs the child without a terminal window, for fully autonomous background work. `--no-focus` keeps your current window focused after the launch.

**Monitoring it:**

```bash
agenc mission inspect <mission-id>
# Status: IDLE = finished and waiting, BUSY = actively processing, STOPPED = not running
```

`IDLE` means the child's Claude has finished its turn and is waiting for input.

While a mission runs, its status follows what its Claude is doing:

```mermaid
stateDiagram-v2
    direction TB
    IDLE --> BUSY : you send a prompt
    BUSY --> IDLE : turn ends
    BUSY --> WAITING : asks permission
    WAITING --> BUSY : you approve
    BUSY --> QUOTA : usage limit hit
    QUOTA --> BUSY : limit resets
    QUOTA --> IDLE : Claude gives up
```

`WAITING` means Claude is asking you for something, usually permission to run a tool. `QUOTA` means the turn stopped on your account's usage limit; Claude Code may pick it up again when the limit resets, so AgenC does not treat it as finished. `RUNNING` means the wrapper is alive but did not report what Claude is doing.

**Reading what it did:**

```bash
agenc mission print <mission-id>           # Full transcript
agenc mission print <mission-id> --tail 50 # Last 50 lines
```

The usual pattern: the parent starts a child with `agenc mission new myrepo --prompt "Run the test suite and report failures"`, checks `agenc mission inspect <id>` until the status is `IDLE`, reads the result with `agenc mission print <id>`, and carries on with it.

**Messaging a running mission.** Claude Code's `SendMessage` tool sends a message straight into another running Claude session, which is often better than waiting for a child to finish. It addresses sessions by a short peer name such as `agent-da`, which says nothing about the mission. To match those names to missions:

```bash
agenc mission peers
```

```
PEER      PANE                  MISSION   STATUS  REPO          TASK
agent-2b  hyperspace:@75.%79    591187e7  BUSY    example/app   Fixing the login redirect
agent-da  hyperspace:@126.%134  dd09fd51  IDLE    example/api   Reviewing the rate limiter
```

The `PEER` and `PANE` columns are the same strings Claude Code's `ListAgents` tool prints, so an agent can join the two listings and learn what each peer is working on before messaging it. A peer that appears in `ListAgents` with no row here is not an active mission. `agenc mission inspect <mission-id>` prints the peer name for a single mission.

The wrapper
-----------

The **wrapper** supervises one mission's Claude process. It:

- **tracks idle state**, through hooks that fire when Claude starts and stops responding
- **writes a heartbeat** to the database every 10 seconds, so the server knows which missions are alive
- **restarts Claude** on command, which is useful after you change your Claude configuration or when something breaks
- **updates the repo library** as soon as you push, so new missions get your changes without waiting
- **passes a stored token** to Claude, if you set one (see [authentication](authentication.md))

When Claude exits, naturally or through `/exit`, the wrapper cleans up and stops. The mission directory stays, so you can resume later.

The server
----------

The **server** is a background process that keeps everything running. Its background loops include:

- **Repo sync** (every 60 seconds): fetches and fast-forwards the repos in the library, so new missions start from fresh code without a slow `git clone`
- **Config auto-commit** (every 10 minutes): if `$AGENC_DIRPATH/config/` is a Git repository, commits and pushes your changes so your configuration stays versioned
- **Config watcher** (on change): applies changes to `config.yml` without a server restart
- **Keybindings writer** (every 5 minutes): regenerates the tmux keybindings to pick up palette command changes. Under `terminalBackend: rex`, `agenc rex inject` installs the same keys into Rex
- **Idle timeout**: stops unattended missions (started with `--headless`, or by a cron job) that have been idle for 30 minutes. A mission you started yourself is never stopped by it
- **Writeable-copy sync**: keeps each writeable copy committed and pushed, and posts a notification when it cannot

The [system architecture](system-architecture.md) lists every loop. The server starts automatically when you run most `agenc` commands.

The repo library
----------------

AgenC keeps a **repo library** of Git repositories at `$AGENC_DIRPATH/repos/`. A new mission copies from the library instead of cloning from GitHub each time.

The server keeps the library fresh by fetching every 60 seconds, and the wrapper updates it as soon as a mission pushes. Missions that already exist see new changes when they next merge, as a person would.

Missions can read the library, to explore code in other repositories, but cannot edit it: AgenC's permissions deny writes there.
