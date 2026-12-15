Run the Rex smoke test in CI
============================

Issue: swade1987/agenc#11, which asks that Rex behaviour be "regression-tested rather than verified by hand". #75 added `make rex-smoke`, which runs `scripts/rex-smoke.sh` against a private, throwaway Rex server; nothing runs it automatically yet. Steve approved continuing the M5 roadmap unattended on 2026-12-14; the approach is my call, recorded here for him to check.

Approaches
----------

1. **A second job in `.github/workflows/e2e.yml` (chosen).** Same triggers as `make e2e` (pull requests and pushes to main), on `macos-latest`. It installs Rex with `brew install --cask rex-app` and runs `make rex-smoke`. The smoke uses its own stand-in `claude`, so no Claude install or credentials are needed.
2. A separate workflow file. Rejected: it would duplicate the checkout, Go setup and `timeout` steps, and the two jobs test the same product from two terminals.
3. A nightly schedule only. Rejected: a regression would land on main before anyone saw it.

Facts this rests on
-------------------

- The `rex-app` cask (version 1.0.0,2275) requires macOS 15 or later, installs `Rex.app` into `/Applications`, and links `rex` into Homebrew's bin (`brew info --cask --json=v2 rex-app`).
- `make rex-smoke` needs `rex`, `jq`, `sqlite3` and `perl` on the client side (`scripts/rex-smoke.sh`), plus the `timeout` the e2e job already provides.
- Unverified until the job runs: that `rex server run` starts and serves on a GitHub-hosted macOS runner, which has no logged-in GUI session. The first CI run is that test. If Rex cannot run there, the job is removed again and #11 records why, rather than leaving a job that always fails or is always skipped.

Design
------

- Job `rex-smoke`, name `make rex-smoke`, `runs-on: macos-latest`, `timeout-minutes: 30`, in `e2e.yml`.
- Steps: checkout and Go setup pinned to the same SHAs as the `e2e` job; the same "Provide timeout" step; `brew install --cask rex-app`; a "Report environment" step printing `rex --version`, `sw_vers -productVersion` and the paths of `jq sqlite3 perl`; then `make rex-smoke`.
- The header comment of `e2e.yml` gains a short paragraph describing the second job.
- Not added to the `main` ruleset's required checks: that is a repository settings change for Steve to make once the job has proven stable.
