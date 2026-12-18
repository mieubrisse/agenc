AgenC
=====

AgenC runs many Claude Code sessions side by side without them getting in each other's way. Each piece of work is a **mission**: a full, independent clone of a Git repository with its own Claude session, so missions never share a working tree or a merge queue.

A command palette and hotkeys launch, switch, stop and resume missions. An assistant called the Adjutant configures and drives AgenC for you. One mission can start other missions, watch them and read what they did. When a mission goes wrong, you fix the Claude configuration it ran with, and every later mission benefits.

This project is a fork of [mieubrisse/agenc](https://github.com/mieubrisse/agenc). It adds [Rex](https://www.superlogical.com/rex) as a second terminal backend, so you can watch and drive missions from the Rex apps on the Mac and the iPhone. tmux stays the default.

AgenC runs on macOS. Linux builds are published too, without cron jobs, which rely on macOS launchd.

How the pieces fit
------------------

You work in a terminal, either tmux or Rex. The `agenc` command line talks to the AgenC server. The server starts and supervises your missions, and keeps a library of your repositories fresh. Each new mission gets its own copy of a repository from that library.

```mermaid
flowchart LR
    you["You"] -- "palette and hotkeys" --> term["tmux or Rex"]
    term --> cli["agenc CLI"]
    cli --> server["AgenC server"]
    server -- "starts and supervises" --> missions["Missions<br/>(one repo clone and one Claude each)"]
    server -- "keeps fresh" --> library[("Repo library")]
    library -- "copied into each new mission" --> missions
```

Quick start
-----------

You need a Mac with [Homebrew](https://brew.sh), Claude Code installed and on your `PATH`, and the GitHub CLI logged in (`gh auth login`).

```console
brew install swade1987/tap/agenc
agenc config init
agenc tmux inject
agenc attach
```

`brew install` builds AgenC from the release's source and installs `gh`, `fzf` and `tmux` with it. `agenc config init` checks that Claude can sign in and offers to back your configuration with a GitHub repository, which AgenC then keeps in sync. `agenc tmux inject` installs AgenC's keybindings, and `agenc attach` opens the `agenc` tmux session. Pick a repository and AgenC clones it, starts a mission and drops you into Claude.

Press `ctrl-y` for the command palette, where you can open a side shell, launch another mission or switch between them.

Before you start
----------------

- Missions are cheap to start, and that makes AgenC easy to over-use. Take breaks, and leave time to wind down before you sleep.
- Each mission runs Claude Code with your own `~/.claude` configuration and permissions, and AgenC adds its own hooks and permissions on top. Set the guardrails you want in that configuration. Claude Code's sandbox mode (`/sandbox`) cuts permission prompts without skipping permissions altogether.
- Missions cannot edit the shared repo library, but they can read it. They push their work like any clone does, so what lands where is up to your Git workflow.

Where to go next
----------------

If you are new:

- [Installation](installation.md) covers installing, switching from upstream's tap and uninstalling.
- [Your first mission](getting-started.md) walks through the palette, the Adjutant and managing missions.

If you already use AgenC:

- [Configuration](configuration.md) describes `config.yml`, palette commands and synced repos.
- [CLI commands](cli/agenc.md) lists every command and flag.
- [Upgrading](upgrading.md) lists changes that need action when you upgrade.
- [Troubleshooting](troubleshooting.md) covers common problems and how to fix them.

If you are curious:

- [How AgenC works](how-it-works.md) explains how missions, the wrapper and the server fit together.
- [Rex terminal](rex.md) explains running missions as Rex tabs.
