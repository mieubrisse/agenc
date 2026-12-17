#!/usr/bin/env bash
# Tests verify-release.sh against a GoReleaser snapshot build. A snapshot is not signed, so this
# signs it with a throwaway cosign key, checks that the untouched files pass, and then that each
# kind of missing or tampered file fails. The keyless identity check the release job uses cannot run
# outside a release; here cosign checks the throwaway key instead.
#
# Usage: test-verify-release.sh <dist directory of a snapshot build>
set -euo pipefail

dist=$(cd "$1" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
version=$(jq -r .version "$dist/metadata.json")
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# A release directory laid out as `gh release download` leaves it, signed with a throwaway key.
cd "$work"
COSIGN_PASSWORD='' cosign generate-key-pair >/dev/null 2>&1
mv cosign.pub throwaway.pub
mv cosign.key throwaway.key
sign() {
  COSIGN_PASSWORD='' cosign sign-blob --yes --key "$work/$1" --use-signing-config=false --tlog-upload=false \
    --bundle "$2.sigstore.json" "$2" >/dev/null 2>&1
}
mkdir good
cp "$dist"/checksums.txt "$dist"/agenc_"${version}"_*.tar.gz* good/
(
  cd good
  for f in checksums.txt agenc_"${version}"_*.tar.gz; do sign throwaway.key "$f"; done
)
arm="agenc_${version}_darwin_arm64.tar.gz"
amd="agenc_${version}_linux_amd64.tar.gz"

verify() {
  "$here/verify-release.sh" "$1" "$version" --key "$work/throwaway.pub" --insecure-ignore-tlog=true
}

failures=0
# expect_fail <case> <command run in a fresh copy of the good release> <text the error must contain>
expect_fail() {
  rm -rf case && cp -R good case
  (cd case && eval "$2")
  if verify case >"$work/out.log" 2>&1; then
    echo "FAIL: $1: verify-release.sh passed"
    failures=$((failures + 1))
  elif ! grep -q "::error::.*$3" "$work/out.log"; then
    echo "FAIL: $1: the error does not say \"$3\":"
    grep '::error::' "$work/out.log" || echo "(no error annotation)"
    failures=$((failures + 1))
  else
    echo "ok: $1: $(grep -m1 '::error::' "$work/out.log")"
  fi
}

if verify good >"$work/out.log" 2>&1; then
  echo "ok: an untouched release passes"
else
  cat "$work/out.log"
  echo "FAIL: an untouched release did not pass"
  failures=$((failures + 1))
fi

expect_fail "archive missing" "rm $arm" "$arm is missing"
expect_fail "archive bundle missing" "rm $amd.sigstore.json" "$amd.sigstore.json is missing"
expect_fail "SBOM missing" "rm $arm.sbom.json" "$arm.sbom.json is missing"
expect_fail "checksums.txt missing" "rm checksums.txt" "checksums.txt is missing"
expect_fail "checksums.txt bundle missing" "rm checksums.txt.sigstore.json" "checksums.txt.sigstore.json is missing"
expect_fail "archive changed" "printf x >> $arm" "does not match checksums.txt"
expect_fail "SBOM changed" "printf x >> $amd.sbom.json" "does not match checksums.txt"
# Not re-signed, so the edit must be caught by checksums.txt's signature, before anything trusts its
# contents; were they read first, this would fail as "not listed" instead.
expect_fail "checksums.txt edited and not re-signed" \
  "grep -v ' $amd\$' checksums.txt > c && mv c checksums.txt" \
  "signature of checksums.txt does not verify"
expect_fail "archive not in checksums.txt, which was re-signed" \
  "grep -v ' $amd\$' checksums.txt > c && mv c checksums.txt && sign throwaway.key checksums.txt" \
  "$amd is not listed"
expect_fail "archive re-signed by another key" \
  "COSIGN_PASSWORD='' cosign generate-key-pair >/dev/null 2>&1 && mv cosign.key '$work/other.key' && rm cosign.pub && sign other.key $arm" \
  "signature of $arm does not verify"
expect_fail "checksums.txt re-signed by another key" \
  "COSIGN_PASSWORD='' cosign generate-key-pair >/dev/null 2>&1 && mv cosign.key '$work/other.key' && rm cosign.pub && sign other.key checksums.txt" \
  "signature of checksums.txt does not verify"

if [ "$failures" -ne 0 ]; then
  echo "$failures case(s) wrong"
  exit 1
fi
echo "all cases behaved"
