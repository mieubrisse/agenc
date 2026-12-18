Authentication
==============

AgenC missions authenticate with Claude Code using one of two mechanisms:

1. **Native authentication (default)** — Claude's own credentials, set up once
   with `claude auth login`. AgenC passes these through automatically; no token
   file is needed.

2. **Explicit OAuth token (opt-in fallback)** — a long-lived token you store via
   `agenc token set`. AgenC passes it as `CLAUDE_CODE_OAUTH_TOKEN`. Useful for
   headless or multi-session workflows where native auth refresh thrashing is a
   problem ([GitHub issue](https://github.com/anthropics/claude-code/issues/24317)).

Most users only need to run `claude auth login` once and never think about tokens.

Setting up native authentication
---------------------------------

```
claude auth login
```

This stores credentials in your macOS Keychain. All AgenC missions pick them up
automatically — no extra configuration required.

Managing the explicit OAuth token (optional)
---------------------------------------------

The `agenc token` command manages the State-X fallback token:

```
agenc token set <token>   Store a long-lived token (must start with sk-ant-)
agenc token clear         Remove the token (revert to native auth)
agenc token setup         Interactive wizard: runs 'claude setup-token' for you
```

The token is stored at `$AGENC_DIRPATH/cache/oauth-token` with mode 600 (never
committed to Git). When set, it overrides native auth for all missions. When
cleared, missions fall back to native Claude authentication.

The legacy config alias still works:

```
agenc config set claudeCodeOAuthToken <token>
agenc config get claudeCodeOAuthToken
agenc config set claudeCodeOAuthToken ""
```

How token passthrough works
----------------------------

Each time the wrapper starts Claude, it checks the token file. When the file is
present and non-empty, the wrapper passes the token to Claude in the
`CLAUDE_CODE_OAUTH_TOKEN` environment variable. When there is no token, it
leaves the variable out and Claude uses its native Keychain credentials:

```mermaid
flowchart TD
    A["Wrapper starts Claude"] --> B{"Token in<br/>cache/oauth-token?"}
    B -->|yes| C["Sets CLAUDE_CODE_OAUTH_TOKEN"]
    B -->|no| D["Leaves it unset"]
    C --> E["Claude signs in<br/>with the token"]
    D --> F["Claude uses the login from<br/>claude auth login"]
```

A mission's own environment variables (`--env`) cannot set
`CLAUDE_CODE_OAUTH_TOKEN`: AgenC refuses or drops that name.

Headless missions
-----------------

Headless missions (spawned by cron or `--headless` flags) work the same way:
if a token is configured it is injected; otherwise native auth is used. If no
credentials are available at all, Claude itself will surface a clear auth error.

Token expiry
------------

Explicit OAuth tokens expire. When yours expires, Claude sessions will fail to
authenticate. To fix this:

1. Obtain a fresh token: `agenc token setup`
2. Or set it directly: `agenc token set <new-token>`

Running missions pick up the new token on their next restart.

MCP OAuth tokens
----------------

MCP servers that use OAuth (like Todoist) store their tokens in Claude's Keychain
independently of the main authentication token. These are managed by Claude Code
itself and are not affected by `agenc token` or `CLAUDE_CODE_OAUTH_TOKEN`.
