AgenC
=====

[![ci](https://github.com/swade1987/agenc/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/swade1987/agenc/actions/workflows/ci.yml)
[![e2e](https://github.com/swade1987/agenc/actions/workflows/e2e.yml/badge.svg?branch=main)](https://github.com/swade1987/agenc/actions/workflows/e2e.yml)
[![Latest release](https://img.shields.io/github/v/release/swade1987/agenc)](https://github.com/swade1987/agenc/releases/latest)
[![License: AGPL-3.0](https://img.shields.io/github/license/swade1987/agenc)](LICENSE)

**Documentation:** the [AgenC documentation site](https://swade1987.github.io/agenc/) covers installation, configuration, guides and every command, with search.

AgenC runs many Claude Code sessions side by side without them getting in each other's way. Each piece of work is a **mission**: a full, independent clone of a Git repository with its own Claude session, so missions never share a working tree or a merge queue. A command palette and hotkeys launch, switch, stop and resume missions; an assistant called the Adjutant configures and drives AgenC for you; and one mission can start other missions, watch them and read what they did. When a mission goes wrong, you fix the Claude configuration it ran with, and every later mission benefits.

This repository is a fork of [mieubrisse/agenc](https://github.com/mieubrisse/agenc). It adds [Rex](https://www.superlogical.com/rex) as a second terminal backend, so you can watch and drive missions from the Rex apps on the Mac and the iPhone. tmux stays the default.

It runs on macOS. Linux builds are published too, without cron jobs, which rely on macOS launchd.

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

`brew install` builds AgenC from the release's source and installs `gh`, `fzf` and `tmux` with it. `agenc config init` checks that Claude can sign in and offers to back your configuration with a GitHub repository, which AgenC then keeps in sync; `agenc tmux inject` installs AgenC's keybindings, and `agenc attach` opens the `agenc` tmux session. Pick a repository and AgenC clones it, starts a mission and drops you into Claude.

Press `ctrl-y` for the command palette, where you can open a side shell, launch another mission or switch between them. If you want to know more about first steps, read the [getting started guide](docs/getting-started.md).

Before you start
----------------

- Missions are cheap to start, and that makes AgenC easy to over-use. Take breaks, and leave time to wind down before you sleep.
- Each mission runs Claude Code with your own `~/.claude` configuration and permissions, and AgenC adds its own hooks and permissions on top. Set the guardrails you want in that configuration. Claude Code's sandbox mode (`/sandbox`) cuts permission prompts without skipping permissions altogether.
- Missions cannot edit the shared repo library, but they can read it. They push their work like any clone does, so what lands where is up to your Git workflow.

If you want to know more about how missions, the wrapper and the server fit together, read [how AgenC works](docs/how-it-works.md).

Documentation
-------------

- If you want to know more about installing, switching from upstream's tap, upgrading or uninstalling, read the [installation guide](docs/installation.md).
- If you want to know more about the palette, the Adjutant and managing missions, read the [getting started guide](docs/getting-started.md).
- If you want to know more about running missions as Rex tabs, read the [Rex guide](docs/rex.md).
- If you want to know more about `config.yml`, palette commands and synced repos, read the [configuration reference](docs/configuration.md).
- If you want to know more about passing 1Password secrets to a mission, read the [secrets guide](docs/1password.md).
- If you want to know more about how missions sign in to Claude, read the [authentication guide](docs/authentication.md).
- If you want to know more about how the pieces fit together, read [how AgenC works](docs/how-it-works.md).
- If you want to know more about the code, read the [system architecture](docs/system-architecture.md).
- If you want to know more about every command and flag, read the [CLI reference](docs/cli/agenc.md) or run `agenc --help`.
- If you want to know more about checking that a download came from this repository's release workflow, read [verifying a release](docs/verifying-releases.md).
- If you want to know more about fixing an error, read the [troubleshooting guide](docs/troubleshooting.md).
- If you want to know more about changes that need action when you upgrade, read the [upgrade guide](docs/upgrading.md).

Contributing, security and license
----------------------------------

If you want to know more about contributing, read the [contributing guide](CONTRIBUTING.md). Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

If you want to know more about reporting a vulnerability, read the [security policy](SECURITY.md). Please do not report security problems in public issues.

AgenC is released under the [GNU Affero General Public License v3.0](LICENSE).
