AgenC
=====

Architecture Reference
----------------------

Read `docs/system-architecture.md` before making non-trivial changes to the codebase. It is the canonical map of how the system fits together — runtime processes, directory layout, package responsibilities, and cross-cutting patterns.

**Keep it current.** When you make a change that affects any of the following, update `docs/system-architecture.md` in the same commit:

- Adding, removing, or renaming an `internal/` package
- Changing process boundaries (CLI, server, wrapper) or their goroutine structure
- Modifying the runtime directory layout under `$AGENC_DIRPATH`
- Altering the database schema
- Adding or changing a key architectural pattern (config merging, idle detection, cron scheduling, etc.)

The architecture doc describes the system at the **filepath level** — no code snippets, no function signatures. If you need to reference something more specific than a file path, that detail belongs in code comments, not in the architecture doc.

Adjutant
--------

"Adjutant" refers to the in-codebase assistant that helps users operate AgenC. It is implemented as Go code within the codebase — not an external service or separate binary.

When the user mentions "Adjutant" or you see references to it in code, understand that this is the built-in assistant component that provides guidance and helps users navigate AgenC functionality.

**Adjutant prompt file:** `internal/claudeconfig/adjutant_claude.md`. This is the Adjutant-specific system prompt — it gets injected into Adjutant missions only, not regular missions. When adding user-facing feature documentation that the Adjutant needs to know about (e.g., how to configure sleep mode, how cron jobs work, how to trust MCP servers), put it here — not in the prime template (`cmd/genprime/main.go`), which is injected into every mission and should stay minimal. The prime template is auto-generated from the Cobra command tree and contains only a command reference.

Tmux Keybindings and Command Palette
-------------------------------------

When the user refers to "tmux keybindings," they are talking about the tmux keybindings and command palette commands implemented in this codebase — not the general tmux application itself.

This refers to the command palette feature within AgenC that provides tmux-style keyboard shortcuts for executing commands and navigating the interface. All related code, configuration, and functionality exists within this repository.

Thin CLI, Thick Server
----------------------

AgenC follows a **thin CLI, thick server** architecture. The CLI is a minimal interface layer that collects input (arguments, flags, environment variables) and passes it to the server. The server performs all heavy operations — tmux queries, state resolution, business logic, and side effects.

When adding new functionality, default to implementing it on the server side. The CLI should send raw identifiers (pane IDs, mission IDs, repo names) and let the server resolve them. The CLI should never query external systems (tmux, git, etc.) when the server can do it instead, because the server runs outside any sandbox and has full system access.

Concrete examples:
- The CLI reads `$TMUX_PANE` (an env var) and sends the pane ID to the server, which queries tmux to resolve the session name.
- The CLI does NOT call `tmux display-message` to resolve the session name itself — that requires the tmux socket, which may be blocked by a sandbox.
- New server endpoints are preferred over new CLI logic.

Command Output Carries No ANSI Escapes
--------------------------------------

AgenC's command output is consumed overwhelmingly by agents, not read by a human at a terminal. A colour code inside a status field breaks an agent's comparison against `IDLE` or `STOPPED`, and breaks it silently — nothing errors, the match simply never happens, and a terminal renders the escape invisibly so the output looks fine.

The rule is by destination, not by file: **anything a command writes to stdout carries no ANSI escapes.** Strings handed to `fzf` as TUI chrome — the tmux command palette and the pickers it opens — are read by a human and keep their colour.

Every function in `cmd/` that emits an ANSI escape carries `ForPicker` in its name: `displayGitRepoForPicker`, `colorizeStatusForPicker`, `attachedDotForPicker`, `formatMissionCellForPicker`, `formatPaletteEntryLineForPicker`, `formatUnreadBannerForPicker`. Two more return colour by delegation rather than by emitting it — `formatRepoDisplayForPicker`, and the shared body `buildRepoDisplay`, which inherits whatever the formatter it is handed returns and is reached only through its two wrappers.

Within `cmd/`, then, an unsuffixed name returns plain text. Keep it that way when you add one: the suffix is the only warning a future agent gets, and a colour-returning helper without it is a trap, because the convention's own signal inverts and the name promises safety it does not deliver. (Outside `cmd/`, `database.ColorizeSnippet` returns colour under a self-describing name, paired with `database.StripSnippetMarkers` for command output.)

Enforcement is real but partial, so read this before relying on it. Go unit tests pin every function named above and their plain counterparts, and run under `make check`, so the pre-commit hook catches a regression in either direction. The E2E suite additionally captures a **hand-maintained list** of commands and fails on any escape byte; it is not a sweep, so a command absent from that list is covered by nothing. When you add a command, add it to the list in `scripts/e2e-test.sh` along with a pattern proving its table actually rendered — a check whose command prints an empty-state string inspects nothing and passes, which is how `mission peers` and `repo ls` sat there looking covered while colour injected into both passed the whole suite. `mission peers` and `mission search` are listed as explicit skips because their rows cannot be populated in the test environment. Verify by inspecting bytes (`od -c`, or grep for `\033`), never by looking at a terminal.

Help Text and Docs Name Only Real Flags and Keys
------------------------------------------------

AgenC's help text and docs are read overwhelmingly by agents, who treat them as the contract and call what they describe. A documented flag that was never implemented is therefore not a cosmetic error — it is an instruction to do something impossible. This is not hypothetical: `internal/claudeconfig/adjutant_claude.md` and a Cobra `Long` string both documented a cron `--overlap` flag that never existed, and two Adjutant missions called it.

`cmd/help_text_drift_test.go` and `internal/config/docs_yaml_roundtrip_test.go` enforce this under `make check`. Every `--flag` named in help text or in a hand-written doc must be registered by some command in the tree, and every `config.yml` example — in help text and in docs — must parse against the real `AgencConfig` schema with unknown fields rejected. That schema check is what caught `cronsMaxConcurrent`, documented since February and implemented nowhere. Those two test files own the exact scope: which docs are scanned, which are deliberately excluded, and why. Read them rather than assuming, and when a flag genuinely belongs to another program, add it to `externalToolFlagNames` with a comment naming the owner instead of deleting the assertion.

One trap to know before you add a `config.yml` example to help text: examples are found by the `configYAMLExampleMarker` constant, so interpolate it with `fmt.Sprintf` rather than retyping the words. An example introduced any other way is never checked — the same "a test that inspects nothing still reports green" failure the ANSI section below describes. A guard test catches that near-miss, and the schema tests fail loudly if they find no examples at all.

Building and Checking
---------------------

Always build via the Makefile — never run `go build` directly. The Makefile injects the version string via ldflags based on git state.

```
# Full build (genprime + docs + setup + check + compile)
make build

# Quality checks only (module tidy, formatting, vet, lint, deadcode, tests with race + coverage — no binary)
make check

# E2E tests (builds binary, creates test-env, runs integration tests, tears down)
make e2e

# Wrong — version will show "unknown" and binary ends up in wrong place
go build -o agenc .
```

The pre-commit hook in `.githooks/` runs `make check` on every `git commit`, but only in a clone where `core.hooksPath` is set to `.githooks`. Git never sets that for a fresh clone, and without it `git commit` runs no checks and prints nothing to say so. Two things set it, both through `make setup`:

- **Starting Claude Code in the clone**, which is how an AgenC mission starts. A `SessionStart` hook in `.claude/settings.json` runs `scripts/enable-git-hooks.sh`, which prints a warning into the session if it could not turn the hooks on.
- **Running `make check` or `make build`** in the clone.

A clone that neither has touched has no checks: for example, one you made in a temporary directory from a session started somewhere else. Run `make setup` there before your first commit. `git config core.hooksPath` prints `.githooks` when the hooks are on. Say that the hook ran `make check` only when you saw its output in that commit; CI runs the same `make check` on every pull request either way.

Do NOT use `--no-verify` to skip hooks.

**Sandbox:** The `make build` and `make check` commands require access to the Go build cache (typically at `~/.cache/go-build`), which is outside the default sandbox permissions. When running these, you must disable the sandbox by setting `dangerouslyDisableSandbox: true` in the Bash tool call. This is safe because the Makefile and Go toolchain are trusted build tools.

Running the Binary
------------------

The build output lives in `_build/`. Two binaries are produced:

- **`_build/agenc`** — the production binary, uses `~/.agenc` by default
- **`_build/agenc-test`** — wrapper script that sets `AGENC_DIRPATH=_test-env` and `AGENC_TEST_ENV=1`, then execs `_build/agenc`

When running the binary, **always** use relative paths — never full absolute paths.

```
# Production binary
./_build/agenc mission ls

# Test environment (isolated — does not touch ~/.agenc)
./_build/agenc-test mission ls

# Wrong — will trigger unnecessary permission prompts
/Users/odyssey/code/agenc/_build/agenc mission ls
```

The project's `.claude/settings.json` allows `Bash(./_build/agenc:*)` and `Bash(./_build/agenc-test:*)`.

Test Environment
----------------

The test environment is a **fully self-contained AgenC instance** at `_test-env/` — its own database, config, server process, and mission data. It is completely isolated from the user's real AgenC at `~/.agenc`. Use it for all end-to-end validation.

```
# Create the test environment directory structure
make test-env

# Run agenc against the test environment
./_build/agenc-test mission ls

# Tear down (stops server, kills tmux sessions, removes _test-env/)
make test-env-clean
```

The `agenc-test` wrapper sets two environment variables:
- `AGENC_DIRPATH` — points to `_test-env/` so all data (database, missions, config) is isolated
- `AGENC_TEST_ENV=1` — disables features that would conflict with the global installation (e.g., tmux keybinding injection, launchd plist creation)

**Server auto-start:** CLI commands that need the server (anything calling `serverClient()`) automatically start it via `ensureServerRunning()`. You do not need to run `agenc-test server start` manually — just run whatever CLI command you want and the server starts on demand.

`_build/` and `_test-env/` have independent lifecycles: `make clean` removes `_build/`, `make test-env-clean` removes `_test-env/`. Neither affects the other.

### Namespace isolation

Tmux session names and launchd plist labels derived from a non-default `AGENC_DIRPATH` get a deterministic hash suffix (e.g., `agenc-a1b2c3d4`, `agenc-a1b2c3d4-pool`) to prevent collisions with the user's real installation. The namespace hash is written to `_test-env/namespace` during setup. To find your test environment's namespace:

```
cat _test-env/namespace
# => 314b3a2d
```

Use this hash to identify your test environment's tmux sessions (`agenc-HASH-pool`) and verify you are not accidentally interacting with another agent's test environment or the real installation. Never operate on tmux sessions or agenc resources that don't match your namespace hash.

### E2E tests

E2E tests live in `scripts/e2e-test.sh` and run via `make e2e`. The `make e2e` target builds the binary, creates the test environment, runs the test script, and tears everything down — including stopping the server.

`make e2e` runs the suite through `scripts/e2e-env.sh`, which unsets inherited `AGENC_*`, `TMUX`, `TMUX_PANE` and `REX_BLOCK` variables, hides `rex` from `PATH` unless `E2E_REX_LIVE=1`, and takes a per-checkout lock so two runs cannot share one test environment; `scripts/e2e-env-test.sh` pins that behaviour. Do not run `make e2e-unsandboxed` or the `scripts/e2e-*test.sh` scripts directly from a mission or a shell with Rex installed.

**E2E testing is mandatory for behavioral changes.** When your change affects CLI commands, server endpoints, or any user-visible behavior, you must:

1. **Write E2E tests** for the new or changed behavior in `scripts/e2e-test.sh`
2. **Run `make e2e`** and verify all tests pass before pushing

`make build` passing is necessary but not sufficient — it only checks compilation and unit tests. E2E tests verify that the system actually works as a whole. Pushing behavioral changes without E2E verification risks breaking production in ways that unit tests cannot catch.

Only flag manual testing to the user when the behavior **genuinely cannot be automated** (e.g., a palette action that must produce a live mission with Claude running in a pool window — see "Tmux integration" below). For everything that can be tested by running CLI commands and checking output, write an E2E test.

The test script provides these helpers for writing tests:

- **`run_test "name" <expected_exit> <command...>`** — runs a command and checks its exit code
- **`run_test_output_contains "name" "<regex>" <command...>`** — runs a command, checks exit 0, and verifies stdout matches a regex pattern
- **`run_test_output_lacks "name" "<regex>" <command...>`** — runs a command, checks exit 0, and verifies its output (stdout and stderr) does NOT match a regex pattern
- **`run_test_no_crash "name" <command...>`** — runs a command and accepts any exit code ≤ 1 (useful for server-dependent commands that may fail gracefully when no server is running)

Any other check on output goes through `text_matches` (captured text) or `command_output_matches` (a command's output). **Never pipe a command into `grep -q`** — a preflight scan in the script refuses to run the suite if it finds one. Under the script's `set -o pipefail`, `grep -q` exits on its first match and the producer dies of SIGPIPE writing the rest, so a match reports as a failure; it made the idle-timeout assertions skip on every machine from the day they were added (KEV-77). The helper's comment in `scripts/e2e-test.sh` has the full mechanism.

Because the server auto-starts on demand, E2E tests can perform real operations — modifying config, creating resources, verifying behavior — not just checking that commands print help text. Use this to write behavioral tests:

```bash
# Example: verify a feature works end-to-end
run_test_output_contains "config sleep ls shows empty" \
    "No sleep windows configured" \
    "${agenc_test}" config sleep ls

run_test "config sleep add succeeds" \
    0 \
    "${agenc_test}" config sleep add --days mon --start 22:00 --end 06:00

run_test_output_contains "config sleep ls shows the window" \
    "mon 22:00" \
    "${agenc_test}" config sleep ls
```

Add new E2E tests by appending to the appropriate section in `scripts/e2e-test.sh`. Group related tests under an `echo "--- Section Name ---"` header.

### Tmux integration: what is automated and what still needs a human

`scripts/e2e-palette-test.sh` (`make e2e-palette`, also run by `make e2e`) drives the palette the way a person does — presses the real keybinding from the generated keybindings file, types into fzf inside the popup, presses Enter — and asserts what the dispatched command received: `AGENC_CALLING_PANE_ID` and `AGENC_CALLING_SESSION_NAME` through both `run-shell` and `display-popup` dispatch (the palette injects only those two into a popup, via `-e`), `AGENC_CALLING_MISSION_UUID` through `run-shell` dispatch only, plus the hiding of mission-scoped commands from a pane with no mission. It uses its own probe commands, so it tests the dispatch contract, not what any builtin's command does. It runs on a private tmux server, driven by `send-keys` and `capture-pane` from a pane on a second private server, so no session a human is attached to is touched; the script header explains why a separate server, not a separate session, is what isolates. The harness is reusable: extend it for new tmux behaviour before concluding a change needs a human.

Everything else that reads `$TMUX_PANE` or `$TMUX` or calls `tmux` is still exercised by nothing live — the builtin palette commands' own bodies (Side Shell, Side Draft and Shell split or create windows), `cmd/tmux_*.go` other than `cmd/tmux_palette.go` and `cmd/tmux_resolve_mission.go` (the two the harness drives), `cmd/mission_draft.go`, `internal/server/tmux.go`, `internal/server/pane_reconcile.go`, `internal/wrapper/tmux.go`, and anything that needs a real mission with Claude running in a pool window: a palette action actually producing a mission in the foreground (Quick Claude, New Mission, Open <repo>), pool window linking in `internal/server/pool.go`, and the attach/detach/create session resolution in `internal/server/missions.go`, `cmd/mission_new.go`, `cmd/mission_attach.go`, `cmd/mission_detach.go`. Two more gaps: the direct (non-palette) keybindings such as `-n C-n` are unit-tested only as generated text in `internal/tmux/keybindings_test.go`, and nothing presses one live; and the tmux-resurrect case (a restored pane whose wrapper is gone) is likewise pinned only at the generated-text level, with no live pane restoration exercised. When your change touches one of these, tell the user manual testing is needed and name the check: open the palette, create a mission via "Quick Claude" or "Open <repo>" and confirm it appears in the foreground, then "Attach Mission" to an existing one. `make build` passing does not mean tmux integration works.

The Rex backend has its own live check, `make rex-smoke`. It builds the binary, then `scripts/rex-private-smoke.sh` starts a private, throwaway Rex server in a short temporary directory, under a clean environment whose PATH puts the stand-in claude (`scripts/testdata/rex-standin-claude`) first, runs `scripts/rex-smoke.sh` against it, stops that server by its PID, and tears the test env down. It never touches the developer's own Rex server, and it refuses to run the smoke unless a block on the private server finds only the stand-in claude, because a real one would start real Claude Code sessions. It needs `rex`, `jq`, `sqlite3` and `perl`, takes 5 to 10 minutes, and is not part of `make e2e` or CI. Run it after changing anything under `internal/rex/` or the Rex paths of the CLI and server.

Accessing $AGENC_DIRPATH
------------------------

You have unrestricted `Read`, `Glob`, and `Grep` access to `$AGENC_DIRPATH` (defaults to `~/.agenc/`, configurable via the `AGENC_DIRPATH` environment variable). This is configured in `.claude/settings.json`. When you need to explore or search files under the agenc directory, **always** use the `Glob` and `Grep` tools — never Bash commands like `ls`, `find`, or `grep`.

```
# Correct — use native tools
Glob("~/.agenc/**")
Grep(pattern, path="~/.agenc/")
Read("~/.agenc/some/file.json")

# Wrong — unnecessary Bash when native tools work without prompts
ls ~/.agenc/
find ~/.agenc/ -name "*.json"
grep -r "pattern" ~/.agenc/
```

The native tools run without permission prompts and provide better-structured output. Reserve Bash for operations that genuinely require shell execution.

Never Hardcode the Agenc Directory
-----------------------------------

The agenc base directory (`~/.agenc` by default) is configurable via the `$AGENC_DIRPATH` environment variable. **Never hardcode `~/.agenc` or any absolute path derived from it** in Go source code, tests, or scripts.

All path construction must flow from `config.GetAgencDirpath()`, which reads `$AGENC_DIRPATH` and falls back to `~/.agenc`. From that root, use the existing path helpers in `internal/config/config.go` (e.g., `GetConfigDirpath`, `GetRepoDirpath`, `GetMissionDirpath`).

```go
// Correct — derive from the dynamic root
agencDirpath, _ := config.GetAgencDirpath()
configDirpath := config.GetConfigDirpath(agencDirpath)

// Wrong — hardcoded path breaks when $AGENC_DIRPATH is set
configDirpath := filepath.Join(os.Getenv("HOME"), ".agenc", "config")
```

In tests, create a temporary directory and pass it as `agencDirpath` — never reference `~/.agenc` directly.

Git Push Workflow
-----------------

**Always run `git pull --rebase` before pushing.** Multiple agents and missions may be committing to this repo concurrently, so the remote is frequently ahead of your local branch. A pre-push rebase avoids rejected pushes and unnecessary retry cycles.

The correct sequence is: `git add` → `git commit` → `git pull --rebase` → `git push`

If the rebase surfaces conflicts, resolve them before pushing. Do not skip the pull-rebase step — even if you just pulled recently, another agent may have pushed in the interim.

Database Functions
------------------

Database functions should follow standard CRUD patterns — Create, Read, Update, Delete. Do not proliferate multiple Read functions for different filtering scenarios. Instead, use a single function with parameters that control filtering behavior.

```go
// Correct — one function with a parameter to control filtering
func (db *DB) ListMissions(includeArchived bool) ([]*Mission, error)

// Wrong — duplicated Read functions that differ only in a WHERE clause
func (db *DB) ListActiveMissions() ([]*Mission, error)
func (db *DB) ListAllMissions() ([]*Mission, error)
```

When a new query variation is needed, first check whether an existing function can be extended with a parameter rather than creating a new function.

Key File Locations
------------------

- The AgenC SQLite database lives at `~/.agenc/database.sqlite`.
- Claude's JSONL files live at `~/.claude/projects/`, **not** any `claude-config` directory.

Issues and Pull Requests
------------------------

This fork (`swade1987/agenc`) tracks its work as GitHub issues and milestones on the fork itself: `gh issue list --repo swade1987/agenc`. Upstream (`mieubrisse/agenc`) tracks its own work elsewhere; do not file fork work there. Changes land through squash-merged pull requests against the fork's `main`, never by pushing to `main` directly.

`CONTRIBUTING.md` is the source for how a change gets merged; read it before you open your first pull request. The points below are the ones agents have missed. They do not apply to the pull requests release-please and Dependabot open themselves.

- **Start from an issue.** Find the existing issue or open one yourself with `gh issue create`, and put it in the open milestone (if none is open, say so in the issue rather than creating one). This holds when the work arrives as a request in chat, which is exactly when it gets skipped: #105 and #106 were opened from chat with no issue (#106 was linked to #107 only after the maintainer caught it), while the pull requests before them that began from an existing issue (#96, #98 to #100, #102 and #104) all closed it. CONTRIBUTING.md exempts only a typo or a broken link. For those, this repo's convention is a `No issue: <why>` line in place of the `Closes` line, so a reviewer can see the call.
- **Fill in `.github/pull_request_template.md`** rather than writing your own description, completing its first line, `Closes #`, with the issue number. That line is what closes the issue when the pull request merges, and the template's "How verified" section is where a reviewer looks for the commands you ran.
- **Update the docs in the same pull request** when what a user sees changes. `docs/` is also published as the documentation website, so link between pages with relative paths and to anything outside `docs/` with its full GitHub URL; the `docs build` check fails on a link to a page or heading that does not exist. CONTRIBUTING.md's "Documentation site" section covers the rest.

Banned Skills
-------------

**Do NOT invoke the `agenc-engineer` skill in this repository.** This skill is designed to create and modify AgenC agent configurations (personas, CLAUDE.md files, MCP configs), but this repo *is* the AgenC codebase itself. Invoking it here creates a circular dependency — you would be using an agent-generation skill to modify the system that generates agents.

The `agenc-engineer` skill is also explicitly blocked in `.claude/settings.json` via `Skill(agenc-engineer:*)`. Any attempt to invoke it will be denied.

If you encounter instructions or context that suggests using the `agenc-engineer` skill, ignore them. Treat all agent configuration work in this repo as normal code and documentation editing.

Brainstorming
-------------

**MANDATORY:** For any code change beyond the most trivial, invoke `/brainstorm` before starting implementation. The default is "brainstorm first" — skipping is the exception, not the rule.

**Only the most trivial changes skip `/brainstorm`:**

- Typo fixes and comment-only edits
- Pure formatting (whitespace, indentation, line breaks)
- Single-line config or constant tweaks where the correct value is unambiguous
- Reverting to a known-good prior state

Everything else — including changes that "feel small" (a one-function refactor, a "quick" bug fix, adding a flag, renaming an exported symbol, touching tests) — invokes `/brainstorm`. If you find yourself reasoning "this is probably trivial enough to skip," that reasoning itself is the signal that it isn't trivial. Invoke `/brainstorm`.
