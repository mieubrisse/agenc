#!/usr/bin/env bash
# Turns on this repo's git hooks in the clone it lives in. Git never enables
# hooks from a cloned repo by itself, so until this (or any `make check` or
# `make build`) runs, `git commit` checks nothing and says nothing about it.
#
# .claude/settings.json runs this as a SessionStart hook, whose stdout Claude
# reads. So a failure is printed there, and the exit code stays 0.
set -u

repo_dirpath="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

output="$(make --no-print-directory -C "${repo_dirpath}" setup 2>&1)"
[ -n "${output}" ] && echo "${output}"

if [ "$(git -C "${repo_dirpath}" config core.hooksPath 2>/dev/null)" != ".githooks" ]; then
    echo "WARNING: the git hooks are NOT enabled in ${repo_dirpath}. 'git commit' here runs no checks: run 'make check' yourself before each commit, and do not report that the pre-commit hook ran."
fi
exit 0
