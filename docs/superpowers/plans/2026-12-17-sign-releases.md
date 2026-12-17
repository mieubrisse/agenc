Sign Releases Implementation Plan
=================================

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every agenc release carries cosign signatures, SBOMs and build provenance, and the release workflow verifies them before leaving the release public.

**Architecture:** GoReleaser generates SBOMs with syft and signs archives and `checksums.txt` keylessly with cosign; `actions/attest` records provenance; a script re-downloads and verifies the published release. A pull-request job tests that script against a snapshot signed with a throwaway key.

**Tech Stack:** GoReleaser v2.20.6, cosign v3, syft, GitHub Actions, bash.

**Spec:** `docs/superpowers/specs/2026-12-17-sign-releases-design.md`

Global Constraints
------------------

- Source to port: `swade1987/whatsapp-mcp` files saved locally under `/private/tmp/claude-501/s/149028815909/scratchpad/wamcp-src/` (`.github/scripts/verify-release.sh`, `.github/scripts/test-verify-release.sh`, `docs/verifying-releases.md`, `CONTRIBUTING.md`); its `.goreleaser.yml` and `release.yml` are quoted in the spec's design. Every whatsapp-mcp literal (`whatsapp-mcp`, its archive naming `-v<ver>-darwin-<arch>`, macOS-only wording, `faq.md`, cgo/macOS-version checks, `.goreleaser.yml` filename) must become agenc's fact or be dropped.
- agenc archives: `agenc_<version>_<os>_<arch>.tar.gz` for `darwin`,`linux` × `amd64`,`arm64` (four). Config file is `.goreleaser.yaml`.
- Signing identity: `https://github.com/swade1987/agenc/.github/workflows/release.yml@refs/heads/main`, issuer `https://token.actions.githubusercontent.com`.
- Action pins (verified against tags): `anchore/sbom-action/download-syft@dfcb83b97731532d72be422cbc51ee64adb6fd56 # v0.24.4`, `sigstore/cosign-installer@881c63bd87e38389154debd8331404ce7ca8a3ab # v4.1.4`, `actions/attest@1e69f48acb82d1966a394da916b4c1698aa569d6 # v4.2.2`. Keep existing pins for other actions. GoReleaser `version: v2.20.6` in both workflows.
- Docs: Setext headers; no local paths, mission IDs or AgenC-setup details (public repo).
- Commits: `git commit -s`, Conventional Commits subject, no other trailers. Never `--no-verify`.

Review Focus
------------

1. A snapshot whose version string contains `-SNAPSHOT-<sha>`: the test script must derive names from `dist/metadata.json` and still find all four archives.
2. `shasum -a 256 -c checksums.txt` lists every file GoReleaser checksummed (archives and SBOMs); a missing listed file must fail, not be skipped.
3. Linux runner: `shasum` and `cosign` both available on `ubuntu-latest` after the installer steps.
4. The draft-on-failure step still runs after a verification failure (it is last, `if: failure() || cancelled()`).
5. `release-check.yml` path filter includes `.github/scripts/**`, so a change to the scripts runs the test.

---

### Task 1: Signing, SBOMs, provenance, verification and docs

**Files:**
- Modify: `.goreleaser.yaml`, `.github/workflows/release.yml`, `.github/workflows/release-check.yml`, `CONTRIBUTING.md` (Releases section), `README.md` (documentation list), `docs/installation.md` (Linux download step)
- Create: `.github/scripts/verify-release.sh`, `.github/scripts/test-verify-release.sh` (both executable), `docs/verifying-releases.md`

- [ ] **Step 1: Write the test first.** Create `test-verify-release.sh` and `verify-release.sh` adapted per the constraints. Cases: untouched passes; archive missing; archive bundle missing; SBOM missing; checksums.txt missing; checksums bundle missing; archive changed; SBOM changed; checksums.txt edited and not re-signed (must fail on the checksums signature); archive removed from a re-signed checksums.txt ("is not listed"); archive re-signed by another key; checksums.txt re-signed by another key. Use a linux archive in at least one case, so both OS families are exercised.
- [ ] **Step 2: Show the test can fail.** Before adding `sboms`/`signs` to `.goreleaser.yaml`, build a snapshot (`goreleaser release --snapshot --clean --skip=sign`) and run the test: it must fail (no SBOMs). Record the output.
- [ ] **Step 3: Configure GoReleaser** per the spec (`sboms`, `signs`). `goreleaser check` passes.
- [ ] **Step 4: Run the test green.** Rebuild the snapshot and run `.github/scripts/test-verify-release.sh dist`: every case reports `ok`, ending `all cases behaved`. Record the output.
- [ ] **Step 5: Workflows.** Edit `release.yml` and `release-check.yml` per the spec. `actionlint` on both passes; `shellcheck` on both scripts passes.
- [ ] **Step 6: Docs.** Write `docs/verifying-releases.md`, link it from `README.md` and `docs/installation.md`, and update `CONTRIBUTING.md`'s recovery steps. Every command in the doc names a real file or flag (check flags with `cosign verify-blob --help` and `gh attestation verify --help`).
- [ ] **Step 7: Commit** (pre-commit runs `make check`).
