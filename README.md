![AgenC — AI work factory](./readme-images/cover.png)

<div align="center">
    <h1>AgenC: the CEO command center for your fleet of Claudes</h1>
</div>

</h1>
  <p align="center">
    AgenC is an AI work factory focused on learning loops.</br>
    </br>
    <b>The idea:</b> Launch tons of parallel Claudes. They stumble. Turn friction → a smarter factory. Repeat.</br>
    </br>
    You spend your time building the factory; the Claudes do the rest.</br>
    </br>
    <a href="#why-agenc">Why AgenC</a>
    |
    <a href="#quickstart">Quickstart</a>
    |
    <a href="#how-it-works">How It Works</a>
    |
    <a href="https://discord.gg/x9Y8Se4XF3">Discord</a>
  </p>
</p>

> **This is a fork of [mieubrisse/agenc](https://github.com/mieubrisse/agenc).** It adds [Rex](https://www.superlogical.com/rex) as a second terminal backend, so you can watch and drive missions from the Rex apps on the Mac and the iPhone. tmux stays the default. The rest of this README applies to both backends; [Run missions in Rex](#7-run-missions-in-rex) covers the switch.

[2026-02-16 demo](https://github.com/user-attachments/assets/feb5506a-2a79-4ffa-826b-82ccee927acf)

Why AgenC
----------
If you're like most people, you use Claude like this:

![](readme-images/common-ai-workflow.png)

Much better is John Rush's philosophy of [Inputs, Not Outputs](https://www.john-rush.com/posts/ai-20250701.html):

![](readme-images/inputs-not-outputs.png)

Each iteration makes all future outputs better.

But it doesn't scale.

The Claudes step on each other, you end up spawning heaps of side Claude windows, juggling the windows becomes a circus, and it's easy to forget what you even started working on.

AgenC tames this chaos. It provides:

- 📦 Claude session isolation in fully independent sandboxes (no Git worktrees, no merge queue - each agent is completely independent!)
- 🎨 Session management and command palette + hotkeys so launching new sessions, switching windows, stopping/resuming sessions, and rolling lessons back into your Claude config is a thought away
- 🔧 Palette customization so your top-used operations are easy
<!-- - 🔁 Cron jobs so your factory can work while you're away -->
- 🔐 1Password secrets injection
- 🏗️ Claude orchestration so one Claude can spawn and coordinate other Claude teammates
- 🤖 An AI assistant that knows how to configure & drive AgenC so you never have to use CLI commands

![](readme-images/agenc-scale-up.png)

And of course, AgenC is built with AgenC.

> ### ⚠️ **ADDICTION WARNING** ⚠️
>
> AgenC feels great to use, like [painting with your mind](https://mieubrisse.substack.com/p/be-rembrandt). But you should know it has a videogame-like addictive quality.
>
> Because it's so easy launch work, you get a "just one more mission" feeling.
> 
> I noticed while building AgenC that it's hard to switch off and go to sleep. My brain would always be buzzing with ideas, and I'd wake up in the middle of the night wanting to launch new work.
>
> Please remember to take breaks and leave sufficient wind-down time before sleep!

Quickstart
-----------

### Prerequisites

- **MacOS** or **Linux** (Ubuntu/Debian)
- **Claude Code** installed and in your PATH

### Install (MacOS)

```bash
brew install swade1987/tap/agenc
```

Use the fully qualified name: Homebrew adds the [swade1987/tap](https://github.com/swade1987/homebrew-tap) tap and builds AgenC from the release's source. This also installs the required dependencies (`gh`, `fzf`, `tmux`).

**Coming from upstream's tap (`mieubrisse/agenc`)?** Switch taps, then restart the AgenC server so it runs the new build:

```bash
brew uninstall agenc
brew untap mieubrisse/agenc
brew install swade1987/tap/agenc
agenc server restart
```

If your `config.yml` sets `defaultModel`, replace it with a `claudeArgs` entry before the restart (see `CHANGELOG.md`): this build refuses to load a config that still sets it, and no mission starts until it loads. Until the restart, AgenC warns `Server is running <old> but CLI is <new>`. Your missions and repos carry over. Going back to upstream's build afterwards is not tested.

### Install (Linux)

Download the `linux` archive for your architecture from the [latest release](https://github.com/swade1987/agenc/releases/latest), unpack it and put `agenc` on your `PATH`. Then install the dependencies:

```bash
sudo apt install gh fzf tmux
```

> **Note:** Cron jobs are not yet supported on Linux. They currently rely on macOS launchd for scheduling.

If you're not logged in to `gh`, use:

```
gh auth login
```

### 1. 🔧 Initialize
The AgenC directory defaults to `~/.agenc`. Override with `AGENC_DIRPATH` if needed.

Run the following and answer the prompts:

```bash
agenc config init
```

I recommend "yes" to creating a config repo; AgenC will sync it to GitHub automatically.

The AgenC interface is tmux. Run this so you get the AgenC keybindings:

```bash
agenc tmux inject
```

If you haven't used tmux before, here's a starter `~/.tmux.conf`:

```tmux
set -g extended-keys on

# Ctrl-h goes to previous window
bind -n C-h previous-window

# Ctrl-l goes to next window
bind -n C-l next-window

# Ctrl-; toggles between panes inside a window
bind -n 'C-;' select-pane -t :.+

# Ctrl-shift-h moves a window to the left
bind -n C-S-h swap-window -t -1\; select-window -t -1

# Ctrl-shift-l moves a window to the right
bind -n C-S-l swap-window -t +1\; select-window -t +1
```

### 2. 🚀 Launch
AgenC's interface runs inside tmux. You can use it from any tmux session — `agenc attach` is just a convenience that creates or resumes a tmux session called `agenc`:

```bash
agenc attach
```

If you already have your own tmux workflow, you can skip `agenc attach` and use `agenc` commands directly from any tmux session. The command palette and keybindings work everywhere.

You'll be dropped into the repo selection screen. Select "Github Repo" and enter a repo you're working on.

AgenC will clone it, launch a new **mission**, and drop you into Claude to start your work.

Missions are the main primitive of AgenC: disposable self-contained workspaces with a fully independent copy of the Git repo (no merge queue needed - the agents figure it out, just like humans).

### 3. 🎨 Command Palette
Inevitably you'll want to do work on the side while Claude is grinding away.

Press `ctrl-y` to open the command palette and...

- 🐚 Open a side shell in your current mission's workspace ("Side Shell" or `ctrl-p`)
  > 💡 [cmdk](https://github.com/mieubrisse/cmdk) is amazing in the side shell
- 🔔 Check your notifications ("Notification Center" or `ctrl-n`)
- 🚀 Launch a side mission ("New Mission", "Side Claude", or "Quick Claude")
- 🔀 Switch between your running missions ("Switch Mission" or `ctrl-m`)
- 💬 Send me feedback about AgenC!

These commands are cheap; use them liberally. AgenC is designed to help you manage having 10+ threads going at once.

The command palette can be configured with custom hotkeys and custom commands.

The hard way to do this is through the [CLI helpdocs](docs/cli/agenc.md) the `agenc config paletteCommand`. For example, this is to quickly set up a new Github repo:

```
agenc config paletteCommand add newRepo \
    --title "🆕 New Repo" \
    --command "agenc mission new \
        --blank \
        --prompt 'I want to create a new GitHub repository. Please:
            1) Ask me what the repository name should be and whether I want it public or private
            2) Create it on GitHub using the gh CLI
            3) Initialize this blank mission directory as a git repo and set it up to track the newly created GitHub repository.'"
```

The easier way is through the Adjutant.

### 4. 🤖 Adjutant
AgenC has an AI assistant called Adjutant ("Adjutant" on the palette or `ctrl-t` for Side Adjutant) that knows how to configure AgenC, as well as launch and manage missions.

You _can_ use the `agenc config` commands to configure stuff like palette commands... but now I just talk to the Adjutant for my AgenC configuration needs.

### 5. Mission Management

When you're done with a mission, you don't need to explicitly stop it — just detach and move on. Use "Detach Mission" (`ctrl-i`) on the command palette to unlink the current mission from your tmux window, or "Exit" to leave the AgenC tmux session entirely. Either way, your missions keep running in the background. After a period of inactivity, AgenC will automatically idle-kill them. You can always re-attach later with "Attach Mission" on the command palette, which will pick up right where you left off.

You can see all missions with `agenc mission ls`, and switch between missions with "Attach Mission" (`ctrl-m`) on the command palette.

If you want to explicitly stop a mission, you can use "Mission Stop" (`ctrl-s`) on the palette. Since each mission is an isolated workspace, no work is lost.

Full CLI docs: [docs/cli/](docs/cli/)

### 6. 🔐 Secrets

If you create a `.claude/secrets.env` with [1Password CLI secret references](https://developer.1password.com/docs/cli/secret-references/) in it, AgenC will resolve them on mission launch and inject them into Claude. This is useful for MCP server credentials.

For example:

.claude/secrets.env:
```bash
SUBSTACK_SESSION_TOKEN="op://Private/Substack Session Token/credential"
SUBSTACK_USER_ID="op://Private/Substack Session Token/username"
```

.mcp.json:
```
{
    "mcpServers": {
        "substack-api": {
            "command": "npx",
            "args": ["-y", "substack-mcp@latest"],
            "env": {
                "SUBSTACK_PUBLICATION_URL": "https://mieubrisse.substack.com/",
                "SUBSTACK_SESSION_TOKEN": "$SUBSTACK_SESSION_TOKEN",
                "SUBSTACK_USER_ID": "$SUBSTACK_USER_ID"
            }
        }
    }
}
```

<!--
### 7. 🔁 Crons

> ⚠️ Crons only work on MacOS for now!

Crons let your factory work while you're away. AgenC runs scheduled headless missions — think "generate a daily report at 9am" or "take a tech debt cleanup pass at the codebase" or "process my inbox every morning".

**Create a cron job:**

The easiest way is through the Adjutant. Just ask: "Create a cron that runs daily at 9am to generate a status report."

You can also use the CLI wizard:

```bash
agenc cron new daily-report
```

The wizard asks for:
- **Schedule** — Standard cron expression (e.g., `0 9 * * *` for 9am daily)
- **Prompt** — What you want Claude to do
- **Git repo** (optional) — Repository to clone into the workspace

**What happens when a cron runs:**

A headless mission gets spawned at the scheduled time. The mission is a regular mission, and runs in isolation with its own workspace like normal. Output is captured to a log file with automatic rotation.

**View cron jobs:**

```bash
agenc cron ls
```

Shows all crons with their schedules, enabled status, last run time, and next run time.

**View cron output:**

```bash
agenc cron logs daily-report
```

Shows output from the most recent run. Add `-f` to tail the log in real-time.

**View run history:**

```bash
agenc cron history daily-report
```

Shows past runs with start time, mission ID, status, and duration.

**Manually trigger a cron:**

```bash
agenc cron run daily-report
```

Runs the cron immediately as a headless mission. Useful for testing before committing to a schedule.

**Disable/enable:**

```bash
agenc cron disable daily-report
agenc cron enable daily-report
```

**Delete:**

```bash
agenc cron rm daily-report
```

**Cron expressions:**

AgenC uses 5-field cron expressions: `minute hour day-of-month month day-of-week`

Scheduling runs through macOS launchd, so each field must be a single integer or `*`. Ranges (`1-5`), lists (`1,3`), step values (`*/15`), and day names (`SUN`) are rejected.

Common examples:
- `0 9 * * *` — 9am every day
- `0 9 * * 1` — 9am every Monday
- `0 0 * * 0` — Midnight on Sundays
- `0 0 1 * *` — Midnight on the 1st of each month
-->

### 7. Run missions in Rex

By default each mission runs in a tmux window. Set `terminalBackend: rex` and each mission opens as a Rex tab instead, which the Rex apps on the Mac and the iPhone show like any other tab. Rex must be installed and running.

The server reads the setting once, when it starts. To switch, stop your running missions, set the backend, then stop the server so the next command starts it on Rex:

```bash
agenc mission stop <mission-id>... # every running mission
agenc config set terminalBackend rex
agenc server stop
agenc rex inject                   # installs AgenC's keybindings into Rex
```

`ctrl-y` opens the command palette, as it does in tmux. On the iPhone, open Rex's own command palette and choose "AgenC: Command Palette". A Rex tab's title starts with the mission's state: 🔴 Claude needs you, 🟡 working or waiting out a usage limit, 🟢 finished its turn and waiting for you. `agenc rex uninject` removes the keybindings again. [docs/configuration.md](docs/configuration.md) covers the setting in full.

### 8. Send feedback
I'd love to hear from you! To send me feedback you can...

- Use "Send Feedback" in the command palette
- Ask the Adjutant to send feedback
- Join the Discord using "Join Discord" on the command palette or [use this link](https://discord.gg/x9Y8Se4XF3)

Tips
----
- **When things go wrong, upgrade!** Pop off a new mission and fix the problem: patch the `settings.json`, upgrade the prompt, debug the issue. Missions are cheap; use them liberally. I'm often juggling 6-8 missions at any given time.

- **Run Claude in sandbox mode.** This cuts a lot of permission request fatigue. Run `/sandbox` once from vanilla Claude (not inside AgenC) to enable sandboxed command execution. This allows Claude to run commands without manual approval prompts on every action. The setting automatically carries into every new AgenC mission (or if you want to upgrade an existing Mission, do "Reconfig Mission" → "Reload Mission"). This is the recommended alternative to `--dangerously-skip-permissions`.

- **Paint, don't code.** Think in Bezos' Type 1 / Type 2 terms: Type 1 decisions are hard to reverse (security, data loss, architecture); Type 2 are easily undone (most implementation details). Act like a lightly-technical PM - set your guardrails in `settings.json` and `CLAUDE.md`, then let the agent make Type 2 decisions freely. Review outcomes, not every character. When something goes wrong, roll the lessons back into your config. Be okay with manageable messes; you can clean up WAY faster now.

- **Commit & push after every turn.** By default my agents commit after every turn, and also push to `main` for repos where I'm the only owner. Branches are for Type 1 decisions only. This occasionally causes some problems... but it's net SO much faster. And when your agents do dumb stuff, roll the lessons back into the Claude config so they get smarter.

- **Rename missions when you stop them.** Use `/rename` inside Claude to give a mission a descriptive name before exiting. This makes finding and resuming the right mission much easier later when you run "Resume Mission".


How It Works
------------

![](readme-images/architecture.png)

AgenC runs several cooperating components that work together to give you a factory of Claudes:

### Missions

A **mission** is AgenC's core primitive — a fully isolated workspace where one Claude works on one task.

When you create a mission, AgenC:

1. **Clones a full copy of your Git repo** into `$AGENC_DIRPATH/missions/<uuid>/agent/`. This is NOT a Git worktree — it's a complete independent clone. This means no merge queue, no conflicts with other missions, and no shared state. Each Claude has its own sandbox.

2. **Builds a custom Claude config** by copying your global `~/.claude` config and injecting AgenC-specific niceties (e.g. skip the "Trust this project?" prompt).

3. **Spawns a wrapper process** that supervises the Claude session. The wrapper handles authentication, tracks mission health, and can restart Claude if needed.

Missions are disposable. You can stop them, resume them, or archive them. Work persists because each mission is a real Git repo — commit and push like normal.

### Cross-Mission Orchestration

Missions aren't just isolated — they can **spawn, monitor, and read each other**. This makes AgenC a true factory: one Claude can delegate subtasks to other Claudes, wait for results, and incorporate the output.

**Spawning a child mission:**

From inside a running mission, a Claude can launch another mission targeting any repo in the library:

```bash
agenc mission new <repo> --prompt "Description of the work to do"
```

The `--headless` flag runs the child mission without a tmux window (useful for fully autonomous background work). The `--no-focus` flag keeps your current window focused after launch.

**Monitoring status:**

```bash
agenc mission inspect <mission-id>
# Status: IDLE = finished and waiting, BUSY = actively processing, STOPPED = not running
```

When the status shows `IDLE`, the child mission's agent has finished its work and is waiting for input.

**Reading the conversation:**

```bash
agenc mission print <mission-id>           # Full transcript
agenc mission print <mission-id> --tail 50 # Last 50 lines
```

This lets a parent mission read what the child Claude did — check its output, verify results, or extract information to continue its own work.

**Typical pattern:**

1. Parent mission spawns a child: `agenc mission new myrepo --prompt "Run the test suite and report failures"`
2. Parent periodically checks: `agenc mission inspect <id>` until status is `IDLE`
3. Parent reads the result: `agenc mission print <id>`
4. Parent incorporates the child's output into its own work

**Messaging a running mission:**

Claude Code can send a message straight into another running Claude session with its `SendMessage` tool, which is often better than waiting for a child mission to finish. It addresses sessions by a short peer name like `agent-da` that says nothing about which mission it is. To match those names to missions:

```bash
agenc mission peers
```

```
PEER      PANE                  MISSION   STATUS  REPO              TASK
agent-2b  hyperspace:@75.%79    591187e7  BUSY    mieubrisse/agenc  Fixing the mission detach path
agent-da  hyperspace:@126.%134  dd09fd51  IDLE    mieubrisse/agenc  Reviewing the cron scheduler
```

The `PEER` and `PANE` columns are the same strings Claude Code's `ListAgents` tool prints, so an agent can join the two listings and learn what each peer is working on before messaging it. A peer that appears in `ListAgents` with no row here is not an active mission. `agenc mission inspect <mission-id>` prints the same peer name for a single mission.

### Wrapper

The **wrapper** is a supervisor process — one per active mission — that tends the Claude child process.

The wrapper:

- **Passes authentication** to Claude via the `CLAUDE_CODE_OAUTH_TOKEN` environment variable (more below)
- **Tracks idle state** by listening to hooks that fire when Claude starts and stops responding
- **Writes heartbeats** to the database every 30 seconds so the server knows which missions are alive
- **Restarts Claude** on command (via unix socket) — useful after upgrading Claude config or when something breaks
- **Updates the repo library** immediately when you push, so new missions get your changes without waiting

When Claude exits (naturally or via `/exit`), the wrapper cleans up and stops. The mission directory stays intact, so you can resume later.

### Server

The **server** is a background process that keeps the factory running smoothly. Its background loops include:

- **Repo sync** (every 60 seconds) — Fetches and fast-forwards repos in the shared library so new missions clone from fresh code without needing to run a slow `git clone`
- **Config auto-commit** (every 10 minutes) — If your `$AGENC_DIRPATH/config/` is a Git repo, the server auto-commits and pushes changes to Github so your config stays version-controlled
- **Config watcher** (on file change) — Watches `config.yml` for changes and applies them without a server restart
- **Keybindings writer** (every 5 minutes) — Regenerates tmux keybindings to pick up any palette command changes. Under `terminalBackend: rex` the same `-n` keys are installed into Rex with `agenc rex inject` (and removed with `agenc rex uninject`) instead
- **Idle timeout** — Stops missions that are detached and have been idle for longer than the timeout
- **Writeable-copy sync** — Keeps each writeable copy committed and pushed

[docs/system-architecture.md](docs/system-architecture.md) lists every loop and what it does.

The server starts automatically when you run most `agenc` commands. If it crashes, just restart it with `agenc server stop` then `agenc server start` - running missions are unaffected.

### Repo Library

AgenC maintains a **repo library** of Git repos at `$AGENC_DIRPATH/repos/`. When you create a mission, AgenC copies from this library instead of cloning from GitHub every time so that new don't require cloning from Github.

The server keeps the library fresh by fetching every 60 seconds. The wrapper contributes by watching for pushes: when you `git push` from a mission, the wrapper immediately updates the library copy so new missions get your changes. Existing missions will notice when they try to merge, same as a human.

Missions cannot read or modify the repo library directly (enforced via permissions). They only see their own workspace.

### Authentication

AgenC missions default to **native Claude authentication** — the same credentials
you set up with `claude auth login`. No extra configuration is needed for most users.

For headless or high-concurrency workflows, standard OAuth tokens can cause
refresh thrashing ([GitHub issue](https://github.com/anthropics/claude-code/issues/24317)).
In those cases, you can store a long-lived token as a fallback:

```
agenc token set <token>   Store a long-lived token (starts with sk-ant-)
agenc token setup         Interactive wizard to obtain and store a token
agenc token clear         Remove the token; revert to native auth
```

When a token is set, it is stored at `$AGENC_DIRPATH/cache/oauth-token` (mode 600,
never committed to Git) and passed to Claude via `CLAUDE_CODE_OAUTH_TOKEN`. When no
token is set, Claude uses its own native Keychain credentials.

To update a stored token: `agenc token set <new-token>`. New missions pick it up
immediately; running missions pick it up on their next restart.

Configuration
-------------

AgenC stores its state in `$AGENC_DIRPATH` (defaults to `~/.agenc`). The central configuration file is `$AGENC_DIRPATH/config/config.yml`.

Key features:

- **Synced repos** — keep repositories continuously up-to-date in a shared library
<!-- - **Cron jobs** — spawn headless missions on a schedule -->
- **Palette commands** — customize the tmux command palette and keybindings (under `terminalBackend: rex`, install the `-n` keys into Rex with `agenc rex inject`; remove them with `agenc rex uninject`)
- **Config auto-sync** — optionally back the config directory with Git for automatic versioning

See [docs/configuration.md](docs/configuration.md) for the full reference.

Troubleshooting
---------------

Run `agenc doctor` to check for common configuration issues.

### "Command Line Tools are too outdated"

If you see this error during installation:

```
Error: Your Command Line Tools are too outdated.
```

This is a [Homebrew requirement](https://docs.brew.sh/Common-Issues#homebrew-is-slow), not an AgenC issue. Homebrew requires up-to-date Xcode Command Line Tools to function, even when installing pre-built binaries.

To fix, update your Command Line Tools:

```
xcode-select --install
```

If that doesn't work, remove and reinstall:

```
sudo rm -rf /Library/Developer/CommandLineTools
xcode-select --install
```

Then retry `brew install swade1987/tap/agenc`.

Upgrading AgenC
----------------

```
brew update
brew upgrade agenc
agenc server restart
```

Uninstall
---------

```
agenc tmux uninject
agenc mission nuke -f
agenc server stop
brew uninstall agenc
```

This stops the agenc server and removes all mission assets. To remove the AgenC data directory itself:

```
rm -rf ~/.agenc
```

If you customized `AGENC_DIRPATH`, remove that directory instead.

Local Development
-----------------

### Prerequisites

- **Go** (version specified in `go.mod`)
- **golangci-lint** and **deadcode**: nothing to install. `make check` installs the
  exact versions pinned in the `Makefile` (`GOLANGCI_LINT_VERSION`, `DEADCODE_VERSION`)
  into `_build/tools/` on first run and always runs those, never whatever is on
  your `PATH`. CI runs the same `make check`, so local and CI results match.

`govulncheck` is not pinned there because nothing in the build currently invokes
it — it was dropped from `make check` in April 2026 and the docs did not follow.
Wiring the vulnerability scan back up is tracked in
[#51](https://github.com/swade1987/agenc/issues/51).

### Build

```bash
make build
```

This runs code generation, quality checks (formatting, vet, lint, dead code analysis, tests with race detection and coverage), and compiles the binary to `_build/agenc`.

### Quality checks only

```bash
make check
```

The pre-commit hook runs `make check` automatically on every commit, so you generally don't need to run this manually.

The hook is activated by `make setup`, which `make check` and `make build` both
depend on — so the first `make` you run in a fresh clone wires it up. If you have
never run `make` in a clone, the hook is not yet active; run `make setup`.

### Continuous integration

`.github/workflows/ci.yml` runs `make check` on every pull request and on every
push to `main`. It is the same gate as the pre-commit hook, so a commit that reached the repo with hooks
bypassed or inactive still fails here.

Local hooks stop honest mistakes; CI detects bypasses. What *prevents* a red
commit from landing on `main` is the repository's `main` ruleset: every change
arrives through a squash-merged pull request whose `make check`, `make e2e`,
`DCO`, `commit-lint` and `pr-lint` checks have passed, and every commit on
`main` must be signed.

### E2E tests

```bash
make e2e
```

Builds the binary, creates an isolated test environment, runs integration tests against it, and tears down the environment.

CLI Reference
-------------
Run `agenc --help` for available commands, or see [docs/cli/](docs/cli/) for complete documentation.

<!--
Theory
------

An AI agent is a probabilistic function. It takes input - context, instructions, tools - and produces a good output some percentage of the time. Not 100%. Never 100%. That's the fundamental constraint of the medium.

This is what makes AI agents different from traditional software. A well-written function returns the correct result every time. An AI agent returns a *useful* result most of the time, and the exact threshold depends on how well you've tuned it.

Your organization is a function too - composed of these agent functions. You have a coding agent, an email agent, a writing agent. Each is a probabilistic function with its own success rate. The org's overall capability is bounded by its weakest agents and degraded by uncertainty compounding across them.

This is what it means to "program an organization." The industrial capitalists could only approximate it - writing policies, training workers, hoping the message got through. You can do it precisely: adjust a prompt, add a permission, provide a better example. The agent updates immediately. The org function improves.

The key insight is that refining the outer function means refining the inner functions. Every time an agent misbehaves, that's signal. Capture it in the agent's config, and you've permanently raised its success rate. Do this systematically across all your agents, and the organization compounds in capability rather than in error.
-->

