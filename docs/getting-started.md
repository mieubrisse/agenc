Getting started
===============

This guide assumes AgenC is installed. If it is not, read the [installation guide](installation.md).

Initialize
----------

The AgenC directory defaults to `~/.agenc`. Override it with `AGENC_DIRPATH` if you need to.

```bash
agenc config init
```

Answer the prompts. Saying yes to a config repo is worth it: AgenC commits and pushes your configuration to GitHub, so it is versioned and backed up.

AgenC's interface runs in tmux by default. Install AgenC's keybindings:

```bash
agenc tmux inject
```

To run missions as Rex tabs instead, read the [Rex guide](rex.md).

If you have not used tmux before, here is a starter `~/.tmux.conf`:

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

Launch your first mission
-------------------------

AgenC works from any tmux session. `agenc attach` is a convenience that creates or resumes a tmux session called `agenc`:

```bash
agenc attach
```

If you already have your own tmux workflow, skip `agenc attach` and use `agenc` commands from any tmux session. The command palette and keybindings work everywhere.

You land on the repo selection screen. Select "Github Repo" and enter a repository you work on. AgenC clones it, launches a new **mission**, and drops you into Claude.

Missions are AgenC's main primitive: disposable, self-contained workspaces, each with a fully independent copy of the Git repository. There is no merge queue; missions reconcile their work the way people do, through Git.

The command palette
-------------------

You will want to do work on the side while Claude is busy. Press `ctrl-y` to open the command palette, then:

- open a side shell in the current mission's workspace ("Side Shell" or `ctrl-p`)
- check your notifications ("Notification Center" or `ctrl-n`)
- launch a side mission ("New Mission", "Side Claude" or "Quick Claude")
- switch between running missions ("Attach Mission" or `ctrl-m`)
- send feedback about AgenC ("Send Feedback")

These commands are cheap; use them freely. AgenC is designed for having ten or more threads going at once.

Starting a mission from the palette goes like this. A repo you pick through "Github Repo" is cloned into your repo library the first time, and is listed by name after that:

```mermaid
flowchart TD
    A["Press ctrl-y"] --> B["Command palette"]
    B -->|"New Mission"| C["Pick a repo"]
    C -->|"Github Repo"| D["Clone it into<br/>your repo library"]
    C -->|"a repo in the list"| E["Copy it into the<br/>mission's own folder"]
    D --> E
    E --> F["Claude starts in a<br/>new window"]
```

You can add your own palette commands and hotkeys with `agenc config paletteCommand`. For example, this adds a command that sets up a new GitHub repository:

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

The easier way is to ask the Adjutant.

The Adjutant
------------

The Adjutant is AgenC's built-in assistant ("Adjutant" on the palette, or `ctrl-t` for a Side Adjutant). It knows how to configure AgenC, and how to launch and manage missions, so you can ask it rather than learn the `agenc config` commands.

Managing missions
-----------------

When you are done with a mission, you do not need to stop it: detach and move on. "Detach Mission" (`ctrl-i`) unlinks the current mission from your window, and "Exit" leaves the AgenC session entirely. Either way, your missions keep running in the background, and AgenC stops them after a period of inactivity. "Attach Mission" picks a mission up again where it left off.

`agenc mission ls` lists every mission. "Attach Mission" (`ctrl-m`) on the palette switches between them.

To stop a mission explicitly, use "Mission Stop" (`ctrl-s`). Each mission is an isolated workspace, so no work is lost.

The [CLI reference](cli/agenc.md) covers every command.

Tips
----

- **When something goes wrong, improve the factory.** Start a new mission to fix the problem: patch `settings.json`, improve the prompt, debug the issue. Missions are cheap.
- **Run Claude in sandbox mode.** Run `/sandbox` once from plain Claude (not inside AgenC) to enable sandboxed command execution, which cuts permission prompts. The setting carries into every new mission; to apply it to a running one, use "Reconfig Mission" then "Reload Mission". It is the recommended alternative to `--dangerously-skip-permissions`.
- **Decide what is reversible.** Hard-to-reverse decisions (security, data loss, architecture) deserve your review; easily undone ones (most implementation details) can be left to the agent. Set your guardrails in `settings.json` and `CLAUDE.md`, review outcomes, and when an agent gets something wrong, put the lesson back into your configuration.
- **Rename missions before you stop them.** Use `/rename` inside Claude to give a mission a descriptive name, so the right one is easy to find later with "Resume Mission".

Send feedback
-------------

- Use "Send Feedback" on the command palette.
- Ask the Adjutant to send feedback.
- [Open an issue](https://github.com/swade1987/agenc/issues/new/choose).
