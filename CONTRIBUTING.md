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

Run `make setup` once in a new clone. It points `core.hooksPath` at `.githooks/`, and from then on the pre-commit hook runs `make check` on every commit. Until then, commits run no checks and git does not say so. The first `make check` or `make build` runs it for you, and so does starting Claude Code in the clone, through a hook in `.claude/settings.json`. Do not skip it with `--no-verify`.

### The test environment

`_build/agenc-test` runs AgenC against a self-contained instance in `_test-env/`, with its own database, config and server, so it never touches your real `~/.agenc`:

```sh
make test-env
./_build/agenc-test mission ls
make test-env-clean
```

Use it for any check you run by hand. A change to user-visible behaviour needs an E2E test in `scripts/e2e-test.sh`. Some tmux and Rex behaviour cannot be automated yet; say in the pull request which manual check you ran.

Before a non-trivial change, read `docs/system-architecture.md`, and update it in the same pull request if you change what it describes.

Documentation site
------------------

The pages in `docs/` are also published as a website at https://swade1987.github.io/agenc/, built with [Zensical](https://zensical.org). There is one copy of every page: edit the Markdown in `docs/`, and the site's home page is `docs/index.md`. Link between pages with relative paths such as `rex.md#using-it`, so a link works both on GitHub and on the site. Link to a file outside `docs/` with its full GitHub URL, because the site holds only the pages in `docs/`. The navigation and the pages kept out of the site (plans, specs, research) are set in `zensical.toml`; add a new user-facing page to its `nav`.

To preview the site, run `make docs-serve`; `make docs-site` builds it once in strict mode. Both install Zensical, at the version pinned in `requirements-docs.txt`, into `.venv-docs/` on first use. Diagrams are written in Mermaid inside the pages.

The `docs build` check builds the site on every pull request and fails on a link to a page or heading that does not exist. A push to `main` publishes the site. The pages in `docs/cli/` are generated from the command tree by `make docs`; edit the command's help text, not the page.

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

CI runs `make check`, `make e2e`, `make vulncheck` and `make rex-smoke` on macOS, the DCO check, the commit and title checks, CodeQL and dependency review. The `main` ruleset requires `make check`, `make e2e`, `make rex-smoke`, `DCO`, `commit-lint`, `pr-lint` and `govulncheck` to pass, allows squash merges only, and requires every commit on `main` to be signed. A maintainer reviews every pull request before it is merged.

`govulncheck` fails a pull request when agenc's code can reach a function with a known vulnerability, in a dependency or in the Go standard library. It also runs weekly, because advisories appear without any code changing. Run it locally with `make vulncheck`. It is not part of `make check`, because it downloads the vulnerability database and the pre-commit hook should not depend on the network. The usual fix is a newer Go patch release in `go.mod` or a dependency bump.

Releases
--------

Contributors do not cut releases. [release-please](https://github.com/googleapis/release-please) reads the Conventional Commit messages on `main` and keeps a release pull request open with the next version and its changelog, so that pull request is where to see what the next release holds. A maintainer merges it to publish the release: release-please tags the commit and creates the GitHub release, and the same workflow builds the archives with GoReleaser and uploads them. Homebrew users get it through [swade1987/homebrew-tap](https://github.com/swade1987/homebrew-tap), which builds the formula from the release's source.

The commit type decides the version, following [semantic versioning](https://semver.org): `fix` produces a patch release, `feat` a minor release, and a breaking change (a `!` after the type, or a `BREAKING CHANGE:` footer) a major release. [What 1.0 promises](docs/compatibility.md) says which changes count as breaking.

release-please runs as a GitHub App installed on this repository, not with the workflow's built-in token, because GitHub runs no checks on a pull request that the built-in token opens. The App needs these repository permissions and nothing else: Contents read and write, Pull requests read and write, Issues read and write, and Metadata read. Its client ID and private key are the repository secrets `RELEASE_APP_CLIENT_ID` and `RELEASE_APP_PRIVATE_KEY`, and `signoff` in `release-please-config.json` must name the App's bot account. The release workflow stops with an error that says what to fix if a secret or the sign-off is wrong.

`CHANGELOG.md` is generated; do not edit it. [`docs/upgrading.md`](docs/upgrading.md) is written by hand and records only changes that can break an existing setup, each with what to do on upgrade. If your change breaks something [What 1.0 promises](docs/compatibility.md) covers, such as removing or renaming a command, flag or config key, mark the commit as breaking and add an entry there in the same pull request. A breaking change waits for the next major version.

### When a published release fails verification

After uploading a release, the `goreleaser` job in [`.github/workflows/release.yml`](.github/workflows/release.yml) downloads it again and checks every file ([`docs/verifying-releases.md`](docs/verifying-releases.md) lists the checks). If that check or any earlier step fails, or the run is cancelled, the job turns the release back into a draft so nobody downloads a broken one. The `::error::` line in the job log says what was wrong. To recover:

1. Publish the release again with `gh release edit <tag> --draft=false`. Do this before re-running: GoReleaser finds the release through GitHub's get-release-by-tag API, which returns only published releases, so a re-run against the draft would create a second release for the same tag. If you do not want the bad assets public while the job runs, delete them first with `gh release delete-asset <tag> <file>`.
2. Re-run the failed `goreleaser` job. `replace_existing_artifacts` in [`.goreleaser.yaml`](.goreleaser.yaml) replaces any assets still there, and the job checks the release again.
3. If it fails again with the same error, re-running will not fix it. Leave the release as a draft, fix the cause on `main`, and ship the fix as the next release.
