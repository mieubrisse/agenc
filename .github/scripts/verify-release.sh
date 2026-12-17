#!/usr/bin/env bash
# Checks a downloaded release the way docs/verifying-releases.md tells users to: every expected
# file is present, checksums.txt verifies against its cosign bundle, every archive and SBOM is
# listed in checksums.txt and matches it, and each archive verifies against its own bundle. Exits
# non-zero on the first problem, with a GitHub Actions error annotation saying what it was.
#
# Usage: verify-release.sh <directory> <version without the v> <cosign verify-blob flags...>
# The flags say whose signature to accept. The release job passes the workflow's certificate
# identity and issuer; test-verify-release.sh passes a throwaway public key.
set -euo pipefail

dir=$1
version=$2
shift 2
cd "$dir"

fail() {
  echo "::error::release v$version: $*"
  exit 1
}

archives=()
for os in darwin linux; do
  for arch in arm64 amd64; do
    archives+=("agenc_${version}_${os}_${arch}.tar.gz")
  done
done

for f in checksums.txt checksums.txt.sigstore.json "${archives[@]}"; do
  [ -s "$f" ] || fail "$f is missing or empty"
done
for a in "${archives[@]}"; do
  for f in "$a.sigstore.json" "$a.sbom.json"; do
    [ -s "$f" ] || fail "$f is missing or empty"
  done
done

# checksums.txt says what every other file should hash to, so check its own signature before
# reading or hashing anything from it.
cosign verify-blob --bundle checksums.txt.sigstore.json "$@" checksums.txt ||
  fail "the cosign signature of checksums.txt does not verify"

# checksums.txt lines are "<sha256>  <file>". Every archive and SBOM must have one, and every
# listed file must match it. This is what covers the SBOMs: they are trusted through the signed
# checksums.txt, so any bundle of their own is not checked.
for a in "${archives[@]}"; do
  for f in "$a" "$a.sbom.json"; do
    awk -v f="$f" '$2 == f { found = 1 } END { exit !found }' checksums.txt || fail "$f is not listed in checksums.txt"
  done
done
shasum -a 256 -c checksums.txt || fail "a file does not match checksums.txt"

for f in "${archives[@]}"; do
  cosign verify-blob --bundle "$f.sigstore.json" "$@" "$f" || fail "the cosign signature of $f does not verify"
done
echo "release v$version: all files present, checksums match, signatures verify"
