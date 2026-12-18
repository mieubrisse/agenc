Troubleshooting
===============

Start with `agenc doctor`. It shows how the server finds claude (the path, which source it came from, and what claude reports as its version), the server's `PATH` and where that came from, whether the server and CLI versions match, and a few local configuration checks. It exits 1 when the server is unreachable, claude does not resolve or run, or the versions differ.

"Command Line Tools are too outdated"
-------------------------------------

If you see this error during installation:

```
Error: Your Command Line Tools are too outdated.
```

This is a [Homebrew requirement](https://docs.brew.sh/Common-Issues#missing-command-line-tools), not an AgenC issue. Homebrew needs up-to-date Xcode Command Line Tools to build AgenC from source.

To fix it, update your Command Line Tools:

```
xcode-select --install
```

If that does not work, remove and reinstall them:

```
sudo rm -rf /Library/Developer/CommandLineTools
xcode-select --install
```

Then retry `brew install swade1987/tap/agenc`.

"Server is running <old> but CLI is <new>"
------------------------------------------

The server started before you upgraded and still runs the old build. Restart it with `agenc server restart`. Running missions are unaffected.

The server stopped
------------------

The server starts automatically when you run most `agenc` commands. If it crashed, run `agenc server stop`, then `agenc server start`. Running missions are unaffected.

Still stuck
-----------

Ask the Adjutant ("Adjutant" on the command palette), or [open an issue](https://github.com/swade1987/agenc/issues/new/choose).
