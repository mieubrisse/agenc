AgenC documentation site
========================

Status: draft for Steve's approval, 2026-12-18.

Intent
------

Today AgenC's documentation is a set of Markdown files in the repo. A reader has to know they exist, find them, and click around GitHub to get from one to the next. Steve wants a documentation website, built with Zensical and hosted on GitHub Pages, that is "all about user experience" and "saves people having to click around hunting for things in the repo itself".

It serves three readers, in Steve's words "anyone interested in the project", "new users about to install for the first time" and "existing users wanting to check something":

- **The curious visitor** wants to know what AgenC is and whether it is for them, in a minute.
- **The first-time installer** wants one clear path from nothing to a working first mission.
- **The existing user** wants to find one fact fast: a config key, a command's flags, what changed in an upgrade.

The writing must work for people who have never used AgenC as well as people who use it every day. Steve asked for Mermaid diagrams to explain concepts where a picture is clearer than prose.

Once the site is live, a v1.0.0 release follows. That is a separate step (see Non-goals).

Goals
-----

1. A site at `https://swade1987.github.io/agenc/`, rebuilt and published from `main` on every merge.
2. A home page that says what AgenC is, shows it in one diagram, gives the quick start, and sends each kind of reader to the right place.
3. Navigation arranged by what the reader is trying to do, not by file name:

   ```
   Home         What AgenC is · Quick start · Where to go next
   Get started  Installation · Your first mission (getting started) · How it works
   Guides       Rex terminal · 1Password secrets · Authentication
   Reference    Configuration · CLI commands · Upgrading
   Help         Troubleshooting · Verifying releases · Contributing · Architecture
   ```

4. Search across every published page, including all CLI command pages, so a user who types `terminalBackend` or `mission send-keys` lands on the answer.
5. Mermaid diagrams on the concepts a newcomer has to picture. Candidates, each to be kept only if it explains something the prose alone does not:
   - the home page: what a mission is (one repo clone plus one Claude, supervised by the server), from the README's existing diagram;
   - how it works: a mission's lifecycle (created, running, idle, stopped, resumed, archived);
   - getting started: from pressing Ctrl+Y to working in a new mission;
   - Rex: which terminal backend is chosen, and where a mission's tab goes on attach and detach;
   - authentication: how a mission signs in to Claude.
6. Light and dark themes, a link to the GitHub repo, and an "edit this page" link on every page.
7. A pull request that breaks the site (a broken link, a page that will not build) fails its checks before it merges.

Non-goals
---------

- **v1.0.0.** Deciding what 1.0 promises (which commands and config keys are stable) is its own short piece of work after the site ships.
- **Rewriting the guides into new tutorials.** Pages keep their content. They get the edits the site needs: working links, diagrams, and wording fixes where a newcomer would be lost. A full rewrite can happen page by page later.
- **Docs for each release version.** Zensical has no native versioning yet (its docs offer a transitional fork of `mike`). The site documents `main`, which is the latest release plus anything merged since.
- **A custom domain.** The default GitHub Pages address is used unless Steve asks for one.

Anti-goals
----------

These would make the site a failure even if it builds:

- **Internal material published.** Plans, design specs, research notes, the metrics baseline and the demo script are working documents for the people building AgenC. They must not be built at all. Hiding them from the navigation is not enough, because Zensical still builds and indexes pages left out of the navigation.
- **Two copies of the docs.** The site is built from `docs/` itself. Nothing is copied into a second folder, so the repo and the site cannot drift apart.
- **Claims the code does not support.** Every diagram and every new sentence about behaviour is checked against the code or a live command. The repo already enforces this for flags and config examples (`cmd/help_text_drift_test.go`, `internal/config/docs_yaml_roundtrip_test.go`); new pages must pass those tests too.
- **A site that rots silently.** If a link breaks or a page stops building, CI fails. Nobody should find out from a reader.

Constraints
-----------

- **Zensical is beta.** PyPI lists version 0.1.7 as "Development Status :: 4 - Beta". Pin the exact version so a new Zensical release cannot change the site unannounced.
- **The source folder is `docs/`.** Zensical reads it as its `docs_dir`, and keeps MkDocs' layout and configuration.
- **Excluding pages.** Zensical's `exclude_docs` setting (gitignore-style patterns) stops matched files from being built or served at all. It wins over `not_in_nav` and `draft_docs`. Files to exclude today: `docs/plans/`, `docs/superpowers/`, `docs/research/`, `docs/design/`, `docs/research-background-coding-agents-2026.md`, `docs/metrics-baseline.md`, `docs/2026-02-16_demo-script.md`.
- **Links that leave `docs/`.** Three user pages link outside the docs folder: `how-it-works.md` to `../readme-images/architecture.png`, `upgrading.md` to `../CHANGELOG.md`, and `verifying-releases.md` to `../.github/scripts/verify-release.sh`. On the site these would be broken. Zensical's docs do not say how it treats a link outside `docs_dir`, so the builder finds out on the first build.
- **Strict builds.** Zensical validates internal links and anchors at build time. With `strict = true` it reports every problem, then aborts with exit code 1. CI uses that.
- **Publishing.** GitHub Pages must be switched to publish from GitHub Actions. The repo is public and Pages is off today (`gh api repos/swade1987/agenc` on 2026-12-18: `visibility` public, `has_pages` false). Zensical's own workflow uses `actions/configure-pages`, `actions/upload-pages-artifact` and `actions/deploy-pages`, on `ubuntu-latest`. A Linux runner also avoids the macOS runner shortages seen on 2026-12-18.
- **Repo conventions.** Every action in `.github/workflows/` is pinned to a full commit SHA with its version in a comment. The new workflow does the same. Commits use Conventional Commits with `git commit -s`, and changes land through pull requests.
- **Generated CLI pages.** `make docs` (`cmd/gendocs`) writes the 105 pages under `docs/cli/` from the Cobra command tree. They are the CLI reference, as generated, and are not hand-edited.
- **The README is the GitHub front page.** It stays, links to the site, and keeps its own short quick start.

Approaches
----------

1. **The site built from `docs/` as it is, with a task-based navigation (chosen).** The existing pages and the generated CLI reference stay where they are. A Zensical config arranges them into the navigation above and excludes the internal material. A new home page is written. This keeps one source for everything.
2. **A separate site folder with rewritten copies of the pages.** It would allow web-first rewrites, but every change would have to be made twice, and the copies would drift. Rejected.
3. **Approach 1 plus a full rewrite of each page as a web tutorial.** Better reading for newcomers, but a much larger job that can happen page by page after launch. Deferred.

Steve chose approach 1 and added the Mermaid diagrams.

Decided
-------

- Zensical, on GitHub Pages, at the default address.
- Built from `docs/`, with internal material excluded so it is never built.
- The navigation sections above.
- A new home page.
- Mermaid diagrams where they explain a concept, written for people who have never used AgenC.
- v1.0.0 comes after the site, as its own step.

Settled after the builder check
-------------------------------

These are the designer's calls. Steve can overrule any of them.

- **Which files the drift tests scan.** The builder reads `cmd/help_text_drift_test.go` and `internal/config/docs_yaml_roundtrip_test.go` before writing a new page, and writes new pages to pass them. A new page gets no exemption.
- **Repo settings.** These are done with `gh api` from the session, once the workflow has merged, and each is read back to confirm it took effect:
  - switch Pages to publish from GitHub Actions;
  - set the repo's website field to the site;
  - add the strict docs build to `main`'s required status checks.

  All three can be reversed.
- **When the site builds.** The strict build runs on every pull request, as a check of its own, so a broken site cannot merge. Every push to `main` builds and deploys, with no path filter. A build takes seconds, and a filter could miss a generated page that changed.
- **README links.** They stay as repo-relative links, so they keep working on GitHub. The README gains a prominent link to the site near the top.
- **Mission states in the lifecycle diagram.** The states come from the code that computes them (`getMissionStatus` in `cmd/mission_ls.go`, and the status values it reads), not from the candidate list above.

Left to the builder
-------------------

- **Config format:** `zensical.toml` or `mkdocs.yml`. Both are supported. Prefer `zensical.toml` unless something needs the other.
- **The three links that leave `docs/`:** for example, move `architecture.png` into `docs/` and point the README at the new path, or link to the file on GitHub. Pick whichever builds strict and keeps the README working.
- **Contributing and Architecture pages:** `CONTRIBUTING.md` lives at the repo root, outside `docs/`. The page can be a short summary linking to the file on GitHub. `system-architecture.md` is already in `docs/` and can be published as is.
- **How the 105 CLI pages appear:** one "CLI commands" entry that opens `cli/agenc.md`, with the rest built and searchable but kept out of the sidebar, or a nested section. Choose what reads best.
- **Which candidate diagrams survive,** and their exact shape. Each is checked against the code.
- **Theme features:** search suggestions, instant navigation, code copy buttons and similar, set for a good reading experience.
- **Python packaging for CI:** a pinned `requirements` file, or `uv` with a lock file.
- **A local preview target** (for example `make docs-serve`) if it helps contributors. It is not required.

Success criteria
----------------

1. `https://swade1987.github.io/agenc/` returns the home page after a merge to `main`.
2. The navigation shows the five sections above, and every user guide is reachable from it.
3. No internal file is built: a request for, say, the published path of `docs/metrics-baseline.md` returns 404, and searching the site for a word found only in internal material finds nothing.
4. Searching the site for `terminalBackend` finds the configuration reference, and searching for `send-keys` finds the CLI page.
5. A strict build reports no warnings. A pull request that adds a broken internal link fails CI.
6. Every published Mermaid diagram renders, and each one has been checked against the code it describes.
7. The README links to the site, and the GitHub repo's website field points at it.
8. `make check` and `make e2e` still pass, including the help-text and config-example drift tests over any new page.
