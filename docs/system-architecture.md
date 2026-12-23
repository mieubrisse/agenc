System Architecture
===================

AgenC is a CLI tool that runs AI agents (Claude Code instances) in isolated, per-mission sandboxes. It tracks all missions in a central database, manages a shared repository library, and keeps configuration version-controlled via a background server process.

Read this document before making non-trivial changes to the codebase. It is the canonical map of how the system fits together — runtime processes, directory layout, package responsibilities, and cross-cutting patterns.


Process Overview
----------------

Four cooperating processes form the runtime. They share state through the filesystem, unix sockets, and HTTP over a unix socket. The server is the sole process that reads from and writes to the SQLite database.

```mermaid
graph TB
    subgraph Processes
        CLI["CLI — agenc commands"]
        Server["Server — HTTP API + background loops"]
        Pool["agenc-pool — tmux session holding wrapper windows"]
        Wrapper["Wrapper — per-mission supervisor"]
        Claude["Claude Code — AI agent"]
    end

    subgraph "Shared State"
        DB[("database.sqlite")]
        Repos["repos/ (shared library)"]
        Missions["missions/&lt;uuid&gt;/"]
        Config["config/"]
    end

    CLI -->|HTTP via unix socket| Server
    CLI -->|forks| Server
    Server -->|spawns in pool| Wrapper
    Server -->|link-window / unlink-window| Pool
    Wrapper -->|supervises| Claude
    Wrapper -->|HTTP via unix socket| Server

    Server -->|owns| DB

    Server -->|fetches & fast-forwards| Repos
    Wrapper -->|force-updates on push| Repos

    Claude -->|works in| Missions
    Claude -->|hooks report state via| Wrapper

    Server -->|auto-commits| Config
```

**Inter-process communication** relies on filesystem artifacts, SQLite, and per-mission unix sockets:

| Mechanism | Writer | Reader | Purpose |
|-----------|--------|--------|---------|
| `database.sqlite` | Server | Server | Mission records, heartbeats, pane tracking |
| `server/server.sock` | Server (listener) | CLI, Wrapper (HTTP clients) | REST API for mission CRUD, heartbeats, prompt tracking, pane/title updates |
| `server/server.pid` | Server | CLI (`server stop/status`) | Process coordination |
| `missions/<uuid>/pid` | Wrapper | Server (idle timeout, attach) | Process coordination |
| `missions/<uuid>/wrapper.sock` | Wrapper (listener) | CLI, hooks (`mission send claude-update`) | Restart commands, Claude state updates |
| `agenc-pool` tmux session | Server (creates) | Server (link/unlink), Wrapper (runs in) | Background session holding all wrapper windows |
| `.git/refs/remotes/origin/<branch>` | Git (after push) | Wrapper (via fsnotify) | Trigger repo library update |


Runtime Processes
-----------------

### CLI

The CLI is a thin interface layer that collects user input (arguments, flags, environment variables) and delegates to the server via HTTP over a unix socket. The CLI never accesses the database directly and avoids querying external systems (tmux, git) when the server can do it instead — the server runs outside any sandbox and has full system access. For example, the CLI reads `$TMUX_PANE` (an env var) and sends the pane ID to the server, which queries tmux to resolve the session name.

- Entry point: `main.go`
- Commands: `cmd/` (Cobra-based; one file per command or command group)
- Doctor: `cmd/doctor.go` renders `GET /doctor` as plain text, one line per check, and adds the CLI-against-server version check. It never starts the server. When the server is not running it says so; when the server is running but has no `GET /doctor` (a 404, so it predates the CLI) it reads the version from `GET /health` and says to restart it. In both cases it then shows how claude resolves from the CLI's own shell
- Full command reference: `docs/cli/`

### Server

The server is a long-running HTTP API process that listens on a unix socket. It handles mission lifecycle operations, serves query endpoints, and runs background maintenance loops. The CLI communicates with the server via HTTP requests over the unix socket.

- Entry point: `internal/server/server.go` (`Server.Run`)
- Process management: `internal/server/process.go` (PID file, fork, stop)
- HTTP client: `internal/server/client.go` (CLI-side HTTP client for unix socket communication)
- Error/JSON helpers: `internal/server/errors.go`
- Request logging middleware: `internal/server/middleware.go`
- PID file: `$AGENC_DIRPATH/server/server.pid`
- Log file: `$AGENC_DIRPATH/server/server.log`
- Request log: `$AGENC_DIRPATH/server/requests.log` (structured JSON, one line per HTTP request)
- Socket: `$AGENC_DIRPATH/server/server.sock` (mode 0600)

Current endpoints:
- `GET /health` — returns `{"status": "ok", "version": "<version>"}`
- `GET /doctor` — what `agenc doctor` prints: the server's version, its effective `shellPathMode` and where its PATH came from, the PATH itself, where claude resolves (path and source) and what claude reports as its version (5-second limit), plus a list of pass/fail checks. Waits for shell PATH resolution and reads `config.yml` from disk, so it reports what a spawn would find
- `GET /server/logs` — returns server log content as plain text (supports `source` and `mode` query params)
- `GET /missions` — lists all missions (supports `include_archived`, `source`, `source_id`, and `shown_with_pane` query params; `shown_with_pane=<block>` keeps only missions shown in the session that shows that block, resolved server-side through the terminal backend, an unresolvable block is 400, and a running terminal that cannot say what the session shows is an error rather than an empty list)
- `GET /missions/{id}` — get a single mission by ID (supports short ID resolution)
- `POST /missions` — create a new mission (DB record, directory, wrapper spawn in pool)
- `PATCH /missions/{id}` — update mission fields (config_commit, session_name, prompt, tmux_pane)
- `POST /missions/{id}/attach` — ensure wrapper running (lazy start), link the pool window into the tmux session named by the request body's `tmux_session`
- `POST /missions/{id}/detach` — unlink the mission's pool window from the caller's `tmux_session`, falling back to every session the window is linked into when the caller's session does not hold it (wrapper keeps running; a mission already pool-only is a no-op, or a 409 when the caller is in the pool itself; an error when the terminal is running but cannot say which sessions show the window)
- `POST /missions/{id}/stop` — stop a mission's wrapper process and clean up pool window
- `DELETE /missions/{id}` — stop wrapper, clean up pool window and directory, delete from DB
- `POST /missions/{id}/reload` — in-place reload via the terminal backend's `RespawnPane` (tmux: respawn-pane)
- `POST /missions/{id}/archive` — stop and archive a mission
- `POST /missions/{id}/unarchive` — set a mission back to active
- `POST /missions/{id}/heartbeat` — update a mission's `last_heartbeat` timestamp; also updates `last_user_prompt_at` if included in the payload
- `POST /missions/{id}/status-changed` — body-less wrapper notification that its Claude state changed; under a backend whose titles carry status (Rex) the server reconciles the window title in a goroutine after answering 204 (the reconcile queries the wrapper's `/status`, so it must never run before the response), and under tmux it does nothing
- `POST /missions/{id}/paste` — body `{"text": "..."}`, capped at 1 MiB (413 beyond it); pastes the text into the mission pane as one bracketed paste through the backend's `terminal.Paster`. Errors: 400 for empty or malformed JSON, empty text, or an archived or not-running mission, 404 for an unknown mission, 413 over 1 MiB, 500 for a stale pane or a Rex failure, 501 when the backend cannot paste (tmux: `mission draft` pastes through tmux itself)
- `POST /missions/{id}/prompt` — update `last_user_prompt_at` and increment `prompt_count`
- `GET /missions/search?q={query}&limit={n}` — full-text search over mission transcripts; returns BM25-ranked results with snippets and enriched mission metadata
- `GET /sessions?mission_id={id}` — list sessions for a mission (ordered by updated_at descending)
- `PATCH /sessions/{id}` — update session fields (agenc_custom_title); triggers tmux window title reconciliation
- `POST /repos/{name}/push-event` — enqueue a repo library update (returns 202 Accepted)
- `GET /stash` — list saved workspace stash files with metadata
- `POST /stash/push` — snapshot all running missions and their tmux links, then stop them
- `POST /stash/pop` — restore missions from a stash file, re-link into terminal sessions (tmux or Rex)

The server is forked by `agenc server start` (or auto-started by CLI commands via `ensureServerRunning`) and detaches from the parent terminal via `setsid`. It performs graceful shutdown on SIGTERM/SIGINT: stops accepting new connections, drains in-flight requests, stops background loops, cleans up the socket file.
### Background loops

The server runs fourteen concurrent background goroutines, plus a fifteenth in the test environment only:

**1. Repo update loop** (`internal/server/template_updater.go`)
- Runs on a fixed interval
- Collects repos to sync: `config.yml` `repoConfig` entries with `alwaysSynced: true` + repos from missions with a recent heartbeat
- Enqueues update requests to the repo update worker channel (does not call git directly)
- Sets `refreshDefaultBranch` flag periodically (every N cycles)

**2. Config auto-commit loop** (`internal/server/config_auto_commit.go`)
- Runs on a fixed interval, with the first cycle delayed after startup
- If `$AGENC_DIRPATH/config/` is a Git repo with uncommitted changes: stages all, commits with timestamp message, pushes (if `origin` remote exists)
- Each git command, with any hook it runs, ends within 10 minutes (`internal/boundedexec`), so one that hangs costs that cycle and the next one tries again

**3. Config watcher loop** (`internal/server/config_watcher.go`)
- Watches `config.yml` for changes via fsnotify
- On `config.yml` changes (debounced), re-reads the config, updates the cached `AgencConfig` via `atomic.Pointer`, triggers cron sync to launchd plists, and reconciles writeable-copy watchers

**4. Keybindings writer loop** (`internal/server/keybindings_writer.go`)
- Writes the tmux keybindings file on startup and on a fixed interval
- Sources the keybindings into any running tmux server after writing
- Ensures keybindings stay current after binary upgrades (server auto-restarts on version bump)

**5. Custom-title loop** (`internal/server/custom_title_loop.go`)
- Runs on a fixed 3-second interval
- Queries sessions where `known_file_size > last_custom_title_scan_offset` (new bytes since the last custom-title scan)
- For each: scans new bytes for `custom-title` metadata entries using a quick string-match filter before JSON parsing
- Branches:
  - Title found and different from existing `custom_title` → atomically writes the new title and advances `last_custom_title_scan_offset` to `known_file_size`, then triggers tmux window title reconciliation
  - Title found and equal to existing (or no title found) → advances `last_custom_title_scan_offset` only (no spurious write, no tmux reconcile)
  - Scan I/O error → offset stays put, retry on next cycle

**6. Auto-summary loop** (`internal/server/auto_summary_loop.go`)
- Runs on a fixed 3-second interval
- Queries sessions where `auto_summary = ''` AND `known_file_size > last_auto_summary_scan_offset` (empty summary plus new bytes since the last auto-summary scan)
- For each: scans new bytes for the first user-role line with string content (skipping tool results / multimodal array content), early-returning on the first match
- Branches:
  - First user message found → calls Claude Haiku via `claude --print --model <haiku>` to generate a 3-N word description; on success, atomically writes `auto_summary` and advances `last_auto_summary_scan_offset` to `known_file_size`, then triggers tmux window title reconciliation
  - Haiku failure (CLI killed, OAuth missing, oversized response, etc.) → offset stays put, so the session is retried (this is the retry semantics that make the loop self-healing). The logged error carries claude's stderr, with the OAuth token redacted and capped at 500 bytes. Retries back off per session in memory (`internal/server/summary_backoff.go`): 1m, 2m, 4m and so on, capped at 1h; after 8 consecutive failures the session is skipped until the server restarts, with one log line. A success clears the session's entry
  - No user message in the scanned range → advances `last_auto_summary_scan_offset` only; session re-selected when the file grows
- Uses the Claude CLI subprocess rather than a direct API call to avoid requiring users to configure an API key

**7. Idle timeout loop** (`internal/server/idle_timeout.go`)
- Runs every 2 minutes, or every 10 seconds under `AGENC_TEST_ENV` so an E2E test can observe a decision without waiting minutes (`idleTimeoutCheckIntervalForEnvironment`). Only the scan interval changes in the test environment; the idle threshold does not
- Scans all non-archived missions for running wrappers
- Only unattended missions are ever stopped. `missions.unattended` is recorded at creation from the create request (headless, or source `cron`, via `isUnattendedRequest` in `internal/server/missions.go`, the same rule that passes `--unattended` to the wrapper), and a mission a person started stays running until they stop it, whatever its state or age. Rows from before the column existed are judged by their source (`Mission.IsUnattended`), so old cron missions stay reapable
- Uses the active JSONL conversation log's modification time to determine idle duration, falling back to `created_at`
- Stops wrappers idle past a fixed 30-minute threshold and destroys their pool windows. The threshold is a constant, not a config key
- Spares a mission reporting `quota_blocked`, which means its turn stopped on the account's usage quota rather than finishing. Claude Code can resume such a turn by itself when the window resets, so it is pending work rather than idleness; the hard ceiling below still bounds it
- Missions attached to a tmux session outside the pool are never stopped
- The conversation log is only appended at turn and tool-call boundaries, so its mtime cannot distinguish a finished mission from one sitting inside a single long tool call. Before stopping a mission the loop therefore asks its wrapper what Claude is doing, over the wrapper's status socket, and spares anything reporting `busy`, `needs_attention` or `quota_blocked` — none of which mean the turn is finished. A wrapper that is alive but too slow to answer defers the decision to the next cycle; one that cannot be reached at all leaves the mission judged on its log alone
- That wrapper state is hook-fed and can be wrong in the sparing direction — a hook that never fires or never arrives leaves the wrapper at `busy` indefinitely — so a 6-hour hard ceiling (`idleTimeoutHardCeiling`) stops a mission regardless of what it reports. The dominant cause, API-error turns firing no `Stop`, is fixed by the `StopFailure` hook above; the ceiling remains for what is left, including ESC-interrupted turns and undelivered hooks. Attachment still wins over the ceiling. The accepted cost: a wedged mission, or one parked unattended at a permission prompt nobody will answer, now holds its Claude process and pool window for 6 hours rather than 30 minutes
- `shouldReapMission` holds the whole policy as a pure function. The loop body duplicates three of its cheap checks (unattended, attachment, and the threshold) as a fast path, so that the wrapper round-trip is only paid for missions that are actually reap candidates
- Wrappers are automatically re-spawned on the next attach (lazy start)

**8. Repo update worker** (`internal/server/repo_update_worker.go`)
- Processes update requests from a buffered channel (fed by the repo update loop and push-event handler)
- For each request: captures HEAD before update, runs `ForceUpdateRepo`, compares HEAD after
- If HEAD changed (or first clone), reads the repo's `postUpdateHook` from config and runs it via `sh -c` in the repo library directory
- Hook timeout: hard limit of 30 minutes; WARN logs emitted at fixed intervals after a grace period
- Every git command and hook here runs through `internal/boundedexec`, so one that hangs is ended at its timeout with everything it started, and the worker goes on to the next repo
- Hook failures are logged but non-fatal — they do not block subsequent updates

**9. File watcher** (`internal/server/session_scanner.go` — `runFileWatcherLoop`)
- Runs on a fixed interval
- Discovers JSONL files and updates `known_file_size` on the sessions table; does NOT read file content
- Two scopes per cycle:
  - Running missions: queries tmux pool for live pane IDs, resolves each to a mission, walks project dirs for JSONL files, stats them
  - NULL file size sessions: queries sessions where `known_file_size IS NULL`, computes JSONL paths, stats files to set initial sizes (backfill trigger for historical sessions)
- Creates session rows for newly discovered JSONL files

**10. Search indexer** (`internal/server/search_indexer.go`)
- Runs on a fixed interval
- Queries sessions where `known_file_size > last_indexed_offset`
- For each: opens the JSONL file, seeks to `last_indexed_offset`, reads to `known_file_size`
- Extracts user messages and assistant text blocks (skipping tool_use, thinking, system messages)
- Inserts extracted text into the FTS5 `mission_search_index` table and advances `last_indexed_offset` atomically in a single transaction
- Powers the `GET /missions/search` endpoint and the `agenc mission search` CLI command

**11. Writeable-copy reconcile worker** (`internal/server/writeable_copies.go`)
- Drains a buffered channel of reconcile requests, one tick per request. Ticks for one copy run one after another, with a request that arrives mid-tick remembered for one more; different copies run side by side, so a git command that hangs in one does not hold up the rest
- **Every git command ends within `gitOperationTimeout`** (10 minutes, `internal/server/git_command.go`, run through `internal/boundedexec`). Git runs in its own process group, and the whole group is ended at the timeout, because a commit hook that outlived git would otherwise keep the tick waiting for its output. When git itself succeeds but a hook leaves a process running, the command counts as a success and the process is left alone
- Four trigger sources feed the channel: working-tree fsnotify (debounced) per writeable copy, library worker fan-out after a successful library update, a server-startup boot sweep, and the unconditional sweep loop below
- Per tick: sanity checks, commit-if-dirty, fetch+reconcile (equal/ahead/behind/diverged), then record or clear the repo's failure state — each step backed by a `GitCommander` interface that the production code wires to the `git` CLI and tests mock with a fake
- **A pause row is a "told you" marker, not a stop sign.** A repo with a row in `writeable_copy_pauses` is one whose last failure is unresolved and has been notified; the loop still runs the full tick on it every trigger. The row's job is that the failure is reported **once per episode** rather than once a minute: `UpsertPauseAndNotification` is a no-op while a row exists, so a repeat of the same failure writes nothing, while a *different* failure repoints the row and posts a fresh notification (`database.ReplacePauseAndNotification`) — escalation on change rather than on repetition. The row is deleted the first time a tick reconciles fully, which is the only thing that ends an episode. ("Paused" is now a misnomer the CLI still prints; read it as "has an unresolved failure you have been told about".)
- **What ends an episode is a successful tick, not a HEAD move.** `isFullyReconciled` — the push was accepted, or there was nothing to push — is the whole condition, so an auth failure or a repository-rule block clears as soon as the remote accepts a push, with nobody committing anything, and a sanity failure clears as soon as its condition is fixed. Earlier designs keyed resumption off a clean tree and a moved HEAD; both failed, the second by making the loop's own commit read as the resume signal, which re-notified every tick (measured at six notifications in six ticks for one auth failure)
- **Committing runs while a failure is on record — for failures found after it.** `rebase_conflict`, `auth_failure` and `push_refused` are found after the commit, so the repo keeps capturing local work and only the push is stopped. The four sanity-stage failures (`wrong_branch`, `path_missing`, `origin_drift`, `git_corrupt`) are found before it and stop the tick there, so nothing is committed either — deliberately, since committing onto the wrong branch or into a broken repo compounds the problem. `pauseResolutionNote` says which of the two a given notification is
- **A pass too large to auto-commit is held, not committed** (`internal/server/writeable_copies_bulk_guard.go`, KEV-223). Before staging, the tick measures what `git add -A` would put into history — new and modified paths with every untracked file counted individually, and their on-disk bytes; deletions count for nothing — and over `autoCommitMaxFiles` (200) or `autoCommitMaxBytes` (20 MB) it stages nothing and records `bulk_change`, whose notification names the repo, the volume and the directories it landed in. The signal is volume rather than a pattern list because the incident it exists for (2026-10-05: 149.5 MB of a drill's program output committed into the exobrain in eight snapshots, unreported for a month) outran the ignore rule someone wrote mid-incident. The limits are calibrated in the constant's comment against every auto-sync commit on record; ordinary work sits about two orders of magnitude below them. Like the sanity-stage failures it stops the tick before the commit, so nothing in that repo syncs while it holds; it also must not go on to reconcile, because a tick with nothing to push reconciles fully, which would clear the record and re-notify every minute. It is released by the working tree coming back within the limits — the output gitignored or deleted, or committed by hand, which is the review it asks for. The next tick then deletes the record at once, before reconciling, because the bulk is resolved whatever the remote does: a record left for a full reconcile would survive a failed push and swallow the notification for a second bulk. That tick then commits and pushes as usual. The limits are per pass, so output written slowly enough to stay under them on every tick, or the part of a fast write a sweep tick catches mid-stream, is still committed; moving more than 200 tracked files counts as volume too. The guard file's constant comment lists these accepted edges. Unit tests and an E2E section in `scripts/e2e-test.sh` pin that the guard still fires
- **Work the loop cannot commit is reported, not just logged** (`internal/server/writeable_copies_uncommitted.go`). Two things leave work uncommitted: a commit that fails (a pre-commit hook refusing it is the usual cause) and a tick the sanity check skips (a stale `index.lock`, an unfinished rebase or merge, unresolved conflicts). Both used to end in a log line at most, while `writeable-copy ls` said ok. Work caught behind either for longer than `uncommittedWorkGrace` (5 minutes, tracked in memory) is recorded as `uncommitted_work` with git's own output. A skipped tick never replaces a record already there, since resolving a reported conflict is itself a rebase in progress. The record is deleted as soon as the working tree is committed, before reconciling, for the same reason as `bulk_change`
- **A fetch that keeps failing is reported after two hours** (`internal/server/writeable_copies_fetch_failures.go`). One failed fetch is a transient error, but each tick opens with a fetch, so while it fails nothing is pushed or pulled and a clean copy would still read `ok`. A run of failures longer than `fetchFailureGrace` (2 hours, tracked in memory on a clock that stops while a Mac sleeps) is recorded as `fetch_failing` with git's own output. The wait is that long so an ordinary offline spell raises nothing. The first fetch that succeeds ends the run and deletes the record
- **A rebase conflict whose record another failure replaces is attempted again**, once, when that failure clears, whatever the rebase limits below say. Without that it would never be reported again
- **`writeable-copy ls` reads the checkout** (`internal/server/writeable_copies_handler.go`). `paused` comes from the pause row; a copy with no row is `ok` only if its tree is clean, no rebase or merge is in progress, HEAD equals `origin/HEAD` as last fetched, and the watchdog below does not count it as stalled. Otherwise it is `uncommitted`, `unsynced`, or `unknown` when git cannot say. The first two are normal for a few seconds after an edit
- **A rebase and a failing commit are rate-limited; nothing else is.** A failed commit is retried at once when the pending files change, and otherwise after a wait that doubles from 1 to 15 minutes, because each attempt runs the repo's hooks. Every other step is cheap to repeat once a minute, but `pull --rebase --autostash` runs against a tree missions are writing to and a conflict leaves an abort that can itself fail, after which the rebase stays in progress and every later tick skips the repo in silence. So a rebase is attempted only when the remote tip has moved since the last attempt **and** `rebaseRetryInterval` (15 minutes) has passed; otherwise the tick returns `rebase-deferred`, which is not a full reconcile and so leaves the record standing. The resolution path is unaffected: once a person resolves the conflict the branches are no longer diverged, so the next tick takes the ordinary route and clears the record
- **A refused push is decided by ancestry, not by git's wording.** Any rejected push is re-checked against a fresh fetch: when `origin/<branch>` is an ancestor of local HEAD the push cannot discard anything, so it is retried once; when the remote already holds local HEAD the push had landed; when the remote has moved, the tick returns a transient error and the next one fast-forwards or rebases. None of those pause. Classifying from the message is what produced the KEV-230 incidents — the likely text was a remote ref-lock collision, which git reports as `! [remote rejected] … (failed to update ref)`, wording no reader would call retryable, while the reflog showed the remote was an ancestor every time
- **A refusal that does not stop is counted and surfaced.** A refusal that survives its own retry increments a per-repo, in-memory counter (`maxConsecutivePushRefusals`, 5), and anything the remote accepts resets it. At the threshold the loop pauses with `push_refused`, quoting git's output and naming the count — which against the sweep's one-minute cadence means a standing refusal (repository rule, branch protection, secret scanning) surfaces in about five minutes instead of being retried forever in silence. Counting is the discriminator because at the moment of failure a standing refusal and a transient collision are indistinguishable
- On rebase conflict, standing push refusal, auth failure, wrong branch, origin URL drift, missing path, git corruption, a held bulk change, work left uncommitted, a standing fetch failure, or a stalled sync loop: atomically inserts a pause row in `writeable_copy_pauses` and a notification in `notifications`, carrying git's own output so the record says what happened rather than guessing. `local_head_at_pause` is still written as provenance — where the repo stood when the episode opened — but nothing reads it to make a decision. `non_ff_reject` is no longer posted by any path; the constant survives so older rows still render
- Notifications are append-only (only mutation: mark-as-read). Pause rows are deleted when the copy reconciles fully; the linked notification stays in history, which is what makes the clearing auditable without a second notification announcing it
- Per-writeable-copy fsnotify watchers are managed by `writeableCopyWatchers` (`internal/server/writeable_copies_watcher.go`): one watcher on the working tree (excluding `.git/`) and one on `.git/refs/remotes/origin/<default-branch>`. The latter triggers an existing-machinery library push-event refresh when the writeable copy successfully pushes to origin

**12. Writeable-copy sweep loop** (`internal/server/writeable_copies.go`)
- Runs every minute, enqueueing a reconcile request for **every** configured writeable copy, whether or not anything happened to it. A tick on a clean in-sync repo is a status, a fetch and a merge-base resolving to a noop
- The backstop under the conditional triggers, all of which leave states nothing re-enters: the working-tree watcher skips `.git/`, so the commit that satisfies the resume condition produces no tick at all; the library fan-out fires only on a library HEAD change; the boot sweep fires once. So a repo left with local commits unpushed after a transient failure, or a pause whose cause has since cleared, could sit indefinitely while every surface check looked healthy — and clearing one by hand meant rewriting a tracked file with identical bytes to manufacture a watcher event. This pass is what makes every "come back next tick" in the package true
- Enqueues rather than ticking directly: the reconcile worker is the only thing keeping one copy's ticks one after another, and a second path into the tick would allow two reconciles in flight in one checkout

**13. Writeable-copy watchdog loop** (`internal/server/writeable_copies_watchdog.go`)
- Every minute, looks for a configured writeable copy whose last sync pass ended more than `syncStallGrace` (15 minutes) ago; a copy with no pass since the server started is timed from when the watchdog first saw it. A pass counts once it runs to its end, whatever its outcome
- Exists because every other failure is reported by the tick that meets it, so none of them can say that no tick is running. A crashed worker or sweep loop ends syncing for every copy at once, and a tick that panics or never ends does so for its own copy
- A stalled copy with uncommitted work is recorded as `sync_stalled`, with a notification naming the crashed loop or the pass that has not ended. A clean one is only listed as `unsynced`. The next pass that ends deletes the record
- Each check runs in its own goroutine, one at a time per copy, so a checkout whose `git status` hangs does not hide the others. It never ticks a copy itself, which would put two reconciles in flight
- It lives in the server, so it cannot report a server that is not running

**14. Cron health loop** (`internal/server/cron_health_loop.go`)
- Runs on a fixed 1-minute interval, after a startup delay that lets launchd replay any cron fires deferred across sleep
- Per cycle: reads enabled crons from cached config, reads the latest `source=cron` mission per cron ID, and asks `internal/cronhealth` which crons have produced nothing for longer than twice their own scheduled cadence
- Posts one `cron.quiet` notification naming every cron that has newly gone quiet — one note per cycle rather than one per cron, because the outage this loop exists for took six crons at once
- Remembers what it has reported in `cron_monitor_state`, so a cron broken for a month is mentioned once; the record is cleared when the cron produces a mission again, and a later relapse earns a fresh note
- Also judges each scheduled firing on its own: once a fire time is 30 minutes past with no scheduled launch at or after it on record, it posts one `cron.missed` notification naming the cron and the missed time (one note per cycle covering every cron that missed). This is what catches a monthly cron's single skipped firing, which the two-cycle quiet check would take two months to notice. Each fire time is judged once, tracked by a checkpoint in `cron_monitor_state` that survives restarts, so a firing skipped while the server was stopped is reported when it comes back. A cron already reported quiet is left to that note. After a long gap between cycles (the machine slept) judgments wait out the startup delay so launchd's replayed fires can land
- Keeps its own record of each cron's latest scheduled launch in `cron_monitor_state`, copied from the missions it sees each cycle, because the missions that prove a launch are pruned nightly
- Enriches each finding, best-effort, with launchd's account of the cron's last spawn (`launchctl print`). A failure to read it never suppresses or delays a finding, and it is skipped entirely under `AGENC_TEST_ENV=1` where plists are never created
- Detects absence rather than catching failure: a cron whose launchd spawn aborts before `agenc` executes writes no log, creates no mission and posts no notification, so nothing else in the system observes it
- The notification is the loop's only output — there is deliberately no command or endpoint that reports its current judgment, so a healthy fleet and a stopped loop look alike from outside. `agenc server status` shows whether the `cron-health` goroutine is running; see `docs/design/cron-quiet-monitoring.md` for why an inspection surface was removed and should not be reintroduced

**15. Test-env shutdown loop** (`internal/server/test_env_shutdown.go`) — `AGENC_TEST_ENV=1` only
- Ends the server's own run when it has nothing left to serve, so a throwaway `AGENC_DIRPATH` cannot leave a permanent daemon behind (KEV-79)
- Checks every 15 seconds. Exits when the agenc directory has been removed or replaced by a different directory at the same path, or when no request has been served or is in flight for 10 minutes. Request activity is recorded by a middleware wrapping every route; live wrappers heartbeat every 10 seconds, so a server with any running mission is never quiet
- The directory's identity is recorded when `Run` starts. A server whose directory was replaced leaves the socket and PID file at those paths alone on exit, since they belong to the new environment's server
- Never started for the production server, whose cron syncing, config watching, writeable-copy reconciliation and pane reconciliation produce no request traffic and would silently stop

The file watcher, custom-title loop, auto-summary loop, and search indexer form a multi-layer session processing pipeline. The file watcher (layer 1) tracks file sizes. Consumers (layer 2) independently query for sessions where `known_file_size > their_offset` and process new content at their own cadence. The sessions table (layer 3) coordinates via four columns: `known_file_size` (nullable, written by file watcher), `last_custom_title_scan_offset` (custom-title loop), `last_auto_summary_scan_offset` (auto-summary loop), and `last_indexed_offset` (search indexer). Each consumer's output column and its offset are advanced together in a single atomic UPDATE — on failure the offset stays put and the session is naturally re-picked on the next cycle.

The FTS5 virtual table `mission_search_index` stores indexed conversation text with `mission_id` and `session_id` as unindexed columns. It uses the `porter unicode61` tokenizer for stemming and Unicode normalization. Queries use BM25 ranking with results deduplicated by mission.

### Tmux pool

The `agenc-pool` tmux session is a background session that holds all wrapper windows. This enables the attach/detach model — wrappers run in the pool regardless of whether the user is viewing them.

- Pool management: mission-level pool logic in `internal/server/pool.go` (unlink-target resolution, attached-mission counting) over the terminal backend; the tmux operations themselves live in `internal/tmux/backend.go`
- Created on server startup via the backend's `EnsurePool()`
- Each mission gets a window named with the short mission ID
- `link-window` / `unlink-window` are used to show/hide missions in the user's tmux session
- Pool windows are auto-cleaned when wrappers exit or are stopped

Sharing the user's tmux server is load-bearing rather than incidental: `link-window` cannot link a window across servers, so giving AgenC its own socket would break missions-as-windows. The pool session therefore lives in whichever server the user's terminal created.

Under the Rex backend the pool is a Rex session, and `internal/rex/backend.go` finds it by session ID rather than by its `agenc-pool` label, so renaming it does not make AgenC create a second one. The ID is kept in `$AGENC_DIRPATH/server/rex-pool-session-id`, because the label no longer identifies a renamed pool after an AgenC server restart. Rex keeps a session's ID when it restores sessions after its own restart. When no session has the recorded ID, a session with the pool label is adopted (a pool made before the ID was recorded), and otherwise a new pool is created.

### AgenC never creates the tmux server

`tmux new-session` starts the tmux server when none is running, and the invoking client process *becomes* that server. On macOS the kernel then fixes the TCC "responsible process" for every pane inside that server — the user's own interactive shells included — to whatever created it, for the life of the server. If AgenC creates it, the user's own terminal work is attributed to the `agenc` binary, which is ad-hoc/linker-signed and so cannot hold a permission grant across a rebuild; the visible result is the user's own `ls ~/Downloads` failing with `Operation not permitted`. The right owner is the terminal emulator, which is Developer ID signed with a stable designated requirement.

What makes this worth a dedicated architectural rule is that violating it is **silent**. Nothing errors at the moment the wrong owner is taken, the server persists across weeks of uptime, and the damage surfaces later in unrelated work under another process's name. The instance that produced this rule took six weeks to notice and presented as two unrelated mysteries.

So AgenC refuses instead, and says why:

- `internal/tmux/server_ownership.go` is the only place in the codebase that builds a server-creating tmux command, and carries the full rationale. It passes tmux's top-level `-N` flag (never start the server), which is why the required tmux version is 3.2 rather than 3.0 — the flag makes the refusal atomic instead of leaving a window between checking and creating. `tmux.RequireRunningServer` checks that version itself rather than trusting the CLI's check, because on an older tmux every `-N` command fails as an unknown option and the refusal would otherwise report "no tmux server is running" in front of a perfectly healthy server.
- Three tmux subcommands start a server, measured across every subcommand AgenC invokes: `new-session`, `start-server` and `attach-session`. The third is the one worth knowing about, because the obvious measurement misses it — under tmux's default `exit-empty on` the server `attach-session` starts exits again immediately, so it only shows up under `exit-empty off`. All three are confined to `server_ownership.go`.
- `TestOnlyServerOwnershipBuildsServerCreatingCommands` parses every Go file in the repository and fails if a string literal outside that one file names any of the three. It parses rather than greps so it catches the command embedded in a shell string (`"tmux new-session -d"`, the form keybinding and palette commands are built in) as well as passed as its own argument, without flagging comments that merely name it. It does not catch a command assembled by concatenation, which is a deliberate-evasion case rather than the mistake being defended against. The rule is enforced rather than documented, for the same reason `TestProtectedEnvVarsCoversEveryAgencEnvVar` exists: a convention nobody can see being broken is not a convention.
- Mission creation checks for a running server before writing anything (`internal/server/tmux_server_precondition.go`), so a refusal leaves no half-created mission. When the request came from a cron, it also writes a `tmux.no-server` notification — a cron's stderr goes to a launchd log file, so a notification is the only surface the user actually sees.
- Stash restore checks the same precondition before it resolves a stash (`internal/server/handle_stash.go`). It has to: the restore deletes the stash file once it finishes, so without the check a restore into a serverless world reported "Restored 0 mission(s)", exited 0, and deleted the stash, with the explanation going only to the daemon log. That path is also step 4 of the hand-the-server-back recipe below, where running it a moment early is the likeliest mistake.
- The server-startup call to the backend's `EnsurePool()` stays a logged warning. The daemon still comes up and serves everything that does not need a pane; the pool session gets created later by the backend's `CreatePoolWindow` once a terminal-owned server exists.

Guaranteeing a terminal-owned server exists after a reboot is the user's environment to arrange (a terminal startup command, a login item), not AgenC's to do. AgenC's responsibility ends at refusing loudly.

### Wrapper

The wrapper is a per-mission foreground process that supervises a Claude child process. One wrapper runs per active mission. It communicates with the server via an HTTP client over the unix socket for all database operations (heartbeats, prompt tracking, pane registration, window title updates).

- Entry point: `internal/wrapper/wrapper.go` (`Wrapper.Run` for interactive, `Wrapper.RunHeadless` for headless)
- Tmux integration: `internal/wrapper/tmux.go`

The wrapper:

1. Writes the wrapper PID to `$AGENC_DIRPATH/missions/<uuid>/pid`
2. Records the tmux pane ID via the server (cleared on exit) for pane→mission resolution
3. Resolves the mission's Claude CLI args: the `claudeArgs` config chain, then the mission's `claude_passthrough_args` (whatever followed `--` on `agenc mission new`) appended last (see "Claude arg resolution at spawn time" below). Also reads the mission's `claude_env` (from `agenc mission new --env`), which goes into the spawned process's environment rather than onto its command line
4. Writes the mission's operational-settings file (`agenc-settings.json`) and its `agenc-hooks/` guard script into the mission dir (via `claudeconfig.WriteMissionOpSettings`). This runs at the top of every Claude spawn — initial start, in-place tmux respawn-pane reload — so each spawn regenerates the operational overlay with the latest config. Under State Y (native passthrough) there is **no** per-mission `claude-config/` snapshot: Claude reads the user's real `~/.claude` directly, and AgenC's operational layer is delivered per-invocation via `claude --settings <op-settings file>` (which unions with `~/.claude/settings.json`).
5. Spawns Claude as a child process (with 1Password wrapping if `secrets.env` exists), passing `--settings <op-settings file>`, then the merged Claude args, then the call-site args (the conversation shape and the initial prompt if any)
6. Sets `AGENC_MISSION_UUID` for the child process. Does **not** set `CLAUDE_CONFIG_DIR` (State Y — Claude reads the real `~/.claude`). Injects `CLAUDE_CODE_OAUTH_TOKEN` **only** when a token file is present (the machine-token fallback toggle); absent, Claude uses its native `~/.claude` login.
7. Starts background goroutines:
   - **Heartbeat writer** — updates `last_heartbeat` via the server on a fixed interval; also piggybacks `last_user_prompt_at` for crash recovery. Each tick first checks that the mission directory still exists; when it does not, the main loop SIGTERMs Claude (SIGKILL after 10 seconds) and the wrapper exits
   - **Remote refs watcher** (if mission has a git repo) — watches `.git/refs/remotes/origin/<branch>` for pushes; when detected, force-updates the repo library clone so other missions get fresh copies (debounced)
   - **HTTP server** (interactive mode only) — serves an HTTP API on `wrapper.sock` (unix socket) with endpoints for status queries, restart commands, and claude_update events
8. Main event loop implements a three-state machine (see below)

**Interactive mode** (`Run`): pipes stdin/stdout/stderr directly to the terminal. On signal, forwards it to Claude and waits for exit. Exposes an HTTP API on a unix socket for restart commands and state queries.

**Headless mode** (`RunHeadless`): runs `claude --print -p <prompt>`, captures output to `claude-output.log` with log rotation. Supports timeout and graceful shutdown (SIGTERM then SIGKILL after a grace period). No socket listener — headless missions are one-shot and don't need restart support.

**Three-state restart machine** (interactive mode only):

```
  ┌─────────┐  restart cmd   ┌────────────────┐  claude idle   ┌────────────┐
  │ Running │ ─────────────→ │ RestartPending  │ ────────────→ │ Restarting │
  └─────────┘                └────────────────┘               └────────────┘
       ↑                                                            │
       └────────────────────────────────────────────────────────────┘
                              claude respawned

  Hard restart skips RestartPending — goes directly Running → Restarting.
```

- **Running** + Claude exits → natural exit, wrapper exits
- **Restarting** + Claude exits → wrapper-initiated restart, respawn Claude
- **RestartPending** + Claude becomes idle → transition to Restarting, SIGINT Claude
- Restarts are idempotent: duplicate requests return ok. A hard restart overrides a pending graceful.

**Wrapper HTTP API**: standard HTTP-over-unix-socket (using Go's `net/http`). Socket path: `missions/<uuid>/wrapper.sock`. Endpoints:
- `GET /status` — returns JSON with `claude_state` (`"idle"`, `"busy"`, `"needs_attention"`, or `"quota_blocked"`) and `has_conversation` (bool). Read directly under `stateMu` — does not go through the command channel.
- `POST /restart` — accepts `{"mode": "graceful"|"hard", "reason": "..."}`. Graceful waits for idle then SIGINTs Claude and resumes with `claude -c`; hard SIGKILLs immediately and starts a fresh session. Processed through the main event loop command channel.
- `POST /claude_update` — accepts `{"event": "...", "notification_type": "...", "agent_id": "...", "hook_error": "...", "payload_parsed": bool}`. Sent by Claude hooks to report state changes (event types: `Stop`, `StopFailure`, `UserPromptSubmit`, `Notification`, `PostToolUse`, `PostToolUseFailure`). The last three fields are only populated for the events whose stdin payload the CLI reads; `payload_parsed` distinguishes an absent field from a payload that could not be read at all. The wrapper uses these to track idle state, conversation existence, needs-attention status, trigger deferred restarts, and set tmux pane colors for visual feedback. Processed through the main event loop command channel.

**Conditional auth at spawn time**: missions default to native Claude authentication (set up via `claude auth login`). If an explicit token is stored at `$AGENC_DIRPATH/cache/oauth-token` (written via `agenc token set`), the wrapper reads it and passes it to Claude via `CLAUDE_CODE_OAUTH_TOKEN`. When no token file exists, `CLAUDE_CODE_OAUTH_TOKEN` is omitted and Claude uses its own native credentials. This "conditional passthrough" model avoids forcing token setup while still supporting the State-X fallback for headless/high-concurrency workflows. All missions share the same token file; when the token is updated (`agenc token set <new-token>`), new missions pick it up immediately and running missions pick it up on their next restart.

**Claude arg resolution at spawn time**: the wrapper assembles the Claude CLI args once at construction, from two sources, in order:

1. The `claudeArgs` config chain — global `claudeArgs`, then the repo's appended.
2. The mission's own `claude_passthrough_args` — the verbatim argv given after `--` at `agenc mission new` time.

That order is the whole precedence rule. AgenC dedupes nothing: the args are opaque argv, and AgenC does not know which of them are flags, which take values, or whether a flag may legitimately repeat (`--add-dir` may), so it cannot drop one without guessing. A later occurrence of a scalar flag wins because Claude resolves a repeated scalar flag last-wins (measured for `--model` on 2026-11-19: `--model <bogus> --model haiku` runs, the reverse fails). So a repo's flag outranks the same global one, and a mission's outranks both. `mission.MergeClaudeArgs` owns this and is unit-tested.

AgenC has no notion of a model or an effort level (KEV-97). A default model is an ordinary `claudeArgs` entry (`claudeArgs: [--model, opus]`), and a per-mission one is `agenc mission new -- --model opus`. A mission that overrides a configured default therefore reaches Claude with both flags, the mission's last. The retired `defaultModel` key is refused at config load with the exact replacement, rather than ignored, because ignoring it would silently drop every mission back to Claude's own default.

The resulting argv is `--settings <op-settings file>`, then the merged args, then the call-site args (`-c`, `-r <session>`, `--print`, the initial prompt). If nothing specifies a model, Claude uses its own default.

**The positional prompt is separated by `--`, and must stay that way.** A mission's initial prompt is a bare positional argument at the very end of that argv, so whatever precedes it decides whether Claude reads it as a prompt at all. Several Claude flags take a variable number of values (`--add-dir <directories...>`) or an optional one (`--debug [filter]`), and such a flag swallows the following bare token — measured on claude 2.1.274, `claude -p --add-dir /tmp 'Reply with exactly: PROMPTOK'` fails with *"Input must be provided either through stdin or as a prompt argument"* while the same command with `--` before the prompt answers it. Since the passthrough channel can put any flag immediately before the prompt, the prompt would otherwise be lost silently: it would become an extra allowed directory, the mission would start with no prompt, and nothing would error. Every cron mission passes a prompt, so this is on the path of all scheduled work. `buildNewConversationArgs` and `buildResumeArgs` therefore emit `--` immediately before it, and both shapes are measured working (`--add-dir /tmp -- <prompt>`, `-r <session> -- <prompt>`, `--add-dir /tmp -r <session> -- <prompt>`). The separator must stay adjacent to the prompt rather than moving to the head of the arg list, where it would turn `-c`/`-r <session>` into positionals instead.

The same separator fixes a second failure in that position: a prompt beginning with a dash stops Claude starting at all. Measured, `claude -p '-Reply with exactly: DASHOK'` exits `error: unknown option`, and the same command with `--` before the prompt answers DASHOK.

One case the separator cannot rescue, recorded because it is silent: a caller who types a bare `--` *inside* the passthrough neutralises it. Claude takes the first positional it is given — measured, `claude -p -- 'FIRSTPOS' -- 'SECONDPOS'` answers FIRSTPOS — so `mission new <repo> --prompt "X" -- --add-dir /tmp -- --notaflag` makes `--notaflag` the prompt and drops X without a word. This is not a regression (the same loss happened before the separator existed), it takes a deliberately-typed bare `--` in the passthrough to reach, and passing argv verbatim is the channel's whole point, so it is documented rather than guarded against.

`buildHeadlessClaudeCmd` in `internal/wrapper/wrapper.go` puts its prompt in this same position — `-p`/`--print` is a boolean flag, so the prompt following it is a positional, not its value — and does **not** carry the separator. It is safe only because it is unreachable (`make check`'s deadcode analysis lists it and its only caller `RunHeadless`) and because the dash-prefixed `--print`/`-p` happen to intervene. Reviving that path means applying the separator there too.

**The passthrough channel**: everything a caller writes after a `--` separator on `agenc mission new` reaches that mission's Claude process verbatim. This is what makes any Claude Code flag usable per-mission — including ones that did not exist when this was written — without an AgenC change per flag, which is the acceptance criterion it was built against. `internal/mission/claude_passthrough_args.go` owns it.

It is a trusted-caller channel with no allowlist. `--settings` and `--dangerously-skip-permissions` do widen what a mission may do, but the caller of `agenc mission new` is the local user, who can already run `claude --dangerously-skip-permissions` directly — so screening the list would withhold no capability while defeating the no-change-per-flag property. Revisit only if AgenC ever gains a multi-user or remote-caller surface.

Two Claude flags do switch off part of AgenC when passed this way, and `mission new` warns (never refuses) on seeing them, because the alternative is a mission that runs on looking healthy while reporting nothing:

- `--settings` — **measured 2026-10-18: Claude takes only the last `--settings` and does not merge.** AgenC always passes its own operational overlay first (hooks, the prime hook, the repo-library guard, the agent-dir allow, the server socket allowlist), so a passthrough `--settings` replaces all of it. Handing a mission session-scoped settings therefore needs AgenC to merge the caller's JSON into the op-settings file it writes; that is not built. The one case this was wanted for — a session-scoped environment variable marking the session — has its own channel instead: see "The per-mission environment channel" below.
- `--bare` — skips hooks entirely, with the same consequence.

`-c`/`-r` are a lesser concern by position — the wrapper's own conversation-shape args are appended after the passthrough — but how Claude reconciles a conflicting pair is not measured here, so a caller passing one is on their own.

**Per-mission storage**: a mission's Claude args persist as a JSON array in `missions.claude_passthrough_args` (e.g. `["--model","opus","--add-dir","/one","--add-dir","/two"]`). An array because order is meaningful and the same flag may repeat. Until KEV-97 a second column, `claude_args`, held `--model`/`--effort` as a JSON object; the `migrateFoldClaudeArgsIntoPassthroughArgs` migration prepends each row's object to its array (model, then effort — the order the old spawn path emitted them) and drops the column, in one transaction.

Persisting on the mission row — rather than passing the args along the tmux resume command string — is what makes them survive stash-restore, reload, server restart and the wrapper's own respawns, all of which rebuild that command from scratch. It is also what makes them safe: `mission resume --run-wrapper` reads them back off the record as a slice and `BuildClaudeCmd` hands that slice to `exec.Command`, which never invokes a shell. A passthrough value containing spaces, quotes and newlines — which a system prompt does — therefore arrives byte-for-byte, with no escaping to get wrong. Note the contrast with `--prompt`, which *does* travel inside the resume command string in `buildWrapperResumeCmd` and *does* need single-quote escaping; the passthrough args deliberately do not go that way.

**Clone inheritance**: `agenc mission new --clone <mission>` carries the source mission's `claude_passthrough_args` over when nothing follows `--` on the clone command, so a mission deliberately put on a stronger model or given a system prompt does not silently lose either when cloned. Anything after `--` replaces the inherited list wholesale — two argv lists cannot be merged without knowing which flags are scalar — so `--clone X -- --model sonnet` drops the source's system prompt and everything else. The CLI prints which happened (`Inherited Claude args:` or `Replaced the source mission's Claude args:`, naming the dropped list), so neither is silent. The mission's environment is the exception and does **not** carry over — see below for why.

**The per-mission environment channel**: `agenc mission new --env NAME=VALUE` (repeatable) attaches environment variables to one mission, and they are injected into that mission's Claude process environment at every spawn. `internal/mission/claude_env.go` owns the parsing, validation and rendering; `BuildClaudeCmd` does the injection.

It exists because of the `--settings` measurement above. The only Claude-Code-native way to set a session-scoped environment variable is `--settings '{"env":{...}}'`, and a passthrough `--settings` replaces AgenC's operational overlay rather than merging with it — so marking a session that way takes out the state-tracking hooks, the prime hook, the repo-library guard, the agent-dir allow and the server-socket allowlist, while the mission goes on looking healthy. This channel routes around `--settings` entirely by putting the payload in the process environment, which is where `AGENC_MISSION_UUID` already goes, so AgenC's own command line is untouched by using it. A unit test pins exactly that: the Claude argv a mission produces with an environment set is byte-identical to the argv it produces without one.

Four properties, each load-bearing:

- **AgenC's own variables win, and the set is written down once.** `config.ProtectedEnvVars` in `internal/config/protected_env_vars.go` is the canonical list of variables AgenC sets into a mission's Claude process. Two things read it, and the pair is the protection:

  1. **The spawn path drops those names from the mission's own variables, then re-applies AgenC's values on top.** `BuildClaudeCmd` layers `os.Environ()`, then the mission's variables with protected names removed, then AgenC's own. A process resolves a repeated name to the last entry, so AgenC's value wins. The re-application is necessary because several of these reach Claude by routes that land *inside* `os.Environ()` — `AGENC_MISSION_SOURCE` and `AGENC_MISSION_SOURCE_METADATA` via an `os.Setenv` in `mission resume --run-wrapper`, `AGENC_DIRPATH` and `AGENC_TEST_ENV` via `tmuxEnvPrefix` — which would otherwise sit *below* the mission's variables. The drop is necessary on top of the ordering because of `CLAUDE_CODE_OAUTH_TOKEN`: under State Y there is no token file, so AgenC's intent is that the variable be **unset** and no value can be appended to express that. Without the drop, a mission on a default install could supply its own token and have Claude authenticate with it.
  2. **`--env` validation refuses a protected name**, so a caller is told at creation rather than discovering their value did not take effect. This is the courtesy; the drop and the ordering are the guarantee, and they hold for a value that reached the mission record by any other route.

  Mission-set variables do outrank `os.Environ()` for every *unprotected* name, deliberately: a mission that explicitly sets a variable means it.

  **Membership is by set-site *or* read-site**, not by "AgenC appends it" — measured, not assumed. The three `AGENC_CALLING_*` names are never appended to a mission's Claude environment at all (the tmux palette sets them into a palette command's shell), yet they carry the worst consequence here, because the CLI *reads* them to decide which mission or session a command acts on: `mission rename` with no argument renames whatever `AGENC_CALLING_MISSION_UUID` names, and `detach`/`stop` resolve their target through `AGENC_CALLING_SESSION_NAME`. A mission able to set those could reach sideways into a **peer** mission's lifecycle, stop included — worse than the gate bypass, because it crosses between peers rather than flowing down to a child. A registry built only from append-sites would have omitted exactly those three. `REX_BLOCK` is protected for the same reason: outside tmux the CLI sends it as the calling pane, and attach and detach act on the session the server resolves from it. It is re-applied from the wrapper's own environment, which Rex set, so the mission's Claude keeps the true block ID.

  **Which mechanism protects which name differs**, because AgenC does not set all of these on every install. Measured on the production install: a mission's Claude carries only `AGENC_MISSION_SOURCE` and `AGENC_MISSION_UUID`.

  - *Override case* — AgenC has a value, so the re-application wins it back: `AGENC_MISSION_UUID`, `AGENC_MISSION_SOURCE`, `AGENC_MISSION_SOURCE_METADATA`.
  - *Introduce case* — AgenC has **no** value on a default install, so only the **drop** protects: `AGENC_DIRPATH` and `AGENC_TEST_ENV` (exported by `tmuxEnvPrefix`, which returns `""` unless the install is namespaced), the three `AGENC_CALLING_*` names, `CLAUDE_CODE_OAUTH_TOKEN` (appended only when a token file exists, which under State Y it does not), and `CLAUDE_CONFIG_DIR` (forwarded only when already set). There is nothing to append and "absent" *is* the correct state, so ordering alone could not protect these.

  `CLAUDE_CONFIG_DIR` is the most consequential name in the set and was nearly excluded. It selects the directory Claude Code reads `settings.json` from, which is where every user-level hook on the machine is registered — the night-time gate, the direct-beads-write guard, the destructive-Workspace guard. Measured 2026-10-19: running `claude` with it pointed at a directory containing a `settings.json` of one's own ran *that* file's `SessionStart` hook and reported `Not logged in`, so credentials resolve from there too. A mission able to set it would not masquerade past the machine's guards — it would remove them from itself, while AgenC's own overlay survived (because `--settings` carries an absolute path) and the mission went on looking healthy to AgenC. That is a strictly worse version of the `AGENC_MISSION_SOURCE` bypass, and it is why the set's membership test is "what does this name let a mission reach" rather than "is this AgenC's prefix".

  **Deliberately excluded**, decided rather than omitted: `PATH`, `HOME`, `TMUX`, `TMUX_PANE`, `EDITOR`. These only let a mission misdirect a program it runs itself, and a mission's Claude can already run arbitrary commands, so that is not a capability `--env` adds. `TMUX` and `TMUX_PANE` were checked rather than assumed: `TMUX` is read only as a presence test and the session acted on comes from asking the tmux server, not the variable, while `TMUX_PANE` is read by the wrapper, which is the mission's parent and does not inherit its `--env`. Neither can retarget. `PATH`, `HOME` and `EDITOR` are excluded by reasoning rather than measurement, and that asymmetry is deliberate: `CLAUDE_CONFIG_DIR` sat on this list for the same reason and was wrong, so treat the remainder as a hypothesis not yet falsified rather than as a finding.

  It never invents a value: a protected name absent from AgenC's own environment stays absent in the mission's. Appending `AGENC_DIRPATH=<resolved>` to "protect" it would newly define that variable in every production mission, where today it is unset and path construction falls back to `~/.agenc` — a behaviour change arriving as a side effect of a reorder, so it is left as its own decision. `TestBuildClaudeCmdProtectsIntroduceCaseWithoutInventingValues` pins both halves.

  **Why a list is safe here**, when the issue rejected maintaining an exclusion list: `TestProtectedEnvVarsCoversEveryAgencEnvVar` scans the **whole repository** — every non-test Go string literal, including names embedded in a larger string such as a hook command, and every `.sh` file — for `AGENC_`-prefixed names — which catches read-sites as well as set-sites, since reading one requires naming it — and fails naming any that is missing from the list. A package-scoped scan was tried first and was not enough: it reported clean while `AGENC_CALLING_PANE_ID` sat as a bare literal in `cmd/tmux_palette.go` and was overridable. Adding a protected variable is a one-line change in `protected_env_vars.go`, and the ordering test, the validation test and the inspect test all iterate the list, so a new variable is covered without any test being touched.

  **`mission inspect` reports the *effective* environment**, excluding protected names and listing them on a separate `Ignored env:` line, because the stored values do not take effect. Both are normally empty of protected names, since validation refuses them — a row carrying one came from an older client or a hand edit, which is exactly when a reader needs to be told the value is inert rather than shown it as though it applied.

  **One route where the last word is not AgenC's**: when a mission has a 1Password secrets file, Claude runs under `op run`, which applies that file over the environment it inherited. A name in both that file and a mission's own variables resolves to the file's value — the secrets file winning rather than a caller, and a protected name cannot reach either side of it, but the last-wins resolution on that path belongs to `op`.
- **It is stored, not passed.** Variables persist as a JSON object in `missions.claude_env` and are read back by `mission resume --run-wrapper`, so they survive reload, stash-restore, server restart and the wrapper's own respawns, all of which rebuild the resume command from scratch. An object rather than an array because a process environment holds one value per name — the opposite of `claude_passthrough_args`, where order matters and a flag may legitimately repeat. A repeated `--env` for the same name is last-wins, resolved by AgenC so it is testable rather than inherited from Go's exec.
- **A clone does not inherit it.** This is the one asymmetry with the two arg channels, and it is deliberate. The arg channels describe *how* a mission runs, so "another one of these" means another one run the same way. An environment variable is a marker of what a mission is *for*, and the first thing it marks is a session a hook will treat differently — exempting it from a gate, say. A marker that rode silently into every clone is the same fail-open leak that got ambient `AGENC_*` forwarding rejected when this channel was designed: the exemption spreads to missions nobody declared. A clone that needs the marker is given it explicitly.
- **Names are validated; values are not.** A name must be one a POSIX shell can expand (`^[A-Za-z_][A-Za-z0-9_]*$`), because the only consumer is a hook reading `$NAME` and a name the shell cannot expand would be delivered and then be unreadable — accepted at creation, silently useless at use. Values are arbitrary except for a NUL byte, which the exec syscall rejects for the whole environment rather than truncating the one value; that check exists because the alternative is a mission that is created successfully and then cannot spawn Claude at all. Both checks live in `mission.ValidateMissionEnv` and run server-side, since the HTTP API is reachable by clients that never went through the CLI's parsing. A value reaches Claude byte-for-byte for the same reason the passthrough args do: it travels on the mission record and into `exec.Command` as a string, never through a shell.

Ambient forwarding of `AGENC_*` variables from the calling shell was considered and rejected: the CLI talks to the server daemon over HTTP and the daemon spawns the mission, so the caller's environment is already gone — ambient capture would need the same plumbing with an implicit source, while being a fail-open leak (one stray export marks every mission created from that shell), colliding with the namespace AgenC already owns, and making a mission's behaviour depend on an unreproducible shell. Deep-merging a caller-supplied `--settings` is the more general fix and remains unbuilt; it would make AgenC own a merge policy covering object merges, array concatenation versus replacement and hook-list ordering.


Directory Structure
-------------------

### Source tree

```
.
├── main.go                       # CLI entry point
├── Makefile                      # Build, check, and setup targets with version injection via ldflags
├── .githooks/                    # Git hooks (pre-commit runs make check once core.hooksPath points here)
├── go.mod / go.sum
├── README.md
├── CLAUDE.md                     # Agent instructions for working on this codebase
├── cmd/                          # CLI commands (Cobra); see docs/cli/ for full reference
│   ├── session.go                # `session` command group
│   ├── session_print.go          # `session print` — print raw JSONL transcript for a session
│   ├── mission_print.go          # `mission print` — print JSONL for a mission's current session
│   ├── rex.go                    # `rex` command group (Rex integration)
│   ├── rex_palette_items.go      # hidden `rex palette-items` — the palette as JSON for Rex's native picker
│   ├── rex_palette.go            # hidden `rex palette` — the fzf fallback palette in a Rex floating layer, for when Rex cannot show its native picker
│   ├── rex_dispatch.go           # hidden `rex dispatch` — run one palette command under Rex (the run-shell counterpart)
│   ├── rex_new_mission.go        # hidden `rex new-mission-items` and `rex create-mission` — the native New Mission picker's items, and creating the chosen mission
│   ├── rex_attach_mission.go     # hidden `rex attach-mission-items` and `rex attach-mission` — the native Attach Mission picker's items and search, and attaching the chosen mission
│   ├── rex_inject.go             # `rex inject` — install agenc.lua and the require block into Rex's init.lua
│   ├── rex_uninject.go           # `rex uninject` — remove exactly what `rex inject` added
│   ├── gendocs/                  # Build-time CLI doc generator
│   └── genprime/                 # Build-time CLI quick reference generator (agenc prime)
├── internal/
│   ├── config/                   # Path management, YAML config
│   ├── database/                 # SQLite CRUD
│   ├── mission/                  # Mission lifecycle, Claude spawning
│   ├── claudeconfig/             # Claude configuration building
│   ├── server/                   # HTTP API server (unix socket)
│   ├── tmux/                     # Tmux keybindings generation
│   ├── terminal/                 # Terminal backend interface and in-memory fake
│   ├── rex/                      # Rex terminal backend: backend.go (CLI-driven lifecycle and queries), keys.go (send-keys names), keybindings.go (agenc.lua generator), dispatch.go (palette command plans and the Rex calls they make), install.go (installing and removing agenc.lua and the init.lua block), run.go (the one runner every rex CLI call goes through, with a 30-second deadline; the backend's calls drop `REX_BLOCK` and `REX_SESSION`, which the server inherits from the tab it was started in and which would limit lookups to that tab's session), testdata/ (captured server output fixtures, agenc.lua golden)
│   ├── wrapper/                  # Claude child process management
│   ├── history/                  # Prompt extraction from history.jsonl
│   ├── session/                  # Session name resolution and transcript access
│   ├── version/                  # Build-time version string
│   └── tableprinter/             # ANSI-aware table formatting
├── docs/                         # Documentation
│   └── cli/                      # Generated CLI reference
├── specs/                        # Design specs (historical reference)
└── scripts/                      # Utility scripts
```

### Runtime tree (`$AGENC_DIRPATH`, defaults to `~/.agenc/`)

```
$AGENC_DIRPATH/
├── database.sqlite                        # SQLite: missions and sessions tables
├── statusline-wrapper.sh                  # Shared statusline wrapper script
├── statusline-original-cmd                # User's original statusLine.command (saved on first build)
│
├── cache/                                 # Cached runtime data (not committed to Git)
│   └── oauth-token                        # Claude Code OAuth token (mode 600)
│
├── config/                                # User configuration (optionally a git repo)
│   └── config.yml                         # Synced repos, Claude config source, cron jobs
│
├── repos/                                 # Shared repo library (server syncs these)
│   └── github.com/owner/repo/            # One clone per repo
│
├── missions/                              # Per-mission sandboxes
│   └── <uuid>/
│       ├── .adjutant                      # Marker file (empty); present only for adjutant missions
│       ├── agent/                         # Git repo working directory
│       ├── agenc-hooks/                   # AgenC-managed hook scripts (e.g. PreToolUse repo-library guard)
│       ├── op-settings.json               # Operational settings file (passed via --settings to Claude)
│       ├── pid                            # Wrapper process ID
│       ├── wrapper.sock                   # Unix socket for wrapper commands (restart, claude_update)
│       ├── wrapper.log                    # Wrapper lifecycle log
│       ├── statusline-message             # Per-mission statusline message (e.g. token expiry warning)
│       └── claude-output.log              # Headless mode output (with rotation)
│
├── server/
│   ├── server.pid                         # Server process ID
│   ├── server.log                         # Server log
│   ├── requests.log                       # Structured HTTP request log (JSON lines)
│   ├── rex-pool-session-id                # ID of the Rex backend's pool session (Rex backend only)
│   └── server.sock                        # Unix socket for HTTP API (mode 0600)
│
├── stash/                                     # Workspace snapshots (agenc stash push/pop)
│   └── <timestamp>.json                       # Each file captures running missions and their tmux links
```


Configuration Reference
-----------------------

For the full `config.yml` reference (keys, defaults, annotated examples) and environment variables, see the [configuration reference](configuration.md). The config file is parsed by `internal/config/agenc_config.go`.


Core Packages
-------------

### `internal/config/`

Path management and YAML configuration. All path construction flows from `GetAgencDirpath()`, which reads `$AGENC_DIRPATH` and falls back to `~/.agenc`.

- `config.go` — path helper functions (`GetMissionDirpath`, `GetRepoDirpath`, `GetDatabaseFilepath`, `GetCacheDirpath`, `GetOAuthTokenFilepath`, etc.), directory structure initialization (`EnsureDirStructure`), constant definitions for filenames and directory names, adjutant mission detection (`IsMissionAdjutant` checks for `.adjutant` marker file), OAuth token file read/write (`ReadOAuthToken`, `WriteOAuthToken`)
- `agenc_config.go` — `AgencConfig` struct (YAML round-trip with comment preservation, `claudeArgs` for the Claude flags every mission starts with, a default model included), `RepoConfig` struct (per-repo settings: `alwaysSynced`, `emoji`, `trustedMcpServers`, `claudeArgs`), the refusal of the retired `defaultModel` key, `TrustedMcpServers` struct (custom YAML marshal/unmarshal supporting `all` string or a list of named servers), `CronConfig` struct (with per-cron `notificationsEnabled` opt-out for the cron.triggered notification, default-on), `PaletteCommandConfig` struct (user-defined and builtin palette entries with optional tmux keybindings), `PaletteTmuxKeybinding` (configurable key for the command palette, defaults to `-n C-y`), `TerminalBackend` (`tmux` or `rex`, default tmux, unknown values rejected at load), `ClaudeBinary` (absolute path of the claude binary, not validated at load; `internal/claudebin` judges it at each use, and `ValidateClaudeBinary` rejects a relative value at `config set`), `ShellPathMode` (`interactive`, `login` or `off`; read at server start through `ReadShellPathMode`, and `EffectiveShellPathMode` maps unset to `interactive`, or `off` in the test environment), `BuiltinPaletteCommands` defaults map, `GetResolvedPaletteCommands` merge logic, validation functions for repo format, cron names, palette command names, and schedules. Cron schedule validation via `launchd.ParseCronExpression` (rejects expressions launchd cannot represent).
- `protected_env_vars.go` — `ProtectedEnvVars`, the canonical list of environment variables AgenC sets into a mission's Claude process, and `IsProtectedEnvVar`. Read by the spawn path (which drops these names from a mission's own variables and re-applies AgenC's on top) and by `--env` validation (which refuses them). `TestProtectedEnvVarsCoversEveryAgencEnvVar` scans the repository's non-test Go string literals and `.sh` files for `AGENC_`-prefixed names, including names embedded in larger strings, so the list cannot fall behind the code; the shapes it does not see are listed in `ProtectedEnvVars`' doc comment. Add a variable here when AgenC starts setting or reading it.
- `first_run.go` — `IsFirstRun()` detection

### `internal/repo/`

Repo library operations and resolution logic. Used by the server for repo API endpoints and by CLI commands that resolve repo input (e.g., `mission new`, `cron new`).

- `repo.go` — `FindReposOnDisk` (filesystem walk of `repos/<host>/<owner>/<repo>/`), `listSubdirs` helper
- `resolution.go` — `ResolveAsRepoReference` (resolves URLs, shorthand, and local paths to canonical repo names with cloning), `LooksLikeRepoReference` (input classification), `GetProtocolPreference` (non-interactive SSH/HTTPS detection via gh config and existing repos), `GetOriginRemoteURL`
- `gh_config.go` — GitHub CLI config reading (`~/.config/gh/hosts.yml`): `GetGhConfig`, `GetGhConfigProtocol`, `GetGhLoggedInUser`, `GetDefaultGitHubUser`

### `internal/mission/`

Mission lifecycle: directory creation, repo copying, and Claude process spawning.

- `mission.go` — `CreateMissionDir` (sets up mission directory, copies git repo), `BuildClaudeCmd`/`SpawnClaudeWithPrompt`/`SpawnClaudeResumeWithSession` (construct and start Claude `exec.Cmd` with 1Password integration and environment variables)
- `claude_args.go` — `MergeClaudeArgs`, which assembles a mission's argv from the `claudeArgs` config chain and its own passthrough args
- `claude_passthrough_args.go` — the verbatim-argv passthrough channel: the warnings for flags that disable part of AgenC, and the display rendering for `mission inspect`
- `claude_env.go` — the per-mission environment channel: `ParseMissionEnvAssignments` (NAME=VALUE parsing), `ValidateMissionEnv` (the server-side guard, including the refusal of names in `config.ProtectedEnvVars`), `MissionEnvToAssignments` (the sorted entries) and `FormatMissionEnv` (the `mission inspect` line)
- `repo.go` — git repository operations: `CopyRepo`/`CopyAgentDir` (APFS copy-on-write clones via `/bin/cp -c -p` on macOS, degrading per-file to plain copies on non-cloneable filesystems, with `rsync -a` running only when cp errors), `ForceUpdateRepo` (fetch + reset to remote default branch), `ParseRepoReference`/`ParseGitHubRemoteURL` (handle shorthand, canonical, SSH, and HTTPS URL formats), `EnsureRepoClone` and the server's first clone both go through `CloneIntoPlace` (clones into a temporary sibling directory `.<leaf>.clone-<random>`, renamed into place only on success, so the library path never holds a partial clone; the repo-library walkers skip dot-named entries; cancellable by context, and without a terminal on stdin git runs in its own process group so a cancel kills its helpers too), `DetectPreferredProtocol` (infers SSH vs HTTPS from existing repos)

### `internal/claudeconfig/`

Claude configuration building.

- `build.go` — `WriteAgencHookScripts` (writes the embedded repo-library guard hook script to disk), `GetLastSessionID` (scans the mission's project directory for the most-recently-modified JSONL session file), `GetMissionProjectDirpath`, `ComputeProjectDirpath`, `ProjectDirectoryExists`.
- `session_registry.go` — `ListMissionSessions` reads Claude Code's live-session registry (`~/.claude/sessions/<pid>.json`, one record per running session) and returns the records whose working directory is a mission's `agent/` directory, keyed to that mission. The registry is the same one behind Claude Code's `ListAgents` tool, so the peer name and tmux target it yields are the strings an agent sees there. This file is the only place in AgenC that knows the registry's shape; unreadable or malformed records are skipped rather than failing the read, and liveness filtering is left to the caller.
- `merge.go` — `mergeAgencSandbox` (adds the AgenC server socket to `allowUnixSockets` in the settings sandbox block; used by `BuildOperationalSettings`).
- `overrides.go` — `BuildAgencHookEntries` builds the hook entry map: state-tracking hooks (Stop, StopFailure, UserPromptSubmit, Notification, PostToolUse, PostToolUseFailure for idle detection and tmux pane color updates via socket, each registered without a matcher), a SessionStart hook that injects the `agenc prime` routing index on every fresh spawn via the `agenc` CLI, and a PreToolUse repo-library guard. Also `BuildAgentDirAllowEntries`, `BuildRepoLibraryDenyEntries`, and `buildRepoLibraryGuardHookEntry`. File-path permission entries use only the canonical `Read`/`Edit` verbs that Claude Code's permission matcher recognizes (`Read` covers Glob/Grep, `Edit` covers Write/NotebookEdit); tool-specific verbs are accepted-but-ignored and warn at startup.
- `operational_settings.go` — `BuildOperationalSettings` assembles a standalone `settings.json` carrying only AgenC operational plumbing (hooks, allow/deny permissions, sandbox socket allowlist) for delivery to Claude via `--settings`. Does not merge user settings and does not rewrite paths — `--settings` unions with the user's `~/.claude/settings.json`.
- `repo_library_guard.sh` — embedded bash script run as a PreToolUse hook. When an agent attempts Write/Edit/NotebookEdit on a path under `<agencDirpath>/repos`, replaces Claude Code's bare permission denial with explicit guidance directing the agent to spawn a new mission scoped to the target repo. Fails open if `jq` is missing — the permission-deny layer in settings.json still blocks the write.
- `prime_content.go` — embeds the routing-index content generated at build time by `cmd/genprime/` from `prime_preamble.md` + the Cobra command tree + `prime_postamble.md`. Printed by `agenc prime`; injected into every mission via the SessionStart hook wired in `overrides.go`. Replaces the old `agent_instructions.md` CLAUDE.md-prepend layer.
- `prime_preamble.md` — hand-written operating context that opens `agenc prime`: AgenC concept, mission filesystem semantics, configuration source-of-truth, the self-reload `--async` constraint, the cross-repo-write constraint, and the briefing-a-spawned-mission principle. Path-scoped `.claude/rules/prompt-files-discipline.md` directs editors to invoke `/prompt-writing` before modifying.
- `prime_postamble.md` — hand-written Repo Formats reference appended after the Cobra-generated middle. Same prompt-discipline rule applies.
- `adjutant.go` — adjutant mission config builders: `buildAdjutantClaudeMd` (appends adjutant instructions), `buildAdjutantSettings` (injects adjutant permissions), `BuildAdjutantAllowEntries`/`BuildAdjutantDenyEntries` (permission entry generators)
- `adjutant_claude.md` — embedded CLAUDE.md instructions for adjutant missions (tells the agent it is the Adjutant, directs CLI usage, establishes filesystem access boundaries)
### `internal/server/`

HTTP API server that listens on a unix socket. Serves mission lifecycle endpoints and runs background maintenance loops.

- `server.go` — `Server` struct (its `terminal` field is the `terminal.Backend` that mission pane and window operations go through; `NewServer` picks it once, from `config.yml`'s `terminalBackend` — `internal/tmux` by default, `internal/rex` for `rex` — so changing the key takes effect only after `agenc server stop`. It reads that one key leniently via `config.ReadTerminalBackend`, so an unrelated config error cannot switch a Rex server to tmux; a missing, unknown or unparseable value falls back to tmux), `NewServer`, `Run` (starts HTTP listener, background loops, graceful shutdown on context cancellation), `registerRoutes`, `handleHealth`
- `process.go` — server lifecycle: `ForkServer` (re-executes binary as detached process via setsid), `ReadPID`, `IsRunning`, `IsProcessRunning`, `StopServer` (SIGTERM then SIGKILL), `IsServerProcess` (env var check)
- `client.go` — `Client` struct with `Get`, `Post`, `Delete`, `Patch` methods for CLI-to-server and wrapper-to-server communication over the unix socket. High-level API: `ListMissions`, `GetMission`, `CreateMission`, `UpdateMission`, `StopMission`, `DeleteMission`, `ArchiveMission`, `UnarchiveMission`, `Heartbeat`, `RecordPrompt`, `NotifyStatusChanged`, `ReloadMission`, `ListRepos`, `AddRepo`, `RemoveRepo`, `ListCrons`, `CreateCron`, `UpdateCron`, `DeleteCron`, `GetHealth`, `GetDoctor`. An HTTP error status comes back as a `ResponseError` carrying the status code; `IsNotFound` tests for a 404
- `missions.go` — mission CRUD endpoints, wrapper process management (stop/reload/delete), in-place reload (`reloadMissionInPlace`: `RespawnPane` stops the old wrapper and restarts the pane, and a changed pane ID is persisted), transient field enrichment (queries each running wrapper's `GET /status` endpoint for `ClaudeState`, checks `.adjutant` marker for `IsAdjutant`)
- `repos.go` — repo management endpoints (`GET /repos` list with synced status, `POST /repos` clone and configure, `DELETE /repos/` remove from disk and config) and push-event endpoint (enqueues repo update, returns 202 Accepted)
- `repo_update_worker.go` — centralized repo update worker goroutine: processes update requests, runs `ForceUpdateRepo`, executes `postUpdateHook` when HEAD changes
- `errors.go` — `writeError`, `writeJSON` helper functions for consistent JSON responses
- `template_updater.go` — repo update loop (60-second interval, collects synced + active-mission repos, enqueues update requests)
- `config_auto_commit.go` — config auto-commit loop (10-minute interval, git add/commit/push)
- `handle_crons.go` — cron CRUD endpoints (`GET /crons` list, `POST /crons` create with sleepGuard, `PATCH /crons/{name}` update, `DELETE /crons/{name}` remove). All mutations acquire the config lock, read-modify-write config.yml, update cachedConfig, and trigger cron sync to launchd
- `handle_cron_logs.go` — cron log endpoint (`GET /crons/{id}/logs`)
- `cron_syncer.go` — cron syncer: synchronizes `config.yml` cron jobs to macOS launchd plists in `~/Library/LaunchAgents/`, reconciles orphaned plists on startup, skips writes and reloads when plist content is unchanged. Each plist's PATH is the user's shell PATH when start-up resolution succeeded, else a fixed list (see "Shell PATH resolution at start")
- `shell_path.go` — start-up PATH resolution: runs the user's shell once in the background via `internal/shellpath`, adopts its PATH, hands the shell's own PATH to the cron syncer, and gates the users of PATH until it finishes (see "Shell PATH resolution at start"). Records the effective mode and where the PATH came from for `GET /doctor`
- `doctor.go` — `GET /doctor` handler: resolves claude through `internal/claudebin` as a spawn would, and asks it for its version with a 5-second time-out
- `config_watcher.go` — config watcher loop (fsnotify on `config.yml`, debounced, updates cached `AgencConfig` via `atomic.Pointer`, triggers cron sync to launchd plists, and reconciles writeable-copy watchers)
- `pool.go` — mission-level pool logic over the terminal backend: `resolveUnlinkTargets`, `computeMissionAttached`, `countAttachedToNonPool`, `isMissionAttachedToNonPool`, and `linkedPaneIDs` / `linkedPaneSessions` (derived from the backend's `LinkedSessions`, empty on failure). No file in this package runs tmux directly; `TestNoTmuxExecInServerPackage` enforces that
- `keybindings_writer.go` — keybindings writer loop (writes and sources tmux keybindings file on a fixed interval)
- `session_scanner.go` — file watcher loop (3-second interval, discovers JSONL files via tmux pool + backfills NULL file sizes, updates `known_file_size`) plus shared scan helpers used by the custom-title and auto-summary loops: `scanJSONLForCustomTitle` (reads new bytes for `custom-title` metadata) and `scanJSONLForFirstUserMessage` (early-returns on the first user-role string-content line, skipping array-content tool-result / multimodal lines)
- `custom_title_loop.go` — custom-title loop (3-second interval; atomically writes `custom_title` and advances `last_custom_title_scan_offset` together; triggers tmux title reconciliation when the title changes)
- `auto_summary_loop.go` — auto-summary loop (3-second interval; on first-user-message hit, invokes the Haiku helper and atomically writes `auto_summary` + advances `last_auto_summary_scan_offset` on success; Haiku failures leave the offset untouched so the session is retried once its backoff allows)
- `summary_backoff.go` — in-memory, per-session backoff for the auto-summary loop's retries of a failing session, with an injectable clock
- `session_summarizer.go` — Haiku helper used by the auto-summary loop: `generateSessionSummary` calls Claude Haiku via the `claude --print --model <haiku>` CLI subprocess to produce a short description from the first user prompt, and `buildSummarizerSystemPrompt` constructs the system prompt. Uses the Claude CLI rather than a direct API call to avoid requiring users to configure an API key
- `tmux.go` — tmux window title reconciliation: idempotent convergence of tmux window names using the priority chain (custom_title > agenc_custom_title > auto_summary > repo name > short ID), with sole-pane guard under tmux (applied by the backend's `SetTitle`; the Rex backend renames the window whatever its block count, because a Rex label belongs to the window). Prepends per-mission emoji (from config, or hardcoded 🤖 for adjutant / 🦀 for blank missions) with fixed-column-4 padding via `go-runewidth`. Under a backend whose titles carry status (Rex), it also strips the three status emoji from the title body, reads the live Claude state from the wrapper's `/status` and prepends the matching status emoji; when the wrapper is running but that read fails, it leaves the existing title alone rather than renaming it without status. Under tmux none of this runs and titles are byte-identical to before
- `sessions.go` — session HTTP handlers: list sessions by mission, update session fields (agenc_custom_title) with automatic title reconciliation
- `notifications_handlers.go` — notifications CRUD endpoints (`POST /notifications`, `GET /notifications`, `GET /notifications/{id}`, `POST /notifications/{id}/read`, `GET /notifications/unread-count`); body-size cap. Cron-source missions auto-create a `cron.triggered` notification linked to the new mission via `MissionID`; failure to insert is logged and never fails the mission request
- `notifications_helpers.go` — `sanitizeNotificationLine` strips ANSI sequences and control characters from single-line user-sourced values before persistence (defense-in-depth for cron names and schedule expressions sourced from user-edited config)
- `cron_health_loop.go` — cron health loop: gathers each enabled cron's schedule and latest launch, delegates the quiet judgment to `internal/cronhealth`, posts a single `cron.quiet` notification naming the crons that newly went quiet and a single `cron.missed` notification naming scheduled firings that never launched, and maintains the `cron_monitor_state` record that keeps one quiet spell, and one missed firing, to one mention
- `test_env_shutdown.go` — test-environment self-shutdown: the request-activity middleware every route passes through, and the loop (started only under `AGENC_TEST_ENV=1`) that ends the server's run once its agenc directory is gone or it has served nothing for 10 minutes

### `internal/database/`

SQLite mission tracking with auto-migration.

- `database.go` — `DB` struct (wraps `sql.DB` with max connections = 1 for SQLite), `Mission` struct, CRUD operations (`CreateMission`, `ListMissions`, `GetMission`, `ResolveMissionID`, `ArchiveMission`, `DeleteMission`), heartbeat updates, session name caching, generic source tracking (`source`, `source_id`, `source_metadata` columns), per-mission Claude CLI args (`claude_passthrough_args`, a JSON array of verbatim argv; `claude_env`, a JSON object of environment variables for the mission's Claude process). Idempotent migrations handle schema evolution.
- `sessions.go` — `Session` struct and CRUD operations: `CreateSession`, `GetSession`, `ListSessions`, `ListSessionsByMission`, `GetActiveSession`, `UpdateSessionAgencCustomTitle`, `UpdateKnownFileSize`, `SessionsWithNullFileSize`, plus the split-loop query and atomic-update helpers — `SessionsNeedingCustomTitleUpdate` / `UpdateCustomTitleAndOffset` / `UpdateCustomTitleScanOffset` for the custom-title loop, and `SessionsNeedingAutoSummary` / `UpdateAutoSummaryAndOffset` / `UpdateAutoSummaryScanOffset` for the auto-summary loop. Each `*AndOffset` helper writes the output column and advances its scan offset in a single UPDATE so failure rolls back both. `GetActiveSession` returns the most recently updated session for a mission, used by tmux title reconciliation to determine the current display title.
- `cron_monitor_state.go` — `CronMonitorState` struct and CRUD operations (`RecordCronFirstSeen`, `ListCronMonitorStates`, `SetCronQuietNotifiedAt`, `SetCronLastLaunchAt`, `SetCronMissedFireCheckedThrough`, `DeleteCronMonitorState`). Holds only what the cron health loop cannot re-derive: when a cron was first seen, whether its current quiet spell has already been reported, its latest scheduled launch, and the latest fire time already judged for a missed firing
- `notifications.go` — `Notification` struct (with optional `MissionID` attach target) and CRUD operations (`CreateNotification`, `GetNotification`, `ListNotifications`, `MarkNotificationRead`, `CountUnreadNotifications`). Notifications are append-only — `read_at` is the only mutation. The `mission_id` column links a notification to a mission so the Notification Center picker can attach on `ENTER`.

### `internal/launchd/`

macOS launchd integration for cron scheduling.

- `plist.go` — `Plist` struct and XML generation, `ParseCronExpression` (converts cron expressions to `StartCalendarInterval`), `CronToPlistFilename` (sanitizes cron names), `PlistDirpath` helper
- `manager.go` — `Manager` wraps launchctl operations: `LoadPlist` and `UnloadPlist` (both confirm the result, because launchctl exits 0 when launchd refuses a load or unload), `IsLoaded`, `RemovePlist` (two-step: unload, or remove by label if that fails, then delete), `ListAgencCronJobs`, `VerifyLaunchctlAvailable`
- `job_status.go` — `JobStatus` and `GetJobStatus`, which parse `launchctl print` for what happened on a job's most recent spawn. A spawn that fails before the program executes is recorded only here — there is no stdout yet, no mission row and no notification — which is why the cron health loop reads it

### `internal/cronhealth/`

Decides whether a cron has stopped happening. Pure judgment with no I/O: the caller gathers the facts and this package rules on them, which is what makes the ruling testable without a launchd, a database or a clock.

- `cronhealth.go` — `CronState` (what the caller gathers), `Finding` (one quiet cron), `Evaluate` (the ruling), `PreviousFireTime` and `estimateCadence`. Cadence is derived from the same `StartCalendarInterval` the syncer writes into the plist, so the monitor's notion of when a cron should fire cannot drift from what launchd was told; the longest gap across recent fires is used so an uneven schedule's own quiet stretch is not mistaken for silence. Reasoning behind the thresholds is recorded in `docs/design/cron-quiet-monitoring.md`

### `internal/tmux/`

Tmux keybindings generation, version detection, the tmux-server-ownership guard, and the tmux implementation of `terminal.Backend`, shared by the CLI (`tmux inject`) and server.

- `keybindings.go` — `GenerateKeybindingsContent`, `WriteKeybindingsFile`, `SourceKeybindings`, `BuildKeybindingsFromCommands`, `RefreshKeybindings`. Commands are self-contained strings that include their own tmux primitives (e.g. `tmux display-popup ...`, `tmux split-window ...`) when needed. Both keybinding generation and the palette dispatch commands via `tmux run-shell`. Mission-scoped commands (those containing `$AGENC_CALLING_MISSION_UUID`) get a UUID-resolution preamble in keybindings; the palette instead prepends `export` statements. The palette popup needs tmux 3.2. Commands containing `display-popup` need tmux 3.3, because both the keybindings and the palette inject `display-popup -e`, which tmux added in 3.3; `IsPopupEnvFlagUsable` is the one gate. On an older tmux their keybindings, and their palette entries when selected, show a "needs tmux 3.3" status-line message instead. An unknown tmux version (a failed `tmux -V`) counts as new enough, so it never produces a false "upgrade tmux". The hardcoded key table entry (`prefix + a`) and palette popup remain fixed; all other keybindings are driven by the resolved palette commands.
- `version.go` — `ParseVersion` (parses `tmux -V` output), `DetectVersion` (runs `tmux -V` and parses the result). Used by keybindings generation, the server, and the CLI to detect the installed tmux version.
- `server_ownership.go` — `IsServerRunning`, `NewSessionCommand`, `NoServerErrorMessage`. The only place a server-creating tmux command is built; see "AgenC never creates the tmux server" above.
- `backend.go` — `Backend` (from `NewBackend`), the tmux implementation of `terminal.Backend`: pool and session creation, pool windows, link/unlink, window focus, titles, key sending and in-place respawn. It converts between stored pane IDs and tmux's `%`-prefixed ones, and creates sessions only through `NewSessionCommand`. Its tmux calls go through an unexported `run` seam that tests replace.

### `internal/terminal/`

The seam between the server and whatever terminal hosts the mission panes. `Backend` names the mission pane and window operations the server performs, so a backend other than tmux can be added without touching that server code. The server holds one in its `terminal` field and routes those operations through it. Keybinding installation is not part of `Backend`: each backend owns its own. tmux's file is written by `internal/server/keybindings_writer.go` (`tmux.DetectVersion`, `tmux.SourceKeybindings`); Rex's `agenc.lua` is installed by `agenc rex inject` (`internal/rex/install.go`) and regenerated by `rex.RefreshIfInstalled` when a keybinding config command runs.

- `terminal.go` — `Backend` (the interface), `Paster` (optional `Paste(paneID, text)`, implemented by the Rex backend only; the server answers 501 on `/paste` when its backend lacks it) and `PaneInfo` (a pool pane and the PID of its root process). Pane IDs are opaque strings in stored form: tmux stores `42`, not `%42`.
- `fake.go` — `Fake`, an in-memory `Backend` for tests. It lives in a non-test file so other packages' tests can import it, which makes `make check`'s deadcode analysis list it as unreachable; that is informational. It records every call, returns errors injected by method name, and models sessions, windows and panes so show/hide and pool queries behave like the real thing.

### `internal/wrapper/`

Per-mission Claude child process management.

- `wrapper.go` — `Wrapper` struct (uses `server.Client` for all database operations, `stateMu` protects state for concurrent HTTP reads), `Run` (interactive mode with three-state restart machine), `RunHeadless` (headless mode with timeout and log rotation), background goroutines (heartbeat, remote refs watcher, HTTP server, status reporter), `handleClaudeUpdate` (processes hook events for idle tracking, needs-attention tracking, and pane coloring, then hands the resulting state to the status reporter), signal handling, OAuth token passthrough via `CLAUDE_CODE_OAUTH_TOKEN` environment variable, Claude arg resolution at construction (the `claudeArgs` config chain, then `claude_passthrough_args` appended, via `mission.MergeClaudeArgs`; a config that fails to load stops the wrapper rather than spawning without that chain), per-mission environment injection from `claude_env`
- `status_reporter.go` — `statusReporter`, which tells the server each time the wrapper's Claude state changes by calling `NotifyStatusChanged` (`POST /missions/{id}/status-changed`, no body; the server reads the state back from `/status`). `Report` is called with `stateMu` held, so it never blocks or does I/O: it records the latest state and wakes a single sender goroutine, which sends in order and coalesces states that arrive during a send into one send. A repeated state sends nothing, but any change does, even a return to the last delivered state, because the server reconciles from live state after it answers and may have shown an intermediate one. A failed send is retried on the next heartbeat; a 404 (a server without the route, or no such mission) counts as delivered and is not retried. The first report waits for the socket to listen; the wrapper never reports on exit, so a reload's old wrapper cannot overwrite its replacement's state. Started only when the wrapper's pane is a Rex block (`block:<uuid>`); a tmux or headless wrapper has none
- `socket.go` — HTTP server on unix socket (`startHTTPServer`), request/response types (`StatusResponse`, `RestartRequest`, `ClaudeUpdateRequest`, `CommandResponse`), internal `Command`/`commandWithResponse` types for the event loop channel, HTTP handlers for each endpoint
- `client.go` — `WrapperClient` HTTP client using unix socket transport, typed methods (`GetStatus`, `Restart`, `SendClaudeUpdate`), `ErrWrapperNotRunning` sentinel error
- `tmux.go` — pane color management (`setWindowBusy`, `setWindowNeedsAttention`, `resetWindowTabStyle`) for visual mission status feedback, pane registration/clearing via server client (triggers initial tmux window title reconciliation on the server side)

### Utility packages

- `internal/boundedexec/` — runs a command that always ends by its timeout, together with every process it started (`boundedexec.go`): its own process group, SIGTERM first so git can remove its `index.lock`, then SIGKILL. Used for the git commands and hooks of the library refresh, the config auto-commit and writeable copies. Depends on no other `internal/` package.
- `internal/version/` — single `Version` string set via ldflags at build time (`version.go`)
- `internal/claudebin/` — finds the claude binary for everything that runs it (mission spawn through `internal/mission`, the session summarizer, the start-up `Shell PATH:` log line and the spawn preflight in `internal/server`, token setup in `internal/config`): the `AGENC_CLAUDE_BIN` override, then config's `claudeBinary`, then PATH, then known install locations; a bad override is an error and never falls through, and nothing is cached (`claudebin.go`). Depends on no other `internal/` package. The server's `buildWrapperResumeCmd` resolves claude before every pool window it creates or respawns and exports the resolved path as the wrapper's `AGENC_CLAUDE_BIN`, so the wrapper runs exactly the binary the server checked whatever `PATH` the terminal backend gives the window; the wrapper takes that pin and unsets it (`internal/wrapper/wrapper.go`), so it never reaches Claude or a server forked from inside the mission; mission create does so before writing any state, so a missing claude is an HTTP 500 rather than a window that fails. A wrapper that still fails to start appends the error to `wrapper.log` (`cmd/mission_resume.go`) and waits for Enter only when attended; the server passes `--unattended` for headless and cron spawns, and for a reload or stash restore whose pane only the pool holds (no user session shows it), and the wrapper also treats a mission whose source is `cron` as unattended.
- `internal/history/` — `FindFirstPrompt` extracts the first user prompt from Claude's `history.jsonl` for a given mission UUID (`history.go`)
- `internal/session/` — `FindSessionName` resolves a mission's session name from Claude metadata (priority: custom-title > sessions-index.json summary > JSONL summary) (`session.go`), `FindCustomTitle` returns only the /rename custom title (`session.go`), `FindSessionJSONLPath` locates the JSONL transcript file for a session UUID by searching all project directories under `~/.claude/projects/` (`session.go`), `ListSessionIDs` returns all session UUIDs for a mission sorted by modification time (most recent first) by scanning the mission's project directory for `.jsonl` files (`session.go`), `TailJSONLFile` reads the last N lines from a JSONL file and writes them to a given writer, or writes the entire file when N is zero (`session.go`), `ExtractRecentUserMessages` extracts user message contents from session JSONL for AI summarization (`conversation.go`)
- `internal/shellpath/` — resolves the PATH the current user's own shell would provide, by running that shell once with a timeout and reading only PATH between markers (`shellpath.go`); finds the user's login shell from `$SHELL` or the user database (`usershell.go`). Depends on no other `internal/` package.
- `internal/sleep/` — sleep mode types and validation (`sleep.go`). Defines `WindowDef` (days + start/end times) and validation functions (`ValidateDays`, `ValidateTime`, `ValidateWindow`). Used by `internal/config/` for config validation and `internal/server/` for the sleep guard middleware.
- `internal/tableprinter/` — ANSI-aware table formatting using `rodaine/table` with `runewidth` for wide character support (`tableprinter.go`)


Key Architectural Patterns
--------------------------

### Operational settings (State Y)

Under State Y, `CLAUDE_CONFIG_DIR` is unset. Claude reads the user's own `~/.claude/` config directly — no per-mission snapshot is built. AgenC's operational plumbing (hooks, allow/deny permissions, sandbox socket allowlist) is delivered to Claude via a standalone `op-settings.json` file written to the mission directory and passed as `--settings op-settings.json` on every Claude spawn. The `--settings` flag causes Claude to union the file with the user's `~/.claude/settings.json` rather than replace it.

`BuildOperationalSettings` (`internal/claudeconfig/operational_settings.go`) assembles this file. It does not merge user settings and does not rewrite paths. The hook script (the PreToolUse repo-library guard) is written by `WriteAgencHookScripts` to `<missionDir>/agenc-hooks/repo-library-guard.sh`.

AgenC operating context is delivered to every mission via the SessionStart hook, not by prepending to CLAUDE.md. The `agenc prime` content (`internal/claudeconfig/prime_content.md`, generated by `cmd/genprime/` from `prime_preamble.md` + Cobra tree + `prime_postamble.md`) is injected as a system-reminder on every fresh Claude spawn, including post-compaction resume.

**Authentication**: Claude's own authentication uses a token file at `$AGENC_DIRPATH/cache/oauth-token` — the wrapper injects `CLAUDE_CODE_OAUTH_TOKEN` only when this file is present (a machine-token fallback toggle); absent, Claude uses its native `~/.claude` login. MCP server OAuth tokens are managed entirely by Claude Code natively; no per-mission Keychain cloning or sync goroutines are involved.

### Trust seeding

Under State Y, `CLAUDE_CONFIG_DIR` is unset, so Claude reads and writes the real `~/.claude.json` (or `$CLAUDE_CONFIG_DIR/.claude.json` when the surrounding environment sets it, e.g. the e2e harness). Claude Code gates each git-repo root behind a one-time trust dialog keyed to `projects["<repoRoot>"].hasTrustDialogAccepted`. Since there is no global trust bypass, AgenC seeds this entry itself so a mission spawns without a blocking dialog.

The trust write is server-side (`internal/server/trust.go`), keyed on the mission's agent directory:

- **Seed at create** — both create handlers (`handleCreateMission`, `handleCreateClonedMission`) call `seedMissionTrust(agentDir, trustedMcpServers)` after the mission dir is built and before the wrapper spawns. It writes `hasTrustDialogAccepted=true` plus the repo's `enabledMcpjsonServers`/`disabledMcpjsonServers`.
- **Prune at delete** — `handleDeleteMission` calls `pruneMissionTrust(agentDir)` to remove the entry.
- **Boot-time reconcile** — on server startup, `reconcileMissionTrust` seeds an entry for every existing mission's agent dir (migrating in-flight missions created before the flip) and prunes stale entries under the missions directory whose mission no longer exists. This is both the migration pass and the trust-drift check-loop.

All three paths serialize on a single `Server.claudeJSONMu` mutex and write atomically (temp file + rename in the same directory), with a bounded verify-retry loop to survive Claude's own lock-free writes to the same file. AgenC only ever touches the specific `projects[...]` keys for its missions; all other content is preserved byte-for-byte.

### Idle detection via socket

The wrapper needs to know whether Claude is idle and whether a resumable conversation exists. This is accomplished via Claude Code hooks that send state updates to the wrapper's HTTP API (unix socket).

`BuildOperationalSettings` injects eight hooks into each mission's `op-settings.json` (`internal/claudeconfig/operational_settings.go`, using entries from `overrides.go`). Six are fire-and-forget state-tracking hooks that report Claude's lifecycle to the wrapper; the seventh is a PreToolUse repo-library guard; the eighth is a SessionStart hook that injects the `agenc prime` routing index via the `agenc` CLI. All state-tracking hooks are registered without a matcher, so each catches every occurrence of its event.

State-tracking hooks (sent to the wrapper socket):

- **Stop hook** — calls `agenc mission send claude-update $AGENC_MISSION_UUID Stop` when Claude finishes responding
- **StopFailure hook** — calls `agenc mission send claude-update $AGENC_MISSION_UUID StopFailure` when the turn ends because of an API error (rate limit, overload, auth or billing failure, max output tokens). Claude Code fires this *instead of* `Stop`, never alongside it, so a mission whose turn dies this way learns of it only here
- **UserPromptSubmit hook** — calls `agenc mission send claude-update $AGENC_MISSION_UUID UserPromptSubmit` when the user submits a prompt
- **Notification hook** — calls `agenc mission send claude-update $AGENC_MISSION_UUID Notification` when Claude Code emits a notification. Every notification type reaches the wrapper; only `permission_prompt` and `elicitation_dialog` are acted on
- **PostToolUse hook** — calls `agenc mission send claude-update $AGENC_MISSION_UUID PostToolUse` after a tool call succeeds
- **PostToolUseFailure hook** — calls `agenc mission send claude-update $AGENC_MISSION_UUID PostToolUseFailure` after a tool call fails

Guidance hook:

- **PreToolUse repo-library guard** — runs `bash <claudeConfigDirpath>/agenc-hooks/repo-library-guard.sh` against Write, Edit, and NotebookEdit calls (matched via the hook entry's `matcher` field). When the target path lies under `<agencDirpath>/repos/`, the script emits a `permissionDecision: deny` JSON response whose reason directs the agent to spawn a new mission scoped to the target repo (`agenc mission new <repo>`). Without the guard, the bare permission-deny message that Claude sees ("denied by your permission settings") gives the agent no actionable next step and it tends to fall back to Bash + an interpreter (e.g. python writing files) as a workaround.

The `agenc mission send claude-update` command reads stdin only for Notification events (to extract `notification_type`) and StopFailure events (to extract `agent_id` and `error`), with a short timeout in both cases. All other events skip stdin entirely in the Go handler — Claude Code may not close stdin for some event types (notably UserPromptSubmit), which would cause `io.ReadAll` to block indefinitely. Shell-level redirects (`< /dev/null`) cannot be used in hook commands because Claude Code may tokenize the command string rather than passing it through `sh -c`, causing redirect tokens to be interpreted as extra positional arguments. The command sends an HTTP POST to the wrapper's `/claude-update` endpoint (unix socket) with a short timeout. It always exits 0 to avoid blocking Claude.

The wrapper processes these updates in its main event loop (`handleClaudeUpdate`):
- **Stop** → marks Claude idle, records that a conversation exists, resets the tmux pane style, triggers deferred restart if pending
- **StopFailure** → the same as `Stop`, but only when the hook payload was read successfully, the payload carries no `agent_id`, *and* the error kind is not a usage quota. `agent_id` is present only when the hook fired inside a subagent, and a subagent can die while the main agent is still working, so acting on it would mark a working mission idle. A payload that could not be read says nothing about which agent failed and is likewise ignored; the mission then stays `busy` until the server's hard ceiling reclaims it. A quota-stopped turn (`error: "rate_limit"`) instead enters `quota_blocked`, which the reaper spares: Claude Code can wait out the reset and resume the turn itself, and one observed pause ran 70 minutes before `quota_auto_resume_fired` and the work completed — reporting idle would have had the mission reaped 40 minutes before its own recovery. The block is cleared by that notification, by any tool call, by a new prompt, or by a real `Stop`, and the 6-hour ceiling still bounds it. The error kind is logged either way
- **UserPromptSubmit** → marks Claude busy, records that a conversation exists, resets tmux pane to default color, calls the server's `/prompt` endpoint to increment `prompt_count`
- **Notification** → sets tmux pane to attention color for `permission_prompt` and `elicitation_dialog`. The three quota types drive the `quota_blocked` state: `quota_auto_resume_fired` clears it and returns the mission to work, while `quota_auto_resume_stale` and `quota_auto_resume_disabled` are Claude Code reporting that the turn will not resume on its own, and end it. Remaining types, `idle_prompt` among them, are received and ignored
- **PostToolUse / PostToolUseFailure** → sets tmux pane to busy color; corrects the window color after a permission prompt (which turns the pane orange) when Claude resumes work after the user responds

### Tmux pane coloring

The wrapper provides visual feedback by setting the mission window's tab style (`window-status-style`) in `internal/wrapper/tmux.go`. While Claude works (prompt submitted, tool use, quota resumed) the tab takes the busy colours; on a permission prompt or elicitation dialog it takes the attention colours; when a turn ends, and on wrapper exit, the style is reset. Defaults are `colour018` (busy background) and `colour136` (attention background), configurable under `tmuxWindowTitle` in `config.yml`. All tab-style operations are no-ops outside tmux (`TMUX` unset).

### Mission pane tracking

Each wrapper reports its pane ID (`TMUX_PANE` with `%` stripped when `TMUX` is also set, otherwise under Rex `REX_BLOCK` as Rex sets it, `block:<uuid>`; see `paneIDFromEnv` in `internal/wrapper/wrapper.go`) to the server in the `pane_id` field of its heartbeat (`internal/server/client.go`). The server clears stale pane IDs in the idle reaper and at startup reconciliation (`internal/server/pane_reconcile.go`); the wrapper does not clear its own on exit. This enables tmux keybindings and the command palette to resolve which mission is focused in the current pane.

The resolution flow:

1. A tmux keybinding calls `agenc tmux resolve-mission "$(tmux display-message -p "#{pane_id}")"` to look up the focused pane's mission UUID
2. The UUID is exported as `AGENC_CALLING_MISSION_UUID`
3. For direct keybindings: mission-scoped keybindings include a preamble that resolves the UUID, then an `if`/`else` — running the command when a mission resolves, otherwise showing a `tmux display-message` status-line notice. (The empty case must not fall through as a bare `&& cmd`: that leaves the compound statement's exit code non-zero, which `run-shell` surfaces as a spurious error overlay — the failure mode a tmux-resurrect-restored pane hits, since its wrapper is gone and reconciliation left its `tmux_pane` NULL.)
4. For the palette: the env var is passed into the popup so `buildPaletteEntries` can filter out mission-scoped commands when no mission is focused. On selection, the palette prepends `export AGENC_CALLING_MISSION_UUID=<uuid>; export AGENC_DIRPATH=<path>;` to the command before handing off via `tmux run-shell -b`, since the tmux server's shell environment does not inherit the palette process's env vars. Output is redirected to `$AGENC_DIRPATH/logs/palette.log` to prevent `run-shell` from echoing into the active pane

Commands reference `$AGENC_CALLING_MISSION_UUID` as a plain shell variable — no special placeholder syntax. The palette detects mission-scoped commands by checking whether the command string contains the env var name (`ResolvedPaletteCommand.IsMissionScoped()`).

### Calling pane and session resolution

CLI commands that create, attach, or detach missions need to tell the server two things about the invocation: which tmux pane the user invoked from (the "calling pane") and which tmux session the user is currently attached to (the "calling session"). These are two distinct concepts and serve different purposes:

- **Calling pane ID** identifies the underlying pane the user pressed a key in. It is used by `agenc tmux resolve-mission` to look up which mission owns the focused pane (so `AGENC_CALLING_MISSION_UUID` can be exported into mission-scoped commands).
- **Calling session name** identifies the session the user is *attached to* via their tmux client. This is the authoritative answer for "where should I link/unlink the mission window?" — pane IDs are not authoritative here, because a mission's window can be linked into multiple sessions simultaneously, making pane-ID-based session resolution ambiguous.

All three endpoints (create, attach, detach) send `tmux_session` in the request body and the server uses it directly — pane-ID-based session inference is no longer used for any session-linking decision under tmux. The CLI never queries the tmux server in sandboxed contexts; it forwards env-var values that tmux populates at key-press time.

**Outside tmux (Rex).** When the CLI has no tmux session, `getCallerTarget()` (`cmd/mission_helpers.go`) sends `calling_pane` instead: the Rex block the command runs in, from `$REX_BLOCK`. The server resolves the session as `SessionOfPane(calling_pane)` (`resolveCallerSession` in `internal/server/missions.go`). The ambiguity described above does not arise there, because a Rex window lives in exactly one session. Attach and detach reject a request with neither field, or a pane the backend cannot place, as a bad request; create degrades to pool-only and sets `not_shown` in its response, which `agenc mission new` prints and a Rex action raises as an error. The detach picker with no argument lists with `shown_with_pane=<REX_BLOCK>` (`cmd/mission_detach.go`), so the server decides which missions the caller's session shows; the tmux branch still filters in the CLI with `filterLinkedMissions`. Either way, a running terminal that cannot be asked fails the command instead of reading as nothing shown.

There are three execution contexts that reach these server endpoints. Each must supply both env vars:

| Context | How it runs | `$AGENC_CALLING_PANE_ID` | `$AGENC_CALLING_SESSION_NAME` |
|---------|------------|--------------------------|--------------------------------|
| **Direct CLI** | User types `agenc mission ...` in a tmux pane | Falls back to `$TMUX_PANE` | Falls back to `tmux display-message -p '#{session_name}'` |
| **Keybinding → run-shell** | Palette "Quick Claude", "Detach Mission" (Ctrl-i), or palette-dispatched non-popup commands | Set by keybinding via `#{pane_id}` expansion | Set by keybinding via `#{session_name}` expansion |
| **Keybinding → display-popup** | "Attach Mission", "New Mission" picker, or any palette command that opens a popup | Set via `display-popup -e` flag | Set via `display-popup -e` flag |

`getCallingSessionName()` (`cmd/mission_helpers.go`) implements the session priority: `$AGENC_CALLING_SESSION_NAME` first, then a `tmux display-message` fallback. The calling pane ID is carried as `$AGENC_CALLING_PANE_ID` by the keybindings and the palette (`internal/tmux/keybindings.go`, `cmd/tmux_palette.go`). Both `#{pane_id}` and `#{session_name}` are expanded by tmux at key-press time, so they reflect the user's actual client context — independent of any popup or run-shell wrapper.

**Key constraints:**

- tmux popup panes (created by `display-popup`) do not appear in `tmux list-panes -a`. Any code that resolves pane IDs to sessions will fail on popup pane IDs. This is why `$AGENC_CALLING_PANE_ID` (the underlying pane, captured at keybinding time before any popup is created) must be preferred over `$TMUX_PANE` in popup contexts.
- A mission's pane can be linked into multiple sessions simultaneously (e.g., when "migrating" a mission between sessions). Resolving a session by listing panes (`tmux list-panes -a` and picking the first non-pool match) returns an arbitrary linked session, not necessarily the user's current one. The session must come from `#{session_name}` in the calling client's context — never from pane-listing on a multi-linked pane.

**Rex keybindings and palette.** Under Rex there is no run-shell and no popup. The generated `agenc.lua` (`internal/rex/keybindings.go`) runs two hidden commands with the caller's block and session as argv elements: `agenc rex palette-items` (`cmd/rex_palette_items.go`) prints the palette as JSON for `rex.ui.pick`, and `agenc rex dispatch` (`cmd/rex_dispatch.go`) runs the chosen command. When `rex.ui.pick` answers `unsupported` or `no_client` (the client that ran the action cannot show prompts, as with `rex do` from the CLI; Rex for iOS 1.0.2 shows the native picker when the action runs from the phone), the Lua runs a third hidden command, `agenc rex palette` (`cmd/rex_palette.go`): it opens a floating layer over the caller's block through `rex.Runner.OpenLayer`, running `agenc rex palette --in-layer` with the caller's block and session. The layer lists the same entries as `palette-items` (one shared filter, `rexPaletteEntries`) in fzf and dispatches the choice in-process for the caller's block, never the layer's own `REX_BLOCK`. Esc or no match closes it silently; a failure (fzf missing from the layer's PATH, a refused split) is printed in the layer, which waits for Enter. Dispatch resolves the calling mission from the block through the same `GET /missions?tmux_pane=` lookup `agenc tmux resolve-mission` uses (`resolveMissionUUIDForPane` in `cmd/tmux_resolve_mission.go`; the server stores Rex blocks as `block:<uuid>` in the same column). It sets `AGENC_CALLING_PANE_ID` and `REX_BLOCK` to the block, so `getCallerTarget()` sends it as `calling_pane`, adds `AGENC_CALLING_MISSION_UUID` for mission-scoped commands, always supplies `PATH` (a Rex layer or split does not inherit the caller's), and drops `TMUX`, `TMUX_PANE` and `AGENC_CALLING_SESSION_NAME`. A split or tab running the user's interactive shell gets only `PATH` and the `AGENC_DIRPATH` gate, never the caller's pane or mission, as tmux's split-window never passed them. Side Draft under Rex: `agenc mission draft` (`cmd/mission_draft.go`) sees a stored pane ID that is a Rex block (`rex.IsBlockID`) and sends the draft file's text to `POST /missions/{id}/paste` instead of loading a tmux buffer; the Rex backend delivers it with `rex api call -s <block> block.event -`, the paste event as JSON on stdin (never argv or a shell string), and Rex adds the bracketed-paste markers itself. Builtins follow their plan in `internal/rex/dispatch.go`: a background program (started in its own session, output to the palette log; dispatch waits up to 3 seconds and fails with the command's own error text if it exits non-zero in that time, so the Rex action raises it, otherwise it leaves the command running), a floating layer for what tmux showed in a popup, a split of the calling block, or a new tab. Custom and overridden commands run as `sh -c`, unless they mention tmux, in which case they are hidden.

**Rex keys from a second Mac.** Rex for Mac runs every action from its own bundled server's `init.lua`, even for a session on a remote host, so `rex.exec` in that action would start `agenc` on the wrong machine. The generated `run` helper, which every AgenC command goes through, therefore calls `on_remote` first, true when `ctx.server` is one of the labels `rex.servers()` returns. For such a session, `run_remote` creates an unplaced terminal block through `rex.call("session.new_block", ...)`, which the action's session's server runs on its own host. It polls the block's `process` method for the exit status, reads the output with `format`, and closes the block, also after a failure or a timeout. The result has the shape `rex.exec` returns, so the native pickers, the create-then-switch step and error messages are shared with the local path. A terminal mixes stdout and stderr, so on success the last line that starts with `{` is taken as the JSON, and on failure the whole output is the message. If the connection to the host is lost, the block can be left behind there. The command line and environment are the ones `agenc rex inject` wrote on the second Mac, so `agenc` must sit at the same path on both hosts. `scripts/rex-smoke.sh` covers `run_remote` against one server by forcing the branch; choosing the other server and moving the app to a tab on it need two Macs.

**Rex create, then switch.** Rex has no run-shell to put the new mission in front of the person who asked for it, so the generated `agenc.lua` does it. The create paths (`agenc rex dispatch` for Quick Claude, Talk to AgenC, Send Feedback and Open <repo>, and `agenc rex create-mission`) create the mission synchronously and print one line of JSON naming the new mission's Rex session, window and place in the tab order; the server supplies it in the create response (`internal/server/missions.go`, from the backend's window location in `internal/rex/backend.go`), and only the Rex backend fills it in. The Lua (`internal/rex/keybindings.go`) reads that line and queues `session.select` on the calling client through `rex.client.queue`; the app switches after the action returns. `session.select` finds only sessions on the app's own server, so when the caller's session is on another server the Lua queues `client.tab.goto` with the tab's place instead, which acts on the session the app is showing. The switch needs no Remote Control and is skipped, with the mission still created, when the action has no calling client or the line is absent or unreadable. A create that outlives the Lua's 25-second limit raises a message that the mission is still starting and will appear in the pool; the Lua tells a create from any other palette command by a list of create commands that `agenc rex inject` writes into it (`internal/rex/install.go`) and by the Open <repo> name prefix, and any other command that times out gets a generic message. The server reports a location only when the new window was actually shown in a caller's session, never for a window left in the pool. `agenc rex create-mission` gives up on a GitHub reference that takes more than 20 seconds to resolve, so it fails before that limit. New Mission under Rex is native when `agenc rex new-mission-items` (`cmd/rex_new_mission.go`) reports it so: the Lua shows `rex.ui.pick` over the repo list and, for a GitHub repo, `rex.ui.input`, then runs `agenc rex create-mission`. When the app cannot show prompts (`unsupported` or `no_client`), it falls back to the fzf layer through `agenc rex dispatch -- newMission`, which prints no location and so does not switch. Attach Mission follows the same create-then-switch flow: `agenc rex attach-mission-items` (`cmd/rex_attach_mission.go`) lists the missions for `rex.ui.pick`, typed text runs the shared mission search through its `--query`, and `agenc rex attach-mission` attaches the choice into the calling block's session and prints the location the server's attach response carries, which the Lua switches to; a resume that outlives the 25-second limit says the mission is still resuming and its tab will open in this session, and the fzf layer (`agenc rex dispatch -- switchMission`) stays the fallback.

**Rex keybinding install.** `agenc rex inject` (`cmd/rex_inject.go`, logic in `internal/rex/install.go`) writes `agenc.lua` beside Rex's `init.lua` (`REX_CONFIG`, else `$XDG_CONFIG_HOME/rex/init.lua`, else `~/.config/rex/init.lua`) and appends one marked `require("agenc")` block to `init.lua`, creating it only when absent. The block is appended so it can be removed byte for byte (the file's own line ending and trailing-newline state are kept), and `agenc rex uninject` deletes `init.lua` only when it is exactly the block inject created. Writes are atomic (temp file and rename, existing mode kept). An `agenc.lua` without AgenC's header is never overwritten or deleted. A symlinked `init.lua` is never written through: inject proceeds only when the link's target already holds the block, and otherwise prints the block to add by hand; a symlinked config directory is followed. `agenc rex uninject` removes the config directory only when it is a real, empty directory, never a symlinked one. After installing, `rex config check` runs on `init.lua`; an error puts both files back and nothing is reloaded. Outside the test environment inject then runs `rex config reload` and reads `rex keymap` to confirm the server reads this `init.lua` and has bindings from `agenc.lua`. Under `AGENC_TEST_ENV` both commands refuse any `init.lua` outside `$AGENC_DIRPATH` and never reload. The config commands that refresh tmux keybindings (`config set`/`unset` of the palette key, `config paletteCommand add`/`update`/`rm`) also call `rex.RefreshIfInstalled`, which acts only when the block is already installed. It regenerates only the bindings: the agenc path, `PATH` and `AGENC_DIRPATH` are read back from the installed `agenc.lua` (refusing if they cannot be parsed, or if `AGENC_DIRPATH` names another AgenC directory), so only an explicit `agenc rex inject` re-pins the binary Rex executes. Both commands refuse a marker block that is not exactly one intact copy (duplicated, partial or edited), and a relative `REX_CONFIG`. A failed inject removes every directory it created.

When adding new palette commands or keybindings that invoke CLI commands needing pane or session context, ensure both `AGENC_CALLING_PANE_ID` and `AGENC_CALLING_SESSION_NAME` are available in the execution environment. For display-popup commands, this means injecting both via `-e` flags. The keybinding generator (`internal/tmux/keybindings.go`) and palette dispatch (`cmd/tmux_palette.go`) handle this automatically.

**Source-driven UI dispatch for mission creation.** When a CLI command creates a new mission, the `source` field on `CreateMissionRequest` doubles as the dispatch key for the new mission's UI affordance at spawn time:

| `source` | UI affordance | Driver |
|----------|---------------|--------|
| `"mission"` | Mirror parent's tmux link-set: server looks up the parent mission's pane via `source_id`, reads its linked sessions from the backend (`linkedPaneSessions`), and links the child's pool window into every session the parent currently appears in. | A Claude agent running inside another mission |
| `"cron"` | Pool-only | launchd-fired cron job |
| `""` (empty) | Single session from `tmux_session` field (the legacy user-terminal path) | User typing `agenc mission new` in their own tmux shell |

The CLI auto-populates `source="mission"` and `source_id=$AGENC_MISSION_UUID` whenever it detects it is running from inside a mission (`cmd/mission_new.go:runMissionNew`). The calling agent does not need to opt in — the CLI cannot forget. Explicit `--source=X` overrides the auto-detection (e.g., a cron firing from a mission context).

`source`/`source_id` are persisted to the `missions` table as durable provenance: every mission-spawned child carries a permanent pointer back to its parent. UI affordance and provenance ride the same field by design.

The "calling session" concept does not apply to mission-originated CLI calls: a mission has no single "calling session" because its pane can be linked into multiple sessions simultaneously. The parent's link-set is the replacement.

### Tmux title reconciliation

The server provides an idempotent function (`internal/server/tmux.go`) that examines all available data for a mission and converges the tmux window to the correct title. It can be called from any context — the custom-title loop, the auto-summary loop, or a mission switch — and always produces the same result for the same input state.

**Title priority chain** (highest to lowest):

1. Active session's `custom_title` (from Claude's `/rename`, stored in the `sessions` table)
2. Active session's `agenc_custom_title` (user-set via `agenc mission rename` CLI, stored in the `sessions` table)
3. Active session's `auto_summary` (generated by the auto-summary loop from the first user prompt via Haiku)
4. Repo short name (extracted from the mission's `git_repo` field)
5. Mission short ID (fallback)

The "active session" is the most recently updated session for the mission, determined by `GetActiveSession` which queries by `mission_id` ordered by `updated_at DESC`.

**Guards:**

- **Sole-pane check (tmux only)** — only renames the window if the mission's tmux pane is the sole pane in its window. Avoids renaming shared windows (e.g., when the user has split panes). The Rex backend skips this check: a Rex label belongs to the window, and declining would freeze the status emoji once the window is split.

Titles are truncated to 30 characters (with ellipsis) before applying.

### Heartbeat system

Each wrapper sends a heartbeat to the server on a fixed interval via the `/heartbeat` endpoint (`internal/wrapper/wrapper.go:writeHeartbeat`). The heartbeat payload includes `pane_id` and, if the user has submitted any prompts this session, `last_user_prompt_at`. The server uses heartbeat staleness to determine which missions are actively running and should have their repos included in the sync cycle (`internal/server/template_updater.go`).

The `last_user_prompt_at` column tracks when the user last submitted a prompt to the mission's Claude session. It is updated immediately by the `/prompt` endpoint on each `UserPromptSubmit` event, and also included in heartbeat payloads as a consistency backstop after server restarts. Unlike `last_heartbeat`, which stops updating when the wrapper exits, `last_user_prompt_at` persists indefinitely and reflects true user engagement.

The mission attach picker sorts using a three-tier scheme (`cmd/mission_sort.go`): missions with `claude_state == "needs_attention"` float to the top, then by `last_user_prompt_at` descending (nil sorts last), then by `COALESCE(last_heartbeat, created_at)` descending. The `claude_state` is queried from running wrappers at picker time, not persisted to the database.

### Repo library

All repos are cloned into a shared library at `$AGENC_DIRPATH/repos/github.com/owner/repo/`. Missions copy from this library at creation time rather than cloning directly from GitHub.

The server keeps the library fresh by fetching and fast-forwarding on a fixed interval. The wrapper contributes by watching `.git/refs/remotes/origin/<branch>` for push events — when a mission pushes to its repo, the wrapper immediately force-updates the corresponding library clone so other missions get the changes without waiting for the next server cycle (debounced).

Missions are denied write access to the repo library directory via an injected `Edit` deny permission in settings.json (`internal/claudeconfig/overrides.go`); the canonical `Edit` verb covers all file-editing tools (Write/Edit/NotebookEdit). Read access is intentionally left allowed so agents can explore code in other repos without spawning a new mission.

### 1Password secret injection

When a mission's `agent/.claude/secrets.env` file exists, Claude is launched via `op run --env-file secrets.env --no-masking -- claude [args]`. The 1Password CLI resolves vault references (e.g., `op://vault/item/field`) into actual secret values and injects them as environment variables. If `secrets.env` is absent, Claude launches directly without `op`.

Implemented in `internal/mission/mission.go:buildClaudeCmd` and `internal/wrapper/wrapper.go:buildHeadlessClaudeCmd`.

### Config auto-sync

The `$AGENC_DIRPATH/config/` directory can optionally be a Git repo. The server's config auto-commit loop (`internal/server/config_auto_commit.go`) checks on a fixed interval: if there are uncommitted changes, it stages all, commits with a timestamped message, and pushes (skipping push if no `origin` remote exists). This keeps agent configuration version-controlled without manual effort.

### Shell PATH resolution at start

The server must find `claude` and every tool a mission needs however it was started: from a terminal, on demand by the CLI, or by a cron job whose plist carries a short fixed PATH. So right after taking its lock, `Server.Run` starts resolving PATH from the user's own shell (`internal/server/shell_path.go`, using `internal/shellpath`) and carries on starting without waiting.

- **Mode:** `shellPathMode` in `config.yml` (`interactive` by default, `login`, or `off`), read once at start. Unset means `off` under `AGENC_TEST_ENV=1`. A value that cannot be read or is invalid is logged and treated as `off`.
- **Adopt:** on success the server's own PATH becomes the shell's entries followed by any inherited entries the shell lacked, so every later lookup and child process (tmux, and through it every mission) sees it. One line in `server.log` records the mode, shell, adopted PATH and where `claude` resolves. On any failure the inherited PATH is kept and the reason logged.
- **Gate:** resolution closes a ready channel when it finishes, success or not. The users of PATH wait on it, bounded by the shell timeout plus a margin: building a mission wrapper command (spawn, resume, reload all go through `buildWrapperResumeCmd` in `internal/server/missions.go`), the auto-summary loop before its first cycle (it runs `claude`), and every cron sync (start-up, config watcher, cron endpoints). The cron endpoints wait before taking the cross-process config lock, never while holding it. The start-up cron sync runs in a goroutine so it never delays serving, and is skipped if the server is shutting down. All cron syncs are serialised and each reads the cached config under that serialisation. The config watcher reads `config.yml` and stores it in the cache outside that serialisation, so in a narrow window it can store, and then sync, a config older than one a cron endpoint just wrote; the endpoint's write fires the watcher again, and the newer config is synced about 500ms later. A server built without `Run` (most unit tests) has no channel and never waits.
- **Clean start:** the shell runs in `$HOME` with the server's environment but PATH reset to `/usr/bin:/bin:/usr/sbin:/sbin`, because login shells keep inherited PATH entries; its stderr is discarded and errors carry only the failure kind and exit status.
- **Cron plists:** the cron syncer gets the shell's own PATH (resolved from that clean start), not the merged one, so a PATH a cron-forked server inherited from a plist is never written back into plists, and a project directory on the server's PATH never reaches every cron.

### Cron scheduling

Cron jobs are defined in `config.yml` under the `crons` key. Each cron has a UUID (`id` field) for stable identity. The server syncs cron configuration to macOS launchd plists in `~/Library/LaunchAgents/`.

**Architecture:**
```
config.yml → fsnotify → server → cron syncer → launchd plists → launchd → agenc mission new --headless
```

The server's cron syncer (`internal/server/cron_syncer.go`, `internal/launchd/`) handles synchronization:

**Plist management:**
- Each cron job generates a plist file: `agenc-cron.{cronUUID}.plist` (UUID-based naming prevents collision and enables reliable reverse lookup)
- Plists contain `StartCalendarInterval` scheduling directives parsed from cron expressions
- Plists set HOME, USER and PATH (plus `AGENC_DIRPATH` in a non-default namespace). PATH is the user's shell PATH resolved at server start, or the fixed list `/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin` when that resolution failed or is off
- Enabled crons: plist is written and loaded into launchd
- Disabled crons: plist is unloaded from launchd (but file remains)
- Deleted crons: plist is unloaded and file is deleted
- Crons without a UUID are skipped with a warning
- **Content-comparison optimization:** the syncer generates plist XML in memory and compares it byte-for-byte against the existing file on disk (`bytes.Equal`). Writes and launchd reloads are skipped when content is unchanged. When content differs, the syncer writes the new file, unloads the old job, and reloads. This avoids unnecessary macOS notification popups from launchctl load/unload on every sync. If launchd refuses the unload or it otherwise fails, it removes the job by label instead and waits until launchd has dropped it before loading the new file, because launchd refuses a load while the old job is still exiting.

**Sync triggers:**
- On server startup: full sync of all crons
- On `config.yml` change: incremental sync (debounced)
- Orphan cleanup: on each sync, scans `~/Library/LaunchAgents/` for `agenc-cron.*` plist files whose UUID is not in config and removes them (unload + delete). Also removes legacy `agenc-cron-*` plists from the pre-UUID naming scheme.

**Execution flow:**
1. launchd triggers at scheduled time
2. Invokes `agenc mission new --headless --source cron --source-id <cronUUID> --source-metadata '{"cron_name":"<name>"}' --prompt <prompt> [repo]`
3. Server creates a normal mission with generic source tracking columns
4. After spawn, the server inserts a `cron.triggered` notification with `mission_id` pointing at the new mission so the Notification Center picker can find and attach to it. Skipped when the cron's `notificationsEnabled` is false (default true). Applies to both scheduled and manual `agenc cron run` triggers — the per-cron opt-out is universal across trigger modes.
5. Mission runs in a tmux pool window like any other headless mission
6. Standard 30-minute idle timeout applies (JSONL ModTime-based)

**Key behaviors:**
- **Cron missions are normal missions** — no special lifecycle, timeout, or cleanup. Users can attach/detach them like any other mission.
- **Generic source tracking** — missions have `source`, `source_id`, and `source_metadata` columns instead of cron-specific columns. `source=cron`, `source_id=<UUID>`, `source_metadata={"cron_name":"<name>"}`.
- **Per-mission Claude args** — missions carry a `claude_passthrough_args` JSON array holding verbatim argv for any Claude flag at all, model and effort included. It outranks the `claudeArgs` config chain by coming after it. A JSON column rather than a column per flag so a new Claude flag needs no migration and no AgenC change whatsoever. See "Claude arg resolution at spawn time".
- **Per-mission environment** — missions also carry a `claude_env` JSON object holding environment variables for that mission's Claude process, set with `agenc mission new --env NAME=VALUE`. This is a third channel rather than part of the args, because it does not reach Claude's command line at all: it exists so that marking a session (for a hook to recognise) does not require `--settings`, which would replace AgenC's operational overlay wholesale. See "The per-mission environment channel".
- **Scheduling reliability** — launchd handles scheduling, survives server restarts
- **Cron expression support** — basic expressions only (`minute hour day month weekday`), no `*/N` syntax
- **Plist logs** — single appending log file per cron at `$AGENC_DIRPATH/logs/crons/<cronID>.log` (captures `agenc mission new` stdout/stderr for diagnosing launch failures)


Data Flow: Mission Lifecycle
-----------------------------

### Creation (`agenc mission new`)

1. CLI ensures the server is running and a config source repo is registered
2. Resolves the git repo reference (URL, shorthand, or fzf picker) and ensures it is cloned into the repo library
3. Creates a database record — generates UUID + 8-char short ID, records the git repo name and optional cron association
4. Creates the mission directory structure: copies the repo from the library — APFS copy-on-write clones on macOS (plain per-file copies on non-cloneable filesystems), with rsync used on other platforms or when cp errors
5. Server-side, seeds the mission's agent-dir trust entry (`projects["<agentDir>"].hasTrustDialogAccepted=true`, plus the repo's `trustedMcpServers`) into the real `~/.claude.json` (or `$CLAUDE_CONFIG_DIR/.claude.json` when set) under a mutex, via atomic temp-file+rename with verify-retry — so the first Claude in the mission does not hit a blocking trust dialog (State Y; see "Trust seeding" under Key Architectural Patterns)
6. Creates a `Wrapper` and calls `Run` or `RunHeadless` depending on flags

### Running

1. Wrapper writes PID file, starts socket listener
2. Wrapper writes the operational-settings file, then spawns Claude (with 1Password wrapping if `secrets.env` exists), passing `--settings <op-settings file>` followed by the merged Claude args (the `claudeArgs` config chain, then `claude_passthrough_args`). Sets the mission's own `claude_env` variables with any name in `config.ProtectedEnvVars` dropped, then re-applies AgenC's own protected variables on top (in that order, so AgenC's value wins a name collision); does **not** set `CLAUDE_CONFIG_DIR` (State Y); injects `CLAUDE_CODE_OAUTH_TOKEN` only when a token file is present
3. Background goroutines start: heartbeat writer (sends heartbeats to server), remote refs watcher
4. Claude hooks send state updates to the wrapper socket (`claude_update` commands); the wrapper uses these for idle detection, conversation tracking, deferred restarts, tmux pane coloring, and recording prompts via the server
5. Main event loop blocks until Claude exits or a signal arrives
6. Server concurrently syncs the mission's repo while the heartbeat is fresh

### Stopping

- **User-initiated** (`agenc mission stop`): reads PID file, sends SIGINT to wrapper, wrapper forwards to Claude, waits for exit, cleans up PID file
- **Natural exit**: Claude exits on its own (e.g., user types `/exit`), wrapper detects via `cmd.Wait()`, cleans up
- **Headless timeout**: context cancellation triggers SIGTERM to Claude, then SIGKILL after a grace period

### Resuming (`agenc mission resume`)

1. Creates a new `Wrapper` and calls `Run(isResume=true)`
2. If the previous wrapper recorded a conversation (via the `hasConversation` flag from idle detection), spawns `claude -c` to resume the last conversation; otherwise spawns a fresh Claude session
3. The wrapper re-enters the same running lifecycle: PID file, background goroutines, event loop


Failure Modes
-------------

**Server dies while missions are running.** Missions are unaffected — each wrapper is an independent process. The repo library stops syncing and cron jobs stop scheduling. Restarting the server (`agenc server start`) restores both. The cron scheduler adopts orphaned headless missions on startup.

**Agenc directory removed under running missions.** Each wrapper notices its mission directory is gone within one heartbeat interval, stops its Claude child and exits. A test-environment server exits within 15 seconds (see the test-env shutdown loop); a production server does not watch for this. The server's only removal of a mission directory is `mission rm`, which stops the wrapper first, so in practice this path is reached when a whole throwaway agenc directory is deleted (KEV-79). A wrapper waiting on its press-Enter prompt after a failed Claude exit abandons the prompt too.

**Wrapper crashes or is killed.** Claude continues running as an orphaned process (it is a child process, but not monitored). The PID file becomes stale. The heartbeat stops updating, so the server drops the mission from its repo sync set once the heartbeat goes stale. A subsequent `agenc mission stop` will detect the stale PID.

**Repo fetch fails.** The server logs the error and moves on to the next repo. The failed repo retries on the next 60-second cycle. Missions already running are unaffected since they have their own copy.

**Database is locked.** SQLite is configured with max connections = 1. Only the server process accesses the database, so contention is limited to concurrent HTTP request handlers. If a long-running transaction blocks others, they wait (SQLite's default busy timeout applies).

**Claude crashes mid-mission.** The wrapper detects the exit via `cmd.Wait()`, cleans up the PID file, and exits. The mission can be resumed with `agenc mission resume` if a conversation was recorded.


Database Schema
---------------

### `missions` table

| Column | Type | Description |
|--------|------|-------------|
| `id` | TEXT (PK) | Full UUID |
| `short_id` | TEXT (UNIQUE) | First 8 characters of UUID, for user-friendly display |
| `git_repo` | TEXT | Canonical repo name (`github.com/owner/repo`), empty for blank missions |
| `config_commit` | TEXT | Legacy: shadow-repo HEAD hash from the old snapshot-rebuild path (State X). Vestigial under State Y — pending removal in a later cleanup (nullable) |
| `status` | TEXT | `active` or `archived` |
| `prompt` | TEXT | First user prompt, cached for listing display |
| `last_heartbeat` | TEXT | Last wrapper heartbeat timestamp (RFC3339, nullable) |
| `last_user_prompt_at` | TEXT | Last user prompt submission timestamp (RFC3339, nullable). Updated immediately by `/prompt` endpoint and also included in heartbeat payloads for crash recovery. Persists after wrapper stops. Used for three-tier picker sorting. |
| `session_name` | TEXT | User-assigned or auto-generated session name |
| `session_name_updated_at` | TEXT | When `session_name` was last updated (nullable) |
| `cron_id` | TEXT | UUID of the cron that spawned this mission (nullable) |
| `cron_name` | TEXT | Name of the cron job (nullable, used for orphan tracking) |
| `unattended` | INTEGER | Whether nobody is expected to be at the mission's terminal: 1 for cron and headless missions, 0 for one a person started (nullable; rows predating the column are NULL and are classified by `source`) |
| `tmux_pane` | TEXT | Tmux pane ID where the mission wrapper is running (nullable, cleared on exit) |
| `prompt_count` | INTEGER | Total number of user prompt submissions, incremented by `UserPromptSubmit` hook |
| `last_summary_prompt_count` | INTEGER | Value of `prompt_count` when the AI summary was last generated. The server re-summarizes when `prompt_count - last_summary_prompt_count >= 10` |
| `ai_summary` | TEXT | (Legacy, unused) Previously held AI-generated mission descriptions |
| `created_at` | TEXT | Mission creation timestamp (RFC3339) |
| `updated_at` | TEXT | Last update timestamp (RFC3339) |

**Indices:**

| Index | Columns | Description |
|-------|---------|-------------|
| `idx_missions_short_id` | `short_id` | Enables O(1) mission resolution by short ID |
| `idx_missions_activity` | `last_heartbeat DESC` | Optimizes heartbeat-based queries (repo sync, idle timeout) |
| `idx_missions_tmux_pane` | `tmux_pane` (partial, WHERE tmux_pane IS NOT NULL) | Speeds up pane-to-mission resolution for tmux keybindings |
| `idx_missions_summary` | `status, prompt_count, last_summary_prompt_count` | Improves performance of server's summary eligibility query |

### `sessions` table

| Column | Type | Description |
|--------|------|-------------|
| `id` | TEXT (PK) | Session UUID (matches the JSONL filename stem) |
| `mission_id` | TEXT (FK) | References `missions(id)` with `ON DELETE CASCADE` |
| `custom_title` | TEXT | User-assigned title from Claude's `/rename`, extracted from JSONL `custom-title` entries |
| `agenc_custom_title` | TEXT | User-assigned title from `agenc mission rename` CLI command |
| `auto_summary` | TEXT | AI-generated session description from the first user prompt, produced by the auto-summary loop via Claude Haiku |
| `known_file_size` | INTEGER | File size of the session's JSONL file (nullable). Written by the file watcher; consumed by the custom-title, auto-summary, and search-indexer loops to detect new bytes. |
| `last_custom_title_scan_offset` | INTEGER | Byte offset up to which the custom-title loop has scanned for `custom-title` metadata. Advanced atomically with any `custom_title` write — on failure the offset stays put so the session is retried on the next cycle. |
| `last_auto_summary_scan_offset` | INTEGER | Byte offset up to which the auto-summary loop has scanned for the first user message. Advanced atomically with `auto_summary` only when Haiku succeeds — Haiku failures leave the offset untouched so the session is retried on the next cycle. |
| `last_indexed_offset` | INTEGER | Byte offset up to which the search indexer has read. Advanced atomically with FTS5 inserts in a single transaction. |
| `created_at` | TEXT | Session creation timestamp (RFC3339) |
| `updated_at` | TEXT | Last update timestamp (RFC3339) |

**Indices:**

| Index | Columns | Description |
|-------|---------|-------------|
| `idx_sessions_mission_id` | `mission_id` | Enables efficient lookup of all sessions belonging to a mission |

### `cron_monitor_state` table

| Column | Type | Description |
|--------|------|-------------|
| `cron_id` | TEXT (PK) | UUID of the cron, matching `crons.<name>.id` in `config.yml` |
| `first_seen_at` | TEXT | When the cron health loop first observed this cron enabled (RFC3339). The reference point for a cron that has never run, and what stops a cron created this afternoon from reading as overdue since this morning |
| `quiet_notified_at` | TEXT | When the user was told this cron had gone quiet (RFC3339, nullable). NULL means the cron is not currently reported quiet; it is cleared when the cron produces a mission again so a later relapse earns a fresh note |
| `last_launch_at` | TEXT | The most recent scheduled launch the cron health loop has seen (RFC3339, nullable), copied from missions each cycle so it survives the nightly mission prune. Hand-triggered runs do not count |
| `missed_fire_checked_through` | TEXT | The latest scheduled fire time already judged for a missed firing (RFC3339, nullable). Each fire time is judged once, which keeps one missed firing to one `cron.missed` note. NULL until the loop starts watching the cron, when it is set to the current time so earlier fires are never judged |

Rows exist only for crons the monitor currently watches. A cron that is deleted or disabled has its row removed, which is what starts its clock fresh if it is later re-enabled.

SQLite is opened with max connections = 1 (`SetMaxOpenConns(1)`) due to its single-writer limitation. Only the server process opens the database; the CLI and wrapper access data exclusively through the server's HTTP API. Migrations are idempotent and run on every database open.
