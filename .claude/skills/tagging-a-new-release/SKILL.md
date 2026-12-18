---
name: tagging-a-new-release
description: >-
  Guides a release of this project, which release-please cuts from its release
  pull request. Invoke when the user asks to tag, release, cut a release, bump
  the version, publish a new version, or asks what the next release holds.
  Reads the release pull request, checks the upgrade guide covers every
  breaking change, presents the version for approval, merges, and confirms the
  release and the Homebrew formula.
---

Tagging a New Release
=====================

Nobody tags this repository by hand. [release-please](https://github.com/googleapis/release-please) reads the Conventional Commit messages on `main` and keeps one release pull request open (head branch `release-please--branches--main`, label `autorelease: pending`) with the next version and the `CHANGELOG.md` section for it. Merging that pull request is the release: in the same run of `.github/workflows/release.yml`, release-please tags the merge commit and creates the GitHub release with that changelog section as its notes, and GoReleaser uploads the archives. Homebrew users get it through `swade1987/homebrew-tap`, whose `bump` workflow builds the formula from the release's source and opens a pull request on the tap. CONTRIBUTING.md, under Releases, explains the machinery and how to recover a failed run.

So the work of a release is judgement, not mechanics: is this the version the user wants, and does someone upgrading know what to do?

Invariants
----------

**Never delete or move a tag**, and never push one by hand. A pushed tag is in changelogs, Homebrew formula URLs and audit trails. If a release run fails, the tag stays: recover as CONTRIBUTING.md says, or fix forward with a new release.

**Merging the release pull request needs the user's explicit approval of that version.** Approval for 0.17.0 is not approval for 0.17.1, and the pull request's version moves whenever a commit lands on `main`, so the approval is for the head commit you showed them.

**Edit the release only through `main`.** release-please rewrites its own branch on every push to `main`, so a commit pushed to the release pull request is lost. To change the changelog wording or the version, change `main`. A `Release-As: x.y.z` footer on a commit on `main` sets the version, but this repository squash-merges and GitHub builds the squash message from the pull request, not the commit: when #119 carried the footer for 1.0.0, the commit on `main` kept only the subject and sign-off and release-please proposed 0.19.2. So put the footer in the squash message itself, `gh pr merge <number> --squash --body "$(printf 'Release-As: x.y.z\n\nSigned-off-by: <name> <email>')"`, with the sign-off of the pull request's commit, because `--body` replaces the default message that would have carried it; then read the merge commit's message on `main` afterwards to confirm it is there.

Workflow
--------

### 1. Read the release pull request

```bash
gh pr list --repo swade1987/agenc --label "autorelease: pending" --json number,title,headRefOid,url
gh pr view <number> --repo swade1987/agenc
gh pr diff <number> --repo swade1987/agenc
```

If there is none, nothing releasable has merged since the last release: `docs`, `ci`, `test` and `chore` commits do not make one. Say so rather than forcing a release.

Check the version against the commits in it. From 1.0, a breaking change bumps the major version, a `feat` the minor version, and `fix` alone gives a patch. A breaking change is anything `docs/compatibility.md` promises to keep, so a major release should be rare and deliberate: if one appears, confirm with the user that they mean to ship 2.0 rather than hold the change.

### 2. Check the upgrade guide covers every breaking change

`docs/upgrading.md` is the hand-written guide for anything that can break an existing setup: a removed or renamed command, flag or config key, a new minimum version of a dependency, or a behaviour an existing setup relies on. Each entry has a **Migration:** section.

For every breaking change in the release, whether the changelog marks it as breaking or not, there must be an entry. Each entry for this release still reads *Not yet released.*; change it to *Shipped in v<version>.* in a pull request to `main` before you merge the release, so the tagged source says which version it shipped in. If a breaking change has no entry, write one in the same pull request.

Check every claim in an entry against the code or a live command, not against the pull request that made the change. A pull request body is a snapshot of what its author believed; in the v0.15.0 notes four claims drafted faithfully from long, well-evidenced pull request bodies were wrong: a remedy that failed on the path users hit first (`cmd/tmux_attach.go` held the right one), a new `QUOTA` state left out (`cmd/mission_ls.go`), a set described by its memorable members (`internal/config/protected_env_vars.go` held ten protected variables, two not named `AGENC_*`), and a dependency version taken from an author's machine. Have a subagent review new entries against the code: the author knows which pull request each claim came from, and that is what makes a wrong claim look checked.

### 3. Present the release, then wait

Show the user:

1. The version, and the head commit of the release pull request
2. The changelog section from the pull request
3. The breaking changes and their `docs/upgrading.md` entries, or that the release breaks nothing

<confirmation-gate>
STOP and wait for the user to approve that version. If they want a different number, land a `Release-As:` footer on `main` as above and show them the updated pull request.
</confirmation-gate>

### 4. Merge it

Re-read the pull request's head commit; if it moved since step 3, go back to step 3. Merge with a squash, pinned to that commit:

```bash
gh pr merge <number> --repo swade1987/agenc --squash --body "" --match-head-commit <sha>
```

### 5. Confirm the release run for this merge

Find the `release` run for the merge commit, not the most recent run, and watch it:

```bash
gh run list --repo swade1987/agenc --workflow=release.yml --commit <merge-sha> --json databaseId,status,conclusion
gh run watch <run-id> --repo swade1987/agenc --exit-status
```

Both jobs must succeed: `release-please` (it tagged and published) and `goreleaser` (it uploaded). Then check the release itself: `gh release view v<version> --repo swade1987/agenc --json isDraft,assets` must show it published, with the four archives and `checksums.txt`. A draft means the `goreleaser` job failed; CONTRIBUTING.md says how to recover.

### 6. Confirm to the user

Report:

- The version and the link to its release page
- Whether the tap's formula moved to it. The tap's `bump` workflow runs daily and can be started by hand (`gh workflow run bump.yml --repo swade1987/homebrew-tap`); it opens a pull request that merges itself once its checks pass. Read `Formula/agenc.rb` on the tap's `main` rather than assuming
- That `brew upgrade agenc` picks it up only once the formula has moved
- Anything you could not verify, named as unverified

*Maintainer lineage for this skill lives in `design.md` beside this file.*
