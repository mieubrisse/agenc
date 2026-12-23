#!/usr/bin/env bash
set -euo pipefail
script_dirpath="$(cd "$(dirname "${0}")" && pwd)"

# When the developer runs `make e2e` from inside a real AgenC mission, their
# shell has AGENC_MISSION_UUID set — but the test environment has its own
# isolated mission DB that doesn't know about the parent mission. Strip the
# var here so commands picking up env-var defaults (e.g. `notification new`)
# don't try to resolve a UUID that only exists in the parent's universe.
unset AGENC_MISSION_UUID

# Physical path (pwd -P), matching the agenc-test wrapper and `make test-env`:
# on macOS /tmp is a symlink to /private/tmp, and the pool session name is a
# hash of the AGENC_DIRPATH string, so every path this script compares against
# AgenC must use the same spelling the wrapper hands the server (KEV-328).
repo_dirpath="$(cd "${script_dirpath}/.." && pwd -P)"
agenc_test="${repo_dirpath}/_build/agenc-test"

# The test server writes the same database this script reads and edits, and
# the sqlite3 CLI's busy timeout is 0, so a statement that lands while the
# server holds a write lock fails at once with "database is locked" and,
# under set -e, ends the suite with no summary. Every sqlite3 call here waits
# for the lock instead, as scripts/e2e-palette-test.sh's does.
sqlite3() {
    command sqlite3 -cmd ".timeout 10000" "$@"
}

passed=0
failed=0
skipped=0
total=0

# Every skip names one of these classes, so the summary can report what kind of
# coverage a run lacked rather than a bare number (KEV-121). Only the first is
# expected anywhere: no environment this suite runs in has an authenticated
# Claude conversation, so those checks skip on a laptop and in CI alike. Every
# other class means a precondition the suite expected did not appear, and CI
# sets E2E_FAIL_ON_ENVIRONMENT_SKIP=1 to fail on them, because a green run that
# quietly skipped them would report coverage it does not have.
#
# The suite needs claude installed: mission new fails with an error when the
# server cannot resolve claude, so without it every mission create fails
# rather than surfacing as no-claude-process skips.
#
# The checks that cannot run in CI, or anywhere else this suite runs, are the
# needs-claude-conversation ones, each pinned by unit tests instead:
#   - "search-fzf orders results newest-first": needs indexed session content
#     and a session title, both written only by a live conversation.
#   - "mission peers emits no ANSI": a peer row needs a live Claude session.
#   - "mission search emits no ANSI": a hit needs indexed session content.
# .github/workflows/e2e.yml names the same list. Keep the two in step.
SKIP_CLASS_NEEDS_CONVERSATION="needs-claude-conversation"
SKIP_CLASS_NO_CLAUDE="no-claude-process"
SKIP_CLASS_NO_WRAPPER_STATE="no-wrapper-state"
SKIP_CLASS_FIXTURE_MISSING="fixture-missing"
SKIP_CLASSES="${SKIP_CLASS_NEEDS_CONVERSATION} ${SKIP_CLASS_NO_CLAUDE} ${SKIP_CLASS_NO_WRAPPER_STATE} ${SKIP_CLASS_FIXTURE_MISSING}"

describe_skip_class() {
    case "${1}" in
        "${SKIP_CLASS_NEEDS_CONVERSATION}") echo "needs an authenticated Claude conversation to populate its rows; no environment this suite runs in has one, with or without credentials" ;;
        "${SKIP_CLASS_NO_CLAUDE}") echo "no Claude process appeared for the mission although the server found claude (the spawn or Claude itself failed), or a check that runs claude directly found none on PATH" ;;
        "${SKIP_CLASS_NO_WRAPPER_STATE}") echo "the wrapper reported no state over its socket: the socket path exceeds the macOS 104-byte limit (KEV-72)" ;;
        "${SKIP_CLASS_FIXTURE_MISSING}") echo "an earlier step that builds this check's fixture (a mission, its tmux pane, the server PID file, a process environment) failed" ;;
        *) echo "unknown skip class '${1}'" ;;
    esac
}

# One line per skip, "<class>", so the summary can count them per class.
skip_classes_seen=""

# E2E_KNOWN_SKIPS is a newline-separated list of check names that the caller
# knows will skip for a defect tracked elsewhere. A listed check that skips does
# not trip E2E_FAIL_ON_ENVIRONMENT_SKIP. A listed check that runs fails the
# suite, so the entry is deleted by the change that fixed it rather than left
# to excuse a future regression.
known_skips_taken=""

# Records a skip of the check whose name the caller has already printed. Pass
# the check's name as the third argument for it to be matchable against
# E2E_KNOWN_SKIPS.
record_skip() {
    local skip_class="${1}"
    local detail="${2}"
    local check_name="${3:-}"
    skipped=$((skipped + 1))
    if [ -n "${check_name}" ] && printf '%s\n' "${E2E_KNOWN_SKIPS:-}" | grep -xF -- "${check_name}" >/dev/null; then
        echo "SKIP [${skip_class}] (${detail}) [known: listed in E2E_KNOWN_SKIPS]"
        known_skips_taken="${known_skips_taken}${check_name}"$'\n'
        return 0
    fi
    echo "SKIP [${skip_class}] (${detail})"
    skip_classes_seen="${skip_classes_seen}${skip_class}"$'\n'
}

# Every check in this script that asks "does this output contain X" goes through
# text_matches (for text already captured) or command_output_matches (for a
# command's output). Never pipe a command into `grep -q`: the preflight check
# below refuses to run the suite if one appears.
#
# The reason is invisible at a glance. Under this script's `set -o pipefail`,
# `producer | grep -q PATTERN` reports FAILURE when the pattern IS found, any
# time the producer still has output to write after the matching line: grep -q
# exits on its first match, the producer's next write hits a closed pipe, the
# producer dies of SIGPIPE (exit 141), and pipefail makes 141 the pipeline's
# status. It needs all three -- an early match, a producer still writing, and
# pipefail -- so the same line typed into an interactive shell succeeds, and a
# single trial can lose the race and "disprove" it. `echo "${var}" | grep -q` is
# not exempt either: once the text outgrows the pipe buffer (64 KiB on macOS),
# echo is still writing when grep exits.
#
# It fails silently in every direction, which is how it survived. In a "must
# contain" check a match reads as a failed test. In a "must not contain" check
# a regression reads as a pass. In a guard it reads as a SKIP that looks like an
# environment limitation: the idle-timeout assertions below skipped on every
# machine for this reason while two investigations looked at socket paths and
# auth (KEV-77).
#
# Matching a here-string removes the producer from the pipeline: the shell has
# written the whole text before grep starts, so there is nothing left to kill.

# text_matches <text> <grep-args...>
# grep -q with the given arguments, run over the text. Returns 0 on a match and
# 1 on none. A grep error (a malformed pattern) stops the suite, because read as
# "no match" it would pass every "must not contain" check that used it.
text_matches() {
    local text="${1}"
    shift
    local grep_status=0
    grep -q "${@}" <<< "${text}" || grep_status=$?
    if [ "${grep_status}" -gt 1 ]; then
        echo "ERROR: grep failed (exit ${grep_status}) with arguments '${*}'" >&2
        exit 1
    fi
    return "${grep_status}"
}

# command_output_matches <extended-regex> <command...>
# Runs the command to completion, then matches its stdout and stderr against the
# regex line by line. Returns 0 on a match, 1 when the command succeeded and
# nothing matched, and 2 when the command itself exited non-zero, leaving that
# exit status in last_command_exit (0 otherwise). A check that skips or passes
# on "no match" must treat 2 differently: a probe whose command died is a broken
# check, not an environment that cannot cover the behaviour.
last_command_exit=0
command_output_matches() {
    local pattern="${1}"
    shift
    local output
    last_command_exit=0
    output="$("${@}" 2>&1)" || last_command_exit=$?
    if [ "${last_command_exit}" -ne 0 ]; then
        return 2
    fi
    text_matches "${output}" -E -- "${pattern}"
}

# short_id_from_create_output <text>
# Echoes the short ID from a `mission new` output's "Created mission:" line.
# awk reads to the end of the text rather than exiting on the match, so it can
# never be the early-exiting reader text_matches warns about.
short_id_from_create_output() {
    awk '!found && /^Created mission:/ { print $3; found = 1 }' <<< "${1}"
}

# create_mission_and_echo_short_id <mission-new-args...>
# Runs `mission new` to completion and echoes the short ID it created. A failed
# `mission new` stops the suite, with its output, since some callers would read
# a missing ID as a skip. Never pipe `mission new` into an early-exiting reader:
# it writes "Running headless" after the "Created mission:" line, so a reader
# that exits on that line kills it with SIGPIPE whenever it wins the race, and
# the suite ends there with exit 141 and no message (KEV-223, CI run
# 44958563319).
create_mission_and_echo_short_id() {
    local output
    local exit_status=0
    output="$("${agenc_test}" mission new "${@}" 2>&1)" || exit_status=$?
    if [ "${exit_status}" -ne 0 ]; then
        echo "ERROR: mission new ${*} exited ${exit_status}: ${output}" >&2
        exit 1
    fi
    short_id_from_create_output "${output}"
}

# Poll `mission inspect` until it reports the wanted status, or give up after 20
# seconds. Returns 0 on match; on failure, last_command_exit tells a dead
# `mission inspect` apart from a status that never arrived.
#
# Polling, because the server asks the wrapper for its state over a socket with
# a 500ms budget (wrapperQueryTimeout), tuned for `mission ls` being
# interactive; under the load this suite generates that query can time out,
# claude_state comes back nil and `mission inspect` falls back to RUNNING. A
# single sample can therefore report a failure that says nothing about the
# state machine.
#
# Polling makes an assertion meaningful only when the status is CHANGING to the
# wanted value, or when the alternative cannot change back. Asserting a status
# the mission already holds proves nothing on its own -- the first sample
# returns immediately whether or not the event under test did anything.
await_mission_status() {
    local uuid="${1}"
    local wanted="${2}"
    local deadline=$((SECONDS + 20))
    while [ "${SECONDS}" -lt "${deadline}" ]; do
        if command_output_matches "^Status:[[:space:]]+${wanted}([[:space:]]|$)" \
            "${agenc_test}" mission inspect "${uuid}"; then
            return 0
        fi
        sleep 2
    done
    return 1
}

run_test() {
    local test_name="${1}"
    shift
    local expected_exit="${1}"
    shift

    total=$((total + 1))
    printf "  %-50s " "${test_name}..."

    local output
    local actual_exit=0
    output=$("$@" 2>&1) || actual_exit=$?

    if [ "${actual_exit}" -ne "${expected_exit}" ]; then
        echo "FAIL (exit ${actual_exit}, expected ${expected_exit})"
        if [ -n "${output}" ]; then
            echo "    Output: ${output}" | head -5
        fi
        failed=$((failed + 1))
        return
    fi

    echo "PASS"
    passed=$((passed + 1))
}

run_test_output_contains() {
    local test_name="${1}"
    shift
    local expected_pattern="${1}"
    shift

    total=$((total + 1))
    printf "  %-50s " "${test_name}..."

    local output
    local actual_exit=0
    output=$("$@" 2>&1) || actual_exit=$?

    if [ "${actual_exit}" -ne 0 ]; then
        echo "FAIL (exit ${actual_exit}, expected 0)"
        if [ -n "${output}" ]; then
            echo "    Output: ${output}" | head -5
        fi
        failed=$((failed + 1))
        return
    fi

    if ! text_matches "${output}" -E -- "${expected_pattern}"; then
        echo "FAIL (output missing pattern: ${expected_pattern})"
        echo "    Output: ${output}" | head -5
        failed=$((failed + 1))
        return
    fi

    echo "PASS"
    passed=$((passed + 1))
}

# The negative of run_test_output_contains: the command must exit 0 and its
# output must NOT match the regex. The exit check matters as much as the match:
# a command that died printed nothing, and nothing never matches.
run_test_output_lacks() {
    local test_name="${1}"
    shift
    local unexpected_pattern="${1}"
    shift

    total=$((total + 1))
    printf "  %-50s " "${test_name}..."

    local output
    local actual_exit=0
    output=$("$@" 2>&1) || actual_exit=$?

    if [ "${actual_exit}" -ne 0 ]; then
        echo "FAIL (exit ${actual_exit}, expected 0)"
        if [ -n "${output}" ]; then
            echo "    Output: ${output}" | head -5
        fi
        failed=$((failed + 1))
        return
    fi

    if text_matches "${output}" -E -- "${unexpected_pattern}"; then
        echo "FAIL (output contains pattern: ${unexpected_pattern})"
        echo "    Output: ${output}" | head -5
        failed=$((failed + 1))
        return
    fi

    echo "PASS"
    passed=$((passed + 1))
}

# run_test_exit_output_contains "name" <exit> "<regex>" <command...>
# Like run_test_output_contains, but the command's exit status must be <exit>,
# or 0 or 1 when <exit> is "0or1". For a command whose exit status depends on
# the machine (agenc doctor fails when claude will not run, which this suite
# cannot control) while what it prints does not.
run_test_exit_output_contains() {
    local test_name="${1}"
    shift
    local expected_exit="${1}"
    shift
    local expected_pattern="${1}"
    shift

    total=$((total + 1))
    printf "  %-50s " "${test_name}..."

    local output
    local actual_exit=0
    output=$("$@" 2>&1) || actual_exit=$?

    local exit_ok=false
    if [ "${expected_exit}" = "0or1" ]; then
        if [ "${actual_exit}" -le 1 ]; then
            exit_ok=true
        fi
    elif [ "${actual_exit}" -eq "${expected_exit}" ]; then
        exit_ok=true
    fi
    if [ "${exit_ok}" != true ]; then
        echo "FAIL (exit ${actual_exit}, expected ${expected_exit})"
        echo "    Output: ${output}" | head -5
        failed=$((failed + 1))
        return
    fi

    if ! text_matches "${output}" -E -- "${expected_pattern}"; then
        echo "FAIL (output missing pattern: ${expected_pattern})"
        echo "    Output: ${output}" | head -5
        failed=$((failed + 1))
        return
    fi

    echo "PASS"
    passed=$((passed + 1))
}

# Polls a command until its output matches a pattern, or the deadline passes.
# For behaviour a server background loop produces on its own schedule, where the
# test cannot make the clock move and asserting immediately would only ever
# assert "not yet".
run_test_eventually_output_contains() {
    local test_name="${1}"
    shift
    local expected_pattern="${1}"
    shift
    local timeout_seconds="${1}"
    shift

    total=$((total + 1))
    printf "  %-50s " "${test_name}..."

    local deadline=$((SECONDS + timeout_seconds))
    local output=""
    while [ "${SECONDS}" -lt "${deadline}" ]; do
        output=$("$@" 2>&1) || true
        if text_matches "${output}" -E -- "${expected_pattern}"; then
            echo "PASS"
            passed=$((passed + 1))
            return
        fi
        sleep 5
    done

    echo "FAIL (pattern never appeared within ${timeout_seconds}s: ${expected_pattern})"
    echo "    Last output: ${output}" | head -5
    failed=$((failed + 1))
}

# Run a command and accept any exit code <= 1 (i.e. it did not crash/segfault).
# Useful for commands that require a server but should not panic without one.
run_test_no_crash() {
    local test_name="${1}"
    shift

    total=$((total + 1))
    printf "  %-50s " "${test_name}..."

    local output
    local actual_exit=0
    output=$("$@" 2>&1) || actual_exit=$?

    if [ "${actual_exit}" -le 1 ]; then
        echo "PASS (exit ${actual_exit})"
        passed=$((passed + 1))
    else
        echo "FAIL (exit ${actual_exit})"
        if [ -n "${output}" ]; then
            echo "    Output: ${output}" | head -5
        fi
        failed=$((failed + 1))
    fi
}

# Runs a command, captures stdout+stderr to a file, and fails if the raw bytes
# contain an ANSI escape (0x1b). Command output is consumed by agents, so an
# escape lands inside the value they compare against and the comparison just
# silently never matches. A terminal renders escapes invisibly, so byte
# inspection is the only check that catches this.
# The second argument is a regex that must match the captured output for the
# check to count. Without it the check is worthless on any command whose table
# is empty in the test environment: it inspects an empty-state string, finds no
# escapes, and reports PASS. That is not hypothetical — colour injected into
# `mission peers` and `repo ls` passed this entire suite before the guard
# existed, because the repo library is emptied and no mission has a peer by the
# time this section runs. A vacuous check is worse than a missing one, because
# it reports as coverage.
run_test_output_has_no_ansi() {
    local test_name="${1}"
    shift
    local populated_pattern="${1}"
    shift

    total=$((total + 1))
    printf "  %-50s " "${test_name}..."

    local capture_filepath
    capture_filepath="$(mktemp)"
    "$@" >"${capture_filepath}" 2>&1 || true

    if ! grep -qE "${populated_pattern}" "${capture_filepath}"; then
        echo "FAIL (vacuous: output never rendered the rows this check inspects)"
        echo "    Expected output matching: ${populated_pattern}"
        head -5 "${capture_filepath}" | sed 's/^/    /'
        rm -f "${capture_filepath}"
        failed=$((failed + 1))
        return
    fi

    if LC_ALL=C grep -q $'\033' "${capture_filepath}"; then
        echo "FAIL (ANSI escape in output)"
        od -c "${capture_filepath}" | head -10 | sed 's/^/    /'
        rm -f "${capture_filepath}"
        failed=$((failed + 1))
        return
    fi

    rm -f "${capture_filepath}"
    echo "PASS"
    passed=$((passed + 1))
}

# ---------------------------------------------------------------------------
# Preflight checks
# ---------------------------------------------------------------------------
if [ ! -x "${agenc_test}" ]; then
    echo "ERROR: ${agenc_test} not found or not executable."
    echo "Run 'make bin' first."
    exit 1
fi

if [ ! -d "${repo_dirpath}/_test-env" ]; then
    echo "ERROR: _test-env/ directory not found."
    echo "Run 'make test-env' first."
    exit 1
fi

# _test-env is a symlink to a short physical directory (see TEST_ENV_PHYS_DIR
# in the Makefile). The agenc-test wrapper resolves it with `pwd -P`, so every
# path the server stores or prints is the physical one. Resolve it the same way
# here, so paths this script builds compare equal to the server's.
test_env_dirpath="$(cd "${repo_dirpath}/_test-env" && pwd -P)"

# A pipe into `grep -q`, or into an awk program that can `exit`, reads as
# correct and dies of SIGPIPE whenever the reader stops before the writer; see
# text_matches and create_mission_and_echo_short_id above. Refuse to run rather
# than let one back in. awk first joins a line ending in `|` to the next, so a
# pipe split across lines is still seen; a pipe that starts a continuation line
# already sits on one line.
early_exit_pipe_scan_exit=0
early_exit_pipe_lines="$(awk '{
        if (pending != "") { line = pending " " $0; line_number = pending_line_number } else { line = $0; line_number = NR }
        if (line ~ /\|[[:space:]]*$/) { pending = line; pending_line_number = line_number; next }
        pending = ""
        print line_number ":" line
    }' "${BASH_SOURCE[0]}" \
    | grep -E -e '\|&?[[:space:]]*(command[[:space:]]+)?[ef]?grep[[:space:]]([^|;&]*[[:space:]])?(-[A-Za-z]*q[A-Za-z]*|--quiet|--silent)([[:space:]]|$)' \
        -e '\|&?[[:space:]]*(command[[:space:]]+)?awk[[:space:]][^|]*[^A-Za-z_]exit([^A-Za-z_]|$)')" \
    || early_exit_pipe_scan_exit=$?
if [ "${early_exit_pipe_scan_exit}" -gt 1 ]; then
    echo "ERROR: could not scan ${BASH_SOURCE[0]} for pipes into early-exiting readers (grep exit ${early_exit_pipe_scan_exit})."
    exit 1
fi
# Comment lines may name the form; only code counts.
early_exit_pipe_lines="$(grep -vE '^[0-9]+:[[:space:]]*#' <<< "${early_exit_pipe_lines}" || true)"
if [ -n "${early_exit_pipe_lines}" ]; then
    echo "ERROR: ${BASH_SOURCE[0]} pipes a command into 'grep -q' or an exiting awk, which under pipefail can fail with SIGPIPE (exit 141)."
    echo "Use text_matches, command_output_matches or create_mission_and_echo_short_id instead. Offending lines:"
    echo "${early_exit_pipe_lines}"
    exit 1
fi

echo "Running E2E tests against ${agenc_test}"
echo "Test environment: ${test_env_dirpath}"
echo ""

# ---------------------------------------------------------------------------
# Tests
# ---------------------------------------------------------------------------

echo "--- Basic CLI ---"
run_test_output_contains "version prints a version string" \
    "agenc version " \
    "${agenc_test}" version

run_test "help exits successfully" \
    0 \
    "${agenc_test}" --help

run_test "unknown command exits non-zero" \
    1 \
    "${agenc_test}" this-command-does-not-exist

echo ""
echo "--- Repo commands (requires server) ---"
# repo ls needs a running server; verify it doesn't panic or segfault.
run_test_no_crash "repo ls does not crash" \
    "${agenc_test}" repo ls

echo ""
echo "--- Config commands ---"
run_test "config --help succeeds" \
    0 \
    "${agenc_test}" config --help

run_test_output_contains "config get returns a value or unset" \
    "(unset|.+)" \
    "${agenc_test}" config get claudeArgs

run_test "config sleep --help succeeds" \
    0 \
    "${agenc_test}" config sleep --help

run_test_output_contains "config get sessionTitleMaxWords returns default" \
    "^15$" \
    "${agenc_test}" config get sessionTitleMaxWords

run_test "config set sessionTitleMaxWords accepts valid int" \
    0 \
    "${agenc_test}" config set sessionTitleMaxWords 10

run_test_output_contains "config get reflects the new value" \
    "^10$" \
    "${agenc_test}" config get sessionTitleMaxWords

run_test "config set sessionTitleMaxWords rejects out-of-range" \
    1 \
    "${agenc_test}" config set sessionTitleMaxWords 100

run_test "config set sessionTitleMaxWords rejects non-integer" \
    1 \
    "${agenc_test}" config set sessionTitleMaxWords abc

run_test "config set sessionTitleMaxWords rejects 0 explicitly" \
    1 \
    "${agenc_test}" config set sessionTitleMaxWords 0

run_test "config set sessionTitleMaxWords reset" \
    0 \
    "${agenc_test}" config set sessionTitleMaxWords 15

echo ""
echo "--- Terminal backend ---"
run_test_output_contains "config get terminalBackend is unset by default" \
    "^unset$" \
    "${agenc_test}" config get terminalBackend

run_test "config set terminalBackend rejects an unknown backend" \
    1 \
    "${agenc_test}" config set terminalBackend screen

run_test_output_contains "config set terminalBackend tmux says a server stop is needed" \
    "agenc server stop" \
    "${agenc_test}" config set terminalBackend tmux

run_test_output_contains "config get terminalBackend reflects the set value" \
    "^tmux$" \
    "${agenc_test}" config get terminalBackend

run_test "config unset terminalBackend succeeds" \
    0 \
    "${agenc_test}" config unset terminalBackend

run_test_output_contains "config get terminalBackend is unset again" \
    "^unset$" \
    "${agenc_test}" config get terminalBackend

echo ""
echo "--- Shell PATH mode ---"
run_test_output_contains "config get shellPathMode is unset by default" \
    "^unset$" \
    "${agenc_test}" config get shellPathMode

run_test "config set shellPathMode rejects an unknown mode" \
    1 \
    "${agenc_test}" config set shellPathMode bogus

run_test "config set shellPathMode login succeeds" \
    0 \
    "${agenc_test}" config set shellPathMode login

run_test_output_contains "config get shellPathMode reflects the set value" \
    "^login$" \
    "${agenc_test}" config get shellPathMode

run_test "config unset shellPathMode succeeds" \
    0 \
    "${agenc_test}" config unset shellPathMode

run_test_output_contains "config get shellPathMode is unset again" \
    "^unset$" \
    "${agenc_test}" config get shellPathMode

# The server adopts the user's shell PATH at start. A stand-in shell prints the
# markers around a PATH containing a unique directory, so the log line proves
# the server ran the configured shell and merged its PATH.
shellpath_standin_filepath="${test_env_dirpath}/shellpath-standin-shell"
cat > "${shellpath_standin_filepath}" <<'STANDIN_EOF'
#!/bin/sh
# Ignores its flags and script; prints the markers around a fixed PATH.
echo "__AGENC_PATH_BEGIN__"
echo "/e2e-shell-path-marker/bin:/usr/bin:/bin"
echo "__AGENC_PATH_END__"
STANDIN_EOF
chmod +x "${shellpath_standin_filepath}"

run_test "config set shellPathMode login for the server start" \
    0 \
    "${agenc_test}" config set shellPathMode login
"${agenc_test}" server stop >/dev/null 2>&1 || true
env SHELL="${shellpath_standin_filepath}" "${agenc_test}" server start >/dev/null 2>&1 || true

total=$((total + 1))
printf "  %-50s " "server log shows the shell PATH was adopted..."
shellpath_logged=false
shellpath_deadline=$((SECONDS + 10))
while [ "${SECONDS}" -lt "${shellpath_deadline}" ]; do
    if command_output_matches "Shell PATH: mode=login .*/e2e-shell-path-marker/bin" \
        "${agenc_test}" server logs print --all; then
        shellpath_logged=true
        break
    fi
    sleep 1
done
if [ "${shellpath_logged}" = true ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (no 'Shell PATH: mode=login' line with the marker directory)"
    failed=$((failed + 1))
fi

echo ""
echo "--- agenc doctor (#87) ---"
# doctor reports the server's own PATH and where it came from. The server
# above adopted the stand-in shell's PATH, whose marker directory exists
# nowhere else, so these lines can only come from the server's report.
run_test_exit_output_contains "doctor names the shell the server's PATH came from" \
    0or1 \
    "PATH source: shell: adopted from .*shellpath-standin-shell \(login mode\)" \
    "${agenc_test}" doctor
run_test_exit_output_contains "doctor prints the server's PATH one entry a line" \
    0or1 \
    "^  /e2e-shell-path-marker/bin$" \
    "${agenc_test}" doctor

"${agenc_test}" config unset shellPathMode >/dev/null 2>&1 || true
"${agenc_test}" server stop >/dev/null 2>&1 || true

# With no server, doctor must not start one: it says the server is not
# reachable, shows this shell's own resolution instead, and exits 1.
run_test_exit_output_contains "doctor with the server down exits 1 and says so" \
    1 \
    "not reachable: the AgenC server is not running" \
    "${agenc_test}" doctor
run_test_exit_output_contains "doctor with the server down shows this shell's claude" \
    1 \
    "^claude \(as this shell resolves it\)$" \
    "${agenc_test}" doctor
run_test_output_contains "doctor did not start the server" \
    "Server is not running" \
    "${agenc_test}" server status

"${agenc_test}" server start >/dev/null 2>&1 || true
for doctor_section in "^AgenC CLI$" "^AgenC server$" "^  shellPathMode: off$" "^PATH$" "^claude$" "^Checks$" "^  OK  server version matches CLI: "; do
    run_test_exit_output_contains "doctor prints ${doctor_section}" \
        0or1 \
        "${doctor_section}" \
        "${agenc_test}" doctor
done

# A missing override fails loudly and names itself. The check after the
# unset shows the override's text appears only while it is set, so the
# failure is the override's and not some other check's.
run_test "config set claudeBinary to a missing path" \
    0 \
    "${agenc_test}" config set claudeBinary /nonexistent
run_test_output_contains "config get claudeBinary round-trips" \
    "^/nonexistent$" \
    "${agenc_test}" config get claudeBinary
run_test_exit_output_contains "doctor exits 1 and names a missing claudeBinary" \
    1 \
    'claudeBinary in config.yml is "/nonexistent"' \
    "${agenc_test}" doctor
run_test_exit_output_contains "doctor marks claude resolves as failed" \
    1 \
    "^  --  claude resolves: " \
    "${agenc_test}" doctor
run_test "config unset claudeBinary" \
    0 \
    "${agenc_test}" config unset claudeBinary
total=$((total + 1))
printf "  %-50s " "doctor no longer names claudeBinary once unset..."
doctor_after_unset="$("${agenc_test}" doctor 2>&1)" || true
if text_matches "${doctor_after_unset}" -F -- "claudeBinary in config.yml"; then
    echo "FAIL (the override is still reported after config unset)"
    failed=$((failed + 1))
elif ! text_matches "${doctor_after_unset}" -E -- "^  (OK|--)  claude resolves: "; then
    echo "FAIL (doctor printed no claude resolves check)"
    echo "    Output: ${doctor_after_unset}" | head -5
    failed=$((failed + 1))
else
    echo "PASS"
    passed=$((passed + 1))
fi

echo ""
echo "--- Attached mission limit ---"
run_test_output_contains "config get attachedMissionLimit is unset by default" \
    "^unset$" \
    "${agenc_test}" config get attachedMissionLimit

run_test "config set attachedMissionLimit accepts positive integer" \
    0 \
    "${agenc_test}" config set attachedMissionLimit 5

run_test_output_contains "config get reflects the new value" \
    "^5$" \
    "${agenc_test}" config get attachedMissionLimit

run_test "config set attachedMissionLimit rejects zero" \
    1 \
    "${agenc_test}" config set attachedMissionLimit 0

run_test "config set attachedMissionLimit rejects negative" \
    1 \
    "${agenc_test}" config set attachedMissionLimit -3

run_test "config set attachedMissionLimit rejects non-integer" \
    1 \
    "${agenc_test}" config set attachedMissionLimit abc

run_test "config unset attachedMissionLimit succeeds" \
    0 \
    "${agenc_test}" config unset attachedMissionLimit

run_test_output_contains "config get is unset after unset" \
    "^unset$" \
    "${agenc_test}" config get attachedMissionLimit

echo ""
echo "--- Palette command default keybindings ---"

# Ctrl+N is the global hotkey for Notification Center (see internal/config/agenc_config.go).
# New Mission is reachable via the palette but has no default global hotkey.
run_test_output_contains "paletteCommand ls shows showNotifications with C-n keybinding" \
    "showNotifications.*C-n" \
    "${agenc_test}" config paletteCommand ls

run_test "paletteCommand ls does not bind newMission to C-n" \
    1 \
    bash -c "'${agenc_test}' config paletteCommand ls | grep -E 'newMission.*C-n'"

echo ""
echo "--- Discord removed ---"

run_test "agenc discord is no longer a command" \
    1 \
    "${agenc_test}" discord

run_test_output_lacks "paletteCommand ls has no Discord entry" \
    "joinDiscord|Discord" \
    "${agenc_test}" config paletteCommand ls

echo "--- Rex palette-items and dispatch ---"

# The generated agenc.lua calls both commands as
#   agenc rex SUB [--block B] [--session S] -- [NAME]
# so every call below uses that shape, trailing "--" included. No block here
# belongs to a mission, so mission-scoped commands are hidden and refused.
rex_no_block="block:00000000-0000-0000-0000-000000000000"

run_test_output_contains "rex palette-items lists showNotifications" \
    '"id":"showNotifications"' \
    "${agenc_test}" rex palette-items --

run_test_output_contains "rex palette-items with a block and session" \
    '"id":"showNotifications"' \
    "${agenc_test}" rex palette-items --block "${rex_no_block}" --session e2e --

run_test_output_lacks "rex palette-items hides detachMission outside a mission" \
    'detachMission' \
    "${agenc_test}" rex palette-items --block "${rex_no_block}" --session e2e --

run_test_output_lacks "rex palette-items omits exitTmux" \
    'exitTmux' \
    "${agenc_test}" rex palette-items --

run_test "rex dispatch -- noSuchCommand exits 1" \
    1 \
    "${agenc_test}" rex dispatch --block "${rex_no_block}" --session e2e -- noSuchCommand

total=$((total + 1))
printf "  %-50s " "rex dispatch error is one plain line, no stack frames..."
rex_output=""
rex_exit=0
rex_output="$("${agenc_test}" rex dispatch --block "${rex_no_block}" --session e2e -- noSuchCommand 2>&1)" || rex_exit=$?
if [ "${rex_exit}" -eq 1 ] && [ "${rex_output}" = 'unknown palette command "noSuchCommand"' ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected 1 with the plain unknown-command line)"
    echo "    Output: ${rex_output}" | head -5
    failed=$((failed + 1))
fi

total=$((total + 1))
printf "  %-50s " "rex palette without a block needs a terminal tab..."
rex_output=""
rex_exit=0
rex_output="$("${agenc_test}" rex palette 2>&1)" || rex_exit=$?
if [ "${rex_exit}" -eq 1 ] && text_matches "${rex_output}" -F -- "can only run from a terminal tab in Rex" && ! text_matches "${rex_output}" -e 'goroutine' -e '\.go:'; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected 1 with the needs-a-tab line and no stack frames)"
    echo "    Output: ${rex_output}" | head -5
    failed=$((failed + 1))
fi

run_test_output_contains "rex new-mission-items lists blank" \
    '"id":"blank"' \
    "${agenc_test}" rex new-mission-items

run_test "rex create-mission rejects an unknown choice" \
    1 \
    "${agenc_test}" rex create-mission -- bogus

run_test "rex create-mission rejects an empty github ref" \
    1 \
    "${agenc_test}" rex create-mission -- "github:"

# Attach Mission's two hidden commands (#92). Their search checks run in the
# ANSI section, where missions exist for a query to filter out.

# A failed attach prints the server's reason as one plain line on stderr and
# nothing on stdout, since the Lua reads stdout as the tab to switch to.
total=$((total + 1))
printf "  %-50s " "rex attach-mission of an unknown mission fails plainly..."
rex_output=""
rex_exit=0
rex_stdout_filepath="$(mktemp)"
rex_output="$("${agenc_test}" rex attach-mission --block "${rex_no_block}" --session e2e -- zz-e2e-no-such-mission 2>&1 >"${rex_stdout_filepath}")" || rex_exit=$?
rex_stdout="$(cat "${rex_stdout_filepath}")"
rm -f "${rex_stdout_filepath}"
if [ "${rex_exit}" -eq 1 ] && [ -z "${rex_stdout}" ] && [ -n "${rex_output}" ] \
    && [ "$(printf '%s\n' "${rex_output}" | wc -l | tr -d ' ')" -eq 1 ] \
    && ! text_matches "${rex_output}" -e 'goroutine' -e '\.go:'; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected 1 with one plain stderr line and empty stdout)"
    echo "    Stderr: ${rex_output}" | head -5
    echo "    Stdout: ${rex_stdout}" | head -5
    failed=$((failed + 1))
fi

run_test "rex dispatch -- --help is a command name, not a flag" \
    1 \
    "${agenc_test}" rex dispatch --block "${rex_no_block}" -- --help

total=$((total + 1))
printf "  %-50s " "rex dispatch of a mission command outside one exits 3..."
rex_output=""
rex_exit=0
rex_output="$("${agenc_test}" rex dispatch --block "${rex_no_block}" --session e2e -- detachMission 2>&1)" || rex_exit=$?
if [ "${rex_exit}" -eq 3 ] && text_matches "${rex_output}" -F -- "No AgenC mission in this pane"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected 3 with the no-mission message)"
    echo "    Output: ${rex_output}" | head -5
    failed=$((failed + 1))
fi

# A custom command runs as sh -c, detached, with the caller in its env and
# tmux's variables dropped. It writes what it saw; dispatch returns before it
# finishes, so poll for the file.
rex_probe_filepath="${test_env_dirpath}/rex-dispatch-probe.txt"
rm -f "${rex_probe_filepath}"
run_test "config paletteCommand add creates the dispatch probe" \
    0 \
    "${agenc_test}" config paletteCommand add rexDispatchProbe --title "Rex dispatch probe" \
    --command "sleep 1; printf '%s|%s|%s' \"\$REX_BLOCK\" \"\$AGENC_CALLING_PANE_ID\" \"\${TMUX:-none}\" > '${rex_probe_filepath}'"

run_test "rex dispatch starts a custom command and returns" \
    0 \
    "${agenc_test}" rex dispatch --block "${rex_no_block}" --session e2e -- rexDispatchProbe

total=$((total + 1))
printf "  %-50s " "the dispatched command saw the caller, not tmux..."
rex_deadline=$((SECONDS + 15))
while [ ! -s "${rex_probe_filepath}" ] && [ "${SECONDS}" -lt "${rex_deadline}" ]; do
    sleep 1
done
rex_probe="$(cat "${rex_probe_filepath}" 2>/dev/null || true)"
if [ "${rex_probe}" = "${rex_no_block}|${rex_no_block}|none" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (probe wrote '${rex_probe}')"
    failed=$((failed + 1))
fi
"${agenc_test}" config paletteCommand rm rexDispatchProbe >/dev/null 2>&1 || true
rm -f "${rex_probe_filepath}"

# A background command that fails at once fails dispatch with its own error
# text on stderr, which agenc.lua raises in Rex. Stack frames are dropped.
run_test "config paletteCommand add creates the failing probe" \
    0 \
    "${agenc_test}" config paletteCommand add rexDispatchFails --title "Rex dispatch failure probe" \
    --command "echo 'Error: e2e probe failed on purpose' >&2; echo ' --- at e2e.go:1 (probe) ---' >&2; exit 3"

total=$((total + 1))
printf "  %-50s " "rex dispatch raises an early background failure..."
rex_output=""
rex_exit=0
rex_output="$("${agenc_test}" rex dispatch --block "${rex_no_block}" --session e2e -- rexDispatchFails 2>&1)" || rex_exit=$?
if [ "${rex_exit}" -eq 1 ] && [ "${rex_output}" = "rexDispatchFails failed: Error: e2e probe failed on purpose" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected 1 with the probe's error line and no stack frame)"
    echo "    Output: ${rex_output}" | head -5
    failed=$((failed + 1))
fi
"${agenc_test}" config paletteCommand rm rexDispatchFails >/dev/null 2>&1 || true

echo ""
echo "--- Rex inject and uninject (test env) ---"
# Every Rex config here lives inside the test env, through REX_CONFIG. Under
# AGENC_TEST_ENV inject refuses any other path and never reloads Rex, so the
# user's real Rex config and server are never touched.
rex_cfg_dirpath="${test_env_dirpath}/rex"
rex_init_filepath="${rex_cfg_dirpath}/init.lua"
rex_lua_filepath="${rex_cfg_dirpath}/agenc.lua"
rm -rf "${rex_cfg_dirpath}"
mkdir -p "${rex_cfg_dirpath}"
printf -- '-- e2e user line\n' > "${rex_init_filepath}"
cp "${rex_init_filepath}" "${test_env_dirpath}/rex-init.before"

total=$((total + 1))
printf "  %-50s " "rex inject refuses under the default tmux backend..."
rex_output=""
rex_exit=0
rex_output="$(env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" rex inject 2>&1)" || rex_exit=$?
if [ "${rex_exit}" -eq 1 ] && text_matches "${rex_output}" -F -- "agenc config set terminalBackend rex" \
    && ! text_matches "${rex_output}" -e '\.go:' -e '--- at' \
    && cmp -s "${rex_init_filepath}" "${test_env_dirpath}/rex-init.before"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected 1 naming the fix and no write)"
    echo "    Output: ${rex_output}" | head -5
    failed=$((failed + 1))
fi

run_test "config set terminalBackend rex for the rex inject tests" \
    0 \
    "${agenc_test}" config set terminalBackend rex

total=$((total + 1))
printf "  %-50s " "rex inject without REX_CONFIG is refused..."
rex_output=""
rex_exit=0
rex_output="$(env -u REX_CONFIG -u XDG_CONFIG_HOME "${agenc_test}" rex inject 2>&1)" || rex_exit=$?
if [ "${rex_exit}" -eq 1 ] && text_matches "${rex_output}" -F -- "AGENC_TEST_ENV"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected 1 naming AGENC_TEST_ENV)"
    echo "    Output: ${rex_output}" | head -5
    failed=$((failed + 1))
fi

run_test_output_contains "rex inject adds the block to a test-env init.lua" \
    "Added the AgenC block to .*/rex/init.lua" \
    env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" rex inject

run_test_output_contains "rex inject wrote agenc.lua with AgenC's header" \
    "^-- AgenC keybindings for Rex$" \
    cat "${rex_lua_filepath}"

cp "${rex_init_filepath}" "${test_env_dirpath}/rex-init.first"
cp "${rex_lua_filepath}" "${test_env_dirpath}/rex-lua.first"

run_test_output_contains "rex inject again finds the block in place" \
    "The AgenC block is already in" \
    env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" rex inject

run_test "rex inject again leaves init.lua byte-identical" \
    0 \
    cmp "${rex_init_filepath}" "${test_env_dirpath}/rex-init.first"

run_test "rex inject again leaves agenc.lua byte-identical" \
    0 \
    cmp "${rex_lua_filepath}" "${test_env_dirpath}/rex-lua.first"

run_test_output_lacks "rex inject never reloads Rex under the test env" \
    "Reloaded the Rex config" \
    env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" rex inject

run_test_output_contains "leaving the rex backend with keybindings installed says to uninject" \
    "agenc rex uninject" \
    env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" config set terminalBackend tmux

run_test_output_contains "unsetting the backend with keybindings installed says to uninject" \
    "agenc rex uninject" \
    env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" config unset terminalBackend

run_test "config set terminalBackend rex again" \
    0 \
    "${agenc_test}" config set terminalBackend rex

run_test_output_contains "rex uninject removes the block" \
    "Removed the AgenC block from" \
    env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" rex uninject

run_test "rex uninject restores init.lua byte for byte" \
    0 \
    cmp "${rex_init_filepath}" "${test_env_dirpath}/rex-init.before"

run_test "rex uninject deletes agenc.lua" \
    1 \
    test -e "${rex_lua_filepath}"

printf -- '-- not AgenC\n' > "${rex_lua_filepath}"
run_test "rex inject refuses an agenc.lua it did not write" \
    1 \
    env REX_CONFIG="${rex_init_filepath}" "${agenc_test}" rex inject

run_test_output_contains "the refused agenc.lua is untouched" \
    "^-- not AgenC$" \
    cat "${rex_lua_filepath}"

run_test "the refused inject left init.lua untouched" \
    0 \
    cmp "${rex_init_filepath}" "${test_env_dirpath}/rex-init.before"

# inject creates a missing Rex config dir; uninject removes it again once it
# is empty, and leaves a dir that holds anything else.
rex_fresh_dirpath="${test_env_dirpath}/rex-fresh"
rm -rf "${rex_fresh_dirpath}"
run_test "rex inject creates a missing config dir" \
    0 \
    env REX_CONFIG="${rex_fresh_dirpath}/init.lua" "${agenc_test}" rex inject
run_test "rex uninject removes the config dir it leaves empty" \
    0 \
    env REX_CONFIG="${rex_fresh_dirpath}/init.lua" "${agenc_test}" rex uninject
run_test "the empty config dir is gone after rex uninject" \
    1 \
    test -e "${rex_fresh_dirpath}"
rm -rf "${rex_fresh_dirpath}"

total=$((total + 1))
printf "  %-50s " "rex inject --bogus prints the flag error..."
rex_output=""
rex_exit=0
rex_output="$("${agenc_test}" rex inject --bogus 2>&1)" || rex_exit=$?
if [ "${rex_exit}" -ne 0 ] && text_matches "${rex_output}" -F -- "unknown flag"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${rex_exit}, expected non-zero naming the unknown flag)"
    echo "    Output: ${rex_output}" | head -5
    failed=$((failed + 1))
fi

run_test "config unset terminalBackend after the rex inject tests" \
    0 \
    "${agenc_test}" config unset terminalBackend

rm -rf "${rex_cfg_dirpath}" "${test_env_dirpath}/rex-init.before" "${test_env_dirpath}/rex-init.first" "${test_env_dirpath}/rex-lua.first"

echo ""
echo "--- Sleep mode (requires server) ---"
run_test_output_contains "sleep ls shows empty initially" \
    "No sleep windows configured" \
    "${agenc_test}" config sleep ls

run_test "sleep add creates a window" \
    0 \
    "${agenc_test}" config sleep add --days mon,tue --start 22:00 --end 06:00

run_test_output_contains "sleep ls shows the added window" \
    "mon,tue 22:00" \
    "${agenc_test}" config sleep ls

run_test "sleep rm removes the window" \
    0 \
    "${agenc_test}" config sleep rm 0

run_test_output_contains "sleep ls is empty after rm" \
    "No sleep windows configured" \
    "${agenc_test}" config sleep ls

run_test "sleep add rejects invalid day" \
    1 \
    "${agenc_test}" config sleep add --days monday --start 22:00 --end 06:00

echo ""
echo "--- Cron CRUD (requires server) ---"
run_test_output_contains "config cron ls shows empty initially" \
    "No cron jobs configured" \
    "${agenc_test}" config cron ls

run_test "config cron add creates a cron job" \
    0 \
    "${agenc_test}" config cron add test-cron --schedule="0 9 * * *" --prompt="Run tests"

run_test_output_contains "config cron ls shows the added cron" \
    "test-cron" \
    "${agenc_test}" config cron ls

run_test "config cron update changes schedule" \
    0 \
    "${agenc_test}" config cron update test-cron --schedule="0 10 * * *"

run_test "cron disable disables the cron" \
    0 \
    "${agenc_test}" cron disable test-cron

run_test "cron enable enables the cron" \
    0 \
    "${agenc_test}" cron enable test-cron

config_filepath="${test_env_dirpath}/config/config.yml"

run_test "config cron add accepts --notifications-enabled=false" \
    0 \
    "${agenc_test}" config cron add quiet-cron --schedule="0 9 * * *" --prompt="quiet" --notifications-enabled=false

run_test_output_contains "config.yml records notificationsEnabled: false" \
    "notificationsEnabled: false" \
    grep -F "notificationsEnabled" "${config_filepath}"

run_test "config cron update flips notifications back on" \
    0 \
    "${agenc_test}" config cron update quiet-cron --notifications-enabled=true

run_test_output_contains "config.yml records notificationsEnabled: true" \
    "notificationsEnabled: true" \
    grep -F "notificationsEnabled" "${config_filepath}"

run_test "config cron rm removes quiet-cron" \
    0 \
    "${agenc_test}" config cron rm quiet-cron

run_test "config cron add omits notificationsEnabled when flag not passed" \
    0 \
    "${agenc_test}" config cron add default-cron --schedule="0 9 * * *" --prompt="default"

run_test "config.yml omits notificationsEnabled by default" \
    1 \
    grep -F "notificationsEnabled" "${config_filepath}"

run_test "config cron rm removes default-cron" \
    0 \
    "${agenc_test}" config cron rm default-cron

run_test "config cron add rejects duplicate name" \
    1 \
    "${agenc_test}" config cron add test-cron --schedule="0 9 * * *" --prompt="Duplicate"

run_test "config cron rm removes the cron" \
    0 \
    "${agenc_test}" config cron rm test-cron

run_test_output_contains "config cron ls is empty after rm" \
    "No cron jobs configured" \
    "${agenc_test}" config cron ls

run_test "config cron rm rejects missing cron" \
    1 \
    "${agenc_test}" config cron rm nonexistent

# A repo that starts with '-' would be read as a flag by the `mission new`
# command line the cron builds (issue #97), so it is refused at creation. The
# CLI rejects it while resolving the repo, before the request reaches the
# server; the server-side check is covered by the Go handler tests. A valid
# cron is added first so the ls checks inspect a populated table.
run_test "config cron add accepts a blank-mission cron" \
    0 \
    "${agenc_test}" config cron add repo-ok-cron --schedule="0 9 * * *" --prompt="p"

run_test "config cron add rejects a repo starting with a dash" \
    1 \
    "${agenc_test}" config cron add repo-bad-cron --schedule="0 9 * * *" --prompt="p" --repo=-x

run_test_output_contains "config cron ls lists the blank-mission cron" \
    "repo-ok-cron" \
    "${agenc_test}" config cron ls

run_test_output_lacks "config cron ls does not list the dash-repo cron" \
    "repo-bad-cron" \
    "${agenc_test}" config cron ls

run_test "config cron update rejects a repo starting with a dash" \
    1 \
    "${agenc_test}" config cron update repo-ok-cron --repo=-x

run_test "config cron rm removes repo-ok-cron" \
    0 \
    "${agenc_test}" config cron rm repo-ok-cron

echo ""
echo "--- Cron quiet monitoring, part 1: plant the failure (agenc-inrf) ---"
# The failure being induced: a cron that is configured, repeatedly due, and
# produces no mission — the shape of the September 2026 outage, where launchd
# fired every job on schedule and the spawn aborted before agenc ever ran, so
# nothing was written anywhere. The test environment reproduces that state
# honestly rather than by contrivance: it deliberately never registers plists,
# so a cron here genuinely cannot fire.
#
# The schedule is every minute so the cron's own cadence — and therefore the two
# skipped cycles the server waits for — is measured in minutes rather than days.
# The assertion that the notice arrived is deliberately at the END of this
# script, so the rest of the suite covers most of the waiting.

run_test "a cron that will never fire is configured" \
    0 \
    "${agenc_test}" config cron add quiet-fixture --schedule="* * * * *" --prompt="never fires in the test env"

# A smoke check only: nothing is reported the instant a cron is added. It runs
# before the monitor has had a chance to do anything, so it cannot tell a working
# first-seen guard from a missing one -- do not read it as covering that. The
# real discriminating check is "a cron planted mid-spell earns no note" at the end
# of this script, backed by the unit tests in cron_health_loop_test.go.
run_test_output_lacks "nothing is reported the instant a cron is added" \
    'cron\.quiet' \
    "${agenc_test}" notification ls --all

echo ""
echo "--- Prime ---"
run_test_output_contains "prime outputs quick reference" \
    "(agenc|AgenC|usage|Usage|command|Command)" \
    "${agenc_test}" prime

echo ""
echo "--- Repo mv (requires server + network) ---"
# Add a small public repo, move it, verify, clean up.
# Placed after cron tests so server is reliably running.
run_test "repo add for mv test" \
    0 \
    "${agenc_test}" repo add mieubrisse/stacktrace

run_test_output_contains "repo ls shows added repo" \
    "mieubrisse/stacktrace" \
    "${agenc_test}" repo ls

run_test "repo mv succeeds" \
    0 \
    "${agenc_test}" repo mv mieubrisse/stacktrace mieubrisse/stacktrace-renamed

run_test_output_contains "repo ls shows new name" \
    "mieubrisse/stacktrace-renamed" \
    "${agenc_test}" repo ls

run_test "repo mv nonexistent fails" \
    1 \
    "${agenc_test}" repo mv nonexistent/repo foo/bar

# A repo name becomes a path under the repo library, so a '..' component must
# be refused, naming the bad component, before anything is cloned or created.
total=$((total + 1))
printf "  %-50s " "repo add rejects a '..' repo name..."
traversal_exit=0
traversal_output="$("${agenc_test}" repo add owner/.. 2>&1)" || traversal_exit=$?
if [ "${traversal_exit}" -ne 0 ] && text_matches "${traversal_output}" -F -- "repo '..' is not a valid GitHub name"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${traversal_exit}): ${traversal_output}"
    failed=$((failed + 1))
fi

run_test "repo rm cleans up renamed repo" \
    0 \
    "${agenc_test}" repo rm github.com/mieubrisse/stacktrace-renamed

echo ""
echo "--- Repo description (requires server + network) ---"
run_test_output_contains "repo add --help mentions --description" \
    "description" \
    "${agenc_test}" repo add --help

run_test_output_contains "config repoConfig set --help mentions --description" \
    "description" \
    "${agenc_test}" config repoConfig set --help

run_test_output_contains "config repoConfig --help lists description in supported settings" \
    "description.*human/agent-readable" \
    "${agenc_test}" config repoConfig --help

run_test "repo add with --description succeeds" \
    0 \
    "${agenc_test}" repo add mieubrisse/stacktrace --description "Initial test description"

run_test_output_contains "repo ls shows DESCRIPTION column header" \
    "DESCRIPTION" \
    "${agenc_test}" repo ls

run_test_output_contains "repo ls shows the added description" \
    "Initial test description" \
    "${agenc_test}" repo ls

run_test "config repoConfig set --description updates the value" \
    0 \
    "${agenc_test}" config repoConfig set github.com/mieubrisse/stacktrace --description "Updated test description"

run_test_output_contains "repo ls reflects the updated description" \
    "Updated test description" \
    "${agenc_test}" repo ls

run_test "config repoConfig set --description= clears the value" \
    0 \
    "${agenc_test}" config repoConfig set github.com/mieubrisse/stacktrace --description=""

# After clearing, repo ls should no longer show the old description text.
total=$((total + 1))
printf "  %-50s " "repo ls no longer shows cleared description..."
ls_output=$("${agenc_test}" repo ls 2>&1) || true
if text_matches "${ls_output}" "Updated test description"; then
    echo "FAIL (cleared description still present in output)"
    echo "    Output: ${ls_output}" | head -5
    failed=$((failed + 1))
else
    echo "PASS"
    passed=$((passed + 1))
fi

run_test "repo rm cleans up description-test repo" \
    0 \
    "${agenc_test}" repo rm github.com/mieubrisse/stacktrace

echo ""
echo "--- Repo-backed mission creation (requires server + network) ---"
# Every other mission test uses --blank, which skips CopyRepo entirely — this
# section is the only end-to-end coverage of the library-repo -> agent/ copy
# path (APFS clones on macOS, rsync fallback).
run_test "repo add for CopyRepo test" \
    0 \
    "${agenc_test}" repo add mieubrisse/stacktrace

copy_mission_output=$("${agenc_test}" mission new mieubrisse/stacktrace --headless --no-focus 2>&1) || true
copy_mission_short_id=$(echo "${copy_mission_output}" | grep -oE '[0-9a-f]{8}' | head -1)

total=$((total + 1))
printf "  %-50s " "repo-backed mission gets the full repo copy..."
if [ -z "${copy_mission_short_id}" ]; then
    echo "FAIL (could not create repo-backed mission)"
    echo "    Output: ${copy_mission_output}" | head -5
    failed=$((failed + 1))
else
    copy_mission_dirpath=$("${agenc_test}" mission inspect "${copy_mission_short_id}" --dir)
    copy_agent_dirpath="${copy_mission_dirpath}/agent"
    library_repo_dirpath="${test_env_dirpath}/repos/github.com/mieubrisse/stacktrace"
    # Same HEAD commit resolvable in both places proves the .git directory
    # arrived intact and complete, whichever copy backend ran.
    library_head=$(git -C "${library_repo_dirpath}" rev-parse HEAD 2>/dev/null || echo "library-head-unreadable")
    mission_head=$(git -C "${copy_agent_dirpath}" rev-parse HEAD 2>/dev/null || echo "mission-head-unreadable")
    if [ "${library_head}" = "${mission_head}" ] && [ "${library_head}" != "library-head-unreadable" ]; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (library HEAD '${library_head}' vs mission HEAD '${mission_head}')"
        failed=$((failed + 1))
    fi
fi

run_test "repo rm cleans up CopyRepo-test repo" \
    0 \
    "${agenc_test}" repo rm github.com/mieubrisse/stacktrace

echo ""
echo "--- Mission commands (requires server) ---"
run_test_no_crash "mission ls does not crash" \
    "${agenc_test}" mission ls

run_test_output_contains "mission reload --help mentions --prompt" \
    "prompt" \
    "${agenc_test}" mission reload --help

run_test_output_contains "mission reload --help mentions --async" \
    "async" \
    "${agenc_test}" mission reload --help

run_test_no_crash "mission reload with bad ID does not crash" \
    "${agenc_test}" mission reload aabbccdd --prompt "hello"

run_test_no_crash "mission reload --async with bad ID does not crash" \
    "${agenc_test}" mission reload aabbccdd --prompt "hello" --async

# mission detach without a resolvable tmux session must emit the
# sandbox-hint error (not the old "requires tmux; run inside a tmux session"
# message, which misled agents into thinking they weren't in tmux).
total=$((total + 1))
printf "  %-50s " "mission detach error message mentions sandbox..."
detach_output=$(env -u TMUX -u AGENC_CALLING_SESSION_NAME -u REX_BLOCK "${agenc_test}" mission detach deadbeef 2>&1 || true)
if text_matches "${detach_output}" -E "sandbox"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (output missing 'sandbox' hint)"
    echo "    Output: ${detach_output}" | head -5
    failed=$((failed + 1))
fi

# The detach picker under Rex lists with shown_with_pane=<REX_BLOCK>; the server
# resolves the caller's session and answers 400 for a block it cannot place.
# This exercises the new list filter end to end: the CLI sends the block, and
# the server's refusal comes back to the user instead of an empty picker or a
# "needs a tmux session" error.
total=$((total + 1))
printf "  %-50s " "mission detach picker sends the Rex block..."
detach_picker_output=$(env -u TMUX -u AGENC_CALLING_SESSION_NAME REX_BLOCK=@e2e-no-such-block "${agenc_test}" mission detach 2>&1 || true)
if text_matches "${detach_picker_output}" -E "could not resolve the session of calling pane" && ! text_matches "${detach_picker_output}" -E "needs a tmux session"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (expected the server's unresolvable-pane error)"
    echo "    Output: ${detach_picker_output}" | head -5
    failed=$((failed + 1))
fi

echo ""
echo "--- Mission stop, archive and rm take several IDs (issue #25) ---"
# Each command documents [mission-id...]; each must act on every ID given,
# report a failing ID without abandoning the rest, and exit non-zero if any
# failed.

# multi_id_check <name> <expected-exit> <output-regex> <command...>
# Runs the command and checks its exit status and that its combined output
# matches the regex.
multi_id_check() {
    local check_name="${1}"
    local expected_exit="${2}"
    local pattern="${3}"
    shift 3
    total=$((total + 1))
    printf "  %-50s " "${check_name}..."
    local output
    local actual_exit=0
    output=$("$@" 2>&1) || actual_exit=$?
    if [ "${actual_exit}" -ne "${expected_exit}" ]; then
        echo "FAIL (exit ${actual_exit}, expected ${expected_exit})"
        echo "    Output: ${output}" | head -5
        failed=$((failed + 1))
        return
    fi
    # Join lines so one pattern can span several result lines.
    output="${output//$'\n'/ }"
    if ! text_matches "${output}" -E -- "${pattern}"; then
        echo "FAIL (output missing pattern: ${pattern})"
        echo "    Output: ${output}" | head -5
        failed=$((failed + 1))
        return
    fi
    echo "PASS"
    passed=$((passed + 1))
}

# multi_id_status_check <name> <short-id> <wanted-status>
multi_id_status_check() {
    total=$((total + 1))
    printf "  %-50s " "${1}..."
    if await_mission_status "${2}" "${3}"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (mission ${2} never reported ${3})"
        failed=$((failed + 1))
    fi
}

multi_a=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_b=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_id_check "mission stop A B stops both" 0 \
    "Mission '${multi_a}' stopped\. Mission '${multi_b}' stopped\." \
    "${agenc_test}" mission stop "${multi_a}" "${multi_b}"
multi_id_status_check "mission stop A B: A is STOPPED" "${multi_a}" "STOPPED"
multi_id_status_check "mission stop A B: B is STOPPED" "${multi_b}" "STOPPED"

# A bad ID given FIRST must not stop the later ones. Each mission below is
# freshly created and still running, so the STOPPED check can fail.
multi_g=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_id_check "mission stop junk G fails, names junk" 1 \
    "not a valid mission ID: zz-junk" \
    "${agenc_test}" mission stop zz-junk "${multi_g}"
multi_id_status_check "mission stop junk G still stops G" "${multi_g}" "STOPPED"

# Short ID and full UUID of one mission: acted on once. The success lines are
# counted, because a pattern would also match two of them.
multi_h=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_h_full=$("${agenc_test}" mission inspect "${multi_h}" | awk '/^Full ID:/ { print $3 }')
multi_stop_output=$("${agenc_test}" mission stop "${multi_h}" "${multi_h_full}" 2>&1) || multi_stop_exit=$?
total=$((total + 1))
printf "  %-50s " "mission stop short+full of H acts once..."
multi_stop_lines=$(grep -c "^Mission '${multi_h}' stopped\.$" <<< "${multi_stop_output}" || true)
if [ "${multi_stop_exit:-0}" -eq 0 ] && [ "${multi_stop_lines}" -eq 1 ] && [ "$(wc -l <<< "${multi_stop_output}")" -eq 1 ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${multi_stop_exit:-0}, ${multi_stop_lines} success lines)"
    echo "    Output: ${multi_stop_output}" | head -5
    failed=$((failed + 1))
fi
multi_id_status_check "mission stop short+full of H: H is STOPPED" "${multi_h}" "STOPPED"

multi_id_check "mission archive A B archives both" 0 \
    "Archived mission: ${multi_a} Archived mission: ${multi_b}" \
    "${agenc_test}" mission archive "${multi_a}" "${multi_b}"
multi_id_status_check "mission archive A B: A is ARCHIVED" "${multi_a}" "ARCHIVED"
multi_id_status_check "mission archive A B: B is ARCHIVED" "${multi_b}" "ARCHIVED"

multi_c=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_id_check "mission archive C junk fails, names junk" 1 \
    "not a valid mission ID: zz-junk" \
    "${agenc_test}" mission archive "${multi_c}" zz-junk
multi_id_status_check "mission archive C junk still archives C" "${multi_c}" "ARCHIVED"

multi_i=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_id_check "mission archive junk I fails, names junk" 1 \
    "not a valid mission ID: zz-junk" \
    "${agenc_test}" mission archive zz-junk "${multi_i}"
multi_id_status_check "mission archive junk I still archives I" "${multi_i}" "ARCHIVED"

multi_d=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_e=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_id_check "mission rm D E removes both" 0 \
    "Removed mission: ${multi_d} Removed mission: ${multi_e}" \
    "${agenc_test}" mission rm "${multi_d}" "${multi_e}"
multi_id_check "mission rm D is gone" 1 "." "${agenc_test}" mission inspect "${multi_d}"
multi_id_check "mission rm E is gone" 1 "." "${agenc_test}" mission inspect "${multi_e}"

multi_f=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_id_check "mission rm F junk fails, names junk" 1 \
    "zz-junk" \
    "${agenc_test}" mission rm "${multi_f}" zz-junk
multi_id_check "mission rm F junk still removed F" 1 "." "${agenc_test}" mission inspect "${multi_f}"

multi_j=$(create_mission_and_echo_short_id --blank --headless --no-focus)
multi_id_check "mission rm junk J fails, names junk" 1 \
    "zz-junk" \
    "${agenc_test}" mission rm zz-junk "${multi_j}"
multi_id_check "mission rm junk J still removed J" 1 "." "${agenc_test}" mission inspect "${multi_j}"

echo ""
echo "--- Mission time filtering (requires server) ---"

# --since today should succeed (may or may not have missions)
run_test "mission ls --since today succeeds" \
    0 \
    "${agenc_test}" mission ls --since "$(date +%Y-%m-%d)"

# --until yesterday should succeed
run_test "mission ls --until yesterday succeeds" \
    0 \
    "${agenc_test}" mission ls --until "$(date -v-1d +%Y-%m-%d)"

# --since after --until should fail
run_test "mission ls --since after --until fails" \
    1 \
    "${agenc_test}" mission ls --since 2026-12-01 --until 2026-01-01

# Invalid date format should fail
run_test "mission ls --since invalid format fails" \
    1 \
    "${agenc_test}" mission ls --since "not-a-date"

# RFC3339 format should succeed
run_test "mission ls --since RFC3339 succeeds" \
    0 \
    "${agenc_test}" mission ls --since "2026-01-01T00:00:00Z"

echo ""
echo "--- Mission search (requires server) ---"

run_test "mission search with no query fails" \
    1 \
    "${agenc_test}" mission search

run_test_output_contains "mission search nonexistent returns no results" \
    "No results" \
    "${agenc_test}" mission search xyznonexistent12345

run_test "mission search --json returns valid output" \
    0 \
    "${agenc_test}" mission search --json xyznonexistent12345

run_test_output_contains "mission search --help shows help" \
    "Search missions" \
    "${agenc_test}" mission search --help

echo ""
echo "--- Mission search-fzf ID lookup (requires server) ---"

# Create a headless blank mission so we have a known short ID to search for
mission_output=$("${agenc_test}" mission new --blank --headless 2>&1) || true
mission_short_id=$(echo "${mission_output}" | grep -oE '[0-9a-f]{8}' | head -1)

if [ -n "${mission_short_id}" ]; then
    run_test_output_contains "search-fzf finds mission by short ID" \
        "${mission_short_id}" \
        "${agenc_test}" mission search-fzf "${mission_short_id}"
else
    total=$((total + 1))
    printf "  %-50s " "search-fzf finds mission by short ID..."
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "could not create test mission"
fi

# Regression: the attach picker reload command (search-fzf) still renders rows
# after the attached-indicator column was added.
run_test_no_crash "mission search-fzf empty query renders" \
    "${agenc_test}" mission search-fzf

# Search-result ordering — newest first, with the direct mission-ID match
# pinned above it — is pinned by unit tests only. Neither ordering path can be
# made to differ here. The substring-merge path reads ListMissions, which
# already returns newest-first, so a test over it passes whether or not the
# sort runs. The FTS path needs indexed session content, and putting a second
# row in front of a mission-ID query needs a session title, and both of those
# need a live Claude session. Listed as a skip rather than a pass so the gap
# stays visible — see agenc-t3fb.
total=$((total + 1))
printf "  %-50s " "search-fzf orders results newest-first..."
record_skip "${SKIP_CLASS_NEEDS_CONVERSATION}" "cannot populate discriminating rows in the test environment"

echo ""
echo "--- LAST PROMPT column (requires server) ---"

# mission ls renders the new column header
run_test_output_contains "mission ls header shows LAST PROMPT" \
    "LAST PROMPT" \
    "${agenc_test}" mission ls

# mission ls does NOT render the old column header
run_test_output_lacks "mission ls header no longer LAST ACTIVE" \
    "LAST ACTIVE" \
    "${agenc_test}" mission ls

echo ""
echo "--- Auto-Summary Pipeline (requires server) ---"

# The split-loop architecture (custom-title + auto-summary) replaced the old
# title-consumer / summarizer-worker pipeline. These tests verify the wiring:
#   (1) the schema migration added the two new offset columns
#   (2) both background loops register as "running" against the live server
#
# Deeper happy-path verification (Haiku actually populating auto_summary) is
# the manual smoke in Task 10 — it requires a real OAuth token and writing
# fixtures into ~/.claude/projects/ (the production Claude state directory),
# both of which are too invasive for an automated E2E pass.

db_filepath="${test_env_dirpath}/database.sqlite"

run_test "auto-summary DB file exists" \
    0 \
    test -f "${db_filepath}"

# Schema check: both new offset columns must exist on the sessions table.
# PRAGMA table_info(sessions) lists one row per column; the column name is
# the second pipe-delimited field, so a literal substring match is enough.
run_test_output_contains "schema has last_custom_title_scan_offset column" \
    "last_custom_title_scan_offset" \
    sqlite3 "${db_filepath}" "PRAGMA table_info(sessions);"

run_test_output_contains "schema has last_auto_summary_scan_offset column" \
    "last_auto_summary_scan_offset" \
    sqlite3 "${db_filepath}" "PRAGMA table_info(sessions);"

# Loop registration: `agenc server status` queries /health and prints one
# line per background loop with its state ("running", "stopped", or
# "crashed"). Both new loops must show as "running" — this catches the
# regression "Task 6 forgot to wire the loop into server.go".
run_test_output_contains "server status reports custom-title loop running" \
    "custom-title +running" \
    "${agenc_test}" server status

run_test_output_contains "server status reports auto-summary loop running" \
    "auto-summary +running" \
    "${agenc_test}" server status

echo ""
echo "--- Notifications (requires server) ---"

# Note: tests don't assume an empty starting state — they verify the create →
# find → read flow is self-consistent for the notification they create.

# `notification manage` is the interactive picker. When run without a TTY it
# either short-circuits with the empty-list message (zero notifications) or
# refuses with the interactive-terminal error (any notifications exist). Both
# exit 0/1 cleanly — verify the command is wired up and doesn't panic.
run_test_no_crash "notification manage runs without crashing in non-TTY" \
    "${agenc_test}" notification manage

# Cron-source missions auto-create a cron.triggered notification. Use the
# hidden --source flags on mission new (the same flags the launchd plist
# passes) to drive handleCreateMission's cron branch end-to-end.
"${agenc_test}" mission new --blank --headless \
    --source cron --source-id e2e-cron-id \
    --source-metadata '{"cron_name":"e2e-cron-name"}' >/dev/null 2>&1 || true

run_test_output_contains "cron-source mission creates cron.triggered notification" \
    "e2e-cron-name" \
    "${agenc_test}" notification ls --kind=cron.triggered --all

# Create
notif_create_output=$("${agenc_test}" notification new --kind=e2e.test --title="E2E Hello" --body="# Body" 2>&1) || true
notif_short_id=$(echo "${notif_create_output}" | grep -oE "'[0-9a-f]{8}'" | head -1 | tr -d "'")

if [ -n "${notif_short_id}" ]; then
    run_test_output_contains "notification ls shows the new entry" \
        "E2E Hello" \
        "${agenc_test}" notification ls

    run_test_output_contains "notification show prints body" \
        "# Body" \
        "${agenc_test}" notification show "${notif_short_id}"

    run_test "notification read marks as read" \
        0 \
        "${agenc_test}" notification read "${notif_short_id}"

    # After read, the entry shouldn't appear in unread filter — but other
    # unread notifications may exist from earlier tests, so filter to ours
    # by short ID.
    run_test_output_lacks "notification ls --kind=e2e.test no longer includes our entry" \
        "${notif_short_id}" \
        "${agenc_test}" notification ls --kind=e2e.test

    run_test_output_contains "notification ls --all still shows it" \
        "E2E Hello" \
        "${agenc_test}" notification ls --all

    run_test_output_contains "notification read is idempotent" \
        "already marked as read" \
        "${agenc_test}" notification read "${notif_short_id}"

    # `notification manage-fzf-input` is the hidden reload source the picker
    # invokes after Ctrl-R. It must print the notification short ID and the
    # short ID must appear in the output even after the notification is read
    # (the picker shows all notifications, not just unread).
    run_test_output_contains "notification manage-fzf-input lists our read entry" \
        "${notif_short_id}" \
        "${agenc_test}" notification manage-fzf-input

    # `notification toggle-read` is the hidden command behind the picker's
    # Ctrl-R bind. The just-read notification toggles back to unread; a
    # second toggle returns it to read. Verify both halves of the flip.
    run_test_output_contains "notification toggle-read flips read -> unread" \
        "as unread" \
        "${agenc_test}" notification toggle-read "${notif_short_id}"

    run_test_output_contains "notification toggle-read leaves it unread (visible in unread filter)" \
        "${notif_short_id}" \
        "${agenc_test}" notification ls --kind=e2e.test

    run_test_output_contains "notification toggle-read flips unread -> read" \
        "as read" \
        "${agenc_test}" notification toggle-read "${notif_short_id}"
else
    total=$((total + 1))
    printf "  %-50s " "notification new produced ID..."
    echo "FAIL (could not extract short ID from: ${notif_create_output})"
    failed=$((failed + 1))
fi

# Title with newlines is rejected
run_test "notification new rejects newline in title" \
    1 \
    "${agenc_test}" notification new --kind=e2e.test --title=$'multi\nline' --body=x

# notification new defaults --mission-id to $AGENC_MISSION_UUID when not
# passed explicitly. Reuses the blank mission created earlier in this script
# (mission_short_id, line 368). Reproduces the bug where notifications posted
# by agents inside missions (e.g. the HN daily pull skill) had empty mission_id
# and the picker's ENTER attach was a no-op.
if [ -n "${mission_short_id}" ]; then
    env_mission_notif_output=$(AGENC_MISSION_UUID="${mission_short_id}" "${agenc_test}" notification new --kind=e2e.mission-default --title="E2E AGENC_MISSION_UUID default" --body=x 2>&1) || true
    env_mission_notif_id=$(echo "${env_mission_notif_output}" | grep -oE "'[0-9a-f]{8}'" | head -1 | tr -d "'")

    if [ -n "${env_mission_notif_id}" ]; then
        # Each row opens with the notification's short ID; the mission column
        # follows it on the same row.
        run_test_output_contains "notification new picks up AGENC_MISSION_UUID when --mission-id omitted" \
            "^${env_mission_notif_id}.*${mission_short_id}" \
            "${agenc_test}" notification manage-fzf-input
    else
        total=$((total + 1))
        printf "  %-50s " "notification new picks up AGENC_MISSION_UUID..."
        echo "FAIL (could not create env-default notification: ${env_mission_notif_output})"
        failed=$((failed + 1))
    fi
fi

echo ""
echo "--- Writeable copies (requires server) ---"

# Empty state
run_test_output_contains "writeable-copy ls (empty)" \
    "No writeable copies configured" \
    "${agenc_test}" repo writeable-copy ls

# Set accepts shorthand 'owner/repo' (canonicalized via ParseRepoReference,
# matching 'agenc repo add' behavior). A bare single word like "bare-repo"
# expands using $GH_DEFAULT_OWNER if set; without that, it errors. So instead
# we test that 'owner/repo' is accepted and canonicalized.
e2e_wc_shorthand_path="$(mktemp -d -t agenc-e2e-wc-sh-XXXXXX)"
rmdir "${e2e_wc_shorthand_path}"
run_test "writeable-copy set accepts shorthand owner/repo" \
    0 \
    "${agenc_test}" repo writeable-copy set e2e-shorthand/test "${e2e_wc_shorthand_path}"
sleep 1
"${agenc_test}" repo writeable-copy unset github.com/e2e-shorthand/test >/dev/null 2>&1 || true
sleep 1

# Set rejects path under agenc dir
test_env_path="${test_env_dirpath}"
run_test "writeable-copy set rejects path inside agenc dir" \
    1 \
    "${agenc_test}" repo writeable-copy set github.com/e2e/test "${test_env_path}/inside"

# Successful set (config-only — server-side cloning is manual-test territory)
e2e_wc_path="$(mktemp -d -t agenc-e2e-wc-XXXXXX)"
rmdir "${e2e_wc_path}" # remove the tempdir; set wants the path absent
run_test "writeable-copy set succeeds with valid args" \
    0 \
    "${agenc_test}" repo writeable-copy set github.com/e2e/test "${e2e_wc_path}"

# Server caches config; wait for the config-watcher to pick up the change
# (debounced at 500ms).
sleep 1

run_test_output_contains "writeable-copy ls shows the new entry" \
    "github.com/e2e/test" \
    "${agenc_test}" repo writeable-copy ls

# Always-synced cannot be disabled while writeable copy is set
run_test "config repoConfig set rejects --always-synced=false with writeable copy" \
    1 \
    "${agenc_test}" config repoConfig set github.com/e2e/test --always-synced=false

# Unset
run_test "writeable-copy unset succeeds" \
    0 \
    "${agenc_test}" repo writeable-copy unset github.com/e2e/test

# Wait for config-watcher debounce
sleep 1

run_test_output_contains "writeable-copy ls is empty after unset" \
    "No writeable copies configured" \
    "${agenc_test}" repo writeable-copy ls

echo ""
echo "--- claude-update stdin handling ---"

# Bug fix: agenc mission send claude-update must not block on stdin for
# non-Notification events. Previously, io.ReadAll hung when Claude Code
# didn't close stdin for UserPromptSubmit hooks.
# Use a fake mission UUID — the command should exit 0 regardless (silent fail).

run_test "claude-update UserPromptSubmit without stdin returns immediately" \
    0 \
    timeout 5 "${agenc_test}" mission send claude-update 00000000-0000-0000-0000-000000000000 UserPromptSubmit

run_test "claude-update Stop without stdin returns immediately" \
    0 \
    timeout 5 "${agenc_test}" mission send claude-update 00000000-0000-0000-0000-000000000000 Stop

run_test "claude-update PostToolUse without stdin returns immediately" \
    0 \
    timeout 5 "${agenc_test}" mission send claude-update 00000000-0000-0000-0000-000000000000 PostToolUse

# Notification event should also not hang (has a stdin read timeout)
run_test "claude-update Notification without stdin returns immediately" \
    0 \
    timeout 5 "${agenc_test}" mission send claude-update 00000000-0000-0000-0000-000000000000 Notification

# StopFailure joins Notification as a stdin-reading event (it extracts agent_id
# and error), so it needs the same no-hang guarantee this section exists for.
run_test "claude-update StopFailure without stdin returns immediately" \
    0 \
    timeout 5 "${agenc_test}" mission send claude-update 00000000-0000-0000-0000-000000000000 StopFailure

echo ""
echo "--- send-keys reads stdin only when asked (#67) ---"

# send-keys used to read all of a non-terminal stdin before anything else, so a
# caller whose stdin is a pipe that never closes hung forever even with every
# key passed as an argument. Keys given and no "-" must never read stdin.
# The writer holds the pipe open for 30 seconds; the time is measured, so the
# check fails on the old code (which waits the full 30 seconds). The writer is a
# process substitution, not the left side of a pipeline, because a pipeline
# waits for its writer and would put those 30 seconds in the measurement whatever
# the command did.
send_keys_started_at="${SECONDS}"
send_keys_exit=0
"${agenc_test}" mission send-keys nosuchmission C-m < <(sleep 30) >/dev/null 2>&1 || send_keys_exit=$?
send_keys_elapsed=$((SECONDS - send_keys_started_at))
total=$((total + 1))
printf "  %-50s " "send-keys with keys ignores an idle stdin pipe..."
if [ "${send_keys_exit}" -ne 0 ] && [ "${send_keys_elapsed}" -lt 15 ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${send_keys_exit}, took ${send_keys_elapsed}s; want non-zero in under 15s)"
    failed=$((failed + 1))
fi

# A second "-" is refused before any server contact.
send_keys_double_dash_output=""
send_keys_double_dash_exit=0
send_keys_double_dash_output="$(echo hi | "${agenc_test}" mission send-keys nosuchmission - - 2>&1)" || send_keys_double_dash_exit=$?
total=$((total + 1))
printf "  %-50s " "send-keys rejects a double - ..."
if [ "${send_keys_double_dash_exit}" -ne 0 ] && text_matches "${send_keys_double_dash_output}" -F -- "more than one"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${send_keys_double_dash_exit}, output: ${send_keys_double_dash_output})"
    failed=$((failed + 1))
fi

echo ""
echo "--- State Y native passthrough ---"

# The State Y flip (agenc-lh8p): a spawned mission runs plain `claude` against
# the isolated config dir with CLAUDE_CONFIG_DIR unset by AgenC (the only
# CLAUDE_CONFIG_DIR is the one the agenc-test harness exports, pointing at
# $(TEST_ENV_DIR)/claude-config — NOT a per-mission BuildMissionConfigDir
# snapshot). AgenC's operational layer is delivered via `claude --settings
# <op-settings file>`, and the mission's trust entry is written server-side into
# the config dir's .claude.json at create. These assertions inspect the
# artifacts the server + wrapper produce at create/spawn — they do not depend on
# Claude actually reaching the API, so they are robust in a sandboxed CI env.
#
# The paired UNIT assertion (internal/mission: TestBuildClaudeCmdStateY) proves
# the PRODUCTION BuildClaudeCmd sets no CLAUDE_CONFIG_DIR at all; this e2e runs
# WITH CLAUDE_CONFIG_DIR set by the harness, so it asserts the absence of a
# per-mission SNAPSHOT dir instead.

# Derive test-env paths from repo_dirpath (this script's shell does NOT have
# AGENC_DIRPATH / CLAUDE_CONFIG_DIR set — those live only inside the agenc-test
# wrapper). The Makefile's TEST_ENV_DIR is _test-env; the agenc-test wrapper
# exports CLAUDE_CONFIG_DIR=$AGENC_DIRPATH/claude-config.
statey_test_env_dir="${test_env_dirpath}"
statey_config_dir="${statey_test_env_dir}/claude-config"
statey_missions_dir="${statey_test_env_dir}/missions"
statey_claude_json="${statey_config_dir}/.claude.json"
real_claude_json="${HOME}/.claude.json"

mkdir -p "${statey_config_dir}/skills" "${statey_config_dir}/hooks"

# (e/prep) Snapshot which test-env paths the real ~/.claude.json mentions BEFORE
# the run (guard: AgenC must write only into the isolated config dir, never the
# developer's real file). The guard reads content, not mtime: every other Claude
# Code session on the machine rewrites ~/.claude.json, so its mtime moves during
# any long run (KEV-422). A leaked trust entry is keyed by a mission agent dir
# under the test env, and mission UUIDs are fresh per run, so a test-env path
# that appears during the run can only have come from this run.
#
# Prints each distinct JSON string in the file that starts with the test env dir,
# one per line, in code-point order (which `LC_ALL=C comm` expects). A missing
# file prints nothing. Each string literal is decoded before the prefix test,
# because Go's encoder writes & < > in a key as &-style escapes. A scan of
# string literals rather than a whole-file parse, so a read that races another
# session's write cannot error out.
test_env_paths_in_claude_json() {
    local claude_json_filepath="${1}"
    python3 - "${claude_json_filepath}" "${statey_test_env_dir}/" <<'PY'
import json, os, re, sys
path, prefix = sys.argv[1], sys.argv[2]
if not os.path.exists(path):
    sys.exit(0)
with open(path, encoding="utf-8", errors="replace") as f:
    text = f.read()
found = set()
for literal in re.findall(r'"(?:[^"\\]|\\.)*"', text):
    try:
        value = json.loads(literal)
    except ValueError:
        continue
    if value.startswith(prefix):
        found.add(value)
for value in sorted(found):
    print(value)
PY
}

real_claude_json_test_paths_before=""
real_claude_json_scan_ok=true
if ! real_claude_json_test_paths_before=$(test_env_paths_in_claude_json "${real_claude_json}"); then
    real_claude_json_scan_ok=false
fi

# Create a real headless mission that triggers a tool use. The op-settings file
# and trust seed are produced at create/spawn regardless of whether Claude
# completes its API call.
statey_out=$("${agenc_test}" mission new --blank --headless \
    --prompt "Run the bash command: echo state-y-probe" 2>&1) || true
statey_short_id=$(echo "${statey_out}" | grep -oE '[0-9a-f]{8}' | head -1)

# Resolve the full mission UUID + agent dir from the missions directory: the
# missions/<uuid>/ dir whose short-id prefix matches.
statey_mission_uuid=""
if [ -n "${statey_short_id}" ] && [ -d "${statey_missions_dir}" ]; then
    for d in "${statey_missions_dir}"/"${statey_short_id}"*; do
        if [ -d "${d}" ]; then
            statey_mission_uuid=$(basename "${d}")
            break
        fi
    done
fi

# (d/prep) Drop a skill into the config dir's skills/ AFTER create. Under State Y
# there is no per-mission snapshot to shadow it, so it is structurally visible
# to the mission without a reload.
mkdir -p "${statey_config_dir}/skills/statey-post-create-skill"
cat > "${statey_config_dir}/skills/statey-post-create-skill/SKILL.md" <<'EOF'
---
name: statey-post-create-skill
description: Sentinel skill dropped after mission create to prove post-create visibility under State Y.
---
Sentinel body.
EOF

# Give the wrapper a moment to write the op-settings file and spawn.
sleep 2

if [ -z "${statey_mission_uuid}" ]; then
    total=$((total + 1))
    printf "  %-50s " "State Y: resolve created mission..."
    echo "FAIL (could not resolve mission UUID from short id '${statey_short_id}')"
    failed=$((failed + 1))
else
    statey_mission_dir="${statey_missions_dir}/${statey_mission_uuid}"
    statey_agent_dir="${statey_mission_dir}/agent"
    statey_op_settings="${statey_mission_dir}/agenc-settings.json"

    # (a) No per-mission SNAPSHOT claude-config dir (State X artifact) exists,
    #     and the op-settings file the --settings flag points at DOES exist.
    total=$((total + 1))
    printf "  %-50s " "State Y: no per-mission config snapshot..."
    if [ -d "${statey_mission_dir}/claude-config" ]; then
        echo "FAIL (found State-X snapshot dir at ${statey_mission_dir}/claude-config)"
        failed=$((failed + 1))
    else
        echo "PASS"
        passed=$((passed + 1))
    fi

    total=$((total + 1))
    printf "  %-50s " "State Y: op-settings file written..."
    if [ -f "${statey_op_settings}" ]; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (missing op-settings file at ${statey_op_settings})"
        failed=$((failed + 1))
    fi

    # (b) Trust entry present in the config dir's .claude.json for the agent dir.
    total=$((total + 1))
    printf "  %-50s " "State Y: trust entry seeded server-side..."
    if [ -f "${statey_claude_json}" ] && \
       grep -q "$(basename "${statey_agent_dir}")" "${statey_claude_json}" 2>/dev/null && \
       grep -q "hasTrustDialogAccepted" "${statey_claude_json}" 2>/dev/null; then
        # Stronger check: the specific agent dir path is a projects key with
        # trust accepted. Use python for a precise JSON assertion when available.
        if command -v python3 >/dev/null 2>&1 && python3 - "$statey_claude_json" "$statey_agent_dir" <<'PY'
import json, sys
path, agent = sys.argv[1], sys.argv[2]
with open(path) as f:
    data = json.load(f)
entry = data.get("projects", {}).get(agent)
sys.exit(0 if entry and entry.get("hasTrustDialogAccepted") is True else 1)
PY
        then
            echo "PASS"
            passed=$((passed + 1))
        else
            echo "FAIL (agent dir '${statey_agent_dir}' not trusted in ${statey_claude_json})"
            failed=$((failed + 1))
        fi
    else
        echo "FAIL (no trust entry in ${statey_claude_json})"
        failed=$((failed + 1))
    fi

    # (c) The --settings HOOK UNION actually FIRES (epic R5 check-loop). This is
    #     the load-bearing assertion: it must prove Claude HONORS the union of
    #     hooks from `--settings <file>` AND the config-dir settings.json — not
    #     merely that the hooks are present in those files (that would be theater
    #     that can never fail, since AgenC/the test wrote them).
    #
    #     Construction: a direct `claude --print` invocation that mirrors exactly
    #     how BuildClaudeCmd delivers the op-settings file (via --settings). It
    #     carries a SessionStart probe hook on BOTH channels — one in the config-
    #     dir settings.json (the native/user channel) and one in a separate
    #     --settings file (the SAME delivery channel AgenC uses for its real
    #     op-settings). Each hook `touch`es its own sentinel WHEN IT FIRES.
    #     SessionStart hooks fire at session start (before the model's turn), so
    #     both sentinels land as long as Claude launches at all — no network to
    #     the API is required for the hooks themselves.
    #
    #     We do NOT drive the union through the mission-spawn path: a pool-spawned
    #     mission runs `claude` interactively in a detached pane with no driving
    #     terminal, so it parks at the prompt and never completes SessionStart in
    #     this harness. The direct `claude --print` invocation is the faithful,
    #     firing-provable exercise of the same `--settings` mechanism.
    #
    #     No credentials are needed, and the check no longer asks for them: run
    #     without any, `claude --print` fires both SessionStart hooks and only
    #     then exits 1 with "Not logged in" (measured against Claude Code
    #     2.1.311, KEV-121). So Claude's exit status says nothing about the
    #     hooks and is ignored; the sentinels are the assertion. The token is
    #     still passed when the test env has one, to mirror BuildClaudeCmd.
    #
    #     Robustness: if the claude binary is absent we print a VISIBLE NAMED
    #     SKIP rather than a can't-fail grep, so the gap is never a silent green.
    statey_claude_bin="$(command -v claude 2>/dev/null || true)"
    statey_token_file="${statey_test_env_dir}/cache/oauth-token"
    statey_union_user_sentinel="${statey_config_dir}/statey-union-user-fired"
    statey_union_settings_sentinel="${statey_config_dir}/statey-union-settings-fired"
    statey_union_settings_file="${statey_config_dir}/statey-union-probe-settings.json"
    rm -f "${statey_union_user_sentinel}" "${statey_union_settings_sentinel}"

    # First assert AgenC's REAL op-settings file routes its operational hooks
    # through this same --settings channel: it must carry the SessionStart
    # `agenc prime` hook. This ties the firing test below to what AgenC actually
    # emits (the firing test uses controlled probes for observable sentinels).
    total=$((total + 1))
    printf "  %-50s " "State Y: agenc SessionStart hook in real op-settings..."
    if [ -f "${statey_op_settings}" ] && grep -q "SessionStart" "${statey_op_settings}" 2>/dev/null && grep -q "prime" "${statey_op_settings}" 2>/dev/null; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (agenc SessionStart prime hook missing from ${statey_op_settings})"
        failed=$((failed + 1))
    fi

    # Native/user channel probe: SessionStart hook in the config-dir settings.json.
    printf '%s\n' '{' \
      '  "hooks": {' \
      '    "SessionStart": [' \
      "      { \"hooks\": [ { \"type\": \"command\", \"command\": \"touch '${statey_union_user_sentinel}'\" } ] }" \
      '    ]' \
      '  }' \
      '}' > "${statey_config_dir}/settings.json"

    # --settings channel probe: a separate settings file, delivered via the same
    # --settings flag AgenC uses for its op-settings.
    printf '%s\n' '{' \
      '  "hooks": {' \
      '    "SessionStart": [' \
      "      { \"hooks\": [ { \"type\": \"command\", \"command\": \"touch '${statey_union_settings_sentinel}'\" } ] }" \
      '    ]' \
      '  }' \
      '}' > "${statey_union_settings_file}"

    statey_union_ran=0
    if [ -n "${statey_claude_bin}" ]; then
        # Mirror BuildClaudeCmd's env: CLAUDE_CONFIG_DIR at the isolated config
        # dir, the machine token when there is one, and --settings <file>.
        # --print keeps it one-shot.
        (
            export CLAUDE_CONFIG_DIR="${statey_config_dir}"
            if [ -f "${statey_token_file}" ]; then
                CLAUDE_CODE_OAUTH_TOKEN="$(cat "${statey_token_file}")"
                export CLAUDE_CODE_OAUTH_TOKEN
            fi
            timeout 60 "${statey_claude_bin}" --settings "${statey_union_settings_file}" \
                --print -p "Say only the word: pong" >/dev/null 2>&1
        ) || true
        statey_union_ran=1
    fi

    total=$((total + 1))
    printf "  %-50s " "State Y: --settings hook union FIRES (both channels)..."
    if [ "${statey_union_ran}" -eq 1 ] && [ -f "${statey_union_user_sentinel}" ] && [ -f "${statey_union_settings_sentinel}" ]; then
        echo "PASS"
        passed=$((passed + 1))
    elif [ "${statey_union_ran}" -eq 0 ]; then
        # No claude binary on PATH. Visible named skip — never a silent green.
        record_skip "${SKIP_CLASS_NO_CLAUDE}" "claude binary not on PATH"
    else
        echo "FAIL (union did not fire: user_sentinel=$([ -f "${statey_union_user_sentinel}" ] && echo yes || echo no), settings_sentinel=$([ -f "${statey_union_settings_sentinel}" ] && echo yes || echo no))"
        failed=$((failed + 1))
    fi

    # (d) Post-create skill is visible: no snapshot shadows it (structural under
    #     State Y — Claude reads the config dir's skills/ directly).
    total=$((total + 1))
    printf "  %-50s " "State Y: post-create skill visible (no snapshot)..."
    if [ -f "${statey_config_dir}/skills/statey-post-create-skill/SKILL.md" ] && [ ! -d "${statey_mission_dir}/claude-config/skills" ]; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (skill shadowed by a snapshot, or skill missing)"
        failed=$((failed + 1))
    fi
fi

# (e) GUARD: no test-env path appeared in the developer's real ~/.claude.json
#     across the run — proves AgenC's trust write hit ONLY the isolated config
#     dir. Runs before the `mission rm` below, which would prune a leaked entry.
#     A scan that cannot run is a FAIL, never a SKIP: a guard that inspects
#     nothing must not read as green.
total=$((total + 1))
printf "  %-50s " "State Y: real ~/.claude.json untouched (guard)..."
real_claude_json_test_paths_after=""
if ! real_claude_json_test_paths_after=$(test_env_paths_in_claude_json "${real_claude_json}"); then
    real_claude_json_scan_ok=false
fi
real_claude_json_new_test_paths=$(LC_ALL=C comm -13 \
    <(printf '%s\n' "${real_claude_json_test_paths_before}") \
    <(printf '%s\n' "${real_claude_json_test_paths_after}") | sed '/^$/d')
if [ "${real_claude_json_scan_ok}" != "true" ]; then
    echo "FAIL (could not scan ${real_claude_json}; needs python3)"
    failed=$((failed + 1))
elif [ -z "${real_claude_json_new_test_paths}" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (test-env paths written to real ${real_claude_json}: $(echo "${real_claude_json_new_test_paths}" | tr '\n' ' '))"
    failed=$((failed + 1))
fi

# Best-effort cleanup of the mission created above.
if [ -n "${statey_short_id}" ]; then
    "${agenc_test}" mission rm "${statey_short_id}" >/dev/null 2>&1 || true
fi

echo ""
echo "--- Repo library guard hook ---"

# The repo-library-guard.sh hook fires from settings.json PreToolUse to block
# Write/Edit/NotebookEdit calls targeting the AgenC repo library and replace
# the bare permission-deny message with explicit guidance about spawning a
# new mission. We test the script directly here rather than wiring up a real
# mission — the script's behavior is the contract.

guard_script="${repo_dirpath}/internal/claudeconfig/repo_library_guard.sh"
guard_test_home="$(mktemp -d)"
trap "rm -rf '${guard_test_home}'" EXIT

# Use a writeable scratch agenc dir under the temp home so the script's
# repos_dirpath computation is fully isolated from the real ~/.agenc.
export AGENC_DIRPATH="${guard_test_home}/.agenc"
export HOME="${guard_test_home}"

run_guard() {
    local payload="${1}"
    printf '%s' "${payload}" | bash "${guard_script}" 2>&1 || true
}

run_guard_assert_blocks() {
    local test_name="${1}"
    local payload="${2}"
    total=$((total + 1))
    printf "  %-50s " "${test_name}..."
    local out
    out=$(run_guard "${payload}")
    if text_matches "${out}" -E 'permissionDecision.*deny'; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (expected deny, got: ${out})"
        failed=$((failed + 1))
    fi
}

run_guard_assert_allows() {
    local test_name="${1}"
    local payload="${2}"
    total=$((total + 1))
    printf "  %-50s " "${test_name}..."
    local out
    out=$(run_guard "${payload}")
    if [ -z "${out}" ]; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (expected no output, got: ${out})"
        failed=$((failed + 1))
    fi
}

run_guard_assert_blocks "guard blocks Edit on repo-library path" \
    "{\"tool_name\":\"Edit\",\"tool_input\":{\"file_path\":\"${AGENC_DIRPATH}/repos/foo/bar.md\"}}"

run_guard_assert_blocks "guard blocks Write on repo-library path" \
    "{\"tool_name\":\"Write\",\"tool_input\":{\"file_path\":\"${AGENC_DIRPATH}/repos/foo/bar.md\"}}"

run_guard_assert_blocks "guard blocks NotebookEdit on repo-library path" \
    "{\"tool_name\":\"NotebookEdit\",\"tool_input\":{\"file_path\":\"${AGENC_DIRPATH}/repos/foo/bar.ipynb\"}}"

run_guard_assert_blocks "guard blocks ~/ form repo-library path" \
    '{"tool_name":"Edit","tool_input":{"file_path":"~/.agenc/repos/foo/bar.md"}}'

run_guard_assert_allows "guard allows Edit on non-repo-library path" \
    '{"tool_name":"Edit","tool_input":{"file_path":"/tmp/some/file.md"}}'

# Read on a repo-library path must not produce any output — the matcher in
# settings.json scopes the hook to Write/Edit/NotebookEdit, but the script
# defends in depth by exiting silently for other tools.
run_guard_assert_allows "guard allows Read on repo-library path" \
    "{\"tool_name\":\"Read\",\"tool_input\":{\"file_path\":\"${AGENC_DIRPATH}/repos/foo/bar.md\"}}"

echo ""
echo "--- Mission spawn-from-mission provenance (requires server) ---"

# These tests verify the CLI auto-population + DB persistence of source/source_id
# when `agenc mission new` runs from inside a mission (AGENC_MISSION_UUID set).
# The tmux-link-set MIRRORING side of the feature (parent's link-set onto child)
# cannot be reliably E2E-tested — see CLAUDE.md "Tmux integration changes
# require manual testing". The DB-level round-trip below is the testable surface.

db_filepath="${test_env_dirpath}/database.sqlite"

# 1. CLI validation: --source without --source-id errors out
run_test "mission new rejects --source without --source-id" \
    1 \
    "${agenc_test}" mission new --blank --source=mission

# 2. CLI validation: --source-id without --source errors out
run_test "mission new rejects --source-id without --source" \
    1 \
    "${agenc_test}" mission new --blank --source-id=some-uuid

# 3. CLI validation: --source-id too long errors out
long_id=$(printf 'x%.0s' $(seq 1 300))
run_test "mission new rejects oversize --source-id" \
    1 \
    "${agenc_test}" mission new --blank --source=mission --source-id="${long_id}"

# 4. Happy path: AGENC_MISSION_UUID set → child mission row carries source=mission, source_id=<env>
fake_parent_uuid="aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
AGENC_MISSION_UUID="${fake_parent_uuid}" run_test \
    "mission new with AGENC_MISSION_UUID succeeds" \
    0 \
    "${agenc_test}" mission new --blank --headless

# Verify the DB row reflects the auto-populated source
run_test_output_contains \
    "child mission has source=mission in DB" \
    "mission" \
    sqlite3 "${db_filepath}" "SELECT source FROM missions WHERE source_id='${fake_parent_uuid}' ORDER BY created_at DESC LIMIT 1;"

run_test_output_contains \
    "child mission has source_id=<parent-uuid> in DB" \
    "${fake_parent_uuid}" \
    sqlite3 "${db_filepath}" "SELECT source_id FROM missions WHERE source_id='${fake_parent_uuid}' ORDER BY created_at DESC LIMIT 1;"

# 5. Explicit override: --source=cron from inside a mission stays cron
fake_cron_id="cron-override-test"
AGENC_MISSION_UUID="${fake_parent_uuid}" run_test \
    "mission new --source=cron overrides auto-detection" \
    0 \
    "${agenc_test}" mission new --blank --headless --source=cron --source-id="${fake_cron_id}"

run_test_output_contains \
    "explicit cron source wins over auto-detected mission source" \
    "cron" \
    sqlite3 "${db_filepath}" "SELECT source FROM missions WHERE source_id='${fake_cron_id}' ORDER BY created_at DESC LIMIT 1;"

# 6. Headless from inside a mission reports the headless path (agenc-vupc:
#    the CLI dropped Headless on the wire and printed the attached-launch
#    message 'Launched in tmux pool' for source=mission spawns).
AGENC_MISSION_UUID="${fake_parent_uuid}" run_test_output_contains \
    "mission new --headless from mission reports headless" \
    "Running headless" \
    "${agenc_test}" mission new --blank --headless --no-focus

headless_from_mission_output=$(AGENC_MISSION_UUID="${fake_parent_uuid}" "${agenc_test}" mission new --blank --headless --no-focus 2>&1) || true
total=$((total + 1))
printf "  %-50s " "headless from mission not reported as attached..."
if text_matches "${headless_from_mission_output}" "Launched in tmux pool"; then
    echo "FAIL (headless spawn printed 'Launched in tmux pool')"
    failed=$((failed + 1))
else
    echo "PASS"
    passed=$((passed + 1))
fi

echo ""
echo "--- Mission peer identity (agenc-padz) ---"

# `mission peers` translates Claude Code's ListAgents peer names into missions.
# The test environment never launches an interactive Claude, so no mission here
# is ever addressable — the empty-state message is the deterministic assertion.
run_test_output_contains "mission peers reports no messageable missions" \
    "No missions are running a Claude session that can be messaged" \
    "${agenc_test}" mission peers

run_test "mission peers rejects arguments" \
    1 \
    "${agenc_test}" mission peers deadbeef

run_test_output_contains "mission peers --help explains the ListAgents join" \
    "ListAgents" \
    "${agenc_test}" mission peers --help

# `mission inspect` must distinguish a mission with no live Claude session from
# one that is running but has no peer identity — a silent "--" would leave an
# agent unable to tell "not running" from "cannot be addressed".
peer_test_mission_id=$(sqlite3 "${db_filepath}" "SELECT id FROM missions ORDER BY created_at DESC LIMIT 1;")
"${agenc_test}" mission stop "${peer_test_mission_id}" >/dev/null 2>&1 || true

peer_inspect_output=""
for _ in $(seq 1 15); do
    peer_inspect_output=$("${agenc_test}" mission inspect "${peer_test_mission_id}" 2>&1 || true)
    if text_matches "${peer_inspect_output}" "no live Claude session"; then
        break
    fi
    sleep 1
done

total=$((total + 1))
printf "  %-50s " "mission inspect names the missing-peer reason..."
if text_matches "${peer_inspect_output}" "^Peer:.*no live Claude session"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (Peer line did not report a stopped mission as having no live session)"
    echo "    Output: ${peer_inspect_output}" | head -5
    failed=$((failed + 1))
fi

echo ""
echo "--- agenc prime routing-index content (agenc-88kh trim) ---"

# The corrected ephemerality framing is the load-bearing bug-fix from this trim.
# The old wording ("only pushed work survives") misled agents into mandatory
# push-everything behavior; the new wording lets local-only work stay local.
run_test_output_contains \
    "agenc prime contains corrected ephemerality framing" \
    "does this need to leave the mission" \
    "${agenc_test}" prime

run_test_output_contains \
    "agenc prime contains new operating-context preamble header" \
    "AgenC Operating Context" \
    "${agenc_test}" prime

run_test_output_contains \
    "agenc prime contains the self-reload --async constraint" \
    "Self-Reload Requires" \
    "${agenc_test}" prime

# The per-surface config-pickup framing is the load-bearing bug-fix from
# KEV-145. The old wording made one blanket claim — edits "take effect on the
# mission's next Claude spawn or reload" — which is wrong for skills, settings
# and hooks, all of which Claude Code picks up live. Agents built rules on top
# of the wrong claim and offered reloads that bought nothing.
run_test_output_contains \
    "agenc prime says skills and settings are watched live" \
    "are watched on disk" \
    "${agenc_test}" prime

# The honest "we did not establish this" marker. A future edit that resolves
# the open question should replace this with the answer, not drop the marker
# and leave a confident guess behind — a confident guess is what KEV-145 fixed.
run_test_output_contains \
    "agenc prime marks the undetermined CLAUDE.md-at-compaction case" \
    "undetermined" \
    "${agenc_test}" prime

# The symlink caveat. Every path under ~/.claude/ is a symlink into the dotfiles
# repo on the machine this ships to, and the canonical edit lands on the target.
# Edits through the skills *directory* symlink were observed arriving live; a
# symlink met inside a watched tree was not followed, and settings.json is still
# open. Without this line the preceding bullet over-promises.
run_test_output_contains \
    "agenc prime carries the symlink caveat" \
    "Symlinked config" \
    "${agenc_test}" prime

# Regression guard against reintroducing the old Layer 1 CLAUDE.md prepend
# title. If this string ever shows up in 'agenc prime' output, someone re-added
# the old agent_instructions.md content under a new name.
run_test_output_lacks "prime omits the old Layer 1 prepend header" \
    "AgenC Agent Operating Instructions" \
    "${agenc_test}" prime

echo ""
echo "--- Watcher FD-Leak Regression (agenc-ku7h) ---"

# Create a synthetic git repo with a large ignored subtree to verify the
# server's watcher doesn't blow up the FD count. On the pre-fix build
# (prior to Task 7 / commit 34c94da) the old fsnotify-walk implementation
# opened one inotify/kqueue FD per directory, causing ~100k FDs for large
# ignored trees. The fsnotify → notify migration pins it to a single
# FSEvents stream (macOS) or inotify watch (Linux) per repo.
fd_test_dir="${TMPDIR:-/tmp}/agenc-fd-test-$$"
rm -rf "${fd_test_dir}"
mkdir -p "${fd_test_dir}"
(
    cd "${fd_test_dir}"
    git init -q
    git config user.email "test@test.com"
    git config user.name "test"
    git commit --allow-empty -m "init" -q
)
printf "fake_node_modules/\n" > "${fd_test_dir}/.gitignore"
mkdir -p "${fd_test_dir}/fake_node_modules"
for i in $(seq 1 500); do
    printf "x" > "${fd_test_dir}/fake_node_modules/file_${i}.tmp"
done

# Register as a writeable copy under a throwaway repo reference that isn't in
# the library. The server will call ensureWriteableCopyExists, see the path
# exists as a git repo, find no library clone to compare against
# (expectedOriginURLForRepo returns ""), and proceed to start the watcher.
fd_test_repo="github.com/e2e-fd-test/fd-leak-guard"
"${agenc_test}" repo writeable-copy set "${fd_test_repo}" "${fd_test_dir}" >/dev/null 2>&1 || true

# Give the config-watcher debounce (500ms) plus watcher startup time to settle.
sleep 5

# Verify the watcher section completed (sanity check on test setup).
total=$((total + 1))
printf "  %-50s " "writeable-copy registered for FD test..."
wc_ls_output=$("${agenc_test}" repo writeable-copy ls 2>&1) || true
if text_matches "${wc_ls_output}" "fd-leak-guard"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (writeable-copy not visible in ls; output: ${wc_ls_output})"
    failed=$((failed + 1))
fi

# Read the test-env server PID and count its open FDs.
server_pid_file="${test_env_dirpath}/server/server.pid"
if [ -f "${server_pid_file}" ]; then
    server_pid=$(cat "${server_pid_file}")
    fd_count=$(lsof -p "${server_pid}" 2>/dev/null | wc -l | tr -d ' ')
    echo "  Server FD count after writeable-copy watcher startup: ${fd_count}"

    total=$((total + 1))
    printf "  %-50s " "FD count stays under 1000 (agenc-ku7h)"
    if [ "${fd_count}" -gt 1000 ]; then
        echo "FAIL (FD count ${fd_count} exceeds threshold of 1000 — regression of agenc-ku7h)"
        failed=$((failed + 1))
    else
        echo "PASS (${fd_count} FDs)"
        passed=$((passed + 1))
    fi
else
    total=$((total + 1))
    printf "  %-50s " "FD count stays under 1000 (agenc-ku7h)"
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "server PID file not found at ${server_pid_file}"
fi

# Clean up the writeable-copy config entry and the synthetic dir.
"${agenc_test}" repo writeable-copy unset "${fd_test_repo}" >/dev/null 2>&1 || true
sleep 1
rm -rf "${fd_test_dir}"

echo ""
echo "--- Writeable-copy bulk-change guard (requires server) ---"

# KEV-223: the sync loop once committed 149.5 MB of a drill's program output
# into a repo's permanent history, and nothing said so for a month. A pass over
# the auto-commit limits (autoCommitMaxFiles, autoCommitMaxBytes) must be held
# back with a notification naming the repo and the volume, while ordinary edits
# keep syncing with nothing new to do.
#
# The fixture is a throwaway bare repo as origin and a clone of it as the
# writeable copy, both under one mktemp dir that is removed at the end, so the
# real sync loop commits and pushes against nothing anyone else syncs. With no
# library clone for the repo, expectedOriginURLForRepo is empty and the origin
# check is skipped.
#
# The copy is registered through a symlinked ancestor directory, because the
# watcher once re-ticked forever on such a path (KEV-366); the idle check below
# fails if it does so again. The link is an ancestor and not the copy itself
# because `writeable-copy set` resolves a symlink in the last path element.
bulk_scratch_dirpath="$(mktemp -d -t agenc-e2e-bulk-XXXXXX)"
bulk_remote_dirpath="${bulk_scratch_dirpath}/remote.git"
mkdir "${bulk_scratch_dirpath}/real"
ln -s real "${bulk_scratch_dirpath}/link"
bulk_copy_dirpath="${bulk_scratch_dirpath}/link/copy"
bulk_repo="github.com/e2e-bulk-guard/bulk-guard"
bulk_file_count=2000 # an order of magnitude over autoCommitMaxFiles (200)
git init -q --bare "${bulk_remote_dirpath}"
git -C "${bulk_remote_dirpath}" symbolic-ref HEAD refs/heads/main
git init -q -b main "${bulk_copy_dirpath}"
git -C "${bulk_copy_dirpath}" config user.email "e2e@example.com"
git -C "${bulk_copy_dirpath}" config user.name "e2e"
git -C "${bulk_copy_dirpath}" remote add origin "${bulk_remote_dirpath}"
printf "seed\n" > "${bulk_copy_dirpath}/README.md"
git -C "${bulk_copy_dirpath}" add -A
git -C "${bulk_copy_dirpath}" commit -q -m "seed"
git -C "${bulk_copy_dirpath}" push -q -u origin main
git -C "${bulk_copy_dirpath}" fetch -q origin
git -C "${bulk_copy_dirpath}" symbolic-ref refs/remotes/origin/HEAD refs/remotes/origin/main

bulk_remote_commit_count() {
    git -C "${bulk_remote_dirpath}" rev-list --count main
}

# Polls until the remote holds the wanted commit count. The watcher normally
# ticks within a few seconds (3-second debounce); 90 seconds also covers a
# missed filesystem event, which the one-minute sweep catches.
await_bulk_remote_commit_count() {
    local wanted="${1}"
    local deadline=$((SECONDS + 90))
    while [ "${SECONDS}" -lt "${deadline}" ]; do
        if [ "$(bulk_remote_commit_count)" = "${wanted}" ]; then
            return 0
        fi
        sleep 1
    done
    return 1
}

# `writeable-copy set` only writes config. Without a running server the copy is
# not watched until some later command starts one, by which time both writes
# below would have landed and been measured as a single pass.
"${agenc_test}" server start >/dev/null 2>&1 || true
"${agenc_test}" repo writeable-copy set "${bulk_repo}" "${bulk_copy_dirpath}" >/dev/null 2>&1 || true
sleep 5 # config-watcher debounce plus watcher startup, as in the FD test above

# Ordinary work: one edit is committed and pushed with nothing else to do.
printf "an ordinary edit\n" > "${bulk_copy_dirpath}/notes.md"
total=$((total + 1))
printf "  %-50s " "an ordinary edit auto-commits and pushes..."
if await_bulk_remote_commit_count 2; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (remote has $(bulk_remote_commit_count) commits, expected 2)"
    failed=$((failed + 1))
fi

# The bulk write lands as one rename, so no tick can see it half-written: this
# tests the per-pass guard, not how fast the loop races a writer.
bulk_staging_dirpath="${bulk_scratch_dirpath}/staging-OUTPUT"
mkdir -p "${bulk_staging_dirpath}"
for i in $(seq 1 "${bulk_file_count}"); do
    printf "generated %s\n" "${i}" > "${bulk_staging_dirpath}/img_${i}.png"
done
mv "${bulk_staging_dirpath}" "${bulk_copy_dirpath}/OUTPUT"

bulk_kind="writeable_copy.bulk_change"
bulk_title_pattern="Auto-commit held back on ${bulk_repo}: ${bulk_file_count} new or changed files"
total=$((total + 1))
printf "  %-50s " "a bulk write posts a notification naming repo+volume..."
bulk_deadline=$((SECONDS + 90))
bulk_notified=1
while [ "${SECONDS}" -lt "${bulk_deadline}" ]; do
    if command_output_matches "${bulk_title_pattern}" \
        "${agenc_test}" notification ls --repo "${bulk_repo}" --kind "${bulk_kind}"; then
        bulk_notified=0
        break
    fi
    sleep 1
done
if [ "${bulk_notified}" -eq 0 ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (no '${bulk_kind}' notification matching '${bulk_title_pattern}' within 90s)"
    failed=$((failed + 1))
fi

total=$((total + 1))
printf "  %-50s " "the bulk write never reaches the remote's history..."
if [ "$(bulk_remote_commit_count)" = "2" ] && [ -z "$(git -C "${bulk_remote_dirpath}" ls-tree -r --name-only main -- OUTPUT)" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (remote has $(bulk_remote_commit_count) commits; OUTPUT/ in its tree: $(git -C "${bulk_remote_dirpath}" ls-tree -r --name-only main -- OUTPUT | wc -l | tr -d ' ') files)"
    failed=$((failed + 1))
fi

total=$((total + 1))
printf "  %-50s " "the held files are all still on disk..."
bulk_files_on_disk=$(find "${bulk_copy_dirpath}/OUTPUT" -type f | wc -l | tr -d ' ')
if [ "${bulk_files_on_disk}" = "${bulk_file_count}" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (${bulk_files_on_disk} files on disk, expected ${bulk_file_count})"
    failed=$((failed + 1))
fi

run_test_output_contains "writeable-copy ls shows the copy held as bulk_change" \
    "bulk_change" \
    "${agenc_test}" repo writeable-copy ls

# Another edit while held triggers another tick: still held, still one
# notification for the episode rather than one per tick.
printf "an edit made while held\n" > "${bulk_copy_dirpath}/notes2.md"
sleep 8
total=$((total + 1))
printf "  %-50s " "a held episode notifies exactly once..."
bulk_notifications=$("${agenc_test}" notification ls --all --repo "${bulk_repo}" --kind "${bulk_kind}" 2>&1) || true
bulk_notification_count=$(grep -c -- "${bulk_kind}" <<< "${bulk_notifications}" || true)
if [ "${bulk_notification_count}" = "1" ] && [ "$(bulk_remote_commit_count)" = "2" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (${bulk_notification_count} notifications, remote at $(bulk_remote_commit_count) commits; expected 1 and 2)"
    failed=$((failed + 1))
fi

# KEV-366: every tick on a held copy logs one line, so an idle held copy shows
# whether the watcher re-ticks on its own ticks' index writes. The unconditional
# sweep runs once a minute, so it lands at most once in the window, and one more
# tick is allowed for a late event from the edit above. The bug ticks about
# every three seconds: 7 in this window with the fix reverted.
bulk_idle_window_seconds=20
bulk_idle_max_ticks=2
bulk_server_log_filepath="${test_env_dirpath}/server/server.log"
bulk_held_tick_count() {
    grep -c -- "Writeable-copy '${bulk_repo}': auto-commit held back" "${bulk_server_log_filepath}" || true
}
total=$((total + 1))
printf "  %-50s " "an idle copy under a symlinked path does not re-tick..."
bulk_ticks_before=$(bulk_held_tick_count)
sleep "${bulk_idle_window_seconds}"
bulk_idle_ticks=$(($(bulk_held_tick_count) - bulk_ticks_before))
if [ "${bulk_ticks_before}" -ge 1 ] && [ "${bulk_idle_ticks}" -le "${bulk_idle_max_ticks}" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (${bulk_idle_ticks} ticks in ${bulk_idle_window_seconds}s idle, expected at most ${bulk_idle_max_ticks}; ${bulk_ticks_before} logged before, expected at least 1)"
    failed=$((failed + 1))
fi

# Release by the route the notification gives for generated output: ignore it.
# The held edit and the .gitignore then sync as one ordinary pass.
printf "OUTPUT/\n" > "${bulk_copy_dirpath}/.gitignore"
total=$((total + 1))
printf "  %-50s " "ignoring the output releases the held edit..."
if await_bulk_remote_commit_count 3 && [ -n "$(git -C "${bulk_remote_dirpath}" ls-tree -r --name-only main -- notes2.md)" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (remote has $(bulk_remote_commit_count) commits, expected 3 including notes2.md)"
    failed=$((failed + 1))
fi

run_test_output_lacks "writeable-copy ls no longer shows bulk_change" \
    "bulk_change" \
    "${agenc_test}" repo writeable-copy ls

# A commit the repo's own hook refuses must not read as ok. The copy is still
# registered and in step from the checks above. The notification follows after
# uncommittedWorkGrace (5 minutes), too long to wait for here, so unit tests in
# writeable_copies_uncommitted_test.go cover it.
sleep 2 # the remote has the push a moment before the clone records it
run_test_output_contains "writeable-copy ls says ok for a synced copy" \
    "${bulk_repo} .*ok" \
    "${agenc_test}" repo writeable-copy ls

# An explicit hooks path keeps a global core.hooksPath from bypassing the hook.
bulk_hook_filepath="${bulk_copy_dirpath}/.git/hooks/pre-commit"
mkdir -p "${bulk_copy_dirpath}/.git/hooks"
printf '#!/bin/sh\necho "refused by e2e" >&2\nexit 1\n' > "${bulk_hook_filepath}"
chmod +x "${bulk_hook_filepath}"
git -C "${bulk_copy_dirpath}" config core.hooksPath "${bulk_copy_dirpath}/.git/hooks"
printf "work the hook refuses\n" > "${bulk_copy_dirpath}/stranded.md"
sleep 8 # past the watcher's 3-second debounce, so the loop has tried and failed
run_test_output_contains "writeable-copy ls reports a refused commit" \
    "${bulk_repo} .*uncommitted" \
    "${agenc_test}" repo writeable-copy ls

# An edit is tried at once; an unchanged tree would wait out the retry interval.
rm "${bulk_hook_filepath}"
printf "fixed\n" >> "${bulk_copy_dirpath}/stranded.md"
total=$((total + 1))
printf "  %-50s " "an edit after a refused commit is synced..."
if await_bulk_remote_commit_count 4; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (remote has $(bulk_remote_commit_count) commits, expected 4)"
    failed=$((failed + 1))
fi

# A remote that is briefly out of reach raises nothing. A standing failure is
# reported after fetchFailureGrace (2 hours), and a stalled sync loop after
# syncStallGrace (15 minutes), so unit tests in
# writeable_copies_fetch_failures_test.go and writeable_copies_watchdog_test.go
# cover those.
bulk_fetch_failure_count() {
    grep -c -- "Writeable-copy fetch failed for '${bulk_repo}'" "${bulk_server_log_filepath}" || true
}
sleep 2 # let the push above finish being recorded in the clone
mv "${bulk_remote_dirpath}" "${bulk_remote_dirpath}.away"
printf "written while offline\n" > "${bulk_copy_dirpath}/offline.md"
sleep 8 # past the watcher's 3-second debounce
total=$((total + 1))
printf "  %-50s " "a short offline spell posts no notification..."
bulk_offline_notifications=$("${agenc_test}" notification ls --all --repo "${bulk_repo}" --kind "writeable_copy.fetch_failing" 2>&1) || true
if [ "$(bulk_fetch_failure_count)" -ge 1 ] && ! text_matches "fetch_failing" "${bulk_offline_notifications}"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL ($(bulk_fetch_failure_count) failed fetches logged, expected at least 1; notifications: ${bulk_offline_notifications})"
    failed=$((failed + 1))
fi
mv "${bulk_remote_dirpath}.away" "${bulk_remote_dirpath}"
total=$((total + 1))
printf "  %-50s " "work written offline is pushed once back..."
if await_bulk_remote_commit_count 5; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (remote has $(bulk_remote_commit_count) commits, expected 5)"
    failed=$((failed + 1))
fi

# A commit hook that hangs in one copy must not hold up the others. The hook
# ends by itself after two minutes if anything here goes wrong. What happens at
# the 10-minute git timeout is covered by writeable_copies_hang_test.go.
hung_repo="github.com/e2e-bulk-guard/hung-hook"
hung_copy_dirpath="${bulk_scratch_dirpath}/hung"
hung_pid_filepath="${bulk_scratch_dirpath}/hung-hook-pid"
git clone -q "${bulk_remote_dirpath}" "${hung_copy_dirpath}"
git -C "${hung_copy_dirpath}" config user.email "e2e@example.com"
git -C "${hung_copy_dirpath}" config user.name "e2e"
git -C "${hung_copy_dirpath}" config core.hooksPath "${hung_copy_dirpath}/.git/hooks"
mkdir -p "${hung_copy_dirpath}/.git/hooks"
printf '#!/bin/sh\nsleep 120 &\necho $! > "%s"\nwait\nexit 1\n' "${hung_pid_filepath}" > "${hung_copy_dirpath}/.git/hooks/pre-commit"
chmod +x "${hung_copy_dirpath}/.git/hooks/pre-commit"
printf "the hook hangs on this\n" > "${hung_copy_dirpath}/hung.md"
"${agenc_test}" repo writeable-copy set "${hung_repo}" "${hung_copy_dirpath}" >/dev/null 2>&1 || true
hung_deadline=$((SECONDS + 90))
while [ ! -s "${hung_pid_filepath}" ] && [ "${SECONDS}" -lt "${hung_deadline}" ]; do
    sleep 1
done
hung_pid="$(cat "${hung_pid_filepath}" 2>/dev/null || true)"
printf "written while another copy hangs\n" > "${bulk_copy_dirpath}/beside.md"
total=$((total + 1))
printf "  %-50s " "a hook hanging in one copy leaves others syncing..."
if [ -n "${hung_pid}" ] && await_bulk_remote_commit_count 6 && kill -0 "${hung_pid}" 2>/dev/null; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (hook pid '${hung_pid}'; remote has $(bulk_remote_commit_count) commits, expected 6 while the hook still runs)"
    failed=$((failed + 1))
fi
"${agenc_test}" repo writeable-copy unset "${hung_repo}" >/dev/null 2>&1 || true
if [ -n "${hung_pid}" ]; then
    kill "${hung_pid}" 2>/dev/null || true
fi

"${agenc_test}" repo writeable-copy unset "${bulk_repo}" >/dev/null 2>&1 || true
sleep 1
rm -rf "${bulk_scratch_dirpath}"

echo ""
echo "--- Mission detach across tmux sessions (requires server + tmux) ---"

# Regression (agenc-vurk): detach must find the mission's window wherever it is
# linked, not only in the session the command was typed in. With several tmux
# sessions open at once, a mission's window routinely lives outside the caller's
# session, and detach used to fail with "pane N not found in session X".
detach_db_filepath="${test_env_dirpath}/database.sqlite"
detach_namespace_filepath="${test_env_dirpath}/namespace"
detach_namespace=""
if [ -f "${detach_namespace_filepath}" ]; then
    detach_namespace=$(cat "${detach_namespace_filepath}")
fi

detach_mission_pane=""
detach_mission_short_id=""
if [ -n "${detach_namespace}" ]; then
    detach_mission_output=$("${agenc_test}" mission new --blank --headless 2>&1) || true
    detach_mission_short_id=$(echo "${detach_mission_output}" | grep -oE '[0-9a-f]{8}' | head -1)
    if [ -n "${detach_mission_short_id}" ]; then
        detach_mission_pane=$(sqlite3 "${detach_db_filepath}" \
            "SELECT tmux_pane FROM missions WHERE id LIKE '${detach_mission_short_id}%';" 2>/dev/null || echo "")
    fi
fi

if [ -z "${detach_mission_pane}" ]; then
    total=$((total + 1))
    printf "  %-50s " "detach unlinks a window in another session..."
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "could not create a mission with a tmux pane"
else
    detach_pool_session="agenc-${detach_namespace}-pool"
    detach_host_session="agenc-${detach_namespace}-e2e-host"
    detach_caller_session="agenc-${detach_namespace}-e2e-caller"
    tmux kill-session -t "=${detach_host_session}" >/dev/null 2>&1 || true
    tmux kill-session -t "=${detach_caller_session}" >/dev/null 2>&1 || true
    tmux new-session -d -s "${detach_host_session}" -x 80 -y 24
    tmux new-session -d -s "${detach_caller_session}" -x 80 -y 24

    # is_pane_in_session <session-name> — exit 0 when the mission's pane is
    # visible in that tmux session, 1 when it is not, and 2 when the session
    # could not be listed at all (see command_output_matches).
    is_pane_in_session() {
        command_output_matches "^%${detach_mission_pane}$" \
            tmux list-panes -s -t "=${1}" -F "#{pane_id}"
    }

    # The mission's window lives in a session the caller is not sitting in.
    tmux link-window -d -a -s "%${detach_mission_pane}" -t "=${detach_host_session}:"

    total=$((total + 1))
    printf "  %-50s " "mission window links into the host session"
    if is_pane_in_session "${detach_host_session}"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (pane %${detach_mission_pane} not visible in ${detach_host_session})"
        failed=$((failed + 1))
    fi

    run_test "detach from a session that does not hold the window succeeds" \
        0 \
        env AGENC_CALLING_SESSION_NAME="${detach_caller_session}" \
        "${agenc_test}" mission detach "${detach_mission_short_id}"

    total=$((total + 1))
    printf "  %-50s " "detach unlinked the window from the host session"
    pane_lookup_status=0
    is_pane_in_session "${detach_host_session}" || pane_lookup_status=$?
    if [ "${pane_lookup_status}" -eq 0 ]; then
        echo "FAIL (pane %${detach_mission_pane} still in ${detach_host_session})"
        failed=$((failed + 1))
    elif [ "${pane_lookup_status}" -eq 2 ]; then
        echo "FAIL (could not list ${detach_host_session}: tmux exit ${last_command_exit})"
        failed=$((failed + 1))
    else
        echo "PASS"
        passed=$((passed + 1))
    fi

    total=$((total + 1))
    printf "  %-50s " "detach left the window running in the pool"
    if is_pane_in_session "${detach_pool_session}"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (pane %${detach_mission_pane} gone from ${detach_pool_session})"
        failed=$((failed + 1))
    fi

    # Detaching an already-pool-only mission is a no-op, not an error: nothing
    # is linked, so detach's postcondition already holds.
    run_test "detach of an already-detached mission succeeds" \
        0 \
        env AGENC_CALLING_SESSION_NAME="${detach_caller_session}" \
        "${agenc_test}" mission detach "${detach_mission_short_id}"

    # Asked for from the pool itself, the same no-op looks like a dead key, so
    # it is refused with the reason.
    total=$((total + 1))
    printf "  %-50s " "detach from inside the pool says why..."
    detach_in_pool_exit=0
    detach_in_pool_output=$(env AGENC_CALLING_SESSION_NAME="${detach_pool_session}" \
        "${agenc_test}" mission detach "${detach_mission_short_id}" 2>&1) || detach_in_pool_exit=$?
    if [ "${detach_in_pool_exit}" -eq 1 ] \
        && text_matches "${detach_in_pool_output}" -F "already in the pool session '${detach_pool_session}'"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (exit ${detach_in_pool_exit}, expected 1 with the reason)"
        echo "    Output: ${detach_in_pool_output}" | head -5
        failed=$((failed + 1))
    fi

    # Unchanged behavior: when the caller's own session holds the window, that
    # is the session detach unlinks from.
    tmux link-window -d -a -s "%${detach_mission_pane}" -t "=${detach_caller_session}:"
    run_test "detach from the session holding the window succeeds" \
        0 \
        env AGENC_CALLING_SESSION_NAME="${detach_caller_session}" \
        "${agenc_test}" mission detach "${detach_mission_short_id}"

    total=$((total + 1))
    printf "  %-50s " "detach unlinked the window from the caller session"
    pane_lookup_status=0
    is_pane_in_session "${detach_caller_session}" || pane_lookup_status=$?
    if [ "${pane_lookup_status}" -eq 0 ]; then
        echo "FAIL (pane %${detach_mission_pane} still in ${detach_caller_session})"
        failed=$((failed + 1))
    elif [ "${pane_lookup_status}" -eq 2 ]; then
        echo "FAIL (could not list ${detach_caller_session}: tmux exit ${last_command_exit})"
        failed=$((failed + 1))
    else
        echo "PASS"
        passed=$((passed + 1))
    fi

    # With no tmux session to send, the CLI sends the pane it runs in
    # (calling_pane, from $REX_BLOCK under Rex) and the server resolves that
    # pane's session through the backend. Driven here through the tmux backend
    # by handing the caller session's own pane in as REX_BLOCK.
    detach_caller_pane=$(tmux list-panes -t "=${detach_caller_session}" -F "#{pane_id}" 2>/dev/null)
    detach_caller_pane="${detach_caller_pane#%}"
    tmux link-window -d -a -s "%${detach_mission_pane}" -t "=${detach_caller_session}:"
    run_test "detach resolves the session from calling_pane" \
        0 \
        env -u TMUX -u AGENC_CALLING_SESSION_NAME REX_BLOCK="${detach_caller_pane}" \
        "${agenc_test}" mission detach "${detach_mission_short_id}"

    total=$((total + 1))
    printf "  %-50s " "calling_pane detach unlinked the caller session"
    pane_lookup_status=0
    is_pane_in_session "${detach_caller_session}" || pane_lookup_status=$?
    if [ "${pane_lookup_status}" -eq 0 ]; then
        echo "FAIL (pane %${detach_mission_pane} still in ${detach_caller_session})"
        failed=$((failed + 1))
    elif [ "${pane_lookup_status}" -eq 2 ]; then
        echo "FAIL (could not list ${detach_caller_session}: tmux exit ${last_command_exit})"
        failed=$((failed + 1))
    else
        echo "PASS"
        passed=$((passed + 1))
    fi

    # Attach Mission under Rex runs agenc rex attach-mission with the calling
    # block; the server resolves that pane's session and links the window in.
    # Driven here end to end through the tmux backend, with the caller
    # session's own pane as the block. tmux reports no tab location, so the
    # command prints the location line with both fields empty (#92).
    run_test_output_contains "rex attach-mission prints an empty location under tmux" \
        '^\{"session_id":"","window_id":""\}$' \
        env -u TMUX -u AGENC_CALLING_SESSION_NAME \
        "${agenc_test}" rex attach-mission --block "${detach_caller_pane}" --session e2e -- "${detach_mission_short_id}"

    total=$((total + 1))
    printf "  %-50s " "rex attach-mission linked the caller session"
    pane_lookup_status=0
    is_pane_in_session "${detach_caller_session}" || pane_lookup_status=$?
    if [ "${pane_lookup_status}" -eq 0 ]; then
        echo "PASS"
        passed=$((passed + 1))
    elif [ "${pane_lookup_status}" -eq 2 ]; then
        echo "FAIL (could not list ${detach_caller_session}: tmux exit ${last_command_exit})"
        failed=$((failed + 1))
    else
        echo "FAIL (pane %${detach_mission_pane} not in ${detach_caller_session})"
        failed=$((failed + 1))
    fi

    # Attaching again is a no-op that still prints the location line. This is
    # rex attach-mission's entry in the no-ANSI checks: it needs this tmux
    # fixture, which is gone by the time the ANSI section runs.
    run_test_output_has_no_ansi "rex attach-mission emits no ANSI" \
        '^\{"session_id":"","window_id":""\}$' \
        env -u TMUX -u AGENC_CALLING_SESSION_NAME \
        "${agenc_test}" rex attach-mission --block "${detach_caller_pane}" --session e2e -- "${detach_mission_short_id}"

    run_test "detach with an unresolvable calling_pane fails" \
        1 \
        env -u TMUX -u AGENC_CALLING_SESSION_NAME REX_BLOCK="999999" \
        "${agenc_test}" mission detach "${detach_mission_short_id}"

    # A mission that cannot be moved to the caller's session still starts, in
    # the pool. mission new must say so rather than report it as shown.
    run_test_output_contains "mission new from an unresolvable pane says so" \
        '^Not shown in any session. To open it: agenc mission attach [0-9a-f]{8}$' \
        env -u TMUX -u AGENC_CALLING_SESSION_NAME REX_BLOCK="999999" \
        "${agenc_test}" mission new --blank

    tmux kill-session -t "=${detach_host_session}" >/dev/null 2>&1 || true
    tmux kill-session -t "=${detach_caller_session}" >/dev/null 2>&1 || true
fi

echo ""
echo "--- Side Draft keeps its draft file (requires server + tmux) ---"

# `agenc mission draft` (the Side Draft palette entry) opens $EDITOR on a temp
# file and pastes the result into the mission's pane. It used to delete that
# file on exit, so a paste that landed garbled destroyed the only copy of what
# the user had typed. The file must outlive the command; the OS reaps it.

draft_db_filepath="${test_env_dirpath}/database.sqlite"
draft_mission_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
draft_mission_pane=""
if [ -n "${draft_mission_short_id}" ]; then
    draft_mission_pane=$(sqlite3 "${draft_db_filepath}" \
        "SELECT tmux_pane FROM missions WHERE id LIKE '${draft_mission_short_id}%';" 2>/dev/null || echo "")
fi

if [ -z "${draft_mission_pane}" ]; then
    total=$((total + 1))
    printf "  %-50s " "mission draft leaves the draft file on disk..."
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "could not create a mission with a tmux pane"
else
    # A private TMPDIR is what makes the draft file findable, since the command
    # names the file itself. $EDITOR becomes a `cp` of a prefilled file:
    # mission draft appends the draft path to $EDITOR's words, so the editor
    # step runs `cp <prefilled> <draft>` and needs no terminal.
    draft_tmp_dirpath="$(mktemp -d)"
    draft_prefilled_filepath="${draft_tmp_dirpath}/prefilled.md"
    # Deliberately over 1 KiB and multi-line. The pty hands its reader at most ~1KB per read,
    # so only a draft this size exercises the chunked path where a draft used to lose its
    # leading bytes; a short one-line draft arrives in a single read and always worked.
    # The fixture ends without a trailing newline. Its internal newlines are inert against a
    # receiver in bracketed-paste mode, but tmux rewrites newlines to carriage returns for one
    # that is not, where each would read as Enter -- so the last byte is left bare either way.
    draft_head_text="side-draft-e2e-head-marker"
    draft_tail_text="side-draft-e2e-tail-marker"
    {
        printf '%s\n' "${draft_head_text}"
        for draft_filler_line in $(seq 1 24); do
            printf 'filler line %02d: padding this draft past the one-kilobyte read boundary\n' \
                "${draft_filler_line}"
        done
        printf '%s' "${draft_tail_text}"
    } > "${draft_prefilled_filepath}"

    total=$((total + 1))
    printf "  %-50s " "the e2e draft exceeds the 1KiB read boundary..."
    draft_prefilled_size=$(wc -c < "${draft_prefilled_filepath}" | tr -d ' ')
    if [ "${draft_prefilled_size}" -gt 1024 ]; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (fixture is ${draft_prefilled_size} bytes, so it never spans two reads)"
        failed=$((failed + 1))
    fi

    run_test "mission draft succeeds with a non-interactive editor" \
        0 \
        env TMPDIR="${draft_tmp_dirpath}" EDITOR="cp ${draft_prefilled_filepath}" \
        "${agenc_test}" mission draft "${draft_mission_short_id}"

    # Drafting twice from one mission must leave two files. The draft name carries the mission
    # short ID so a recovered draft is attributable, and the second draft must not overwrite
    # the first on its way to being attributable.
    run_test "mission draft succeeds again for the same mission" \
        0 \
        env TMPDIR="${draft_tmp_dirpath}" EDITOR="cp ${draft_prefilled_filepath}" \
        "${agenc_test}" mission draft "${draft_mission_short_id}"

    total=$((total + 1))
    printf "  %-50s " "both drafts survive, named for their mission"
    draft_surviving_count=0
    draft_with_text_count=0
    while IFS= read -r draft_leftover_filepath; do
        draft_surviving_count=$((draft_surviving_count + 1))
        if grep -qF "${draft_head_text}" "${draft_leftover_filepath}" \
            && grep -qF "${draft_tail_text}" "${draft_leftover_filepath}"; then
            draft_with_text_count=$((draft_with_text_count + 1))
        fi
    done < <(find "${draft_tmp_dirpath}" -name "agenc-draft-${draft_mission_short_id}-*.md")

    if [ "${draft_surviving_count}" != "2" ]; then
        echo "FAIL (expected 2 drafts named for mission ${draft_mission_short_id}, found ${draft_surviving_count})"
        failed=$((failed + 1))
    elif [ "${draft_with_text_count}" != "2" ]; then
        echo "FAIL (only ${draft_with_text_count} of 2 surviving drafts hold the whole drafted text)"
        failed=$((failed + 1))
    else
        echo "PASS"
        passed=$((passed + 1))
    fi

    rm -f "${draft_tmp_dirpath}"/*
    rmdir "${draft_tmp_dirpath}"
fi

echo ""
echo "--- Per-mission Claude args (one ordered list, KEV-97) ---"

# A mission's Claude flags -- model and effort included -- are whatever follows
# a "--" separator on `mission new`, stored in order in
# missions.claude_passthrough_args so they survive wrapper restarts,
# stash-restore and reload. AgenC has no --model or --effort flag of its own.
#
# Every mission below is identified by the short ID its own create output
# printed. Selecting "the newest row" instead would be unreliable: created_at
# has second granularity, so missions created in the same second tie.

claude_args_db_filepath="${test_env_dirpath}/database.sqlite"

model_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus -- --model haiku)

total=$((total + 1))
printf "  %-50s " "mission new -- --model created a mission..."
if [ -n "${model_short_id}" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (no mission short ID in create output)"
    failed=$((failed + 1))
fi

run_test_output_contains \
    "the model persists in the single ordered list" \
    '^\["--model","haiku"\]$' \
    sqlite3 "${claude_args_db_filepath}" "SELECT claude_passthrough_args FROM missions WHERE short_id='${model_short_id}';"

# The second channel is gone from the schema, not merely unused.
run_test_output_contains \
    "the missions table has no claude_args column" \
    "^0$" \
    sqlite3 "${claude_args_db_filepath}" "SELECT COUNT(*) FROM pragma_table_info('missions') WHERE name='claude_args';"

run_test_output_contains \
    "mission inspect surfaces the per-mission Claude args" \
    "Claude args: --model haiku" \
    "${agenc_test}" mission inspect "${model_short_id}"

multi_flag_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus -- --model haiku --effort low)
run_test_output_contains \
    "multiple Claude flags render in the order given" \
    "Claude args: --model haiku --effort low" \
    "${agenc_test}" mission inspect "${multi_flag_short_id}"

# A mission with no args stores NULL and runs on the claudeArgs config chain.
no_args_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
run_test_output_contains \
    "mission without Claude args stores none" \
    "^$" \
    sqlite3 "${claude_args_db_filepath}" "SELECT COALESCE(claude_passthrough_args, '') FROM missions WHERE short_id='${no_args_short_id}';"

# --model and --effort are Claude flags now, so writing them where an AgenC flag
# goes is a parse error like any other Claude flag. The same flags reach the
# mission fine after "--", which the tests above exercise.
run_test "mission new rejects --model written as an AgenC flag" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --model=haiku

run_test "mission new rejects --effort written as an AgenC flag" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --effort=low

run_test "mission new rejects a Claude flag written as an AgenC flag" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --bare

run_test "mission new rejects an unknown flag" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --bogus=value

# A clone means "another one of these", so the source mission's Claude args
# carry over when nothing follows "--" -- and the CLI says so, since silently
# inheriting a more expensive model would be a surprise.
run_test_output_contains \
    "mission new --clone reports inherited Claude args" \
    "Inherited Claude args: --model haiku" \
    "${agenc_test}" mission new --clone "${model_short_id}" --headless --no-focus

cloned_short_id=$(create_mission_and_echo_short_id --clone "${model_short_id}" --headless --no-focus)
run_test_output_contains \
    "cloned mission carries the inherited Claude args" \
    "Claude args: --model haiku" \
    "${agenc_test}" mission inspect "${cloned_short_id}"

# Args after "--" on a clone replace the source's list wholesale -- no merge --
# and the CLI names what was dropped, so the loss is visible when it happens.
clone_replace_output=$("${agenc_test}" mission new --clone "${multi_flag_short_id}" --headless --no-focus -- --effort high 2>&1)
total=$((total + 1))
printf "  %-50s " "mission new --clone reports replaced Claude args..."
if text_matches "${clone_replace_output}" -- "Replaced the source mission's Claude args: --model haiku --effort low"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (output: ${clone_replace_output})"
    failed=$((failed + 1))
fi

clone_override_short_id=$(short_id_from_create_output "${clone_replace_output}")
run_test_output_contains \
    "Claude args on a clone replace the source's, not merge" \
    '^\["--effort","high"\]$' \
    sqlite3 "${claude_args_db_filepath}" "SELECT claude_passthrough_args FROM missions WHERE short_id='${clone_override_short_id}';"

# The retired defaultModel key is no longer settable; a default model is an
# ordinary claudeArgs entry.
run_test "config set defaultModel is refused" \
    1 \
    "${agenc_test}" config set defaultModel opus

# Polls for a mission's own Claude child, matched on its --settings path, which
# embeds the mission UUID, and echoes its argv (empty if none appeared).
find_mission_claude_argv() {
    local mission_uuid="${1}"
    local argv=""
    for _ in $(seq 1 20); do
        argv=$(ps -eo args 2>/dev/null | grep -- "${mission_uuid}" | grep "bin/claude" | grep -v grep || true)
        if [ -n "${argv}" ]; then
            break
        fi
        sleep 1
    done
    echo "${argv}"
}

# Asserts that a mission's spawned Claude argv contains an expected fragment.
assert_mission_claude_argv_contains() {
    local test_name="${1}"
    local mission_uuid="${2}"
    local expected_fragment="${3}"
    total=$((total + 1))
    printf "  %-50s " "${test_name}..."
    local argv
    argv=$(find_mission_claude_argv "${mission_uuid}")
    if [ -z "${argv}" ]; then
        # Not a pass and not a failure: this environment never brought a Claude
        # process up (no credentials, no binary). Say so rather than counting it.
        record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the mission"
    elif text_matches "${argv}" -- "${expected_fragment}"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (Claude argv lacked '${expected_fragment}': ${argv})"
        failed=$((failed + 1))
    fi
}

# The assertion the rest of this section cannot make: that the flag reaches the
# real Claude command line.
model_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${model_short_id}';")
assert_mission_claude_argv_contains \
    "spawned Claude process carries --model" \
    "${model_mission_uuid}" \
    "--model haiku"

# A default model is set as config claudeArgs and reaches a mission that names
# none. Config is read at wrapper start, so the mission is created after the
# config change; the config is cleared again so later sections see none. The
# "--" is needed because the value starts with a dash, which Cobra would
# otherwise read as a flag of `config set`.
run_test "config set claudeArgs takes a default model" \
    0 \
    "${agenc_test}" config set claudeArgs -- "--model,sonnet"
default_model_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
default_model_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${default_model_short_id}';")
assert_mission_claude_argv_contains \
    "config claudeArgs default model reaches the mission" \
    "${default_model_mission_uuid}" \
    "--model sonnet"
run_test "config set claudeArgs clears the default model" \
    0 \
    "${agenc_test}" config set claudeArgs ""

echo ""
echo "--- Per-mission Claude passthrough args (KEV-88) ---"

# Everything after a "--" separator on `mission new` reaches that mission's
# Claude process verbatim, so any Claude Code flag is usable per-mission
# without AgenC gaining a flag of its own for it.
#
# The value used throughout is deliberately hostile: a marker token, then a
# space, a newline, and both quote styles. That combination is what an
# --append-system-prompt value actually looks like, and it is what would break
# if these args ever travelled through a shell instead of through the mission
# record. "--add-dir" is passed alongside it as a flag AgenC knows nothing
# about at all, and twice over, since a repeated flag must survive verbatim.
passthrough_marker="KEV88MARKER"
passthrough_tail="TAILAFTERNEWLINE"
passthrough_prompt="${passthrough_marker} don't open \"work\" topics."$'\n'"${passthrough_tail}"

passthrough_short_id=$(create_mission_and_echo_short_id \
    --blank --headless --no-focus \
    -- --append-system-prompt "${passthrough_prompt}" --add-dir /tmp --add-dir /var/tmp)

total=$((total + 1))
printf "  %-50s " "mission new with passthrough args created a mission..."
if [[ -n "${passthrough_short_id}" ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (no mission short ID in create output)"
    failed=$((failed + 1))
fi

# Stored as a JSON array, not an object: order is meaningful and --add-dir
# repeats.
run_test_output_contains \
    "passthrough args persist as a JSON array" \
    '\["--append-system-prompt"' \
    sqlite3 "${claude_args_db_filepath}" "SELECT claude_passthrough_args FROM missions WHERE short_id='${passthrough_short_id}';"

run_test_output_contains \
    "the repeated passthrough flag is stored twice" \
    '"--add-dir","/tmp","--add-dir","/var/tmp"' \
    sqlite3 "${claude_args_db_filepath}" "SELECT claude_passthrough_args FROM missions WHERE short_id='${passthrough_short_id}';"

run_test_output_contains \
    "mission inspect surfaces the passthrough args" \
    "Claude args: --append-system-prompt" \
    "${agenc_test}" mission inspect "${passthrough_short_id}"

# The inspect rendering has to stay on one line whatever the value contains:
# the surrounding output is an aligned block that callers read line by line.
total=$((total + 1))
printf "  %-50s " "inspect renders a multi-line value on one line..."
passthrough_inspect_line_count=$("${agenc_test}" mission inspect "${passthrough_short_id}" 2>&1 \
    | grep -c "^Claude args: " || true)
if [[ "${passthrough_inspect_line_count}" -eq 1 ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (expected exactly 1 'Claude args:' line, got ${passthrough_inspect_line_count})"
    failed=$((failed + 1))
fi

# A flag set on one mission must not appear on another.
no_passthrough_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
run_test_output_contains \
    "a mission created without passthrough args has none" \
    "^$" \
    sqlite3 "${claude_args_db_filepath}" "SELECT COALESCE(claude_passthrough_args, '') FROM missions WHERE short_id='${no_passthrough_short_id}';"

# Cloning carries the passthrough list over, and says so.
run_test_output_contains \
    "mission new --clone reports inherited passthrough args" \
    "Inherited Claude args: --append-system-prompt" \
    "${agenc_test}" mission new --clone "${passthrough_short_id}" --headless --no-focus

# A flag that switches off part of AgenC is passed through anyway -- the caller
# can run `claude` with it directly, so refusing withholds nothing -- but the
# consequence is said out loud rather than left silent.
total=$((total + 1))
printf "  %-50s " "passthrough --settings warns without refusing..."
settings_warning_output=$("${agenc_test}" mission new --blank --headless --no-focus \
    -- --settings '{"env":{"KEV88":"1"}}' 2>&1) || true
if text_matches "${settings_warning_output}" "Warning: --settings" \
    && text_matches "${settings_warning_output}" "^Created mission:"; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (expected both a --settings warning and a created mission: ${settings_warning_output})"
    failed=$((failed + 1))
fi

# The assertions the rest of this section cannot make: that the hostile value
# reaches the real Claude command line intact, and that it is still there after
# the mission is reloaded. Reload is the respawn path for everything -- the
# wrapper has no in-process restart, so a config reload, a stash-restore and a
# server restart all rebuild the resume command from scratch and re-read the
# mission record (see reloadMissionInPlace). Verifying reload therefore verifies
# the class.
#
# Matched on the mission UUID, which appears in the --settings path AgenC
# passes. The PID is resolved first and the args read by PID, because the value
# contains a newline: filtering `ps` output by line would drop everything past
# it.
#
# What this can and cannot show, stated plainly because it is easy to overclaim:
# `ps -o args=` renders argv space-joined, so it cannot reveal where one element
# ends and the next begins. What it establishes is that the flag and every part
# of its value -- including the part after the embedded newline -- reached the
# command line rather than being truncated or mangled on the way. The stronger
# claim, that the value arrives as exactly ONE argv element, is pinned by
# TestBuildClaudeCmdCarriesHostilePassthroughValueIntact in
# internal/mission/mission_test.go, which compares cmd.Args element by element.
# That is a build-side proof; the gap to the running process is closed by Go's
# own contract that exec.Command hands Args to execve with no shell and no
# re-splitting, and was additionally measured out of band during review by
# reading the live process's KERN_PROCARGS2 (argc 11, the hostile value in a
# single element).
passthrough_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${passthrough_short_id}';")

find_mission_claude_pid() {
    local mission_uuid="${1}"
    local attempt
    local pid
    for attempt in $(seq 1 20); do
        pid=$(ps -eo pid=,args= 2>/dev/null \
            | grep -- "${mission_uuid}" \
            | grep "bin/claude" \
            | grep -v grep \
            | awk '{print $1}' \
            | head -1 || true)
        if [[ -n "${pid}" ]]; then
            echo "${pid}"
            return 0
        fi
        sleep 1
    done
    return 0
}

# Echoes PASS/FAIL/SKIP for one argv assertion against a mission's live Claude.
assert_claude_argv_carries_passthrough() {
    local label="${1}"
    local mission_uuid="${2}"
    local claude_pid
    local claude_argv

    total=$((total + 1))
    printf "  %-50s " "${label}"

    claude_pid=$(find_mission_claude_pid "${mission_uuid}")
    if [[ -z "${claude_pid}" ]]; then
        # Not a pass and not a failure: this environment never brought a Claude
        # process up (no credentials, no binary). Say so rather than counting it.
        record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the mission"
        return 0
    fi

    claude_argv=$(ps -ww -o args= -p "${claude_pid}" 2>/dev/null || true)
    if ! text_matches "${claude_argv}" -- "--append-system-prompt"; then
        echo "FAIL (Claude argv lacked --append-system-prompt: ${claude_argv})"
        failed=$((failed + 1))
        return 0
    fi
    if ! text_matches "${claude_argv}" -- "${passthrough_marker}"; then
        echo "FAIL (Claude argv lacked the value marker: ${claude_argv})"
        failed=$((failed + 1))
        return 0
    fi
    # The fragment that sits after the newline: absent if the value were
    # truncated at the newline on its way to the command line.
    if ! text_matches "${claude_argv}" -- "${passthrough_tail}"; then
        echo "FAIL (Claude argv lost the value past its newline: ${claude_argv})"
        failed=$((failed + 1))
        return 0
    fi
    if ! text_matches "${claude_argv}" -- "--add-dir"; then
        echo "FAIL (Claude argv lacked the flag AgenC has no flag of its own for: ${claude_argv})"
        failed=$((failed + 1))
        return 0
    fi
    echo "PASS"
    passed=$((passed + 1))
}

assert_claude_argv_carries_passthrough \
    "spawned Claude carries the hostile passthrough..." \
    "${passthrough_mission_uuid}"

"${agenc_test}" mission reload "${passthrough_short_id}" >/dev/null 2>&1 || true
sleep 2
assert_claude_argv_carries_passthrough \
    "...and still carries it after mission reload" \
    "${passthrough_mission_uuid}"

# The containment half of the same assertion: a sibling mission's Claude must
# not have picked the value up. Checked in argv rather than only in the
# database, because leaking through the config chain or through a shared
# wrapper would not show up in the other mission's row.
no_passthrough_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${no_passthrough_short_id}';")
total=$((total + 1))
printf "  %-50s " "a sibling mission's Claude never sees it..."
sibling_claude_pid=$(find_mission_claude_pid "${no_passthrough_mission_uuid}")
if [[ -z "${sibling_claude_pid}" ]]; then
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the sibling mission"
else
    sibling_claude_argv=$(ps -ww -o args= -p "${sibling_claude_pid}" 2>/dev/null || true)
    if text_matches "${sibling_claude_argv}" -- "${passthrough_marker}"; then
        echo "FAIL (sibling Claude argv carried another mission's value: ${sibling_claude_argv})"
        failed=$((failed + 1))
    else
        echo "PASS"
        passed=$((passed + 1))
    fi
fi

# A passthrough flag that takes a variable number of values (--add-dir
# <directories...>) or an optional one (--debug [filter]) used to sit
# immediately before the mission's positional prompt and swallow it. Nothing
# errored: the prompt became an extra allowed directory and Claude started with
# no prompt. Measured on claude 2.1.274 -- `claude -p --add-dir /tmp 'Reply with
# exactly: PROMPTOK'` fails with "Input must be provided either through stdin or
# as a prompt argument", and the same command with "--" before the prompt
# answers it.
#
# Every cron mission passes --prompt, so this was on the path of all scheduled
# work. The fix puts a "--" immediately before the prompt. That separator token
# IS visible in space-joined `ps` output, which is why this assertion can be
# made here at all.
prompt_marker="KEV88PROMPT"
eaten_prompt_short_id=$(create_mission_and_echo_short_id \
    --blank --headless --no-focus --prompt "${prompt_marker} please reply ok" \
    -- --add-dir /tmp)
eaten_prompt_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${eaten_prompt_short_id}';")

total=$((total + 1))
printf "  %-50s " "a trailing variadic flag cannot eat the prompt..."
eaten_prompt_claude_pid=$(find_mission_claude_pid "${eaten_prompt_mission_uuid}")
if [[ -z "${eaten_prompt_claude_pid}" ]]; then
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the mission"
else
    eaten_prompt_argv=$(ps -ww -o args= -p "${eaten_prompt_claude_pid}" 2>/dev/null || true)
    if text_matches "${eaten_prompt_argv}" -- "-- ${prompt_marker}"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (no '--' separator before the prompt: ${eaten_prompt_argv})"
        failed=$((failed + 1))
    fi
fi

echo ""
echo "--- Per-mission environment (KEV-96) ---"

# `--env NAME=VALUE` attaches environment variables to one mission, and they
# reach that mission's Claude process environment. This exists because the only
# Claude-Code-native way to set a session-scoped variable is
# `--settings '{"env":{...}}'`, and a passthrough --settings REPLACES AgenC's
# operational overlay rather than merging with it -- so marking a session that
# way silently takes out the hooks AgenC tracks mission state with. The
# acceptance criterion that matters most here is therefore the negative one:
# using this channel must leave AgenC's own configuration untouched.
#
# Two values are used throughout. The marker is space-free, because the only
# way to read a live process's environment is `ps -E`, which space-joins it the
# same way it space-joins argv -- a value containing a space could not be
# distinguished from two variables. The second value is deliberately hostile
# (spaces, a newline, both quote styles) and is asserted on the stored and
# displayed paths, where exactness can actually be checked.
env_marker="KEV96MARKER"
env_hostile_note="Tonight is for reflection.\"Don't\" open 'work' topics."$'\n'"KEV96TAILAFTERNEWLINE"

env_short_id=$(create_mission_and_echo_short_id \
    --blank --headless --no-focus \
    --env "REFLECTION_SESSION=${env_marker}" \
    --env "REFLECTION_NOTE=${env_hostile_note}")

total=$((total + 1))
printf "  %-50s " "mission new --env created a mission..."
if [[ -n "${env_short_id}" ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (no mission short ID in create output)"
    failed=$((failed + 1))
fi

# Stored as a JSON object, not an array: a process environment holds one value
# per name, which is the opposite of claude_passthrough_args where order
# matters and a flag may repeat.
run_test_output_contains \
    "the mission environment persists as a JSON object" \
    '"REFLECTION_SESSION":"'"${env_marker}"'"' \
    sqlite3 "${claude_args_db_filepath}" "SELECT claude_env FROM missions WHERE short_id='${env_short_id}';"

run_test_output_contains \
    "mission inspect surfaces the mission environment" \
    "Environment: " \
    "${agenc_test}" mission inspect "${env_short_id}"

# The inspect rendering has to stay on one line whatever the value contains:
# the surrounding output is an aligned block that callers read line by line.
total=$((total + 1))
printf "  %-50s " "inspect renders a multi-line value on one line..."
env_inspect_line_count=$("${agenc_test}" mission inspect "${env_short_id}" 2>&1 \
    | grep -c "^Environment: " || true)
if [[ "${env_inspect_line_count}" -eq 1 ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (expected exactly 1 'Environment:' line, got ${env_inspect_line_count})"
    failed=$((failed + 1))
fi

# A mission given none stores NULL, so "this mission sets no environment
# variables" has exactly one representation.
no_env_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
run_test_output_contains \
    "a mission created without --env has no environment" \
    "^$" \
    sqlite3 "${claude_args_db_filepath}" "SELECT COALESCE(claude_env, '') FROM missions WHERE short_id='${no_env_short_id}';"

# A name a shell cannot expand is refused at creation. Not pedantry: the only
# consumer is a hook reading "$NAME", so accepting one would accept something
# that is delivered to the process and then unreadable.
run_test "mission new rejects an environment name a shell cannot expand" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "BAD-NAME=1"

run_test "mission new rejects an environment name starting with a digit" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "1BAD=1"

run_test "mission new rejects an assignment with no '='" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "NOTANASSIGNMENT"

# A clone deliberately does NOT inherit the environment, which is the one
# asymmetry with the two Claude-arg channels. An environment variable marks
# what a mission is FOR, and the first thing it marks is a session a hook will
# treat differently -- exempting it from a gate, say. A marker that rode
# silently into every clone would spread that exemption to missions nobody
# declared, which is the same fail-open leak that got ambient AGENC_*
# forwarding rejected when this channel was designed.
env_clone_short_id=$(create_mission_and_echo_short_id --clone "${env_short_id}" --headless --no-focus)
run_test_output_contains \
    "a clone does not inherit the mission environment" \
    "^$" \
    sqlite3 "${claude_args_db_filepath}" "SELECT COALESCE(claude_env, '') FROM missions WHERE short_id='${env_clone_short_id}';"

run_test_output_lacks "a clone shows no Environment line at all" \
    "^Environment: " \
    "${agenc_test}" mission inspect "${env_clone_short_id}"

# ...but a clone given one explicitly does get it: not inheriting is about what
# travels silently, not about the flag working differently on a clone.
env_clone_explicit_short_id=$(create_mission_and_echo_short_id \
    --clone "${env_short_id}" --headless --no-focus --env "CLONE_OWN=KEV96CLONEOWN")
run_test_output_contains \
    "an explicit --env on a clone does apply" \
    '"CLONE_OWN":"KEV96CLONEOWN"' \
    sqlite3 "${claude_args_db_filepath}" "SELECT claude_env FROM missions WHERE short_id='${env_clone_explicit_short_id}';"

# THE ACCEPTANCE CRITERION THE ISSUE EXISTS FOR: AgenC's own operational
# settings for a mission must be unaffected by using this channel. That
# configuration is the op-settings file AgenC delivers via `--settings` -- the
# state-tracking hooks, the prime hook, the repo-library guard, the agent-dir
# allowlist and the server-socket allowlist. The direct proof is that the file
# an --env mission gets is identical to the one a plain mission gets, once the
# mission UUID (which is legitimately embedded in it) is normalised away.
env_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${env_short_id}';")
no_env_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${no_env_short_id}';")
env_op_settings_filepath="${test_env_dirpath}/missions/${env_mission_uuid}/agenc-settings.json"
no_env_op_settings_filepath="${test_env_dirpath}/missions/${no_env_mission_uuid}/agenc-settings.json"

total=$((total + 1))
printf "  %-50s " "AgenC's operational overlay is unchanged by --env..."
if [[ ! -f "${env_op_settings_filepath}" || ! -f "${no_env_op_settings_filepath}" ]]; then
    # The wrapper writes this file on every spawn, so an absent one means no
    # spawn happened in this environment (no credentials, no binary). Say so
    # rather than counting it.
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no operational settings file written for one of the missions"
else
    env_op_settings_normalized=$(sed "s|${env_mission_uuid}|MISSION_UUID|g" "${env_op_settings_filepath}")
    no_env_op_settings_normalized=$(sed "s|${no_env_mission_uuid}|MISSION_UUID|g" "${no_env_op_settings_filepath}")
    if [[ "${env_op_settings_normalized}" == "${no_env_op_settings_normalized}" ]]; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (the operational settings differ between an --env mission and a plain one)"
        diff <(echo "${no_env_op_settings_normalized}") <(echo "${env_op_settings_normalized}") || true
        failed=$((failed + 1))
    fi
fi

# The containment half: the marker must not have leaked into the overlay at
# all. A future change that implemented this by writing the variables into the
# op-settings "env" block would pass the comparison above only by also changing
# the plain mission, and would fail this.
total=$((total + 1))
printf "  %-50s " "the marker never reaches the overlay file..."
if [[ ! -f "${env_op_settings_filepath}" ]]; then
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no operational settings file written for the mission"
elif grep -q "${env_marker}" "${env_op_settings_filepath}"; then
    echo "FAIL (the mission environment leaked into AgenC's operational settings)"
    failed=$((failed + 1))
else
    echo "PASS"
    passed=$((passed + 1))
fi

# The assertion the stored and displayed paths cannot make: that the variable
# reaches the real Claude process's environment, and is still there after a
# reload. Reload is the respawn path for everything -- a config reload, a
# stash-restore and a server restart all rebuild the resume command from
# scratch and re-read the mission record -- so verifying reload verifies the
# class.
#
# `ps -E` prints a process's environment on macOS, space-joined after its argv.
# That is why the marker value is space-free: a value with a space in it could
# not be told apart from two variables in this output. What this establishes is
# that the assignment is present in the live process's environment; that it is
# exactly one entry is pinned by TestBuildClaudeCmdInjectsMissionEnv in
# internal/mission/mission_test.go, which compares cmd.Env entry by entry.
assert_claude_env_carries_marker() {
    local label="${1}"
    local mission_uuid="${2}"
    local claude_pid
    local claude_env

    total=$((total + 1))
    printf "  %-50s " "${label}"

    claude_pid=$(find_mission_claude_pid "${mission_uuid}")
    if [[ -z "${claude_pid}" ]]; then
        record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the mission"
        return 0
    fi

    claude_env=$(ps -Eww -o command= -p "${claude_pid}" 2>/dev/null || true)
    if [[ -z "${claude_env}" ]]; then
        record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "could not read the Claude process environment"
        return 0
    fi
    if text_matches "${claude_env}" -- "REFLECTION_SESSION=${env_marker}"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (Claude process environment lacked REFLECTION_SESSION=${env_marker})"
        failed=$((failed + 1))
    fi
}

assert_claude_env_carries_marker \
    "spawned Claude carries the mission environment..." \
    "${env_mission_uuid}"

"${agenc_test}" mission reload "${env_short_id}" >/dev/null 2>&1 || true
sleep 2
assert_claude_env_carries_marker \
    "...and still carries it after mission reload" \
    "${env_mission_uuid}"

# The per-mission half of the same assertion: a sibling mission's Claude must
# not have picked the marker up. Checked in the live environment rather than
# only in the database, because leaking through the wrapper or through an
# inherited process environment would not show up in the other mission's row.
total=$((total + 1))
printf "  %-50s " "a sibling mission's Claude never sees it..."
env_sibling_claude_pid=$(find_mission_claude_pid "${no_env_mission_uuid}")
if [[ -z "${env_sibling_claude_pid}" ]]; then
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the sibling mission"
else
    env_sibling_claude_env=$(ps -Eww -o command= -p "${env_sibling_claude_pid}" 2>/dev/null || true)
    if [[ -z "${env_sibling_claude_env}" ]]; then
        record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "could not read the sibling Claude process environment"
    elif text_matches "${env_sibling_claude_env}" -- "${env_marker}"; then
        echo "FAIL (sibling Claude carried another mission's marker: ${env_sibling_claude_env})"
        failed=$((failed + 1))
    else
        echo "PASS"
        passed=$((passed + 1))
    fi
fi

# A name AgenC owns is refused outright, which is the courtesy half of the
# protection -- the caller is told at creation rather than discovering their
# value was overridden at spawn. The guarantee is the spawn-path ordering, which
# TestBuildClaudeCmdMissionEnvCannotOverrideAgencOwnVars pins over the whole
# registry, and which holds even for a value that reached the mission record by
# some route other than this flag.
#
# AGENC_MISSION_SOURCE is called out on its own because it is the one with
# teeth: Kevin's night-time gate hook exempts a mission whose
# AGENC_MISSION_SOURCE is "cron", so letting a mission set it would be a
# self-granted exemption from his own shutdown window.
run_test "mission new refuses to set AgenC's mission UUID" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "AGENC_MISSION_UUID=hijacked"

run_test "mission new refuses to set AgenC's mission source" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "AGENC_MISSION_SOURCE=cron"

run_test "mission new refuses to set AgenC's own dirpath" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "AGENC_DIRPATH=/tmp/elsewhere"

# Not AGENC_-prefixed, but AgenC is what sets it, and under State Y (no token
# file, which is the default) AgenC sets it to nothing at all so Claude uses its
# native auth. A mission supplying one would be handing Claude credentials of
# its choosing.
run_test "mission new refuses to set the Claude OAuth token" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-supplied"

# The sharpest one. CLAUDE_CONFIG_DIR selects the directory Claude reads
# settings.json from, which is where every user-level hook on the machine is
# registered -- including the night-time gate this whole channel exists to let a
# session be recognised by. Measured: pointing it at a directory with a
# settings.json of one's own runs THAT hook and reports "Not logged in", so
# whoever sets it chooses which hooks exist. A mission able to set it would not
# masquerade past the machine's guards, it would remove them from itself, while
# AgenC's own overlay survived (--settings is an absolute path) and the mission
# went on looking healthy.
run_test "mission new refuses to redirect Claude's config directory" \
    1 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "CLAUDE_CONFIG_DIR=/tmp/no-hooks-here"

# The one case where this change could break something and still look fine.
# This test environment DOES set CLAUDE_CONFIG_DIR, for isolation from the real
# ~/.claude, and AgenC forwards it through the tmux env prefix. So the two
# halves of the protection have to do opposite things to the same name here:
# the drop has to kill a caller's value (asserted by the refusal above), and the
# re-application has to preserve the environment's (asserted here).
#
# A green suite does not distinguish "both halves work" from "the drop silently
# did nothing in this environment", because a mission that fell back to the real
# ~/.claude would still function -- that is production behaviour. Only reading
# the live process settles it. The unit test pins the same property
# deterministically for every name in the registry, but it exercises only
# BuildClaudeCmd; this covers the whole forwarding chain from tmuxEnvPrefix down.
total=$((total + 1))
printf "  %-50s " "the environment's own CLAUDE_CONFIG_DIR survives..."
configdir_claude_pid=$(find_mission_claude_pid "${env_mission_uuid}")
if [[ -z "${configdir_claude_pid}" ]]; then
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the mission"
else
    configdir_claude_env=$(ps -Eww -o command= -p "${configdir_claude_pid}" 2>/dev/null || true)
    if [[ -z "${configdir_claude_env}" ]]; then
        record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "could not read the Claude process environment"
    else
        configdir_resolved=$(echo "${configdir_claude_env}" \
            | tr ' ' '\n' \
            | grep "^CLAUDE_CONFIG_DIR=" \
            | tail -1 \
            | cut -d= -f2 || true)
        # Matched on the suffix rather than the full path: the wrapper script
        # resolves AGENC_DIRPATH with its own `cd && pwd`, so a symlink
        # anywhere above the repo could render the same directory by a
        # different string. The suffix is enough for the property being
        # asserted -- that the value is the test environment's own, rather than
        # a caller's or absent.
        if [[ "${configdir_resolved}" == */_test-env/claude-config ]]; then
            echo "PASS"
            passed=$((passed + 1))
        else
            echo "FAIL (CLAUDE_CONFIG_DIR resolved to '${configdir_resolved:-<absent>}', want the test environment's own)"
            failed=$((failed + 1))
        fi
    fi
fi

# The refusal says which names are AgenC's, so a caller can fix it without
# reading the source.
run_test_output_contains \
    "the refusal names the variables AgenC owns" \
    "AGENC_MISSION_SOURCE" \
    bash -c "'${agenc_test}' mission new --blank --headless --no-focus --env 'AGENC_DIRPATH=/tmp/x' 2>&1 || true"

# An ordinary caller-chosen name is unaffected by all of the above -- the point
# is to protect AgenC's namespace, not to narrow the channel.
run_test "mission new still accepts an ordinary name" \
    0 \
    "${agenc_test}" mission new --blank --headless --no-focus --env "REFLECTION_SESSION=1"

# The guarantee has to hold for a value that never passed validation, which is
# the whole reason it is a drop at spawn rather than only a refusal at creation.
# Writing the row by hand is the only way to reach that state, and it is also
# the state an older client would produce.
#
# `mission inspect` must then say the stored value is inert rather than print it
# as if it applied: the question it answers is what the mission's environment
# IS, and the acceptance criterion asks for the EFFECTIVE additions.
handedited_short_id=$(create_mission_and_echo_short_id \
    --blank --headless --no-focus --env "REFLECTION_SESSION=1")
handedited_mission_uuid=$(sqlite3 "${claude_args_db_filepath}" "SELECT id FROM missions WHERE short_id='${handedited_short_id}';")
sqlite3 "${claude_args_db_filepath}" \
    "UPDATE missions SET claude_env='{\"AGENC_MISSION_SOURCE\":\"cron\",\"REFLECTION_SESSION\":\"1\"}' WHERE id='${handedited_mission_uuid}';"

run_test_output_contains \
    "inspect reports only the effective environment" \
    "Environment: REFLECTION_SESSION=1" \
    "${agenc_test}" mission inspect "${handedited_short_id}"

run_test_output_contains \
    "inspect names a stored protected value as inert" \
    "Ignored env: AGENC_MISSION_SOURCE" \
    "${agenc_test}" mission inspect "${handedited_short_id}"

# And the smuggled value must not reach the process. AGENC_MISSION_SOURCE=cron
# is what the night-time gate hook exempts, so this is the assertion that the
# bypass is closed even when validation never saw the value.
"${agenc_test}" mission reload "${handedited_short_id}" >/dev/null 2>&1 || true
sleep 3
total=$((total + 1))
printf "  %-50s " "a hand-edited protected value never reaches Claude..."
handedited_claude_pid=$(find_mission_claude_pid "${handedited_mission_uuid}")
if [[ -z "${handedited_claude_pid}" ]]; then
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the mission"
else
    handedited_claude_env=$(ps -Eww -o command= -p "${handedited_claude_pid}" 2>/dev/null || true)
    if [[ -z "${handedited_claude_env}" ]]; then
        record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "could not read the Claude process environment"
    else
        # "|| true" because absent is a legitimate PASS here: after the drop,
        # AgenC re-applies this variable only if it has one of its own, and on
        # a default install it does not. Without it, grep exits 1 on the
        # success case and `set -o pipefail` kills the whole script.
        handedited_resolved_source=$(echo "${handedited_claude_env}" \
            | tr ' ' '\n' \
            | grep "^AGENC_MISSION_SOURCE=" \
            | tail -1 \
            | cut -d= -f2 || true)
        if [[ "${handedited_resolved_source}" == "cron" ]]; then
            echo "FAIL (a hand-edited AGENC_MISSION_SOURCE=cron reached Claude; the night-gate bypass is open)"
            failed=$((failed + 1))
        else
            echo "PASS (resolved to '${handedited_resolved_source:-<absent>}', not 'cron')"
            passed=$((passed + 1))
        fi
    fi
fi

# The delivery half of the same criterion. The comparison above shows the
# overlay FILE is unchanged; this shows it is still handed to Claude -- an
# --env mission's live Claude must carry `--settings <its own overlay file>`
# on its command line. Together the two close the acceptance criterion from
# both ends: the configuration AgenC writes is identical, and it still reaches
# the process.
#
# This is deliberately an argv assertion rather than an observation of the
# hooks firing. The hooks report state over a unix socket inside the mission
# directory, and macOS caps socket paths at 104 bytes, which a deep checkout
# (an AgenC mission clone, for one) overruns -- leaving the wrapper alive but
# socket-less and every Claude state nil regardless of whether the overlay
# applied. See the idle-timeout section below, which skips for the same
# reason. Hook execution for an --env mission was instead verified out of band
# during review, in an installation with a short enough path: `agenc prime`
# ran and the mission reported IDLE.
total=$((total + 1))
printf "  %-50s " "the overlay is still delivered to an --env Claude..."
env_overlay_claude_pid=$(find_mission_claude_pid "${env_mission_uuid}")
if [[ -z "${env_overlay_claude_pid}" ]]; then
    record_skip "${SKIP_CLASS_NO_CLAUDE}" "no Claude process observed for the mission"
else
    env_overlay_argv=$(ps -ww -o args= -p "${env_overlay_claude_pid}" 2>/dev/null || true)
    if text_matches "${env_overlay_argv}" -- "--settings ${env_op_settings_filepath}"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (Claude argv lacked '--settings ${env_op_settings_filepath}': ${env_overlay_argv})"
        failed=$((failed + 1))
    fi
fi
echo ""
echo "--- No ANSI escapes in command output (agenc-hxr4) ---"

# AgenC command output is consumed overwhelmingly by agents, not read by a
# human at a terminal. A color code in a status field breaks a comparison
# against IDLE or STOPPED with no error to notice, so command output carries no
# escapes at all. Interactive TUI surfaces (the tmux command palette and the
# fzf pickers it opens) are a separate destination and keep their color, which
# TestFormatRepoDisplayForPicker_KeepsAnsi and its siblings hold in place.
#
# Each check below passes a pattern proving the command actually rendered its
# table. Earlier sections leave the repo library empty and no crons defined, so
# this section seeds both first — otherwise the repo and cron checks inspect an
# empty-state string and pass without testing anything.

"${agenc_test}" repo add mieubrisse/stacktrace >/dev/null 2>&1 || true
"${agenc_test}" config cron add ansi-check-cron --schedule="0 9 * * *" --prompt="ansi check" >/dev/null 2>&1 || true

run_test_output_has_no_ansi "mission ls emits no ANSI" \
    "[0-9a-f]{8}" \
    "${agenc_test}" mission ls

run_test_output_has_no_ansi "mission ls --all emits no ANSI" \
    "[0-9a-f]{8}" \
    "${agenc_test}" mission ls --all

run_test_output_has_no_ansi "repo ls emits no ANSI" \
    "stacktrace" \
    "${agenc_test}" repo ls

run_test_output_has_no_ansi "cron ls emits no ANSI" \
    "ansi-check-cron" \
    "${agenc_test}" cron ls

run_test_output_has_no_ansi "cron history emits no ANSI" \
    "ansi-check-cron|No runs" \
    "${agenc_test}" cron history ansi-check-cron

run_test_output_has_no_ansi "doctor emits no ANSI" \
    "claude resolves: " \
    "${agenc_test}" doctor

run_test_output_has_no_ansi "server status emits no ANSI" \
    "Server" \
    "${agenc_test}" server status

run_test_output_has_no_ansi "notification ls emits no ANSI" \
    "[0-9a-f]{8}|notifications" \
    "${agenc_test}" notification ls

# repoConfig rows come from configured repos, not the repo library, so the
# seeded repo above does not appear here — any owner/name row proves the table
# rendered.
run_test_output_has_no_ansi "config repoConfig ls emits no ANSI" \
    "[a-z0-9._-]+/[a-z0-9._-]+" \
    "${agenc_test}" config repoConfig ls

# JSON for Rex's native picker: every title passes through encoding/json, so
# even a title holding ESC reaches stdout as \u001b, never a raw escape.
run_test_output_has_no_ansi "rex palette-items emits no ANSI" \
    '"id":"showNotifications"' \
    "${agenc_test}" rex palette-items --

run_test_output_has_no_ansi "rex new-mission-items emits no ANSI" \
    '"title":"New Mission"' \
    "${agenc_test}" rex new-mission-items

# Attach Mission's items carry each mission's repo display, the field the
# fzf picker colours. The pattern needs the stacktrace mission's subtitle, so
# the check inspects a rendered repo, not just a list of blank missions.
run_test_output_has_no_ansi "rex attach-mission-items emits no ANSI" \
    '"subtitle":"[^"]*stacktrace[^"]* · [A-Z]+ · [0-9a-f]{8}"' \
    "${agenc_test}" rex attach-mission-items --

# --query filters: a search for one mission's short ID lists it and leaves
# out another mission, and a search that finds nothing is an empty native
# list, which the generated Lua turns into "No missions match <text>.". Both
# missions exist here, so a --query that filtered nothing would list both and
# fail. The flag goes before "--", as the Lua's argv puts it.
if [ -n "${model_short_id}" ] && [ -n "${default_model_short_id}" ]; then
    run_test_output_contains "rex attach-mission-items --query lists the match" \
        "\"subtitle\":\"([^\"]* · )?[A-Z]+ · ${model_short_id}\"" \
        "${agenc_test}" rex attach-mission-items --query="${model_short_id}" --
    run_test_output_lacks "rex attach-mission-items --query leaves out others" \
        "${default_model_short_id}" \
        "${agenc_test}" rex attach-mission-items --query="${model_short_id}" --
else
    for attach_query_check in "rex attach-mission-items --query lists the match" "rex attach-mission-items --query leaves out others"; do
        total=$((total + 1))
        printf "  %-50s " "${attach_query_check}..."
        record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "no mission short IDs available"
    done
fi
run_test_output_contains "rex attach-mission-items: a search with no hits is empty" \
    '^\{"native":true,"items":\[\]\}$' \
    "${agenc_test}" rex attach-mission-items --query=zz-e2e-no-mission-matches-this --

if [ -n "${model_short_id}" ]; then
    run_test_output_has_no_ansi "rex attach-mission-items --query emits no ANSI" \
        "\"subtitle\":\"([^\"]* · )?[A-Z]+ · ${model_short_id}\"" \
        "${agenc_test}" rex attach-mission-items --query="${model_short_id}" --
else
    total=$((total + 1))
    printf "  %-50s " "rex attach-mission-items --query emits no ANSI..."
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "no mission short ID available"
fi

# rex attach-mission's own no-ANSI check runs in the tmux detach section
# ("rex attach-mission emits no ANSI"), because attaching needs that
# section's caller session and mission pane.

# inject creates init.lua in an empty test-env directory and uninject deletes
# it again, so each pattern proves the command did its real work.
rex_ansi_init_filepath="${test_env_dirpath}/rex-ansi/init.lua"
rm -rf "${test_env_dirpath}/rex-ansi"
run_test "config set terminalBackend rex for the ANSI checks" \
    0 \
    "${agenc_test}" config set terminalBackend rex
run_test_output_has_no_ansi "rex inject emits no ANSI" \
    "Created .*/rex-ansi/init.lua holding only the AgenC block" \
    env REX_CONFIG="${rex_ansi_init_filepath}" "${agenc_test}" rex inject

run_test_output_has_no_ansi "rex uninject emits no ANSI" \
    "Deleted .*/rex-ansi/init.lua" \
    env REX_CONFIG="${rex_ansi_init_filepath}" "${agenc_test}" rex uninject
run_test "config unset terminalBackend after the ANSI checks" \
    0 \
    "${agenc_test}" config unset terminalBackend
rm -rf "${test_env_dirpath}/rex-ansi"

if [ -n "${model_short_id}" ]; then
    run_test_output_has_no_ansi "mission inspect emits no ANSI" \
        "Full ID:" \
        "${agenc_test}" mission inspect "${model_short_id}"
else
    total=$((total + 1))
    printf "  %-50s " "mission inspect emits no ANSI..."
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "no mission short ID available"
fi

# Inspecting a mission that has no passthrough args never renders the
# Claude args line, so the check above proves nothing about it. Pin it against
# a mission that does, and require the line in the output so the assertion
# cannot pass by inspecting an empty state.
if [ -n "${passthrough_short_id}" ]; then
    run_test_output_has_no_ansi "mission inspect with passthrough args emits no ANSI" \
        "Claude args: " \
        "${agenc_test}" mission inspect "${passthrough_short_id}"
else
    total=$((total + 1))
    printf "  %-50s " "mission inspect with passthrough args emits no ANSI..."
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "no passthrough mission short ID available"
fi

# Same reasoning for the Environment line: a mission with no environment never
# renders it, so it needs its own assertion against a mission that does, with
# the line required in the output so the check cannot pass by inspecting an
# empty state.
if [ -n "${env_short_id}" ]; then
    run_test_output_has_no_ansi "mission inspect with a mission environment emits no ANSI" \
        "Environment: " \
        "${agenc_test}" mission inspect "${env_short_id}"
else
    total=$((total + 1))
    printf "  %-50s " "mission inspect with a mission environment emits no ANSI..."
    record_skip "${SKIP_CLASS_FIXTURE_MISSING}" "no --env mission short ID available"
fi

echo ""
echo "--- Cron quiet monitoring, part 2: the notice arrives (agenc-inrf) ---"
# Closing the induction planted earlier: the cron has been due every minute and
# has produced nothing, so the server's cron health loop should have noticed the
# absence on its own and posted an informational notification naming it. Nothing
# in this section triggers the check — the point is that it happens unprompted.

run_test_eventually_output_contains "the quiet cron earns a notification unprompted" \
    "quiet-fixture hasn't run in a while" \
    300 \
    "${agenc_test}" notification ls

quiet_notification_id="$("${agenc_test}" notification ls 2>/dev/null | grep 'cron\.quiet' | awk '{print $1}' | head -1 || true)"
if [ -n "${quiet_notification_id}" ]; then
    run_test_output_contains "the notification names the quiet cron" \
        "quiet-fixture" \
        "${agenc_test}" notification show "${quiet_notification_id}"

    run_test_output_contains "the notification reads as informational" \
        "Heads up" \
        "${agenc_test}" notification show "${quiet_notification_id}"

    # The note is the only thing this monitor produces, so it has to carry the
    # next step itself rather than assume the reader knows where to look.
    run_test_output_contains "the notification says how to look closer" \
        "agenc cron history" \
        "${agenc_test}" notification show "${quiet_notification_id}"

    run_test_output_has_no_ansi "the notification emits no ANSI" \
        "quiet-fixture" \
        "${agenc_test}" notification show "${quiet_notification_id}"
else
    total=$((total + 4))
    failed=$((failed + 4))
    echo "  the notification body checks...                   FAIL (no cron.quiet notification to read)"
fi

# Two properties are left, and both need a monitor cycle to elapse AFTER the
# first note landed. Counting the moment it appears proves nothing: the loop has
# not had a chance to post a second one, so the count reads 1 whether or not the
# code remembers what it already reported. Planting a second cron first lets one
# wait cover both.
#
# The wait is bounded on both sides and the bounds are the point:
#   - it must EXCEED one monitor cycle (60s) so a cycle provably runs, otherwise
#     neither assertion below can fail no matter what the code does;
#   - it must STAY UNDER the new cron's own quiet threshold (two of its
#     every-minute cycles, so 120s), or that cron legitimately earns a note and
#     the assertion becomes wrong rather than strict.
# 90s sits in the middle. Do not shorten it to speed the suite up -- that is
# exactly how this pair of checks became decorative the first time.
run_test "a second cron is planted mid-spell" \
    0 \
    "${agenc_test}" config cron add fresh-fixture --schedule="* * * * *" --prompt="never fires in the test env either"

echo "  (waiting 90s so the monitor runs at least one more cycle)"
sleep 90

# Mentioned once per quiet spell, not once per missed cycle. The original fixture
# has gone on missing its every-minute schedule across that whole wait, and a
# monitor that forgot it had already reported would have posted again.
total=$((total + 1))
printf "  %-50s " "the quiet cron is mentioned only once..."
quiet_notification_count="$("${agenc_test}" notification ls --all 2>/dev/null | grep -c 'cron\.quiet' || true)"
if [ "${quiet_notification_count}" = "1" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (expected 1 cron.quiet notification, found ${quiet_notification_count})"
    failed=$((failed + 1))
fi

# The first-seen guard, for real this time. The cron planted above is as overdue
# by its schedule as the original one, and differs only in that the monitor has
# just met it. A monitor judging from the schedule alone would have named it in
# the cycle that ran during the wait.
#
# Read the notification BODIES, not the list. A note about a single quiet cron
# names it in the title, but a note covering two or more is titled "N cron jobs
# haven't run in a while" and the names live only in the body -- so grepping the
# list silently stops looking for the one case where several crons go quiet at
# once, which is precisely what a broken first-seen guard produces.
total=$((total + 1))
printf "  %-50s " "a cron planted mid-spell earns no note..."
quiet_notification_ids="$("${agenc_test}" notification ls --all 2>/dev/null | grep 'cron\.quiet' | awk '{print $1}' || true)"
mid_spell_mentions=0
inspected_notifications=0
unreadable_notifications=""
for notification_id in ${quiet_notification_ids}; do
    inspected_notifications=$((inspected_notifications + 1))
    mid_spell_match_status=0
    command_output_matches 'fresh-fixture' \
        "${agenc_test}" notification show "${notification_id}" || mid_spell_match_status=$?
    if [ "${mid_spell_match_status}" -eq 0 ]; then
        mid_spell_mentions=$((mid_spell_mentions + 1))
    elif [ "${mid_spell_match_status}" -eq 2 ]; then
        unreadable_notifications="${unreadable_notifications} ${notification_id}(exit ${last_command_exit})"
    fi
done
if [ "${inspected_notifications}" = "0" ]; then
    echo "FAIL (no cron.quiet notification exists, so this check inspected nothing)"
    failed=$((failed + 1))
elif [ -n "${unreadable_notifications}" ]; then
    echo "FAIL (notification show failed for:${unreadable_notifications}, so their bodies went unread)"
    failed=$((failed + 1))
elif [ "${mid_spell_mentions}" = "0" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (named in ${mid_spell_mentions} note(s) before the monitor had watched it for its own cadence)"
    failed=$((failed + 1))
fi

run_test "config cron rm removes the quiet fixture" \
    0 \
    "${agenc_test}" config cron rm quiet-fixture

run_test "config cron rm removes the mid-spell fixture" \
    0 \
    "${agenc_test}" config cron rm fresh-fixture

# `mission peers` and `mission search` are agent-facing and de-coloured by the
# same change, but neither can be populated here: a peer row needs a live
# Claude session, and a search hit needs indexed session content. Their
# formatters are pinned by unit tests instead (TestFormatPlainRepoName_HasNoAnsi,
# TestPlainGitRepoName_HasNoAnsi). Listed as skips rather than passes so the
# gap stays visible — see agenc-pman.
for uncoverable in "mission peers" "mission search"; do
    total=$((total + 1))
    printf "  %-50s " "${uncoverable} emits no ANSI..."
    record_skip "${SKIP_CLASS_NEEDS_CONVERSATION}" "cannot populate rows in the test environment"
done

echo "--- StopFailure ends a turn, but only the main agent's (requires server + wrapper socket) ---"

# A turn killed by an API error fires StopFailure INSTEAD OF Stop, so before
# this hook was registered the wrapper stayed "busy" for the rest of its life —
# measured at 13.7% of missions, and the reason the idle reaper could never
# reclaim them.
#
# The same event also fires when a SUBAGENT's turn dies while the main agent
# keeps working, and the only thing telling the two apart is an agent_id in the
# hook payload. Both branches are asserted here, over the real path a hook
# takes (stdin -> CLI -> unix socket -> wrapper state -> mission inspect),
# because a unit test cannot show that the payload survives that journey.
#
# No backdating and no reaping in this section: it is about what the wrapper
# reports, not about what the server does with it.

stopfailure_mission_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
stopfailure_mission_uuid=""
if [ -n "${stopfailure_mission_short_id}" ]; then
    stopfailure_mission_uuid=$(sqlite3 "${test_env_dirpath}/database.sqlite" \
        "SELECT id FROM missions WHERE id LIKE '${stopfailure_mission_short_id}%';" 2>/dev/null || echo "")
fi

# Same guard as the idle-timeout section below: without a reachable wrapper
# socket every state reads nil, and both assertions would inspect nothing while
# reporting green. Skip loudly instead.
#
# The skip carries the observed status, because "no wrapper state" has more
# than one cause and the message is the only clue the next reader gets. A
# socket path over the macOS 104-byte limit leaves the wrapper alive but
# unbindable (KEV-72). The other cause that once produced this skip on short
# paths was the check itself, not the environment: a pipe into `grep -q`
# (KEV-77, see text_matches).
stopfailure_state_observable="no"
stopfailure_observed_status=""
if [ -n "${stopfailure_mission_uuid}" ]; then
    "${agenc_test}" mission send claude-update "${stopfailure_mission_uuid}" UserPromptSubmit >/dev/null 2>&1 || true
    sleep 2
    stopfailure_observed_status=$("${agenc_test}" mission inspect "${stopfailure_mission_uuid}" 2>&1 \
        | grep -E "^Status:" | head -1 | tr -s ' ' || true)
    case "${stopfailure_observed_status}" in
        "Status: BUSY"*) stopfailure_state_observable="yes" ;;
    esac
fi

if [ "${stopfailure_state_observable}" != "yes" ]; then
    for stopfailure_uncoverable in \
        "subagent StopFailure reaches the wrapper" \
        "subagent StopFailure is not treated as the turn ending" \
        "StopFailure from a subagent leaves the mission busy" \
        "a quota-stopped turn reports QUOTA, not IDLE" \
        "quota auto-resume puts the mission back to work" \
        "a quota wait Claude Code abandons ends the turn" \
        "StopFailure from the main agent ends the turn"; do
        total=$((total + 1))
        printf "  %-50s " "${stopfailure_uncoverable}..."
        record_skip "${SKIP_CLASS_NO_WRAPPER_STATE}" "no wrapper state: mission=${stopfailure_mission_short_id:-none}, saw '${stopfailure_observed_status:-<no status line>}', wanted BUSY" "${stopfailure_uncoverable}"
    done
else
    # Every state read below polls through await_mission_status rather than
    # sampling once; its comment says why. The subagent case is the shape
    # polling cannot prove on its own -- the mission is already BUSY -- which
    # is why it leans on the wrapper's own decision record in the log and
    # treats the status check as corroboration rather than as the test.
    stopfailure_wrapper_log_filepath="${test_env_dirpath}/missions/${stopfailure_mission_uuid}/wrapper.log"

    # A subagent died. The main agent is still working, so the mission must
    # stay busy — marking it idle here is the bug KEV-70 fixed, re-introduced.
    #
    # "Still BUSY" is a dangerous shape for an assertion: the CLI always exits
    # 0 by design, so if this message never reached the wrapper at all the
    # mission would still read BUSY and the test would pass having inspected
    # nothing. Both halves are therefore asserted — that the payload arrived,
    # and what the wrapper decided about it — straight out of the wrapper log,
    # which is immune to the status-query timeout described above.
    printf '{"hook_event_name":"StopFailure","error":"unknown","agent_id":"e2e-subagent","agent_type":"general-purpose"}' \
        | "${agenc_test}" mission send claude-update "${stopfailure_mission_uuid}" StopFailure >/dev/null 2>&1 || true
    sleep 2

    total=$((total + 1))
    printf "  %-50s " "subagent StopFailure reaches the wrapper..."
    if grep -q '"agent_id":"e2e-subagent"' "${stopfailure_wrapper_log_filepath}" 2>/dev/null; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (the subagent payload never reached the wrapper, so the next assertion proves nothing)"
        failed=$((failed + 1))
    fi

    total=$((total + 1))
    printf "  %-50s " "subagent StopFailure is not treated as the turn ending..."
    if grep -q '"agent_id":"e2e-subagent".*"treated_as_idle":false' "${stopfailure_wrapper_log_filepath}" 2>/dev/null; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (a subagent's StopFailure was treated as the main agent's turn ending)"
        echo "    Last line: $(grep '"agent_id":"e2e-subagent"' "${stopfailure_wrapper_log_filepath}" 2>/dev/null | tail -1)"
        failed=$((failed + 1))
    fi

    total=$((total + 1))
    printf "  %-50s " "StopFailure from a subagent leaves the mission busy..."
    if await_mission_status "${stopfailure_mission_uuid}" "BUSY"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (a subagent's StopFailure marked the mission idle while the main agent was still working)"
        echo "    Last output: $("${agenc_test}" mission inspect "${stopfailure_mission_uuid}" 2>&1 | grep -E "^Status:")"
        failed=$((failed + 1))
    fi

    # A turn stopped on the usage quota is NOT a finished turn — Claude Code
    # can wait out the reset and resume it. Reporting idle would hand the
    # mission to the reaper at the 30-minute threshold; an observed real pause
    # ran 70 minutes before resuming.
    printf '{"hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"API Error: 429"}' \
        | "${agenc_test}" mission send claude-update "${stopfailure_mission_uuid}" StopFailure >/dev/null 2>&1 || true
    sleep 2

    total=$((total + 1))
    printf "  %-50s " "a quota-stopped turn reports QUOTA, not IDLE..."
    if await_mission_status "${stopfailure_mission_uuid}" "QUOTA"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (a turn stopped on the usage quota was reported as something the reaper may kill)"
        echo "    Last output: $("${agenc_test}" mission inspect "${stopfailure_mission_uuid}" 2>&1 | grep -E "^Status:")"
        failed=$((failed + 1))
    fi

    # Claude Code's own signal that the quota window reset and work resumed.
    printf '{"hook_event_name":"Notification","notification_type":"quota_auto_resume_fired"}' \
        | "${agenc_test}" mission send claude-update "${stopfailure_mission_uuid}" Notification >/dev/null 2>&1 || true
    sleep 2

    total=$((total + 1))
    printf "  %-50s " "quota auto-resume puts the mission back to work..."
    # Changing QUOTA -> BUSY, so this one is a real transition.
    if await_mission_status "${stopfailure_mission_uuid}" "BUSY"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (the mission stayed quota-blocked after Claude Code resumed it, so it would never be reaped)"
        echo "    Last output: $("${agenc_test}" mission inspect "${stopfailure_mission_uuid}" 2>&1 | grep -E "^Status:")"
        failed=$((failed + 1))
    fi

    # Claude Code reporting that it has given up on resuming: "this task will
    # not resume on its own". Without handling it the mission stays spared
    # until the 6-hour ceiling, hours after recovery was ruled out. Re-enter
    # the quota state first, since the resume above cleared it.
    printf '{"hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"API Error: 429"}' \
        | "${agenc_test}" mission send claude-update "${stopfailure_mission_uuid}" StopFailure >/dev/null 2>&1 || true
    sleep 2
    printf '{"hook_event_name":"Notification","notification_type":"quota_auto_resume_disabled"}' \
        | "${agenc_test}" mission send claude-update "${stopfailure_mission_uuid}" Notification >/dev/null 2>&1 || true
    sleep 2

    total=$((total + 1))
    printf "  %-50s " "a quota wait Claude Code abandons ends the turn..."
    if await_mission_status "${stopfailure_mission_uuid}" "IDLE"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (the mission stayed quota-blocked after Claude Code said the task will not resume)"
        echo "    Last output: $("${agenc_test}" mission inspect "${stopfailure_mission_uuid}" 2>&1 | grep -E "^Status:")"
        failed=$((failed + 1))
    fi

    # Finally the ordinary case: an API error that is not a quota. This is the
    # KEV-71 wedge itself — before StopFailure was registered the wrapper sat
    # at busy here for the rest of its life.
    printf '{"hook_event_name":"StopFailure","error":"server_error","last_assistant_message":"API Error: 500"}' \
        | "${agenc_test}" mission send claude-update "${stopfailure_mission_uuid}" StopFailure >/dev/null 2>&1 || true
    sleep 2

    total=$((total + 1))
    printf "  %-50s " "StopFailure from the main agent ends the turn..."
    if await_mission_status "${stopfailure_mission_uuid}" "IDLE"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (a turn killed by an API error left the wrapper reporting busy — the KEV-71 wedge)"
        echo "    Last output: $("${agenc_test}" mission inspect "${stopfailure_mission_uuid}" 2>&1 | grep -E "^Status:")"
        failed=$((failed + 1))
    fi
fi

echo ""
echo "--- Idle timeout spares a working mission (requires server + wrapper socket) ---"

# The idle-timeout loop used to infer "idle" from one signal: the mtime of the
# mission's JSONL conversation log. That log is only appended at turn and
# tool-call boundaries, so a mission sitting inside a single long tool call
# looked idle and had its wrapper SIGTERMed mid-work. The loop now also asks the
# wrapper what Claude is doing and spares anything reporting busy.
#
# Both assertions below use the same mission, in order, and the second one is
# what makes the first mean anything: if the backdating silently failed, nothing
# was ever eligible for reaping, and "still BUSY" would pass while inspecting
# nothing. The reap assertion fails in that case.
#
# This section runs last because it shortens nothing globally but does leave a
# backdated mission behind, and because a mission reaped here must not be one a
# later section depends on.

idle_db_filepath="${test_env_dirpath}/database.sqlite"
idle_mission_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
idle_mission_uuid=""
if [ -n "${idle_mission_short_id}" ]; then
    idle_mission_uuid=$(sqlite3 "${idle_db_filepath}" \
        "SELECT id FROM missions WHERE id LIKE '${idle_mission_short_id}%';" 2>/dev/null || echo "")
fi

# Can this environment report a Claude state at all? The wrapper serves its
# state over a unix socket inside the mission directory, and macOS caps socket
# paths at 104 bytes — which a deep checkout (an AgenC mission clone, for one)
# overruns, leaving the wrapper alive but socket-less and every state nil
# (KEV-72). In that case there is no veto to observe, so skip loudly rather than
# fail. A probe whose own `mission inspect` died is not that case: it is a
# broken check, and it fails rather than skips.
#
# Until KEV-77 this probe piped `mission inspect` into `grep -q`, which made it
# false in every environment (see text_matches), so both assertions below
# skipped everywhere and the reaper's busy veto had no end-to-end coverage.
#
# The mission must be BUSY before it is backdated, never after (KEV-949). Once
# backdated it is eligible for reaping, and the test environment scans every 10
# seconds; a scan that lands before the wrapper reports busy reaps it legitimately
# — the wrapper says idle, or nothing at all — and the probe then sees STOPPED
# and skips as if this environment had no wrapper state. Two things open that
# window: `mission new` returns before the wrapper's socket is listening, and
# `mission send claude-update` exits 0 even when it reached no wrapper (it is a
# hook, and a hook must never fail Claude), so a prompt sent too early is lost
# without a trace. Hence the resend on every poll, and the backdate only after
# BUSY is seen: until then the mission is minutes old and no scan can touch it.
idle_state_observable="no"
idle_probe_died="no"
if [ -n "${idle_mission_uuid}" ]; then
    idle_probe_deadline=$((SECONDS + 20))
    while [ "${SECONDS}" -lt "${idle_probe_deadline}" ]; do
        "${agenc_test}" mission send claude-update "${idle_mission_uuid}" UserPromptSubmit >/dev/null 2>&1 || true
        if command_output_matches "^Status:[[:space:]]+BUSY([[:space:]]|$)" \
            "${agenc_test}" mission inspect "${idle_mission_uuid}"; then
            idle_state_observable="yes"
            break
        fi
        sleep 2
    done
    if [ "${idle_state_observable}" != "yes" ] && [ "${last_command_exit:-0}" -ne 0 ]; then
        idle_probe_died="yes"
    fi
fi

# Backdate the mission past the 30-minute threshold. A blank mission has no
# JSONL log yet, so missionIdleDuration falls back to created_at — that is the
# clock to move. The busy timeout matters: the server holds this database open
# and it is not in WAL mode, so a bare write can lose a race to SQLITE_BUSY.
# A failed write is a broken check, not a missing wrapper socket, so it fails
# rather than skipping under the no-wrapper-state class.
idle_backdate_died="no"
if [ "${idle_state_observable}" = "yes" ]; then
    if ! sqlite3 -cmd ".timeout 5000" "${idle_db_filepath}" \
        "UPDATE missions SET created_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '-40 minutes') WHERE id = '${idle_mission_uuid}';" 2>/dev/null; then
        idle_backdate_died="yes"
    fi
fi

# What the server and the wrapper recorded about this mission. Printed under any
# outcome other than a pass, so a failure or skip here diagnoses itself rather
# than needing a re-run to reproduce: the server logs every reap with its
# verdict, and the wrapper logs every claude_update it received.
print_idle_mission_logs() {
    local server_log_filepath="${test_env_dirpath}/server/server.log"
    local wrapper_log_filepath="${test_env_dirpath}/missions/${idle_mission_uuid}/wrapper.log"
    echo "    Server log for ${idle_mission_short_id:-none}:"
    grep -F "${idle_mission_short_id:-none}" "${server_log_filepath}" 2>/dev/null | tail -5 | sed 's/^/      /' || true
    echo "    Wrapper claude_update log:"
    grep -F "claude_update" "${wrapper_log_filepath}" 2>/dev/null | tail -5 | sed 's/^/      /' || true
}

if [ "${idle_probe_died}" = "yes" ]; then
    for idle_unprobed in "idle timeout spares a busy mission" "idle timeout still reaps an idle mission"; do
        total=$((total + 1))
        printf "  %-50s " "${idle_unprobed}..."
        echo "FAIL (the state probe itself died: mission inspect exited ${last_command_exit}, mission=${idle_mission_short_id})"
        failed=$((failed + 1))
    done
    print_idle_mission_logs
elif [ "${idle_backdate_died}" = "yes" ]; then
    for idle_unbackdated in "idle timeout spares a busy mission" "idle timeout still reaps an idle mission"; do
        total=$((total + 1))
        printf "  %-50s " "${idle_unbackdated}..."
        echo "FAIL (could not backdate the mission in ${idle_db_filepath}, mission=${idle_mission_short_id})"
        failed=$((failed + 1))
    done
elif [ "${idle_state_observable}" != "yes" ]; then
    idle_observed_status="$("${agenc_test}" mission inspect "${idle_mission_uuid:-none}" 2>&1 \
        | grep -E "^Status:" | head -1 | tr -s ' ' || true)"
    for idle_uncoverable in "idle timeout spares a busy mission" "idle timeout still reaps an idle mission"; do
        total=$((total + 1))
        printf "  %-50s " "${idle_uncoverable}..."
        record_skip "${SKIP_CLASS_NO_WRAPPER_STATE}" "no wrapper state in this environment: mission=${idle_mission_short_id:-none}, saw '${idle_observed_status:-<no status line>}', wanted BUSY" "${idle_uncoverable}"
    done
    print_idle_mission_logs
else
    # One fixed wait, not a poll. A poll that finds BUSY immediately proves
    # nothing about what the loop would have done; the mission has to survive a
    # scan. The test environment scans every 10 seconds
    # (idleTimeoutCheckIntervalForEnvironment), so 25 seconds clears at least
    # two scans with margin.
    sleep 25

    # Polling cannot fake a pass here: a reaped mission reads STOPPED and never
    # returns to BUSY on its own.
    total=$((total + 1))
    printf "  %-50s " "idle timeout spares a busy mission..."
    if await_mission_status "${idle_mission_uuid}" "BUSY"; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (a mission reporting busy was stopped despite being past the idle threshold)"
        echo "    Last output: $("${agenc_test}" mission inspect "${idle_mission_uuid}" 2>&1 | grep -E "^Status:")"
        print_idle_mission_logs
        failed=$((failed + 1))
    fi

    # Now let the same mission go genuinely idle. It must be reaped, which both
    # proves the veto is not unconditional and proves the backdating above
    # actually took effect.
    "${agenc_test}" mission send claude-update "${idle_mission_uuid}" Stop >/dev/null 2>&1 || true

    idle_failed_before_reap="${failed}"
    run_test_eventually_output_contains "idle timeout still reaps an idle mission" \
        "^Status:[[:space:]]+STOPPED" \
        60 \
        "${agenc_test}" mission inspect "${idle_mission_uuid}"
    if [ "${failed}" -ne "${idle_failed_before_reap}" ]; then
        print_idle_mission_logs
    fi
fi

# A mission a person started is theirs to keep or stop: the idle timeout only
# reclaims unattended missions (headless, or fired by cron). Every other mission
# in this suite is --headless, so this one is created without it, the way a
# person starts one, and is then made as reapable as the headless mission above
# was: genuinely idle, past the threshold, and attached to no session (with no
# TMUX in the environment, a non-headless create lives in the pool only). The
# assertion that the headless mission above was reaped is what shows the loop
# was running and the backdating works; this one shows it skips a person's
# mission all the same.
#
# The wrapper must first report a state, for the same reason as above: without
# it there is no way to know the mission was IDLE when the scans ran, and an
# environment with no wrapper state skips rather than passes. It is driven BUSY
# first (proof the socket answers), then IDLE, and only then backdated.
attended_mission_short_id=$(create_mission_and_echo_short_id --blank --no-focus)
attended_mission_uuid=""
if [ -n "${attended_mission_short_id}" ]; then
    attended_mission_uuid=$(sqlite3 "${idle_db_filepath}" \
        "SELECT id FROM missions WHERE id LIKE '${attended_mission_short_id}%';" 2>/dev/null || echo "")
fi

attended_state_observable="no"
attended_probe_died="no"
if [ -n "${attended_mission_uuid}" ]; then
    attended_probe_deadline=$((SECONDS + 20))
    while [ "${SECONDS}" -lt "${attended_probe_deadline}" ]; do
        "${agenc_test}" mission send claude-update "${attended_mission_uuid}" UserPromptSubmit >/dev/null 2>&1 || true
        if command_output_matches "^Status:[[:space:]]+BUSY([[:space:]]|$)" \
            "${agenc_test}" mission inspect "${attended_mission_uuid}"; then
            attended_state_observable="yes"
            break
        fi
        sleep 2
    done
    if [ "${attended_state_observable}" != "yes" ] && [ "${last_command_exit:-0}" -ne 0 ]; then
        attended_probe_died="yes"
    fi
fi

# Idle, not busy: a busy mission is spared by the busy veto whoever started it,
# so only an idle one tests the rule this section is about.
attended_went_idle="no"
if [ "${attended_state_observable}" = "yes" ]; then
    "${agenc_test}" mission send claude-update "${attended_mission_uuid}" Stop >/dev/null 2>&1 || true
    if await_mission_status "${attended_mission_uuid}" "IDLE"; then
        attended_went_idle="yes"
    fi
fi

attended_backdate_died="no"
if [ "${attended_went_idle}" = "yes" ]; then
    if ! sqlite3 -cmd ".timeout 5000" "${idle_db_filepath}" \
        "UPDATE missions SET created_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '-40 minutes') WHERE id = '${attended_mission_uuid}';" 2>/dev/null; then
        attended_backdate_died="yes"
    fi
fi

print_attended_mission_logs() {
    echo "    Server log for ${attended_mission_short_id:-none}:"
    grep -F "${attended_mission_short_id:-none}" "${test_env_dirpath}/server/server.log" 2>/dev/null | tail -5 | sed 's/^/      /' || true
    echo "    Wrapper claude_update log:"
    grep -F "claude_update" "${test_env_dirpath}/missions/${attended_mission_uuid}/wrapper.log" 2>/dev/null | tail -5 | sed 's/^/      /' || true
}

attended_checks=("idle timeout spares a mission a person started" "idle timeout logs no stop for a person's mission")
if [ "${attended_probe_died}" = "yes" ]; then
    for attended_check in "${attended_checks[@]}"; do
        total=$((total + 1))
        printf "  %-50s " "${attended_check}..."
        echo "FAIL (the state probe itself died: mission inspect exited ${last_command_exit}, mission=${attended_mission_short_id})"
        failed=$((failed + 1))
    done
    print_attended_mission_logs
elif [ "${attended_state_observable}" != "yes" ]; then
    attended_observed_status="$("${agenc_test}" mission inspect "${attended_mission_uuid:-none}" 2>&1 \
        | grep -E "^Status:" | head -1 | tr -s ' ' || true)"
    for attended_check in "${attended_checks[@]}"; do
        total=$((total + 1))
        printf "  %-50s " "${attended_check}..."
        record_skip "${SKIP_CLASS_NO_WRAPPER_STATE}" "no wrapper state in this environment: mission=${attended_mission_short_id:-none}, saw '${attended_observed_status:-<no status line>}', wanted BUSY" "${attended_check}"
    done
    print_attended_mission_logs
elif [ "${attended_went_idle}" != "yes" ] || [ "${attended_backdate_died}" = "yes" ]; then
    for attended_check in "${attended_checks[@]}"; do
        total=$((total + 1))
        printf "  %-50s " "${attended_check}..."
        echo "FAIL (could not make the mission idle and past the threshold: went_idle=${attended_went_idle}, backdate_died=${attended_backdate_died}, mission=${attended_mission_short_id})"
        failed=$((failed + 1))
    done
    print_attended_mission_logs
else
    # Long enough for at least two 10-second scans with margin, as above.
    sleep 25

    attended_failed_before="${failed}"
    run_test_output_lacks "idle timeout spares a mission a person started" \
        "^Status:[[:space:]]+STOPPED" \
        "${agenc_test}" mission inspect "${attended_mission_uuid}"
    run_test_output_lacks "idle timeout logs no stop for a person's mission" \
        "Idle timeout: stopping mission ${attended_mission_short_id}" \
        cat "${test_env_dirpath}/server/server.log"
    if [ "${failed}" -ne "${attended_failed_before}" ]; then
        print_attended_mission_logs
    fi
fi

echo ""

echo ""
echo "--- Throwaway environments do not leak processes (KEV-79) ---"

# Removing an agenc directory used to strand everything running against it:
# every mission's wrapper and its Claude child, and the server, kept running
# with nothing left to stop them. One evening of wrapper-state verification
# measured 190 orphans holding 7.2 GB. Each process must now notice and exit.

# Polls until a PID is gone. Returns non-zero if it is still alive at the
# deadline.
wait_for_pid_exit() {
    local pid="${1}"
    local timeout_seconds="${2}"
    local deadline=$((SECONDS + timeout_seconds))
    while [ "${SECONDS}" -lt "${deadline}" ]; do
        if ! kill -0 "${pid}" 2>/dev/null; then
            return 0
        fi
        sleep 1
    done
    ! kill -0 "${pid}" 2>/dev/null
}

# Removes a directory that a live process may still be writing into, which is
# exactly what these fixtures do on purpose. rm -rf lists a directory, deletes
# what it listed, then removes the directory; a file the process creates in
# between makes that last step fail with "Directory not empty", and under
# `set -e` that alone used to end the whole suite (KEV-438). Repeating the
# removal clears whatever arrived since. It never fails the suite: whether the
# process notices the removal and exits is what the checks after it judge, so a
# process that should have been reaped and was not still fails them.
remove_dirpath_under_live_writer() {
    local dirpath="${1}"
    local attempt
    for attempt in 1 2 3 4 5 6 7 8 9 10; do
        if rm -rf "${dirpath}" 2>/dev/null && [ ! -e "${dirpath}" ]; then
            if [ "${attempt}" -gt 1 ]; then
                echo "  (note: removing ${dirpath} took ${attempt} attempts; something was still writing into it)"
            fi
            return 0
        fi
        sleep 0.2
    done
    echo "  (warning: ${dirpath} still exists after ${attempt} removal attempts; what remains:)"
    # Under pipefail, find exiting non-zero (the path vanished, or SIGPIPE
    # once head has its 20 lines) would otherwise end the suite here.
    find "${dirpath}" 2>/dev/null | head -20 | sed 's/^/    /' || true
    return 0
}

# A wrapper checks its mission directory on every 10-second heartbeat, then
# gives Claude up to 10 seconds to exit on SIGTERM. 40 seconds covers both with
# margin.
orphan_db_filepath="${test_env_dirpath}/database.sqlite"
orphan_mission_short_id=$(create_mission_and_echo_short_id --blank --headless --no-focus)
orphan_mission_uuid=""
if [ -n "${orphan_mission_short_id}" ]; then
    orphan_mission_uuid=$(sqlite3 "${orphan_db_filepath}" \
        "SELECT id FROM missions WHERE id LIKE '${orphan_mission_short_id}%';" 2>/dev/null || echo "")
fi
orphan_mission_dirpath="${test_env_dirpath}/missions/${orphan_mission_uuid}"

orphan_wrapper_pid=""
orphan_claude_pid=""
if [ -n "${orphan_mission_uuid}" ]; then
    orphan_claude_pid="$(find_mission_claude_pid "${orphan_mission_uuid}" || true)"
    orphan_wrapper_pid="$(cat "${orphan_mission_dirpath}/pid" 2>/dev/null || true)"
fi

# Without a live Claude there is nothing to leak, so skip loudly like the other
# sections that need one, rather than fail on a machine with no Claude.
if [ -z "${orphan_wrapper_pid}" ] || [ -z "${orphan_claude_pid}" ]; then
    for orphan_uncoverable in "wrapper exits when its mission dir is removed" "its Claude child exits with it"; do
        total=$((total + 1))
        printf "  %-50s " "${orphan_uncoverable}..."
        record_skip "${SKIP_CLASS_NO_CLAUDE}" "no live wrapper and Claude: mission=${orphan_mission_short_id:-none} wrapper=${orphan_wrapper_pid:-none} claude=${orphan_claude_pid:-none}" "${orphan_uncoverable}"
    done
else
    remove_dirpath_under_live_writer "${orphan_mission_dirpath}"

    total=$((total + 1))
    printf "  %-50s " "wrapper exits when its mission dir is removed..."
    if wait_for_pid_exit "${orphan_wrapper_pid}" 40; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (wrapper PID ${orphan_wrapper_pid} still running 40s after its mission directory was removed)"
        failed=$((failed + 1))
    fi

    # Checked separately because the Claude child is the expensive half of the
    # leak: a wrapper that exited without stopping it would still pass above.
    total=$((total + 1))
    printf "  %-50s " "its Claude child exits with it..."
    if wait_for_pid_exit "${orphan_claude_pid}" 5; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (Claude PID ${orphan_claude_pid} outlived its wrapper)"
        failed=$((failed + 1))
    fi
fi
# Drop the mission's record so later sections do not list a mission whose
# directory no longer exists.
if [ -n "${orphan_mission_uuid}" ]; then
    "${agenc_test}" mission rm "${orphan_mission_uuid}" >/dev/null 2>&1 || true
fi

# A test-environment server checks its agenc directory every 15 seconds. It runs
# in its own short-path environment, and in an empty tmux universe so it cannot
# leave a pool session in the developer's tmux server: with no tmux server to
# use, the server logs a warning and runs without a pool session (KEV-168).
orphan_server_env_dirpath="$(mktemp -d /tmp/agenc-e2e-orphan.XXXXXX)"
orphan_server_tmux_dirpath="$(mktemp -d /tmp/agenc-e2e-orphtmux.XXXXXX)"
mkdir -p "${orphan_server_env_dirpath}/config" "${orphan_server_env_dirpath}/claude-config"
git -C "${orphan_server_env_dirpath}/config" init --quiet

# CLAUDE_CONFIG_DIR is pointed inside the throwaway too, as agenc-test does, so
# the server's boot-time trust reconcile never reads the real ~/.claude.json.
env -u TMUX TMUX_TMPDIR="${orphan_server_tmux_dirpath}" \
    AGENC_DIRPATH="${orphan_server_env_dirpath}" AGENC_TEST_ENV=1 \
    CLAUDE_CONFIG_DIR="${orphan_server_env_dirpath}/claude-config" \
    "${repo_dirpath}/_build/agenc" server start >/dev/null 2>&1 || true
orphan_server_pid="$(cat "${orphan_server_env_dirpath}/server/server.pid" 2>/dev/null || true)"

total=$((total + 1))
if [ -z "${orphan_server_pid}" ] || ! kill -0 "${orphan_server_pid}" 2>/dev/null; then
    printf "  %-50s " "test-env server exits when its agenc dir is removed..."
    echo "FAIL (the throwaway server never started: pid=${orphan_server_pid:-none})"
    failed=$((failed + 1))
else
    # `server start` returns once the server answers /health, and the server's
    # keybindings writer creates tmux-keybindings.conf at this directory's root
    # just after: 0.1-20 ms later in every traced run on a macOS runner
    # (KEV-438). This removal can race that write.
    remove_dirpath_under_live_writer "${orphan_server_env_dirpath}"
    printf "  %-50s " "test-env server exits when its agenc dir is removed..."
    if wait_for_pid_exit "${orphan_server_pid}" 40; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (server PID ${orphan_server_pid} still running 40s after its agenc directory was removed)"
        failed=$((failed + 1))
        # Scoped to the PID read from this environment's own PID file, so this
        # cannot touch any other server.
        kill "${orphan_server_pid}" 2>/dev/null || true
        wait_for_pid_exit "${orphan_server_pid}" 10 || true
    fi
fi
remove_dirpath_under_live_writer "${orphan_server_env_dirpath}"
remove_dirpath_under_live_writer "${orphan_server_tmux_dirpath}"

echo ""
echo "--- AgenC refuses to create the tmux server (KEV-168) ---"
# AgenC must never be the process that creates the tmux server: on macOS
# whichever process does becomes the TCC "responsible process" for every pane
# inside it -- the user's own shells included -- for the life of that server,
# and AgenC is ad-hoc signed so it cannot hold a grant under that identity. The
# visible damage is the user's own `ls ~/Downloads` failing weeks later.
#
# Testing this needs a world with NO tmux server in it, and `tmux kill-server`
# is emphatically not how to get one: this suite runs inside the real server,
# alongside the developer's own sessions and every other running mission. tmux
# finds its server through $TMUX when inside a session and through its socket
# directory otherwise, so clearing TMUX and pointing TMUX_TMPDIR at a fresh
# empty directory gives a disposable tmux universe that cannot see or touch the
# real one.
#
# The socket directory must be SHORT. A tmux socket path lives in a unix-domain
# address, capped near 104 bytes on macOS, and an over-long one fails with
# "File name too long" -- which looks like a passing refusal while actually
# testing nothing.
tmux_guard_socket_dirpath="$(mktemp -d /tmp/agenc-e2e-tmuxguard.XXXXXX)"
tmux_guard_socket_subdirpath="${tmux_guard_socket_dirpath}/tmux-$(id -u)"

# The daemon, not the CLI, is what creates the pool session, so the isolated
# environment has to reach IT. `ForkServer` passes no explicit Env, so the
# daemon inherits the environment of whichever CLI invocation forks it --
# meaning the running test daemon must be stopped first so the next command
# forks a fresh one inside the isolated tmux universe.
"${agenc_test}" server stop >/dev/null 2>&1 || true

agenc_test_without_tmux_server() {
    env -u TMUX TMUX_TMPDIR="${tmux_guard_socket_dirpath}" "${agenc_test}" "$@"
}

tmux_in_guard_universe() {
    env -u TMUX TMUX_TMPDIR="${tmux_guard_socket_dirpath}" tmux "$@"
}

# Substring checks here use bash pattern matching on captured output, which is
# as safe as text_matches; never a pipe into `grep -q` (see text_matches).
#
# Both halves of the assertion matter and they fail independently: the command
# has to refuse WITH AN EXPLANATION (a bare non-zero exit teaches the user
# nothing, and the remedy is not guessable), and it has to leave no server
# behind (a loud message over a server it created anyway is the actual bug).
total=$((total + 1))
printf "  %-50s " "mission new refuses when no tmux server runs..."
tmux_guard_exit=0
tmux_guard_output="$(agenc_test_without_tmux_server mission new --blank --headless 2>&1)" || tmux_guard_exit=$?
if [ "${tmux_guard_exit}" -eq 0 ]; then
    echo "FAIL (mission new succeeded with no tmux server running)"
    failed=$((failed + 1))
elif [[ "${tmux_guard_output}" != *"will not start one"* ]]; then
    echo "FAIL (refused without naming the cause)"
    echo "    Output: ${tmux_guard_output}" | head -5
    failed=$((failed + 1))
elif [[ "${tmux_guard_output}" != *"Open a terminal window and run"* ]]; then
    echo "FAIL (refused without naming the remedy)"
    echo "    Output: ${tmux_guard_output}" | head -5
    failed=$((failed + 1))
else
    echo "PASS"
    passed=$((passed + 1))
fi

# Inspect the socket directory rather than asking tmux. A socket file is the
# artifact a server leaves behind, and asking tmux whether a server is running
# is the very thing under test.
total=$((total + 1))
printf "  %-50s " "the refused command created no tmux server..."
tmux_guard_leftover_sockets="$(ls -A "${tmux_guard_socket_subdirpath}" 2>/dev/null || true)"
if [ -z "${tmux_guard_leftover_sockets}" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (socket left in ${tmux_guard_socket_subdirpath}: ${tmux_guard_leftover_sockets})"
    failed=$((failed + 1))
fi

# A cron cannot read stderr -- launchd sends it to a log file nobody opens --
# so a scheduled run that never started has to leave a notification behind.
total=$((total + 1))
printf "  %-50s " "a refused cron mission leaves a notification..."
agenc_test_without_tmux_server mission new --blank --headless \
    --source=cron --source-id="tmux-guard-fixture-cron" >/dev/null 2>&1 || true
tmux_guard_notifications="$(agenc_test_without_tmux_server notification ls --all --kind=tmux.no-server 2>&1 || true)"
if [[ "${tmux_guard_notifications}" == *"tmux-guard-fixture-cron"* ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (no tmux.no-server notification after a refused cron mission)"
    echo "    Output: ${tmux_guard_notifications}" | head -5
    failed=$((failed + 1))
fi

# The other half of the contract: with a server the terminal created, nothing
# changes. This session stands in for the one a terminal would have made --
# note it is created by plain `tmux`, which is exactly the point. AgenC does
# not refuse because a server is unwelcome; it refuses because creating one is
# not its job.
tmux_in_guard_universe new-session -d -s "agenc-e2e-terminal-stand-in" -x 80 -y 24

total=$((total + 1))
printf "  %-50s " "mission new works once a server exists..."
tmux_guard_success_exit=0
tmux_guard_success_output="$(agenc_test_without_tmux_server mission new --blank --headless --no-focus 2>&1)" || tmux_guard_success_exit=$?
if [ "${tmux_guard_success_exit}" -eq 0 ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${tmux_guard_success_exit} with a tmux server running)"
    echo "    Output: ${tmux_guard_success_output}" | head -5
    failed=$((failed + 1))
fi

# And the mission really got a window in that server, rather than the create
# merely returning without one. Pool creation happens inside the backend's CreatePoolWindow,
# so this is the assertion that the normal path is intact.
total=$((total + 1))
printf "  %-50s " "the pool session lands in that server..."
tmux_guard_session_names="$(tmux_in_guard_universe list-sessions -F "#{session_name}" 2>&1 || true)"
if [[ "${tmux_guard_session_names}" == *"-pool"* ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (no pool session in the stand-in server)"
    echo "    Sessions: ${tmux_guard_session_names}" | head -5
    failed=$((failed + 1))
fi

# Stash restore is the path where a swallowed refusal does real damage, because
# the restore deletes the stash file when it finishes regardless of how many
# missions came back. Refused without this guard, it printed "Restored 0
# mission(s)", exited 0, and destroyed the stash. It is also step 4 of the
# documented recipe for handing the tmux server back to the terminal, where
# running it a moment too early is the obvious mistake -- so the stash surviving
# is the assertion that matters, not just the exit code.
# --force so the push does not depend on the mission reading idle. Without it,
# an environment where Claude actually starts (one with an OAuth token, unlike
# CI) gets a 409 conflict here and the three assertions below fail for a reason
# that has nothing to do with what they test.
tmux_guard_push_output="$(agenc_test_without_tmux_server stash push --force 2>&1 || true)"

# `stash push` answers the CLI as soon as the stash file is written and then
# stops the wrappers in the background, holding an in-progress flag that makes
# every mutating mission request fail with "stash operation in progress" until
# it clears. Killing the tmux server inside that window is both unrepresentative
# and flaky -- the pop then gets refused for the wrong reason. So wait for the
# stashed mission to actually reach STOPPED before taking the server away.
tmux_guard_stashed_short_id="$(printf '%s' "${tmux_guard_success_output}" | sed -n 's/^Created mission: \([0-9a-f]*\).*/\1/p' | head -1)"
if [ -n "${tmux_guard_stashed_short_id}" ]; then
    for _ in $(seq 1 30); do
        tmux_guard_stashed_status="$(agenc_test_without_tmux_server mission inspect "${tmux_guard_stashed_short_id}" 2>&1 || true)"
        if [[ "${tmux_guard_stashed_status}" == *"STOPPED"* ]]; then
            break
        fi
        sleep 1
    done
fi

tmux_in_guard_universe kill-server >/dev/null 2>&1 || true

total=$((total + 1))
printf "  %-50s " "stash pop refuses when no tmux server runs..."
tmux_guard_pop_exit=0
tmux_guard_pop_output=""
# Retry past the in-progress flag if the wait above was not enough, so a
# concurrency guard cannot masquerade as the refusal under test.
for _ in $(seq 1 20); do
    tmux_guard_pop_exit=0
    tmux_guard_pop_output="$(agenc_test_without_tmux_server stash pop 2>&1)" || tmux_guard_pop_exit=$?
    if [[ "${tmux_guard_pop_output}" != *"stash operation in progress"* ]]; then
        break
    fi
    sleep 1
done
if [ "${tmux_guard_pop_exit}" -eq 0 ]; then
    echo "FAIL (stash pop reported success with no tmux server running)"
    echo "    Push output: ${tmux_guard_push_output}" | head -3
    failed=$((failed + 1))
elif [[ "${tmux_guard_pop_output}" != *"will not start one"* ]]; then
    echo "FAIL (refused without naming the cause)"
    echo "    Output: ${tmux_guard_pop_output}" | head -5
    failed=$((failed + 1))
else
    echo "PASS"
    passed=$((passed + 1))
fi

total=$((total + 1))
printf "  %-50s " "the refused pop did not eat the stash..."
tmux_guard_stash_list="$(agenc_test_without_tmux_server stash ls 2>&1 || true)"
if [[ "${tmux_guard_stash_list}" == *"No stashed workspaces"* ]]; then
    echo "FAIL (the stash was deleted by a pop that restored nothing)"
    failed=$((failed + 1))
else
    echo "PASS"
    passed=$((passed + 1))
fi

# And the stash is still usable, which is what makes the refusal a pause rather
# than a loss: bring a terminal-created server back and the same pop succeeds.
tmux_in_guard_universe new-session -d -s "agenc-e2e-terminal-stand-in-2" -x 80 -y 24

total=$((total + 1))
printf "  %-50s " "the same stash pops once a server is back..."
tmux_guard_repop_exit=0
tmux_guard_repop_output="$(agenc_test_without_tmux_server stash pop 2>&1)" || tmux_guard_repop_exit=$?
# The count has to be non-zero, not merely present. The CLI prints
# "Restored %d mission(s)." for any count, so matching the bare word would have
# passed on "Restored 0" -- an assertion satisfied by restoring nothing, under a
# name claiming the opposite, which is the green-but-blind shape this suite has
# been bitten by before. Pinning an exact count would be wrong in the other
# direction: `stash push` stashes every running mission, so the number depends
# on how many earlier sections left running.
if [ "${tmux_guard_repop_exit}" -eq 0 ] \
    && [[ "${tmux_guard_repop_output}" == *"Restored "* ]] \
    && [[ "${tmux_guard_repop_output}" != *"Restored 0 mission(s)"* ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${tmux_guard_repop_exit} restoring a stash with a server running)"
    echo "    Output: ${tmux_guard_repop_output}" | head -5
    failed=$((failed + 1))
fi

# Teardown has to happen here rather than in `make test-env-clean`: that target
# kills sessions in the default socket directory and knows nothing about this
# isolated universe, so anything left here would outlive the suite. Stopping
# the daemon too is what stops a later command talking to a server that still
# believes it lives in a tmux world that no longer exists.
agenc_test_without_tmux_server server stop >/dev/null 2>&1 || true
tmux_in_guard_universe kill-server >/dev/null 2>&1 || true
rm -rf "${tmux_guard_socket_dirpath}"

echo ""
echo "--- server stop stops only its own directory's server (#73) ---"

# `server stop` used to sweep every `server run` process started from the same
# binary, so stopping a scratch directory's server also killed every other
# directory's server (under Homebrew, the user's real one). The sweep is now
# scoped to processes holding this directory's server lock. Two servers from
# the same binary: the test environment's and a scratch directory's. Stopping
# the scratch one must leave the test environment's running.
stopscope_tmux_dirpath="$(mktemp -d /tmp/agenc-e2e-sstmux.XXXXXX)"
stopscope_dirpath="$(mktemp -d /tmp/agenc-e2e-stopscope.XXXXXX)"

env -u TMUX TMUX_TMPDIR="${stopscope_tmux_dirpath}" \
    "${agenc_test}" server start >/dev/null 2>&1 || true
stopscope_test_env_pid="$(cat "${test_env_dirpath}/server/server.pid" 2>/dev/null || true)"

env -u TMUX TMUX_TMPDIR="${stopscope_tmux_dirpath}" \
    AGENC_DIRPATH="${stopscope_dirpath}" AGENC_TEST_ENV=1 AGENC_SKIP_SETUP=1 \
    CLAUDE_CONFIG_DIR="${stopscope_dirpath}/claude-config" \
    "${repo_dirpath}/_build/agenc" server start </dev/null >/dev/null 2>&1 || true
stopscope_scratch_pid="$(cat "${stopscope_dirpath}/server/server.pid" 2>/dev/null || true)"

if [ -z "${stopscope_test_env_pid}" ] || ! kill -0 "${stopscope_test_env_pid}" 2>/dev/null \
    || [ -z "${stopscope_scratch_pid}" ] || ! kill -0 "${stopscope_scratch_pid}" 2>/dev/null; then
    for stopscope_name in "scratch dir's server stop stops its server" "it leaves the test env's server running"; do
        total=$((total + 1))
        printf "  %-50s " "${stopscope_name}..."
        echo "FAIL (a server never started: test-env pid=${stopscope_test_env_pid:-none}, scratch pid=${stopscope_scratch_pid:-none})"
        failed=$((failed + 1))
    done
else
    env -u TMUX TMUX_TMPDIR="${stopscope_tmux_dirpath}" \
        AGENC_DIRPATH="${stopscope_dirpath}" AGENC_TEST_ENV=1 \
        CLAUDE_CONFIG_DIR="${stopscope_dirpath}/claude-config" \
        "${repo_dirpath}/_build/agenc" server stop </dev/null >/dev/null 2>&1 || true

    # Positive control: the stop did reach its own server.
    total=$((total + 1))
    printf "  %-50s " "scratch dir's server stop stops its server..."
    if wait_for_pid_exit "${stopscope_scratch_pid}" 20; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (scratch server ${stopscope_scratch_pid} still running)"
        failed=$((failed + 1))
        kill "${stopscope_scratch_pid}" 2>/dev/null || true
    fi

    total=$((total + 1))
    printf "  %-50s " "it leaves the test env's server running..."
    if kill -0 "${stopscope_test_env_pid}" 2>/dev/null; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (test env server ${stopscope_test_env_pid} was killed by the scratch dir's server stop)"
        failed=$((failed + 1))
    fi
fi

"${agenc_test}" server stop >/dev/null 2>&1 || true
remove_dirpath_under_live_writer "${stopscope_dirpath}"
remove_dirpath_under_live_writer "${stopscope_tmux_dirpath}"

echo ""
echo "--- Non-interactive setup (AGENC_SKIP_SETUP, server stop on a missing directory) ---"

# Scripted and agent-driven setups of a fresh directory have no TTY and no
# config repo to offer. AGENC_SKIP_SETUP=1 opts out of first-run setup, and
# `server stop` must never run setup (or create the directory) at all.
#
# Each command runs against its own throwaway directory with stdin from
# /dev/null, so nothing can answer a prompt. Each `server stop` here touches
# only its own directory's server (see the #73 section above).
noninteractive_root_dirpath="$(mktemp -d /tmp/agenc-e2e-noninteractive.XXXXXX)"
noninteractive_tmux_dirpath="$(mktemp -d /tmp/agenc-e2e-nitmux.XXXXXX)"

# agenc_in_fresh_dir <agenc-dirpath> <command...>: the binary against another
# directory, as the orphan-server section does, in an empty tmux universe.
agenc_in_fresh_dir() {
    local agenc_dirpath="${1}"
    shift
    env -u TMUX TMUX_TMPDIR="${noninteractive_tmux_dirpath}" \
        AGENC_DIRPATH="${agenc_dirpath}" AGENC_TEST_ENV=1 \
        CLAUDE_CONFIG_DIR="${agenc_dirpath}/claude-config" \
        "${repo_dirpath}/_build/agenc" "$@" </dev/null
}

# 1. server stop on a missing directory: exits 0, says so, creates nothing.
noninteractive_missing_dirpath="${noninteractive_root_dirpath}/missing"
run_test_output_contains "server stop on a missing dir says there is nothing to stop" \
    "No AgenC directory at ${noninteractive_missing_dirpath}; nothing to stop" \
    agenc_in_fresh_dir "${noninteractive_missing_dirpath}" server stop

total=$((total + 1))
printf "  %-50s " "server stop on a missing dir does not create it..."
if [ ! -e "${noninteractive_missing_dirpath}" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (${noninteractive_missing_dirpath} exists afterwards)"
    failed=$((failed + 1))
fi

# 2. A normal command on a fresh directory without the variable errors, naming it.
noninteractive_plain_dirpath="${noninteractive_root_dirpath}/plain"
total=$((total + 1))
printf "  %-50s " "config set without AGENC_SKIP_SETUP names the variable..."
noninteractive_plain_exit=0
noninteractive_plain_output="$(agenc_in_fresh_dir "${noninteractive_plain_dirpath}" config set sessionTitleMaxWords 20 2>&1)" || noninteractive_plain_exit=$?
if [ "${noninteractive_plain_exit}" -eq 1 ] && [[ "${noninteractive_plain_output}" == *"AGENC_SKIP_SETUP=1"* ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${noninteractive_plain_exit}, output: ${noninteractive_plain_output})"
    failed=$((failed + 1))
fi

# 3. AGENC_SKIP_SETUP=0 and empty behave as unset.
for noninteractive_value in "0" ""; do
    total=$((total + 1))
    printf "  %-50s " "AGENC_SKIP_SETUP='${noninteractive_value}' behaves as unset..."
    noninteractive_value_exit=0
    noninteractive_value_output="$(AGENC_SKIP_SETUP="${noninteractive_value}" agenc_in_fresh_dir "${noninteractive_root_dirpath}/value-${noninteractive_value:-empty}" config set sessionTitleMaxWords 20 2>&1)" || noninteractive_value_exit=$?
    if [ "${noninteractive_value_exit}" -eq 1 ] && [[ "${noninteractive_value_output}" == *"AGENC_SKIP_SETUP=1"* ]]; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (exit ${noninteractive_value_exit}, output: ${noninteractive_value_output})"
        failed=$((failed + 1))
    fi
done

# 4. With AGENC_SKIP_SETUP=1 the same command succeeds and reads back, with no
# git repo made of the config directory.
noninteractive_skip_dirpath="${noninteractive_root_dirpath}/skip"
export_skip_setup() { AGENC_SKIP_SETUP=1 agenc_in_fresh_dir "$@"; }
run_test "config set with AGENC_SKIP_SETUP=1 succeeds" \
    0 \
    export_skip_setup "${noninteractive_skip_dirpath}" config set sessionTitleMaxWords 20

run_test_output_contains "config get reads the value back under AGENC_SKIP_SETUP=1" \
    "^20$" \
    export_skip_setup "${noninteractive_skip_dirpath}" config get sessionTitleMaxWords

total=$((total + 1))
printf "  %-50s " "AGENC_SKIP_SETUP=1 leaves config/ without a git repo..."
if [ -d "${noninteractive_skip_dirpath}/config" ] && [ ! -e "${noninteractive_skip_dirpath}/config/.git" ]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (config/ missing, or it became a git repo)"
    failed=$((failed + 1))
fi

# 5. server stop never runs setup: a directory set up with the variable stops
# without it and without a TTY (it used to fail with "configuration is
# incomplete" and leave the server running).
total=$((total + 1))
printf "  %-50s " "server stop without AGENC_SKIP_SETUP exits 0..."
noninteractive_stop_exit=0
noninteractive_stop_output="$(agenc_in_fresh_dir "${noninteractive_skip_dirpath}" server stop 2>&1)" || noninteractive_stop_exit=$?
if [ "${noninteractive_stop_exit}" -eq 0 ] && [[ "${noninteractive_stop_output}" != *"configuration is incomplete"* ]]; then
    echo "PASS"
    passed=$((passed + 1))
else
    echo "FAIL (exit ${noninteractive_stop_exit}, output: ${noninteractive_stop_output})"
    failed=$((failed + 1))
fi

# And a server really started for that directory is gone afterwards.
AGENC_SKIP_SETUP=1 agenc_in_fresh_dir "${noninteractive_skip_dirpath}" server start >/dev/null 2>&1 || true
noninteractive_stop_pid="$(cat "${noninteractive_skip_dirpath}/server/server.pid" 2>/dev/null || true)"
total=$((total + 1))
printf "  %-50s " "server stop without the variable stops a running server..."
if [ -z "${noninteractive_stop_pid}" ] || ! kill -0 "${noninteractive_stop_pid}" 2>/dev/null; then
    echo "FAIL (the server never started: pid=${noninteractive_stop_pid:-none})"
    failed=$((failed + 1))
else
    agenc_in_fresh_dir "${noninteractive_skip_dirpath}" server stop >/dev/null 2>&1 || true
    if wait_for_pid_exit "${noninteractive_stop_pid}" 20; then
        echo "PASS"
        passed=$((passed + 1))
    else
        echo "FAIL (server ${noninteractive_stop_pid} still running)"
        failed=$((failed + 1))
    fi
fi

# config init says it skipped setup rather than skipping silently.
run_test_output_contains "config init notes AGENC_SKIP_SETUP skipped setup" \
    "Setup skipped because AGENC_SKIP_SETUP=1" \
    export_skip_setup "${noninteractive_skip_dirpath}" config init

# Teardown: stop anything those commands auto-started, then remove the
# directories. server stop is a no-op for a directory that never had a server.
for noninteractive_dirpath in "${noninteractive_skip_dirpath}" "${noninteractive_plain_dirpath}"; do
    if [ -d "${noninteractive_dirpath}" ]; then
        AGENC_SKIP_SETUP=1 agenc_in_fresh_dir "${noninteractive_dirpath}" server stop >/dev/null 2>&1 || true
    fi
done
remove_dirpath_under_live_writer "${noninteractive_root_dirpath}"
remove_dirpath_under_live_writer "${noninteractive_tmux_dirpath}"

# ---------------------------------------------------------------------------
# Summary
# ---------------------------------------------------------------------------
echo ""
echo "=========================================="
if [ "${skipped}" -gt 0 ]; then
    echo "  E2E Results: ${passed}/${total} passed, ${failed} failed, ${skipped} skipped"
else
    echo "  E2E Results: ${passed}/${total} passed, ${failed} failed"
fi
echo "=========================================="

# Skips by class, so a green run states what it did not exercise. Mirrored to
# the GitHub Actions job summary when running there.
environment_skip_count=0
if [ "${skipped}" -gt 0 ]; then
    skip_report="Skipped checks by class (${skipped} total):"$'\n'
    if [ -n "${known_skips_taken}" ]; then
        skip_report="${skip_report}  known, listed in E2E_KNOWN_SKIPS:"$'\n'
        while IFS= read -r known_skip_name; do
            skip_report="${skip_report}    - ${known_skip_name}"$'\n'
        done <<< "${known_skips_taken%$'\n'}"
    fi
    for skip_class in ${SKIP_CLASSES}; do
        class_count=$(printf '%s' "${skip_classes_seen}" | grep -cxF -- "${skip_class}" || true)
        if [ "${class_count}" -eq 0 ]; then
            continue
        fi
        skip_report="${skip_report}  ${class_count} x ${skip_class}: $(describe_skip_class "${skip_class}")"$'\n'
        if [ "${skip_class}" != "${SKIP_CLASS_NEEDS_CONVERSATION}" ]; then
            environment_skip_count=$((environment_skip_count + class_count))
        fi
    done
    echo ""
    printf '%s' "${skip_report}"
    echo "  (grep this log for 'SKIP \[' to see which checks.)"
    if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
        {
            echo "### E2E: ${passed}/${total} passed, ${failed} failed, ${skipped} skipped"
            echo '```'
            printf '%s' "${skip_report}"
            echo '```'
        } >> "${GITHUB_STEP_SUMMARY}"
    fi
fi

# Counter coherence: every test that incremented 'total' must land in exactly
# one outcome bucket. A SKIP (or any outcome) path that forgets its counter
# silently inflates the denominator — the exact bug behind bead agenc-uhie —
# so bookkeeping drift fails the suite loudly instead.
accounted=$((passed + failed + skipped))
if [ "${accounted}" -ne "${total}" ]; then
    echo ""
    echo "COUNTER BUG: ${passed} passed + ${failed} failed + ${skipped} skipped = ${accounted}, but total is ${total}."
    echo "Some test path updated 'total' without updating exactly one outcome counter (or vice versa)."
    exit 1
fi

if [ "${failed}" -gt 0 ]; then
    exit 1
fi

# A known skip that no longer skips is stale: its defect is fixed, and leaving
# the entry would excuse a future regression of the same check.
stale_known_skips=""
while IFS= read -r known_skip_name; do
    if [ -z "${known_skip_name}" ]; then
        continue
    fi
    if ! printf '%s' "${known_skips_taken}" | grep -xF -- "${known_skip_name}" >/dev/null; then
        stale_known_skips="${stale_known_skips}    - ${known_skip_name}"$'\n'
    fi
done <<< "${E2E_KNOWN_SKIPS:-}"
if [ -n "${stale_known_skips}" ]; then
    echo ""
    echo "E2E_KNOWN_SKIPS lists checks that did not skip. Delete them from the list (.github/workflows/e2e.yml):"
    printf '%s' "${stale_known_skips}"
    echo "Only once the defect the workflow cites for each is fixed: a defect that is a race (KEV-77's SIGPIPE) can let one run through, and that is not a fix."
    exit 1
fi

if [ "${E2E_FAIL_ON_ENVIRONMENT_SKIP:-0}" = "1" ] && [ "${environment_skip_count}" -gt 0 ]; then
    echo ""
    echo "E2E_FAIL_ON_ENVIRONMENT_SKIP is set and ${environment_skip_count} check(s) skipped for a reason other than ${SKIP_CLASS_NEEDS_CONVERSATION}."
    echo "This environment was expected to run them; see the classes above."
    exit 1
fi
