Label the mission's Claude block under Rex
==========================================

Issue: swade1987/agenc#30. On 2026-12-15 Steve chose "name the mission's block as well as its window, so the app labels the pane". The exact label is my call, recorded here for him to check.

Why
---

In the phone test (#13), Steve typed `claude` in a mission tab, which started a second, unmanaged Claude. On a phone, little tells the mission's own pane apart from any other. AgenC names the Rex window after the mission's short ID (`CreatePoolWindow`, `internal/rex/backend.go`), but the mission's block keeps Rex's default label (`shell` in `internal/rex/testdata/block-inspect.json`).

Approaches
----------

1. **Label the block when the window is created (chosen).** One `rex block rename` call after `rex window new`, in the Rex backend's `CreatePoolWindow`.
2. Palette and Adjutant guidance not to start `claude` in a mission tab. Rejected as the primary fix: guidance is easy to miss on a phone.
3. Skip Claude's onboarding in the test environment. Out of scope: it only affects test runs.

Design
------

- Label: `Mission Claude <short-id>`, where the short ID is the window name `CreatePoolWindow` already receives. It passes through `sanitizeLabel`, like window titles.
- In `internal/rex/backend.go` `CreatePoolWindow`, after the block ID is parsed, run `rex block rename -s <pool session> <block> -- <label>`, or whatever argument form `rex block rename --help` accepts. Use `rex block rename --help` and the private smoke server to confirm the form. A failure is logged and ignored: the window and mission still come up.
- tmux: no change.
- Unchanged: the status emoji goes on the window label (`SetTitle`), not the block label.
- `docs/rex.md`: one sentence saying the mission's Claude pane is labelled `Mission Claude <id>`.

Tests
-----

- Go: `CreatePoolWindow` issues the rename with the block it created, and still returns the block ID when the rename fails. Use the package's existing fake-rex or runner seam.
- Rex smoke (`make rex-smoke`, private server): after a mission starts, `rex block inspect <block> --json` reports the label `Mission Claude <short>`. A side shell's block in that window does not carry it. The status emoji still updates the window label, so check that the existing title checks still pass.
- Device check (#40), not automatable: the label shows on the phone.
