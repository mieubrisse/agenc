What 1.0 promises
=================

From version 1.0, AgenC follows [semantic versioning](https://semver.org): a release that could break a setup that worked on the release before it gets a new major version, such as 2.0. Patch and minor releases within 1.x only fix and add. This page says which parts of AgenC that promise covers, so you, and the agents that drive AgenC for you, know what can be relied on.

Covered by the promise
----------------------

Within 1.x, these keep working the way the documentation describes them:

- **Commands and flags.** Every command and flag in the [CLI reference](cli/agenc.md) keeps its name and meaning. A new flag may be added; an existing one is not removed, renamed or given a different default.
- **`config.yml` keys.** Every key in the [configuration reference](configuration.md) keeps its name, its format and its meaning. A key that a later release no longer uses still loads, and AgenC ignores it, so an old `config.yml` never stops the server from starting.
- **Environment variables.** AgenC keeps reading `AGENC_DIRPATH`, `AGENC_CLAUDE_BIN` and `AGENC_SKIP_SETUP` as [configuration](configuration.md) describes, and keeps setting `AGENC_MISSION_UUID` in every mission.
- **Where your data lives.** Your configuration stays at `$AGENC_DIRPATH/config/config.yml`, and each mission's working copy at `$AGENC_DIRPATH/missions/<uuid>/agent/`.
- **What scripts and agents read.** The mission states `agenc mission ls` shows (`RUNNING`, `BUSY`, `IDLE`, `WAITING`, `QUOTA`, `STOPPED` and `ARCHIVED`) keep their names and meanings. Output written to standard output carries no colour codes. Output requested with `--json` keeps its field names; a field may be added. A command exits 0 when it succeeds and non-zero when it fails.
- **Default keys.** `ctrl-y` keeps opening the command palette, and the default keys [Rex](rex.md) and tmux bind keep doing what they do now. You can still change any of them in `config.yml`.

Not covered
-----------

These are AgenC's own workings. They can change in any release, so do not build on them:

- The server's API and its socket. Use the CLI, which is covered.
- The database and every other file under `$AGENC_DIRPATH` that is not named above.
- Commands hidden from `agenc --help`. The palette and the Rex and tmux integrations call them.
- The wording of messages, help text and tables meant for people to read, and the order and descriptions of palette entries. A script that needs to read output should use a mission state or `--json`.
- Environment variables AgenC sets for its own commands, such as `AGENC_CALLING_MISSION_UUID`, and `AGENC_TEST_ENV`.
- Files AgenC writes into other programs' configuration: the tmux keybindings, Rex's `agenc.lua` and the hooks it gives Claude. AgenC rewrites them, and an upgrade may ask you to run `agenc tmux inject` or `agenc rex inject` again.
- The Go packages in this repository. AgenC is a program, not a library.

Upgrading within 1.x
--------------------

After every upgrade, restart the server with `agenc server restart`, as [installation](installation.md) says. A release that needs anything more, such as re-running `agenc rex inject`, says so in the [upgrade guide](upgrading.md). Needing a restart or a re-inject is not a breaking change.

Moving back to an older version is not supported. The database is migrated forward the first time a new version opens it, and an older version may not read it.

How a breaking change is made
-----------------------------

A covered behaviour changes only in a new major version. Before that, a minor release may mark it deprecated: the documentation says what replaces it, and where AgenC can tell you are using it, it warns you. Every breaking change is listed in the [upgrade guide](upgrading.md) with the steps to take, and in [`CHANGELOG.md`](https://github.com/swade1987/agenc/blob/main/CHANGELOG.md) under "BREAKING CHANGES".

A bug fix can change behaviour that was never intended, even when something relied on it. When a fix like that could break a real setup, it is still listed in the upgrade guide.

Platforms and dependencies
--------------------------

AgenC 1.x is supported on macOS. Linux builds are published as well, without cron jobs, which need macOS's launchd. AgenC needs Claude Code, Git, and tmux or [Rex](rex.md), and works with the versions current when each release ships. When a new version of one of those changes how AgenC behaves, the fix ships as an ordinary AgenC release.

This repository is a fork of [mieubrisse/agenc](https://github.com/mieubrisse/agenc). The promise on this page is the fork's own, whatever changes upstream.
