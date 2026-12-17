Sign release archives and publish SBOMs and build provenance (#56)
==================================================================

Intent
------

A user can check a download against `checksums.txt`, but nothing shows this repository's release workflow built it. After this change every release carries a keyless cosign signature per archive and for `checksums.txt`, an SBOM per archive, and a GitHub build provenance attestation, and the release workflow verifies what it published before leaving it public. Homebrew builds from source, so this matters for direct downloads (the Linux install path in `docs/installation.md`) and for anyone auditing a release.

Approved by Steve in chat on 2026-12-15 ("build 56 as designed"), with the decision to prove real keyless signing on the next real release rather than cut one for this change.

Approach
--------

Port `swade1987/whatsapp-mcp`'s setup, which shipped v1.0.1 this way. Source files read: its `.goreleaser.yml`, `.github/workflows/release.yml`, `.github/scripts/verify-release.sh`, `.github/scripts/test-verify-release.sh`, `docs/verifying-releases.md`, and the "When a published release fails verification" section of its `CONTRIBUTING.md`. The commit that added verification there (b13df87) changed exactly those script, workflow, CONTRIBUTING and docs files, so all of them have a counterpart here.

Alternatives considered: a long-lived cosign key in a secret (rejected: a key to steal and rotate; keyless ties the signature to the workflow identity); attestation only, no cosign (rejected: the issue asks for signatures, and cosign bundles verify offline without the GitHub CLI).

Design
------

- `.goreleaser.yaml`: add `sboms: [{artifacts: archive}]` and a `signs:` entry for the `agenc` archive id with `cmd: cosign`, `signature: "${artifact}.sigstore.json"`, args `sign-blob --yes --oidc-provider=github-actions --bundle=${signature} ${artifact}`, `artifacts: all` (archives and `checksums.txt`). Archive names stay `agenc_<version>_<os>_<arch>.tar.gz`, so existing download links keep working (`.goreleaser.yaml:36`).
- `.github/workflows/release.yml`, `goreleaser` job: add `id-token: write` and `attestations: write`; install syft (`anchore/sbom-action/download-syft`) and cosign (`sigstore/cosign-installer`) before GoReleaser; pin GoReleaser to `v2.20.6`; after GoReleaser, attest provenance for `dist/*.tar.gz` and `dist/checksums.txt` with `actions/attest`; then download the published release and run `.github/scripts/verify-release.sh` with certificate identity `https://github.com/swade1987/agenc/.github/workflows/release.yml@refs/heads/main` and issuer `https://token.actions.githubusercontent.com`. The existing draft-on-failure step stays last (`.github/workflows/release.yml:128`, `if: failure() || cancelled()`) and so also covers a failed verification. The job stays on `ubuntu-latest` with harden-runner.
- `.github/scripts/verify-release.sh`: whatsapp-mcp's script with agenc's four archives (`darwin`/`linux` × `amd64`/`arm64`) and names.
- `.github/scripts/test-verify-release.sh`: whatsapp-mcp's test, adapted to agenc's names; signs a snapshot with a throwaway key and checks an untouched release passes and each missing, tampered or wrongly signed case fails with the expected message.
- `.github/workflows/release-check.yml`: install syft and cosign, build the snapshot with `--skip=sign` (pinned GoReleaser `v2.20.6`), then run the test script on `dist`. Add `.github/scripts/**` to its path filter. Fix its header comment, which still says releases run on a tag push.
- `docs/verifying-releases.md`: whatsapp-mcp's guide adapted to agenc: four archives, Linux and macOS architecture selection, agenc's identities and names, the Homebrew section saying the formula builds from source. No notarization section (agenc has no FAQ entry for it). Linked from `README.md`'s documentation list and from the Linux download step in `docs/installation.md`.
- `CONTRIBUTING.md`: replace the recovery paragraph in "Releases" with whatsapp-mcp's "When a published release fails verification" steps, adapted.

Constraints
-----------

- Every `uses:` pinned to a full SHA with its exact version in a comment (SHAs checked against the tags with `gh api repos/<action>/commits/<tag>`: sbom-action v0.24.4 `dfcb83b9…`, cosign-installer v4.1.4 `881c63bd…`, attest v4.2.2 `1e69f48a…`).
- No secret or stored key is added.
- Nothing tags, deletes or moves a release.

Not covered by this change
--------------------------

Real keyless signing needs a release run's OIDC token, so the first real proof is the next release. If it fails there, the release goes back to draft and the CONTRIBUTING steps apply.

Builder's calls
---------------

Wording of the docs, and the exact error texts, follow whatsapp-mcp's.
