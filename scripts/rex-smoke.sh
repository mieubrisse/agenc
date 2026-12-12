#!/usr/bin/env bash
# Live smoke check of the Rex terminal backend (#5): drives one real mission
# through a real Rex server, end to end, and prints one PASS/FAIL line per
# assertion. Exits non-zero on any FAIL.
#
# Manual tool only. It is NOT part of `make e2e`, because CI has no Rex. Run it
# from the repo root after `make bin` (or `make build`), with a Rex server
# already running (this script never starts one: every rex call passes
# --autostart=false):
#
#   scripts/rex-smoke.sh
#
# It uses the isolated test environment (_test-env, created with `make
# test-env` if missing) with terminalBackend: rex, and touches only the two Rex
# sessions labelled with this test env's namespace hash:
#   agenc-<ns>       the caller session (where the user "is")
#   agenc-<ns>-pool  AgenC's pool session
# Every other Rex session is left alone. Cleanup kills only those two, by the
# ID that carries the exact label. Run `make test-env-clean` afterwards.
#
# The CLI runs inside a block of the caller session through `rex run -s
# <caller>`, so it carries REX_BLOCK exactly as a user's command would.
set -uo pipefail

script_dirpath="$(cd "$(dirname "${0}")" && pwd -P)"
repo_dirpath="$(cd "${script_dirpath}/.." && pwd -P)"
cd "${repo_dirpath}"

# The developer's own shell may be inside tmux or an AgenC mission. None of
# that belongs to the test env, and TMUX would make the CLI resolve the caller
# through tmux instead of Rex.
unset AGENC_MISSION_UUID AGENC_CALLING_SESSION_NAME AGENC_CALLING_PANE_ID TMUX TMUX_PANE

agenc_test="./_build/agenc-test"
passed=0
failed=0

pass() { echo "PASS: ${1}"; passed=$((passed + 1)); }
fail() { echo "FAIL: ${1}${2:+ (${2})}"; failed=$((failed + 1)); }
# check NAME CONDITION-COMMAND... : PASS when the command succeeds.
check() {
    local name="${1}"; shift
    if "$@"; then pass "${name}"; else fail "${name}"; fi
}
# check_eq NAME GOT WANT
check_eq() {
    if [ "${2}" = "${3}" ]; then pass "${1}"; else fail "${1}" "got '${2}', want '${3}'"; fi
}
# check_eq_nonempty NAME GOT WANT: like check_eq, but two empty values fail.
check_eq_nonempty() {
    if [ -n "${2}" ] && [ "${2}" = "${3}" ]; then pass "${1}"; else fail "${1}" "got '${2}', want '${3}', both non-empty"; fi
}
# check_ne NAME GOT NOT-WANT
check_ne() {
    if [ -n "${2}" ] && [ "${2}" != "${3}" ]; then pass "${1}"; else fail "${1}" "got '${2}', must be non-empty and differ from '${3}'"; fi
}

not() { ! "$@"; }
# text_has TEXT ERE: true when a line of TEXT matches. grep reads all of its
# input (no -q), so pipefail never sees a SIGPIPE'd printf.
text_has() { printf '%s\n' "${1}" | grep -E -- "${2}" >/dev/null; }
server_running() {
    local p
    p="$(cat _test-env/server/server.pid 2>/dev/null)"
    [ -n "${p}" ] && kill -0 "${p}" 2>/dev/null
}

rexc() { rex --autostart=false "$@"; }

session_id_for_label() {
    rexc ls --json | jq -r --arg l "${1}" '.sessions[] | select(.label == $l) | .session_id'
}
block_session() { rexc block inspect "${1}" --json 2>/dev/null | jq -r '.session_id'; }
block_window() { rexc block inspect "${1}" --json 2>/dev/null | jq -r '.block.window_id'; }
block_pid() { rexc block call -b "${1}" process 2>/dev/null | jq -r '.child.pid'; }
block_proc_name() { rexc block call -b "${1}" process 2>/dev/null | jq -r '.child.name'; }
window_label() {
    rexc window ls -s "${1}" --json | jq -r --arg w "${2}" '.windows[] | select(.window_id == $w) | .label'
}
window_in_session() {
    [ -n "$(rexc window ls -s "${1}" --json 2>/dev/null | jq -r --arg w "${2}" '.windows[] | select(.window_id == $w) | .window_id')" ]
}
block_exists() { rexc block inspect "${1}" --json >/dev/null 2>&1; }

db_filepath="_test-env/database.sqlite"
mission_pane() { sqlite3 "${db_filepath}" "SELECT IFNULL(tmux_pane, '') FROM missions WHERE id = '${1}'"; }
wrapper_pid() { cat "_test-env/missions/${1}/pid" 2>/dev/null; }

# in_caller NAME CMD: runs CMD with sh in a new block of the caller session and
# waits for it. Its output goes to the file named NAME in the work directory;
# the exit status is CMD's.
in_caller() {
    local out="${work_dirpath}/${1}.out"
    rexc run -s "${caller_id}" -c "${repo_dirpath}" --focus=false --wait --json -- \
        sh -c "{ ${2}; } > '${out}' 2>&1" >/dev/null
}

# wait_until SECONDS CONDITION-COMMAND...: polls every 0.5 s.
wait_until() {
    local deadline=$(( $(date +%s) + ${1} )); shift
    while [ "$(date +%s)" -lt "${deadline}" ]; do
        if "$@"; then return 0; fi
        sleep 0.5
    done
    "$@"
}

# ---------------------------------------------------------------------------
# Preconditions
# ---------------------------------------------------------------------------

for tool in rex jq sqlite3; do
    if ! command -v "${tool}" >/dev/null; then echo "rex-smoke: ${tool} is required" >&2; exit 2; fi
done
if [ ! -x "_build/agenc" ] || [ ! -x "${agenc_test}" ]; then
    echo "rex-smoke: build first with 'make bin' or 'make build'" >&2; exit 2
fi
if ! rexc whoami --json >/dev/null 2>&1; then
    echo "rex-smoke: no Rex server is reachable; start Rex first (this script never starts it)" >&2; exit 2
fi
if [ ! -f "_test-env/namespace" ]; then
    make test-env >/dev/null || { echo "rex-smoke: make test-env failed" >&2; exit 2; }
fi

ns="$(cat _test-env/namespace)"
# The labels below name sessions on the user's live Rex server, which this
# script creates and kills. A malformed hash must stop it before either.
if ! [[ "${ns}" =~ ^[0-9a-f]{8}$ ]]; then
    echo "rex-smoke: _test-env/namespace holds '${ns}', not an 8-character hex hash; refusing to touch Rex" >&2
    exit 2
fi
caller_label="agenc-${ns}"
pool_label="agenc-${ns}-pool"
work_dirpath="$(mktemp -d "${TMPDIR:-/tmp}/rex-smoke.XXXXXX")"
mission_id=""
caller_id=""

echo "Namespace: ${ns} (caller '${caller_label}', pool '${pool_label}')"
echo "--- rex ls before ---"
rexc ls

cleanup() {
    echo "--- Cleanup ---"
    if [ -n "${mission_id}" ]; then
        "${agenc_test}" mission stop "${mission_id}" >/dev/null 2>&1 || true
    fi
    "${agenc_test}" server stop >/dev/null 2>&1 || true
    local label id
    for label in "${caller_label}" "${pool_label}"; do
        for id in $(session_id_for_label "${label}"); do
            rexc kill "${id}" >/dev/null && echo "killed Rex session ${label} (${id})"
        done
    done
    rm -rf "${work_dirpath}"
    echo "--- rex ls after ---"
    rexc ls
}
trap cleanup EXIT

# Leftovers from an earlier run carry this namespace's labels, so they are ours.
for label in "${caller_label}" "${pool_label}"; do
    for id in $(session_id_for_label "${label}"); do
        rexc kill "${id}" >/dev/null && echo "removed leftover Rex session ${label} (${id})"
    done
done

# The server reads terminalBackend at start, so stop it before switching.
"${agenc_test}" server stop >/dev/null 2>&1 || true
"${agenc_test}" config set terminalBackend rex >/dev/null
log_filepath="_test-env/server/server.log"
run_log_start="$(cat "${log_filepath}" 2>/dev/null | wc -l | tr -d ' ')"
"${agenc_test}" server start >/dev/null
check_eq "test env uses the rex backend" "$("${agenc_test}" config get terminalBackend)" "rex"

# ---------------------------------------------------------------------------
# 1. Caller session
# ---------------------------------------------------------------------------
echo "--- 1. Caller session ---"
caller_id="$(rexc new "${caller_label}" --json | jq -r '.session_id')"
check_ne "rex new created the caller session" "${caller_id}" "null"
[ -n "${caller_id}" ] && [ "${caller_id}" != "null" ] || { echo "rex-smoke: cannot continue without a caller session"; exit 1; }

# ---------------------------------------------------------------------------
# 2. mission new --blank, run inside a block of the caller session
# ---------------------------------------------------------------------------
echo "--- 2. mission new --blank inside the caller ---"
in_caller new 'echo "REX_BLOCK=${REX_BLOCK:-}"; echo "TMUX=${TMUX:-}"; '"${agenc_test}"' mission new --blank'
rc=$?
check_eq "mission new exits 0" "${rc}" "0"
new_out="$(cat "${work_dirpath}/new.out" 2>/dev/null)"
check "the CLI ran in a Rex block (REX_BLOCK set)" text_has "${new_out}" '^REX_BLOCK=block:'
check "the CLI ran outside tmux (TMUX empty)" text_has "${new_out}" '^TMUX=$'
short_id="$(printf '%s\n' "${new_out}" | sed -n 's/^Created mission: \([0-9a-f]*\).*/\1/p' | head -1)"
check_ne "mission new printed a short ID" "${short_id}" ""
mission_id="$(sqlite3 "${db_filepath}" "SELECT id FROM missions WHERE short_id = '${short_id}'")"
check_ne "the mission is in the database" "${mission_id}" ""
[ -n "${mission_id}" ] || { echo "rex-smoke: cannot continue without a mission"; printf '%s\n' "${new_out}"; exit 1; }

# ---------------------------------------------------------------------------
# 3. Window in the caller session, running the wrapper
# ---------------------------------------------------------------------------
echo "--- 3. Window in the caller, running the wrapper ---"
pane_stored() { [ -n "$(mission_pane "${mission_id}")" ]; }
wait_until 15 pane_stored
pane="$(mission_pane "${mission_id}")"
check "stored pane is a Rex block ID" text_has "${pane}" '^block:'
window_id="$(block_window "${pane}")"
check_eq "mission block is in the caller session" "$(block_session "${pane}")" "${caller_id}"
check "caller window label names the mission (${short_id})" text_has "$(window_label "${caller_id}" "${window_id}")" "${short_id}"
wpid_written() { [ -n "$(wrapper_pid "${mission_id}")" ]; }
wait_until 15 wpid_written
wpid="$(wrapper_pid "${mission_id}")"
pid="$(block_pid "${pane}")"
check_eq_nonempty "block's child PID is the wrapper PID" "${pid}" "${wpid}"
check_eq "block's child process is agenc" "$(block_proc_name "${pane}")" "agenc"
check "block's child runs 'mission resume --run-wrapper'" text_has "$(ps -o command= -p "${pid}" 2>/dev/null)" "mission resume --run-wrapper ${mission_id}"

# ---------------------------------------------------------------------------
# 4. Detach: back to the pool, same process
# ---------------------------------------------------------------------------
echo "--- 4. Detach ---"
pool_id="$(session_id_for_label "${pool_label}")"
check_ne "pool session exists" "${pool_id}" ""
in_caller detach "${agenc_test} mission detach ${short_id}"
check_eq "mission detach exits 0" "$?" "0"
check_eq "after detach the block is in the pool" "$(block_session "${pane}")" "${pool_id}"
check_eq "after detach the block ID is unchanged" "$(mission_pane "${mission_id}")" "${pane}"
check_eq_nonempty "after detach the PID is unchanged" "$(block_pid "${pane}")" "${pid}"
check "after detach the window is gone from the caller" not window_in_session "${caller_id}" "${window_id}"

# ---------------------------------------------------------------------------
# 5. Attach: back in the caller session
# ---------------------------------------------------------------------------
echo "--- 5. Attach ---"
in_caller attach "${agenc_test} mission attach ${short_id}"
check_eq "mission attach exits 0" "$?" "0"
check_eq "after attach the block is in the caller" "$(block_session "${pane}")" "${caller_id}"
check_eq_nonempty "after attach the PID is unchanged" "$(block_pid "${pane}")" "${pid}"

# ---------------------------------------------------------------------------
# 6. Reload: replacement block, stored pane updated
# ---------------------------------------------------------------------------
echo "--- 6. Reload ---"
in_caller reload "${agenc_test} mission reload ${short_id}"
check_eq "mission reload exits 0" "$?" "0"
pane_changed() { local p; p="$(mission_pane "${mission_id}")"; [ -n "${p}" ] && [ "${p}" != "${pane}" ]; }
wait_until 30 pane_changed
new_pane="$(mission_pane "${mission_id}")"
check_ne "reload stored a new block ID" "${new_pane}" "${pane}"
check "the new block exists" block_exists "${new_pane}"
wait_until 15 not block_exists "${pane}"
check "the old block is gone" not block_exists "${pane}"
check_eq "the new block is in the same window" "$(block_window "${new_pane}")" "${window_id}"
check_eq "the new block is still in the caller" "$(block_session "${new_pane}")" "${caller_id}"
wpid_reloaded() { local w; w="$(wrapper_pid "${mission_id}")"; [ -n "${w}" ] && [ "${w}" != "${wpid}" ] && [ "$(block_pid "${new_pane}")" = "${w}" ]; }
wait_until 30 wpid_reloaded
new_wpid="$(wrapper_pid "${mission_id}")"
check_ne "reload started a new wrapper" "${new_wpid}" "${wpid}"
check_eq_nonempty "new block's child PID is the new wrapper PID" "$(block_pid "${new_pane}")" "${new_wpid}"

# ---------------------------------------------------------------------------
# 6b. Server restart: pane reconciliation matches the wrapper PID under Rex
# ---------------------------------------------------------------------------
echo "--- 6b. Server restart reconciles the pane ---"
"${agenc_test}" server stop >/dev/null
check "server stopped" not server_running
# The server log is appended to, so the lines past this count are the
# restarted server's. A heartbeat also writes the stored pane (the wrapper
# sends REX_BLOCK every 10 s), so the stored pane alone cannot tell
# reconciliation happened. The reconcile log line can: only reconcilePaneIDs
# writes it, after it clears every stored pane and matches wrapper PIDs to
# blocks, and only a PID match makes N >= 1.
log_lines_before="$(wc -l < "${log_filepath}" | tr -d ' ')"
# Control: this run's log before the restart holds the reconcile line from the
# setup start, made before the mission existed, so it matched 0. That shows
# the pattern below reads the real line, and that N >= 1 is new.
pre_restart_log="$(sed -n "$((run_log_start + 1)),${log_lines_before}p" "${log_filepath}")"
check "pre-restart log has this run's reconcile line with 0 matches" text_has "${pre_restart_log}" 'Pane reconciliation: matched 0 missions to pool panes'
check "pre-restart log has no reconcile line with a match" not text_has "${pre_restart_log}" 'Pane reconciliation: matched [1-9][0-9]* missions to pool panes'
# Any server command auto-starts the server.
"${agenc_test}" mission ls >/dev/null
check "server auto-started" server_running
new_log() { tail -n +"$((log_lines_before + 1))" "${log_filepath}"; }
reconcile_matched() { text_has "$(new_log)" 'Pane reconciliation: matched [1-9][0-9]* missions to pool panes'; }
wait_until 20 reconcile_matched
check "restarted server's reconciliation matched the mission by wrapper PID" reconcile_matched
check_eq_nonempty "stored pane is the current block after reconciliation" "$(mission_pane "${mission_id}")" "${new_pane}"

# ---------------------------------------------------------------------------
# 7. Stop: the window goes
# ---------------------------------------------------------------------------
echo "--- 7. Stop ---"
in_caller stop "${agenc_test} mission stop ${short_id}"
check_eq "mission stop exits 0" "$?" "0"
wait_until 15 not block_exists "${new_pane}"
check "the mission block is gone" not block_exists "${new_pane}"
check "the window is gone from the caller" not window_in_session "${caller_id}" "${window_id}"
check "the window is not in the pool" not window_in_session "${pool_id}" "${window_id}"
check "the wrapper process exited" not kill -0 "${new_wpid}" 2>/dev/null

echo ""
echo "rex-smoke: ${passed} passed, ${failed} failed"
[ "${failed}" -eq 0 ]
