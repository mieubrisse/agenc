#!/usr/bin/env bash
# Tests .githooks/pre-commit in a throwaway repo: `git commit -a` must work
# (git hands the hook a temporary index in GIT_INDEX_FILE, and the hook must read
# that one, not the real index), cmd/ changes must trigger `make docs`, and an
# internal/ package change without the architecture doc must be refused.
# Needs no network. Runs under macOS's bash 3.2 as well as Linux bash.
set -u

script_dirpath="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
hook_filepath="${script_dirpath}/../.githooks/pre-commit"

# A caller (including git, when this runs from the hook) may export variables
# that point git at another repository; the test repo must not inherit them.
unset GIT_DIR GIT_INDEX_FILE GIT_WORK_TREE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES

fixture_dirpath="$(mktemp -d)"
cleanup() {
    # Only the fixture this run created.
    rm -rf "${fixture_dirpath}"
}
trap cleanup EXIT

failures=0
pass() { echo "PASS: $1"; }
fail() { echo "FAIL: $1"; failures=$((failures + 1)); }

repo="${fixture_dirpath}/repo"
bin_dirpath="${fixture_dirpath}/bin"
make_log="${fixture_dirpath}/make.log"
mkdir -p "${repo}" "${bin_dirpath}"

# A stub make records its arguments and succeeds, so the hook's own logic is
# what is tested, not the real quality checks.
printf '#!/bin/sh\necho "$@" >> "%s"\n' "${make_log}" > "${bin_dirpath}/make"
chmod +x "${bin_dirpath}/make"
export PATH="${bin_dirpath}:${PATH}"

cd "${repo}" || exit 1
git init -q
git config user.name test
git config user.email test@example.com
git config commit.gpgsign false
mkdir -p hooks cmd internal/a docs/cli
cp "${hook_filepath}" hooks/pre-commit
chmod +x hooks/pre-commit
git config core.hooksPath hooks
echo one > f.txt
echo pkg > cmd/x.go
echo pkg > internal/a/x.go
echo arch > docs/system-architecture.md
echo cli > docs/cli/c.md
git add -A
git -c core.hooksPath=/dev/null commit -q -m init
: > "${make_log}"

# (a) commit -a with a modified tracked file succeeds and commits the change.
echo two > f.txt
out="$(git commit -a -m a 2>&1)"; rc=$?
if [ ${rc} -eq 0 ] && [ "$(git show HEAD:f.txt)" = "two" ] && [ -z "$(git status --porcelain)" ]; then
    pass "(a) commit -a commits a modified tracked file"
else
    fail "(a) commit -a commits a modified tracked file (rc=${rc}): ${out}"
fi

# (b) a staged cmd/ file makes the hook run `make docs`.
: > "${make_log}"
echo changed > cmd/x.go
git add cmd/x.go
out="$(git commit -m b 2>&1)"; rc=$?
if [ ${rc} -eq 0 ] && grep -x 'docs' "${make_log}" >/dev/null; then
    pass "(b) a staged cmd/ file runs make docs"
else
    fail "(b) a staged cmd/ file runs make docs (rc=${rc}, make saw: $(tr '\n' ',' < "${make_log}")): ${out}"
fi

# (b2) the same through commit -a, which only the temporary index shows.
: > "${make_log}"
echo changed again > cmd/x.go
out="$(git commit -a -m b2 2>&1)"; rc=$?
if [ ${rc} -eq 0 ] && grep -x 'docs' "${make_log}" >/dev/null; then
    pass "(b2) a cmd/ change reaching the commit through -a runs make docs"
else
    fail "(b2) a cmd/ change reaching the commit through -a runs make docs (rc=${rc}, make saw: $(tr '\n' ',' < "${make_log}")): ${out}"
fi

# (c) a new internal/ package without the architecture doc is refused.
mkdir -p internal/b
echo pkg > internal/b/x.go
git add internal/b
out="$(git commit -m c 2>&1)"; rc=$?
if [ ${rc} -ne 0 ] && echo "${out}" | grep 'internal/ package directories have changed' >/dev/null; then
    pass "(c) a new internal/ package without the architecture doc is refused"
else
    fail "(c) a new internal/ package without the architecture doc is refused (rc=${rc}): ${out}"
fi
git reset -q
rm -rf internal/b

# (c2) the same change reaching the commit only through -a: removing a package.
rm -rf internal/a
out="$(git commit -a -m c2 2>&1)"; rc=$?
if [ ${rc} -ne 0 ] && echo "${out}" | grep 'internal/ package directories have changed' >/dev/null; then
    pass "(c2) an internal/ package removed through -a without the architecture doc is refused"
else
    fail "(c2) an internal/ package removed through -a without the architecture doc is refused (rc=${rc}): ${out}"
fi

# (d) the same change with the architecture doc modified too goes through.
echo arch2 > docs/system-architecture.md
out="$(git commit -a -m d 2>&1)"; rc=$?
if [ ${rc} -eq 0 ] && [ -z "$(git ls-tree --name-only -d HEAD internal/ | grep -x 'internal/a')" ]; then
    pass "(d) an internal/ package change with the architecture doc updated is accepted"
else
    fail "(d) an internal/ package change with the architecture doc updated is accepted (rc=${rc}): ${out}"
fi

if [ "${failures}" -ne 0 ]; then
    echo "${failures} check(s) failed"
    exit 1
fi
echo "All pre-commit hook checks passed"
