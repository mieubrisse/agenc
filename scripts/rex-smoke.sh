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
# first_grapheme TEXT: the first extended grapheme cluster of TEXT (perl's \X),
# so a multi-code-point emoji would come back whole rather than split.
first_grapheme() { printf '%s' "${1}" | perl -CSD -ne 'print $1 if /^(\X)/'; }
# status_prefix SESSION WINDOW: the first grapheme of the window's label, which
# under Rex is the status emoji ('<status>  <repo emoji> <title>').
status_prefix() { first_grapheme "$(window_label "${1}" "${2}")"; }
# prefix_is SESSION WINDOW EMOJI: for wait_until.
prefix_is() { [ "$(status_prefix "${1}" "${2}")" = "${3}" ]; }
# hook EVENT [PAYLOAD]: drives the wrapper through the real CLI Claude's hooks
# call. The payload goes on stdin; the wrapper reads it only for Notification
# and StopFailure, and only when hook_event_name matches the event.
hook() {
    printf '%s' "${2:-}" | "${agenc_test}" mission send claude-update "${mission_id}" "${1}"
}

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
# 5b. Status emoji: each hook event changes the tab's leading emoji
# ---------------------------------------------------------------------------
echo "--- 5b. Status emoji ---"
# Controls for the reader: it returns a whole leading emoji and nothing else,
# and it returns nothing for an empty label.
check_eq "first_grapheme reads a leading status emoji" "$(first_grapheme '🔴  🦀 title')" "🔴"
check_eq "first_grapheme of an empty label is empty" "$(first_grapheme '')" ""
# Positive control on the live tab before any event: a blank mission with no
# prompt is idle, so the reader must print 🟢 here. A reader that always
# printed nothing would fail this, and so cannot pass the checks below.
wait_until 15 prefix_is "${caller_id}" "${window_id}" "🟢"
check_eq "after attach the tab starts with 🟢 (idle)" "$(status_prefix "${caller_id}" "${window_id}")" "🟢"
check "the 🟢 label still names the mission (${short_id})" text_has "$(window_label "${caller_id}" "${window_id}")" "${short_id}"
# One step per hook event, each with the state the wrapper maps it to
# (handleClaudeUpdate, getClaudeStateString) and the emoji the server maps that
# state to (statusEmoji).
status_step() {
    local event="${1}" payload="${2}" want="${3}"
    hook "${event}" "${payload}"
    wait_until 15 prefix_is "${caller_id}" "${window_id}" "${want}"
    check_eq "${event} gives ${want}" "$(status_prefix "${caller_id}" "${window_id}")" "${want}"
    check "after ${event} the label still names the mission (${short_id})" text_has "$(window_label "${caller_id}" "${window_id}")" "${short_id}"
}
status_step UserPromptSubmit "" "🟡"
status_step Notification '{"hook_event_name":"Notification","notification_type":"permission_prompt"}' "🔴"
status_step PostToolUse "" "🟡"
status_step Stop "" "🟢"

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
# 6c. Status survives a server restart
# ---------------------------------------------------------------------------
echo "--- 6c. Status survives a server restart ---"
# Baseline: the reloaded wrapper starts idle, so the change to 🟡 below is new.
wait_until 15 prefix_is "${caller_id}" "${window_id}" "🟢"
check_eq "before the restart the tab starts with 🟢" "$(status_prefix "${caller_id}" "${window_id}")" "🟢"
"${agenc_test}" server stop >/dev/null
check "server stopped for the status restart" not server_running
# The wrapper's status-changed notify fails here, with no server to take it.
hook UserPromptSubmit
"${agenc_test}" mission ls >/dev/null
check "server auto-started after the status change" server_running
# 25 s: two 10 s heartbeat ticks, on which the wrapper retries the send.
wait_until 25 prefix_is "${caller_id}" "${window_id}" "🟡"
check_eq "after the restart the tab shows 🟡 within 25 s" "$(status_prefix "${caller_id}" "${window_id}")" "🟡"
check "after the restart the label still names the mission (${short_id})" text_has "$(window_label "${caller_id}" "${window_id}")" "${short_id}"

# ---------------------------------------------------------------------------
# 6d. Stash push and pop
# ---------------------------------------------------------------------------
echo "--- 6d. Stash push and pop ---"
# Pop restores the only stash without a picker, so this run's must be the only one.
in_caller stash_ls_before "${agenc_test} stash ls"
check_eq "stash ls before the push exits 0" "$?" "0"
check "no stash exists before the push" text_has "$(cat "${work_dirpath}/stash_ls_before.out" 2>/dev/null)" 'No stashed workspaces'
in_caller stash_push "${agenc_test} stash push --force"
check_eq "stash push --force exits 0" "$?" "0"
check "stash push reports one mission stashed" text_has "$(cat "${work_dirpath}/stash_push.out" 2>/dev/null)" 'Stashed 1 mission'
wait_until 15 not block_exists "${new_pane}"
check "after push the mission block is gone" not block_exists "${new_pane}"
check "after push the window is gone from the caller" not window_in_session "${caller_id}" "${window_id}"
check "after push the window is not in the pool" not window_in_session "${pool_id}" "${window_id}"
wrapper_dead() { ! kill -0 "${new_wpid}" 2>/dev/null; }
wait_until 15 wrapper_dead
check "after push the wrapper process exited" wrapper_dead
check_eq_nonempty "the caller session still exists after the push" "$(session_id_for_label "${caller_label}")" "${caller_id}"
in_caller stash_ls "${agenc_test} stash ls"
check_eq "stash ls exits 0" "$?" "0"
check "stash ls lists one stash with one mission" text_has "$(cat "${work_dirpath}/stash_ls.out" 2>/dev/null)" '[[:space:]]1[[:space:]]*$'
in_caller stash_pop "${agenc_test} stash pop"
check_eq "stash pop exits 0" "$?" "0"
popped_pane_stored() { local p; p="$(mission_pane "${mission_id}")"; [ -n "${p}" ] && [ "${p}" != "${new_pane}" ]; }
wait_until 30 popped_pane_stored
popped_pane="$(mission_pane "${mission_id}")"
check "after pop the stored pane is a new Rex block" text_has "${popped_pane}" '^block:'
check_ne "after pop the block ID differs from the stashed one" "${popped_pane}" "${new_pane}"
check_eq "after pop the block is in the caller session" "$(block_session "${popped_pane}")" "${caller_id}"
popped_window="$(block_window "${popped_pane}")"
popped_wpid_matches() { local w; w="$(wrapper_pid "${mission_id}")"; [ -n "${w}" ] && [ "${w}" != "${new_wpid}" ] && [ "$(block_pid "${popped_pane}")" = "${w}" ]; }
wait_until 30 popped_wpid_matches
popped_wpid="$(wrapper_pid "${mission_id}")"
check_ne "after pop a new wrapper runs" "${popped_wpid}" "${new_wpid}"
check_eq_nonempty "after pop the block's child PID is the new wrapper PID" "$(block_pid "${popped_pane}")" "${popped_wpid}"
popped_label_named() { text_has "$(window_label "${caller_id}" "${popped_window}")" "${short_id}"; }
wait_until 15 popped_label_named
check "after pop the label names the mission (${short_id})" popped_label_named
prefix_is_status() { case "$(status_prefix "${caller_id}" "${popped_window}")" in 🔴|🟡|🟢) return 0 ;; *) return 1 ;; esac; }
wait_until 15 prefix_is_status
check "after pop the label starts with a status emoji ($(status_prefix "${caller_id}" "${popped_window}"))" prefix_is_status
# Section 7 stops the popped mission.
new_pane="${popped_pane}"
window_id="${popped_window}"
new_wpid="${popped_wpid}"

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
