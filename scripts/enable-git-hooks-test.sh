#!/usr/bin/env bash
# Tests that starting Claude in a fresh clone turns the git hooks on: runs the
# SessionStart command from .claude/settings.json in a throwaway repo and checks
# that the next commit runs the hook, and that a failure is said out loud.
# Needs no network. Runs under macOS's bash 3.2 as well as Linux bash.
set -u

script_dirpath="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root_dirpath="$(cd "${script_dirpath}/.." && pwd)"

# See scripts/pre-commit-hook-test.sh: git exports these when it runs the hook.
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

# The command exactly as settings.json holds it, with its JSON quotes unescaped.
hook_command="$(sed -n 's/.*"command": "\(.*enable-git-hooks\.sh.*\)".*/\1/p' "${root_dirpath}/.claude/settings.json" | sed 's/\\"/"/g')"
if [ -z "${hook_command}" ]; then
    echo "FAIL: .claude/settings.json has no hook that runs scripts/enable-git-hooks.sh"
    exit 1
fi

repo="${fixture_dirpath}/repo"
mkdir -p "${repo}/scripts" "${repo}/.githooks"
cp "${root_dirpath}/Makefile" "${root_dirpath}/go.mod" "${repo}/"
cp "${script_dirpath}/enable-git-hooks.sh" "${repo}/scripts/"
printf '#!/bin/sh\necho hook-ran\n' > "${repo}/.githooks/pre-commit"
chmod +x "${repo}/.githooks/pre-commit"
cd "${repo}" || exit 1
git init -q
git config user.name test
git config user.email test@example.com
git config commit.gpgsign false
git add -A

# Control: without the session hook, a commit runs nothing. An empty global
# config keeps the developer's own core.hooksPath out of it.
export GIT_CONFIG_GLOBAL=/dev/null
out="$(git commit -m control 2>&1)"
if grep 'hook-ran' <<< "${out}" >/dev/null; then
    fail "(a) a fresh clone does not run the hook by itself: ${out}"
else
    pass "(a) a fresh clone does not run the hook by itself"
fi

out="$(CLAUDE_PROJECT_DIR="${repo}" bash -c "${hook_command}" 2>&1)"; rc=$?
commit_out="$(git commit --allow-empty -m enabled 2>&1)"
if [ ${rc} -eq 0 ] && grep 'hook-ran' <<< "${commit_out}" >/dev/null; then
    pass "(b) after the session hook, a commit runs the pre-commit hook"
else
    fail "(b) after the session hook, a commit runs the pre-commit hook (rc=${rc}): ${out} ${commit_out}"
fi

out="$(CLAUDE_PROJECT_DIR="${repo}" bash -c "${hook_command}" 2>&1)"
if [ -z "${out}" ]; then
    pass "(c) it is silent once the hooks are on"
else
    fail "(c) it is silent once the hooks are on: ${out}"
fi

# A held config lock makes `git config` fail for real.
git config --unset core.hooksPath
: > .git/config.lock
out="$(CLAUDE_PROJECT_DIR="${repo}" bash -c "${hook_command}" 2>&1)"; rc=$?
rm -f .git/config.lock
if [ ${rc} -eq 0 ] && grep 'NOT enabled' <<< "${out}" >/dev/null && ! grep 'Git hooks configured' <<< "${out}" >/dev/null; then
    pass "(d) a failure to enable the hooks is reported"
else
    fail "(d) a failure to enable the hooks is reported (rc=${rc}): ${out}"
fi

if [ "${failures}" -ne 0 ]; then
    echo "${failures} check(s) failed"
    exit 1
fi
echo "All enable-git-hooks checks passed"
