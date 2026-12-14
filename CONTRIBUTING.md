Contributing to AgenC
=====================

This guide covers how to set up a development machine, run the checks, and get a change merged into this fork. By taking part you agree to follow the [code of conduct](CODE_OF_CONDUCT.md).

This repository is a fork of [mieubrisse/agenc](https://github.com/mieubrisse/agenc). Changes to the fork, including everything about the Rex backend, belong here. Do not report a security problem in a public issue: follow [SECURITY.md](SECURITY.md) instead.

Start with an issue
-------------------

Open an issue before you write code, unless the change is a typo or a broken link. Agreeing on the problem first saves you from building something that cannot be merged. Search the existing issues before opening one.

Development setup
-----------------

Develop on macOS. The quality gate runs on macOS in CI, and some of its tests need macOS: `internal/launchd`'s tests shell out to `plutil`, because AgenC's cron scheduling runs through launchd. You need:

- Go, at the version in `go.mod`
- `bc`, which the coverage gate in `make check` uses (macOS ships it)
- `tmux` 3.3 or later and `fzf` for the E2E tests (`brew install tmux fzf`), and Claude Code installed

golangci-lint and deadcode need no install: `make check` installs the versions pinned in the `Makefile` into `_build/tools/` and always runs those.

Build through the Makefile, never with `go build` directly, because the Makefile stamps the version:

```sh
make build     # code generation, docs, the quality gate, then the binary in _build/agenc
make check     # the quality gate only: module tidiness, formatting, vet, lint, dead code, tests with race detection and coverage
make e2e       # builds the binary, creates an isolated test environment, runs scripts/e2e-test.sh and the palette tests, and tears it down
```

The first `make check` or `make build` in a clone runs `make setup`, which points `core.hooksPath` at `.githooks/`. From then on the pre-commit hook runs `make check` on every commit. Do not skip it with `--no-verify`.

### The test environment

`_build/agenc-test` runs AgenC against a self-contained instance in `_test-env/`, with its own database, config and server, so it never touches your real `~/.agenc`:

```sh
make test-env
./_build/agenc-test mission ls
make test-env-clean
```

Use it for any check you run by hand. A change to user-visible behaviour needs an E2E test in `scripts/e2e-test.sh`. Some tmux and Rex behaviour cannot be automated yet; say in the pull request which manual check you ran.

Before a non-trivial change, read `docs/system-architecture.md`, and update it in the same pull request if you change what it describes.

Commits
-------

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org): `type(scope): subject`, for example `fix(rex): keep the tab title when a mission restarts`. The `commit-lint` check (`@commitlint/config-conventional`) checks every commit in a pull request.

Every commit must carry a `Signed-off-by` line, which certifies that you wrote the change or have the right to submit it under the project's license, as set out in the [Developer Certificate of Origin](https://developercertificate.org). Add it with `-s`:

```sh
git commit -s -m "fix(rex): keep the tab title when a mission restarts"
```

The `DCO` check fails any pull request with a commit that lacks it. To fix commits you already made on your branch:

```sh
git rebase --signoff origin/main
git push --force-with-lease
```

Pull requests
-------------

- Keep each pull request small and about one thing, and link the issue it resolves with `Closes #<number>` in the description.
- Give the pull request a Conventional Commit title. Pull requests are squash-merged, so the title becomes the commit on `main`, and the `pr-lint` check enforces the format.
- Add or update tests for any change in behaviour, and update the docs when what a user sees changes.
- Never put tokens, secrets or private repository names in tests, fixtures, logs or screenshots.
- Fill in the pull request template, including how you verified the change.

CI runs `make check`, `make e2e` and `make vulncheck` on macOS, the DCO check, the commit and title checks, CodeQL and dependency review. The `main` ruleset requires `make check`, `make e2e`, `DCO`, `commit-lint` and `pr-lint` to pass, allows squash merges only, and requires every commit on `main` to be signed. A maintainer reviews every pull request before it is merged.

`govulncheck` fails a pull request when agenc's code can reach a function with a known vulnerability, in a dependency or in the Go standard library. It also runs weekly, because advisories appear without any code changing. Run it locally with `make vulncheck`. It is not part of `make check`, because it downloads the vulnerability database and the pre-commit hook should not depend on the network. The usual fix is a newer Go patch release in `go.mod` or a dependency bump.

Releases
--------

Contributors do not cut releases. A maintainer pushes a version tag, and the release workflow builds the archives with GoReleaser and publishes the GitHub release. Homebrew users get it through [swade1987/homebrew-tap](https://github.com/swade1987/homebrew-tap), which builds the formula from the release's source.

`CHANGELOG.md` records only changes that can break an existing setup, each with what to do on upgrade. If your change removes or renames a command, flag or config key, or changes behaviour an existing setup relies on, say so in the pull request.
