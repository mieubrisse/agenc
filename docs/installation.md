Installation
============

Prerequisites
-------------

- macOS, or Linux (Ubuntu or Debian). Cron jobs need macOS, because they run through launchd.
- Claude Code, installed and on your `PATH`.
- The GitHub CLI, logged in. If it is not, run `gh auth login`.

Install on macOS
----------------

```bash
brew install swade1987/tap/agenc
```

Use the fully qualified name: Homebrew adds the [swade1987/tap](https://github.com/swade1987/homebrew-tap) tap and builds AgenC from the release's source. This also installs the required dependencies (`gh`, `fzf`, `tmux`).

Then follow the [getting started guide](getting-started.md).

Switching from upstream's tap
-----------------------------

If you installed AgenC from upstream's tap (`mieubrisse/agenc`), switch taps, then restart the AgenC server so it runs the new build:

```bash
brew uninstall agenc
brew untap mieubrisse/agenc
brew install swade1987/tap/agenc
agenc server restart
```

If your `config.yml` sets `defaultModel`, replace it with a `claudeArgs` entry before the restart (see [`docs/upgrading.md`](upgrading.md)): this build refuses to load a config that still sets it, and no mission starts until it loads. Until the restart, AgenC warns `Server is running <old> but CLI is <new>`. Your missions and repos carry over. Going back to upstream's build afterwards is not tested.

Install on Linux
----------------

Download the `linux` archive for your architecture from the [latest release](https://github.com/swade1987/agenc/releases/latest), unpack it and put `agenc` on your `PATH`. To check the download first, read [verifying a release](verifying-releases.md). Then install the dependencies:

```bash
sudo apt install gh fzf tmux
```

Upgrading
---------

```bash
brew update
brew upgrade agenc
agenc server restart
```

Read [`docs/upgrading.md`](upgrading.md) first: it lists every change that needs action on upgrade.

Uninstalling
------------

```bash
agenc tmux uninject
agenc mission nuke -f
agenc server stop
brew uninstall agenc
```

This removes AgenC's keybindings, stops the server and removes all mission assets. If you ran missions in Rex, also run `agenc rex uninject`. To remove the AgenC data directory itself:

```bash
rm -rf ~/.agenc
```

If you customized `AGENC_DIRPATH`, remove that directory instead.
