#!/usr/bin/env bash
# Live smoke check of the Rex terminal backend (#5): drives one real mission
# through a real Rex server, end to end, and prints one PASS/FAIL line per
# assertion. Exits non-zero on any FAIL.
#
# Manual tool only. It is NOT part of `make e2e`, because CI has no Rex. The
# normal way to run it is
#
#   make rex-smoke
#
# which builds the binary and runs it through scripts/rex-private-smoke.sh
# against a private, throwaway Rex server whose PATH puts the stand-in claude
# first, then tears the test env down. Run directly, from the repo root after
# `make bin`, it uses whatever Rex server REX_SERVER (or Rex's default) names,
# which must already be running (this script never starts one: every rex call
# passes --autostart=false):
#
#   scripts/rex-smoke.sh
#
# WARNING: run directly, its missions start whatever claude that Rex server's
# blocks find first on PATH. On a developer's own server that is the real
# claude, which starts real Claude Code sessions on their account. Prefer
# `make rex-smoke`, which refuses to run unless a block finds the stand-in.
#
# It uses the isolated test environment (_test-env, created with `make
# test-env` if missing) with terminalBackend: rex, and touches only the three Rex
# sessions labelled with this test env's namespace hash:
#   agenc-<ns>       the caller session (where the user "is")
#   agenc-<ns>-pool  AgenC's pool session (agenc-<ns>-pool-renamed during 6e)
#   agenc-<ns>-other the session the server is restarted from in 6f
# Every other Rex session is left alone. Cleanup kills only those, by the
# ID that carries the exact label. Run `make test-env-clean` afterwards.
#
# The CLI runs inside a block of the caller session through `rex run -s
# <caller>`, so it carries REX_BLOCK exactly as a user's command would.
#
# Sections 7a-7d check the keybindings. `agenc rex inject` writes agenc.lua
# under _test-env/rex (REX_CONFIG points there; under AGENC_TEST_ENV inject
# refuses anything outside the test env and never reloads Rex), and each key's
# action runs through `rex do agenc.lua --action ...`, as Rex runs it for a key
# press. The user's own Rex config and keymap are never touched. A second
# mission runs a stand-in claude that echoes what it reads, so pastes and
# send-keys can be read back with `rex capture`.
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

# bounded SECONDS CMD...: runs CMD, killed by SIGALRM after SECONDS (stock
# macOS has no timeout(1); an alarm survives exec). A cut-off call exits 142
# and is recorded in the timeouts file, and every recorded timeout is a FAIL
# in the summary, so a stalled step can never pass. Only real programs can be
# bounded; shell functions are bounded through the calls they make.
bounded() {
    local secs="${1}" rc; shift
    perl -e '$s = shift @ARGV; alarm $s; exec { $ARGV[0] } @ARGV or die "exec $ARGV[0]: $!\n"' "${secs}" "$@"
    rc=$?
    if [ "${rc}" -eq 142 ]; then
        printf 'timed out after %ss: %s\n' "${secs}" "$*" >> "${timeouts_filepath:-/dev/null}"
    fi
    return "${rc}"
}
# report_timeouts FILE: one FAIL line per timeout recorded in FILE.
report_timeouts() {
    local line
    [ -s "${1}" ] || return 0
    while IFS= read -r line; do fail "${line}"; done < "${1}"
}

rexc() { bounded 30 rex --autostart=false "$@"; }
# agenct runs the test-env CLI with a bound. Server starts and mission
# commands can take a while; none legitimately needs a minute.
agenct() { bounded 60 "${agenc_test}" "$@"; }

session_id_for_label() {
    rexc ls --json | jq -r --arg l "${1}" '.sessions[] | select(.label == $l) | .session_id'
}
block_session() { rexc block inspect "${1}" --json 2>/dev/null | jq -r '.session_id'; }
block_label() { rexc block inspect "${1}" --json 2>/dev/null | jq -r '.block.label'; }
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
    printf '%s' "${2:-}" | agenct mission send claude-update "${mission_id}" "${1}"
}

db_filepath="_test-env/database.sqlite"
mission_pane() { sqlite3 "${db_filepath}" "SELECT IFNULL(tmux_pane, '') FROM missions WHERE id = '${1}'"; }
wrapper_pid() { cat "_test-env/missions/${1}/pid" 2>/dev/null; }

# in_caller NAME CMD: runs CMD with sh in a new block of the caller session and
# waits for it. Its output goes to the file named NAME in the work directory;
# the exit status is CMD's.
in_caller() {
    local out="${work_dirpath}/${1}.out"
    bounded 120 rex --autostart=false run -s "${caller_id}" -c "${repo_dirpath}" --focus=false --wait --json -- \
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
renamed_pool_label="${pool_label}-renamed"
other_label="${caller_label}-other"
work_dirpath="$(mktemp -d "${TMPDIR:-/tmp}/rex-smoke.XXXXXX")"
mission_id=""
mission2_id=""
headless_id=""
tab_mission_id=""
caller_id=""
timeouts_filepath="${work_dirpath}/timeouts"
: > "${timeouts_filepath}"
# Whole-run watchdog, behind the per-call bounds: on expiry it sends TERM to
# this script, whose TERM trap exits through the EXIT trap so cleanup runs,
# then TERMs the script's children so a foreground call it is waiting on
# returns. REX_SMOKE_DEADLINE (seconds) overrides it.
smoke_deadline="${REX_SMOKE_DEADLINE:-900}"
perl -e '($p, $s) = @ARGV; sleep $s; kill "TERM", $p; exec "pkill", "-TERM", "-P", $p' "$$" "${smoke_deadline}" &
watchdog_pid=$!
on_watchdog() {
    trap - TERM
    fail "the smoke ran past its ${smoke_deadline}s watchdog"
    report_timeouts "${timeouts_filepath}"
    echo "rex-smoke: ${passed} passed, ${failed} failed"
    exit 1
}
trap on_watchdog TERM

# Self-test of the bound: a stalled call is cut off, recorded, and reported
# as a FAIL. It writes to its own file, so the real run's tally is untouched.
selftest_filepath="${work_dirpath}/selftest-timeouts"
timeouts_filepath="${selftest_filepath}" bounded 1 sleep 30
check_eq "self-test: a stalled call is cut off at its bound (exit 142)" "$?" "142"
check "self-test: the cut-off is recorded with its command" text_has "$(cat "${selftest_filepath}")" '^timed out after 1s: sleep 30$'
selftest_report="$(passed=0; failed=0; report_timeouts "${selftest_filepath}"; echo "failed=${failed}")"
check "self-test: a recorded timeout is reported as FAIL" text_has "${selftest_report}" '^FAIL: timed out after 1s: sleep 30$'
check "self-test: a recorded timeout counts as a failure" text_has "${selftest_report}" '^failed=1$'

echo "Namespace: ${ns} (caller '${caller_label}', pool '${pool_label}')"
echo "--- rex ls before ---"
rexc ls

cleanup() {
    echo "--- Cleanup ---"
    # The summary has already counted the run's timeouts.
    timeouts_filepath="${timeouts_filepath}.cleanup"
    local m
    for m in "${mission_id}" "${mission2_id}" "${headless_id}" "${tab_mission_id}"; do
        [ -n "${m}" ] && { agenct mission stop "${m}" >/dev/null 2>&1 || true; }
    done
    # Side Draft deliberately keeps its draft file; this run's mission is new,
    # so the files named after its short ID are ours to remove.
    if [ -n "${short2:-}" ]; then rm -f "${TMPDIR:-/tmp}"/agenc-draft-"${short2}"-*.md; fi
    agenct server stop >/dev/null 2>&1 || true
    local label id
    for label in "${caller_label}" "${pool_label}" "${renamed_pool_label}" "${other_label}"; do
        for id in $(session_id_for_label "${label}"); do
            rexc kill "${id}" >/dev/null && echo "killed Rex session ${label} (${id})"
        done
    done
    kill "${watchdog_pid}" 2>/dev/null
    # Timeouts in cleanup itself come after the summary; still show them.
    local before_cleanup="${failed}"
    report_timeouts "${timeouts_filepath}.cleanup"
    [ "${failed}" -eq "${before_cleanup}" ] || echo "rex-smoke: cleanup had $((failed - before_cleanup)) timeouts"
    rm -rf "${work_dirpath}"
    echo "--- rex ls after ---"
    rexc ls
}
trap cleanup EXIT

# Leftovers from an earlier run carry this namespace's labels, so they are ours.
for label in "${caller_label}" "${pool_label}" "${renamed_pool_label}" "${other_label}"; do
    for id in $(session_id_for_label "${label}"); do
        rexc kill "${id}" >/dev/null && echo "removed leftover Rex session ${label} (${id})"
    done
done

# A stand-in claude, so the checks below can read what reaches a mission's
# block: it echoes every byte it reads, one read per line, printable ASCII as
# itself and anything else as <hh>. Its one copy lives in scripts/testdata;
# scripts/rex-private-smoke.sh puts the same file on its Rex server's PATH.
fakebin_dirpath="${work_dirpath}/fakebin"
mkdir -p "${fakebin_dirpath}"
cp "${script_dirpath}/testdata/rex-standin-claude" "${fakebin_dirpath}/claude"
chmod +x "${fakebin_dirpath}/claude"
standin_claude_filepath="${fakebin_dirpath}/claude"

# The server refuses a mission when it cannot resolve claude, and pins the
# exact path it resolved for the wrapper. So the server, not only the Rex
# block, must find the stand-in on every start this script makes, including
# the auto-starts in 6b and 6c, which do not carry a PATH prefix.
# claudeBinary in the test env's config does that until 7b, which drops it to
# show the pin itself reaches the wrapper. AGENC_CLAUDE_BIN would outrank
# every source, so none is inherited.
unset AGENC_CLAUDE_BIN

# The server reads terminalBackend at start, so stop it before switching.
agenct server stop >/dev/null 2>&1 || true
agenct config set terminalBackend rex >/dev/null
agenct config set claudeBinary "${standin_claude_filepath}" >/dev/null
check_eq "test env's claudeBinary is the stand-in" "$(agenct config get claudeBinary)" "${standin_claude_filepath}"
log_filepath="_test-env/server/server.log"
run_log_start="$(cat "${log_filepath}" 2>/dev/null | wc -l | tr -d ' ')"
agenct server start >/dev/null
check_eq "test env uses the rex backend" "$(agenct config get terminalBackend)" "rex"

# ---------------------------------------------------------------------------
# 1. Caller session
# ---------------------------------------------------------------------------
echo "--- 1. Caller session ---"
caller_id="$(rexc new "${caller_label}" --json | jq -r '.session_id')"
check_ne "rex new created the caller session" "${caller_id}" "null"
[ -n "${caller_id}" ] && [ "${caller_id}" != "null" ] || { echo "rex-smoke: cannot continue without a caller session"; exit 1; }
# The caller's own shell, a block with no mission behind it (section 7b).
caller_shell_block="$(rexc block ls -s "${caller_id}" --json | jq -r '.blocks[0].block_id')"
check "the caller session has a plain shell block" text_has "${caller_shell_block}" '^block:'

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
check_eq "the mission's block is labelled Mission Claude ${short_id}" "$(block_label "${pane}")" "Mission Claude ${short_id}"
wpid_written() { [ -n "$(wrapper_pid "${mission_id}")" ]; }
wait_until 15 wpid_written
wpid="$(wrapper_pid "${mission_id}")"
pid="$(block_pid "${pane}")"
check_eq_nonempty "block's child PID is the wrapper PID" "${pid}" "${wpid}"
check_eq "block's child process is agenc" "$(block_proc_name "${pane}")" "agenc"
check "block's child runs 'mission resume --run-wrapper'" text_has "$(ps -o command= -p "${pid}" 2>/dev/null)" "mission resume --run-wrapper ${mission_id}"
# wrapper_child_runs WRAPPER_PID PATH: the wrapper's claude child runs from
# exactly PATH. macOS hides another process's environment, so this reads the
# child's command line (the stand-in is a perl script: perl PATH ...).
wrapper_child_runs() {
    local cmds
    cmds="$(ps -A -o ppid= -o command= 2>/dev/null | awk -v p="${1}" '$1 == p')"
    case "${cmds}" in *"${2}"*) return 0 ;; esac
    return 1
}
# Config is honoured: claudeBinary names the stand-in, so that is what runs.
# This cannot tell the server's pin from the wrapper reading config itself;
# 7b drops claudeBinary to check the pin.
wait_until 15 wrapper_child_runs "${wpid}" "${standin_claude_filepath}"
check "the wrapper runs the claudeBinary stand-in (config is honoured)" wrapper_child_runs "${wpid}" "${standin_claude_filepath}"

# ---------------------------------------------------------------------------
# 4. Detach: back to the pool, same process
# ---------------------------------------------------------------------------
echo "--- 4. Detach ---"
pool_id="$(session_id_for_label "${pool_label}")"
check_ne "pool session exists" "${pool_id}" ""
# While Rex runs but cannot be reached, a detach must fail and say so, not
# claim a success that moved nothing. Only the private runner names a socket it
# is safe to close off.
if [ -n "${REX_SMOKE_PRIVATE_SOCKET:-}" ]; then
    socket_mode="$(stat -f %Lp "${REX_SMOKE_PRIVATE_SOCKET}")"
    chmod 000 "${REX_SMOKE_PRIVATE_SOCKET}"
    unreachable_out="$(AGENC_CALLING_SESSION_NAME="${caller_label}" agenct mission detach "${short_id}" 2>&1)"
    unreachable_rc=$?
    chmod "${socket_mode}" "${REX_SMOKE_PRIVATE_SOCKET}"
    check_eq "mission detach exits 1 when Rex cannot be reached" "${unreachable_rc}" "1"
    check "it says it could not ask the terminal" text_has "${unreachable_out}" 'could not ask the terminal'
    check_eq_nonempty "the block stayed in the caller session" "$(block_session "${pane}")" "${caller_id}"
fi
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
agenct server stop >/dev/null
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
agenct mission ls >/dev/null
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
agenct server stop >/dev/null
check "server stopped for the status restart" not server_running
# The wrapper's status-changed notify fails here, with no server to take it.
hook UserPromptSubmit
agenct mission ls >/dev/null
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
# 6e. A renamed pool is still the pool, also after an AgenC server restart
# ---------------------------------------------------------------------------
echo "--- 6e. Renamed pool ---"
rexc session rename "${pool_id}" "${renamed_pool_label}" >/dev/null
check_eq "the pool session is renamed" "$(session_id_for_label "${renamed_pool_label}")" "${pool_id}"
# The restarted server knows the pool only from the ID it recorded.
agenct server stop >/dev/null
check "server stopped with the pool renamed" not server_running
headless_out="$(agenct mission new --blank --headless --no-focus 2>&1)"
check_eq "headless mission new exits 0" "$?" "0"
headless_short_id="$(printf '%s\n' "${headless_out}" | sed -n 's/^Created mission: \([0-9a-f]*\).*/\1/p' | head -1)"
check_ne "headless mission new printed a short ID" "${headless_short_id}" ""
headless_id="$(sqlite3 "${db_filepath}" "SELECT id FROM missions WHERE short_id = '${headless_short_id}'")"
headless_pane_stored() { [ -n "$(mission_pane "${headless_id}")" ]; }
wait_until 15 headless_pane_stored
check_eq_nonempty "the new mission's window is in the renamed pool" "$(block_session "$(mission_pane "${headless_id}")")" "${pool_id}"
in_caller detach_renamed "${agenc_test} mission detach ${short_id}"
check_eq "mission detach exits 0 with the pool renamed" "$?" "0"
check_eq "the detached window is in the renamed pool" "$(block_session "${new_pane}")" "${pool_id}"
check_eq "no second pool was created" "$(session_id_for_label "${pool_label}")" ""
in_caller attach_renamed "${agenc_test} mission attach ${short_id}"
check_eq "after attach the block is back in the caller" "$(block_session "${new_pane}")" "${caller_id}"
agenct mission stop "${headless_short_id}" >/dev/null
check_eq "the headless mission stops" "$?" "0"
rexc session rename "${pool_id}" "${pool_label}" >/dev/null
check_eq "the pool has its own label again" "$(session_id_for_label "${pool_label}")" "${pool_id}"

# ---------------------------------------------------------------------------
# 6f. A server restarted from a tab still sees every session
# ---------------------------------------------------------------------------
echo "--- 6f. Server restarted from a tab ---"
# The server inherits the environment of the tab `agenc server restart` runs
# in. The restart is typed into the shell of a tab that stays open, because
# Rex stops limiting lookups to REX_BLOCK's session once that block is gone:
# `rex run --wait`, whose block ends with its command, would hide the failure.
other_id="$(rexc new "${other_label}" --json | jq -r '.session_id')"
other_block="$(rexc block ls -s "${other_id}" --json | jq -r '.blocks[0].block_id')"
check "the other session has a shell block" text_has "${other_block}" '^block:'
restart_filepath="${work_dirpath}/tab_restart.out"
rexc send -b "${other_block}" -- "cd '${repo_dirpath}' && { echo REX_BLOCK=\$REX_BLOCK; ${agenc_test} server restart; echo restart=\$?; } > '${restart_filepath}' 2>&1" >/dev/null
rexc send-key -b "${other_block}" enter >/dev/null
tab_restarted() { text_has "$(cat "${restart_filepath}" 2>/dev/null)" '^restart='; }
wait_until 40 tab_restarted
check "server restart typed into the tab exits 0" text_has "$(cat "${restart_filepath}" 2>/dev/null)" '^restart=0$'
check "the restart ran in the other session's tab" text_has "$(cat "${restart_filepath}" 2>/dev/null)" "^REX_BLOCK=${other_block}$"
# Control: the rex CLI, given that tab, cannot find a block in the caller
# session. If a later Rex drops that limit, this section proves nothing.
check "control: rex finds the caller's block with no tab named" block_exists "${caller_shell_block}"
REX_BLOCK="${other_block}" check "control: rex called from that tab does not" not block_exists "${caller_shell_block}"
in_caller new_after_tab_restart "${agenc_test} mission new --blank"
check_eq "mission new exits 0 after the restart from a tab" "$?" "0"
tab_out="$(cat "${work_dirpath}/new_after_tab_restart.out" 2>/dev/null)"
check "it says the mission is shown in the caller's session" text_has "${tab_out}" 'shown in your current session$'
tab_short_id="$(printf '%s\n' "${tab_out}" | sed -n 's/^Created mission: \([0-9a-f]*\).*/\1/p' | head -1)"
tab_mission_id="$(sqlite3 "${db_filepath}" "SELECT id FROM missions WHERE short_id = '${tab_short_id}'")"
check_ne "the mission is in the database" "${tab_mission_id}" ""
check_eq_nonempty "the new mission opened in the caller session" "$(block_session "$(mission_pane "${tab_mission_id}")")" "${caller_id}"
agenct mission stop "${tab_short_id}" >/dev/null
check_eq "that mission stops" "$?" "0"
rexc kill "${other_id}" >/dev/null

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

# ---------------------------------------------------------------------------
# 7a. Generated config: rex inject into the test env, never the user's config
# ---------------------------------------------------------------------------
echo "--- 7a. Generated config ---"
test_env_dirpath="$(cd _test-env && pwd -P)"
rex_config_filepath="${test_env_dirpath}/rex/init.lua"
agenc_lua_filepath="${test_env_dirpath}/rex/agenc.lua"
keymap_generation() { rexc keymap --json | jq -r '.config.generation'; }
generation_before="$(keymap_generation)"
# A stand-in EDITOR for Side Draft (section 7b). Inject runs with its
# directory first on PATH and EDITOR set to its bare name, as a user's shell
# would have them, so the draft check proves both that EDITOR travels and that
# its name is resolved against that PATH: a Rex split's login PATH does not
# hold this directory. It records how it was called, waits for the go file,
# writes the go file's text into the file it was given, and exits.
editor_dirpath="$(mkdir -p "${work_dirpath}/editorbin" && cd "${work_dirpath}/editorbin" && pwd -P)"
editor_filepath="${editor_dirpath}/agenc-smoke-editor"
cat > "${editor_filepath}" <<'SH'
#!/bin/sh
dir="$(cd "$(dirname "$0")" && pwd -P)"
printf '%s\n' "$0" > "${dir}/argv0"
printf '%s\n' "$@" > "${dir}/args"
i=0
while [ ! -f "${dir}/go" ]; do
    i=$((i + 1))
    [ "${i}" -le 600 ] || exit 1
    sleep 0.1
done
for last in "$@"; do :; done
cat "${dir}/go" > "${last}"
SH
chmod +x "${editor_filepath}"
inject_out="$(PATH="${editor_dirpath}:${PATH}" EDITOR=agenc-smoke-editor REX_CONFIG="${rex_config_filepath}" agenct rex inject 2>&1)"
check_eq "rex inject into the test env exits 0" "$?" "0"
check "inject wrote agenc.lua in the test env" text_has "${inject_out}" "${agenc_lua_filepath}"
check "inject did not reload Rex" text_has "${inject_out}" '^Did not reload Rex: AGENC_TEST_ENV is set'
check "agenc.lua carries the EDITOR inject ran with" text_has "$(cat "${agenc_lua_filepath}")" '^local env = \{PATH = "'"${editor_dirpath}"':.*, EDITOR = "agenc-smoke-editor"\}$'
check_eq_nonempty "the Rex server's config generation is unchanged" "$(keymap_generation)" "${generation_before}"
# agenc_binding_count JSON: how many of a keymap's bindings come from
# agenc.lua. It fails, printing nothing, unless .bindings is an array, so a
# missing or renamed field cannot read as "no AgenC binding".
agenc_binding_count() {
    printf '%s' "${1}" | jq -r 'if (.bindings | type) == "array"
        then [.bindings[] | select((.source // "") | startswith("agenc.lua"))] | length
        else error("keymap has no bindings array") end' 2>/dev/null
}
check_eq "control: the probe counts a binding from agenc.lua" "$(agenc_binding_count '{"bindings":[{"source":"agenc.lua:110"},{"source":"init.lua:3"}]}')" "1"
check_eq "control: the probe gives nothing without a bindings array" "$(agenc_binding_count '{"config":{}}')" ""
check_eq "rex keymap shows no AgenC binding" "$(agenc_binding_count "$(rexc keymap --json)")" "0"
check_out="$(rexc config check "${agenc_lua_filepath}" --json)"
check_eq "rex config check on agenc.lua exits 0" "$?" "0"
check_eq "rex config check reports no diagnostics" "$(printf '%s' "${check_out}" | jq '.diagnostics | length')" "0"
check_eq "rex config check reports 2 actions" "$(printf '%s' "${check_out}" | jq '.actions | length')" "2"
check_eq "both actions' source is agenc.lua" "$(printf '%s' "${check_out}" | jq -r '[.actions[].source | select(startswith("agenc.lua:"))] | length')" "2"
# Positive control: the same file with a stray quote must fail the same check.
mkdir -p "${work_dirpath}/broken"
{ cat "${agenc_lua_filepath}"; echo '"'; } > "${work_dirpath}/broken/agenc.lua"
broken_out="$(rexc config check "${work_dirpath}/broken/agenc.lua" --json 2>/dev/null)"
check_eq "rex config check fails on a broken copy (exit 1)" "$?" "1"
check "the broken copy's diagnostic is an error" text_has "$(printf '%s' "${broken_out}" | jq -r '.diagnostics[].severity')" '^error$'

# ---------------------------------------------------------------------------
# 7b. Each key's action, through rex do, from a running mission's block
# ---------------------------------------------------------------------------
echo "--- 7b. Keybinding actions ---"
# Under Rex the mission's wrapper runs in a Rex block, whose PATH Rex builds
# from the system login PATH and the Rex server's own PATH, never from the
# AgenC server's. The wrapper does not search that PATH for claude: the server
# pins the path its own preflight resolved, in AGENC_CLAUDE_BIN on the
# wrapper's start command. To show the pin is what reaches the wrapper,
# claudeBinary is dropped and the server restarted with only its PATH naming
# the fakebin stand-in (shellPathMode off keeps that PATH as given). Without
# the pin the wrapper would find the other copy, the one
# scripts/rex-private-smoke.sh puts on the Rex server's PATH, at a different
# path. Nothing after this restarts the server, so neither setting is put back.
# The fakebin copy announces itself, so the window shows which copy ran; the
# copy on the Rex server's PATH prints the plain ready line. A process probe
# cannot do this, because the stand-in may already have exited when it looks.
sed 's/RAWCAT READY/RAWCAT READY PINNED/' "${script_dirpath}/testdata/rex-standin-claude" > "${standin_claude_filepath}"
chmod +x "${standin_claude_filepath}"
agenct config unset claudeBinary >/dev/null
agenct config set shellPathMode off >/dev/null
check_eq "claudeBinary is unset for the pin check" "$(agenct config get claudeBinary)" "unset"
agenct server stop >/dev/null
PATH="${fakebin_dirpath}:${PATH}" agenct server start >/dev/null
check "server restarted with the stand-in claude on its PATH only" server_running
in_caller new2 "${agenc_test} mission new --blank"
check_eq "second mission new exits 0" "$?" "0"
short2="$(sed -n 's/^Created mission: \([0-9a-f]*\).*/\1/p' "${work_dirpath}/new2.out" | head -1)"
mission2_id="$(sqlite3 "${db_filepath}" "SELECT id FROM missions WHERE short_id = '${short2}'")"
check_ne "the second mission is in the database" "${mission2_id}" ""
[ -n "${mission2_id}" ] || { echo "rex-smoke: cannot continue without a second mission"; cat "${work_dirpath}/new2.out"; exit 1; }
pane2_stored() { [ -n "$(mission_pane "${mission2_id}")" ]; }
wait_until 15 pane2_stored
pane2="$(mission_pane "${mission2_id}")"
window2="$(block_window "${pane2}")"
check_eq "the second mission's block is in the caller" "$(block_session "${pane2}")" "${caller_id}"
capture() { rexc capture -b "${1}" --trim --unwrap 2>/dev/null; }
stand_in_ready() { text_has "$(capture "${pane2}")" 'RAWCAT READY'; }
wait_until 15 stand_in_ready
check "the mission's block runs the stand-in claude" stand_in_ready
check "the second mission runs the fakebin copy the server pinned, not the Rex PATH copy" text_has "$(capture "${pane2}")" 'RAWCAT READY PINNED'

window_blocks() { rexc window inspect "${1}" --json 2>/dev/null | jq -r '.layers[].blocks[].block_id'; }
floating_block() { rexc window inspect "${1}" --json 2>/dev/null | jq -r '.layers[] | select(.kind == "floating") | .blocks[].block_id'; }
has_floating() { [ -n "$(floating_block "${1}")" ]; }
# new_block WINDOW BEFORE: a block of WINDOW not in the list BEFORE.
new_block() { window_blocks "${1}" | grep -vxF -f <(printf '%s\n' "${2}") | head -1; }
block_cwd() { rexc block call -b "${1}" process 2>/dev/null | jq -r '.foreground.cwd // empty'; }
# rex_do NAME COMMAND BLOCK: runs agenc_run as the key would, in the caller
# session with BLOCK focused. stderr goes to NAME.err in the work directory.
rex_do() {
    rexc do "${agenc_lua_filepath}" --action agenc_run "command=${2}" -s "${caller_id}" -b "${3}" \
        >/dev/null 2>"${work_dirpath}/${1}.err"
}

# sideShell: a shell split beside the mission, in its agent directory.
before="$(window_blocks "${window2}")"
rex_do side_shell sideShell "${pane2}"
check_eq "sideShell exits 0" "$?" "0"
side_appeared() { [ -n "$(new_block "${window2}" "${before}")" ]; }
wait_until 5 side_appeared
side_block="$(new_block "${window2}" "${before}")"
check "sideShell made a new block in the mission's window" text_has "${side_block}" '^block:'
mission2_agent_dirpath="$(cd "_test-env/missions/${mission2_id}/agent" && pwd -P)"
side_in_agent_dir() { [ "$(block_cwd "${side_block}")" = "${mission2_agent_dirpath}" ]; }
wait_until 5 side_in_agent_dir
check_eq_nonempty "the side shell's directory is the mission's agent directory" "$(block_cwd "${side_block}")" "${mission2_agent_dirpath}"
check "the side shell's block does not carry the mission label" not text_has "$(block_label "${side_block}")" 'Mission Claude'
rexc block close "${side_block}" >/dev/null 2>&1

# draft: a split running agenc mission draft; the saved text is pasted into
# the mission's block. Its editor is the stand-in from 7a, named by the bare
# EDITOR inject captured. The split's login PATH does not hold the stand-in,
# so it runs only if dispatch resolved the name to its absolute path.
check "control: a block's login PATH does not find the stand-in editor" not in_caller editor_path 'command -v agenc-smoke-editor'
before="$(window_blocks "${window2}")"
rex_do draft draft "${pane2}"
check_eq "draft exits 0" "$?" "0"
wait_until 5 side_appeared
draft_block="$(new_block "${window2}" "${before}")"
check "draft made a new block in the mission's window" text_has "${draft_block}" '^block:'
check_eq "the draft block's process is agenc" "$(block_proc_name "${draft_block}")" "agenc"
editor_ran() { [ -s "${editor_dirpath}/args" ]; }
wait_until 10 editor_ran
check_eq_nonempty "the draft ran the stand-in editor by its resolved path" "$(cat "${editor_dirpath}/argv0" 2>/dev/null)" "${editor_filepath}"
draft_args="$(cat "${editor_dirpath}/args" 2>/dev/null)"
check "the editor's one argument is this mission's draft file" text_has "${draft_args}" "^/.*/agenc-draft-${short2}-[^/]*\.md$"
check_eq "the editor was given exactly one argument" "$(printf '%s\n' "${draft_args}" | wc -l | tr -d ' ')" "1"
draft_text="agenc smoke draft ${short2}"
check "the mission block lacks the draft text before saving" not text_has "$(capture "${pane2}")" "${draft_text}"
printf '%s\n' "${draft_text}" > "${editor_dirpath}/go"
draft_pasted() { text_has "$(capture "${pane2}")" "${draft_text}"; }
wait_until 10 draft_pasted
check "the draft text arrived in the mission's block" draft_pasted
wait_until 10 not block_exists "${draft_block}"
check "the draft block closed after the paste" not block_exists "${draft_block}"

# Layers: a floating layer over the mission's window shows the picker or
# prompt within 5 s, and escape closes it. Rename needs a session to rename;
# the stand-in claude writes none, so the test gives it one.
session2_id="$(uuidgen | tr 'A-Z' 'a-z')"
sqlite3 "${db_filepath}" "INSERT INTO sessions (id, short_id, mission_id, created_at, updated_at) VALUES ('${session2_id}', '${session2_id:0:8}', '${mission2_id}', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))"
layer_step() {
    local name="${1}" prompt="${2}" layer
    rex_do "${name}" "${name}" "${pane2}"
    check_eq "${name} exits 0" "$?" "0"
    wait_until 5 has_floating "${window2}"
    check "${name} opened a floating layer in the mission's window" has_floating "${window2}"
    layer="$(floating_block "${window2}")"
    layer_prompt() { text_has "$(capture "${layer}")" "${prompt}"; }
    wait_until 5 layer_prompt
    check "${name}'s layer shows '${prompt}' within 5 s" layer_prompt
    rexc send-key -b "${layer}" escape >/dev/null
    wait_until 5 not has_floating "${window2}"
    check "escape closes ${name}'s layer" not has_floating "${window2}"
    if has_floating "${window2}"; then rexc block close "${layer}" >/dev/null 2>&1; fi
}
layer_step showNotifications 'Notification Center >'
# switchMission is native now (#92), so this reaches the fzf layer only
# because rex.ui.pick answers unsupported or no_client: true on this private
# smoke server, which has no app connected to show the picker.
layer_step switchMission 'Search missions:'
layer_step renameSession 'New title'

# quickClaude creates a mission synchronously and prints where it landed: the
# window_id in that JSON must be a window of the caller session. This is the
# location the Lua queues session.select for.
create_out="$(bounded 60 "${agenc_test}" rex dispatch --block "${caller_shell_block}" --session "${caller_id}" -- quickClaude 2>"${work_dirpath}/create.err")"
check_eq "quickClaude dispatch exits 0" "$?" "0"
create_window="$(printf '%s' "${create_out}" | jq -r '.window_id // empty' 2>/dev/null)"
check_ne "quickClaude printed a window_id" "${create_window}" ""
# tab_place WINDOW: its place in the caller session's tab order, from 1. The Lua
# goes to a tab on another server by this number (#147).
tab_place() { rexc window ls -s "${caller_id}" --json 2>/dev/null | jq -r --arg w "${1}" '[.windows[].window_id] | index($w) + 1'; }
check_eq_nonempty "quickClaude printed the tab's place" "$(printf '%s' "${create_out}" | jq -r '.tab_index // empty' 2>/dev/null)" "$(tab_place "${create_window}")"
check_eq_nonempty "the reported window is listed in the caller session" "$(rexc window ls -s "${caller_id}" --json 2>/dev/null | jq -r --arg w "${create_window}" '.windows[] | select(.window_id == $w) | .window_id')" "${create_window}"

# detachMission: the mission's window leaves the caller session.
rex_do detach detachMission "${pane2}"
check_eq "detachMission exits 0" "$?" "0"
wait_until 15 not window_in_session "${caller_id}" "${window2}"
check "detachMission took the mission's window out of the caller" not window_in_session "${caller_id}" "${window2}"

# Pressed again, now in the pool, it has nowhere to move the window: the person
# must see why, and the window must stay (#142).
detach_pool_id="$(block_session "${pane2}")"
rexc do "${agenc_lua_filepath}" --action agenc_run command=detachMission -s "${detach_pool_id}" -b "${pane2}" \
    >/dev/null 2>"${work_dirpath}/detach_in_pool.err"
check_eq "detachMission pressed in the pool exits 1" "$?" "1"
check "it says the mission is already in the pool" text_has "$(cat "${work_dirpath}/detach_in_pool.err")" 'already in the pool session'
check_eq_nonempty "the mission's window stayed in the pool" "$(block_session "${pane2}")" "${detach_pool_id}"

# Attach Mission (#92): agenc rex attach-mission, as the generated Lua runs it,
# attaches the detached mission into the calling block's session and prints
# where its tab landed. The window_id must be the mission's own window, now
# listed in the caller session: the location the Lua queues session.select for.
attach_out="$(bounded 60 "${agenc_test}" rex attach-mission --block "${caller_shell_block}" --session "${caller_id}" -- "${short2}" 2>"${work_dirpath}/attach_mission.err")"
check_eq "rex attach-mission exits 0" "$?" "0"
attach_window="$(printf '%s' "${attach_out}" | jq -r '.window_id // empty' 2>/dev/null)"
attach_session="$(printf '%s' "${attach_out}" | jq -r '.session_id // empty' 2>/dev/null)"
check_ne "rex attach-mission printed a window_id" "${attach_window}" ""
check_eq_nonempty "the attach reported the caller session" "${attach_session}" "${caller_id}"
check_eq_nonempty "the attach reported the mission's own window" "${attach_window}" "$(block_window "${pane2}")"
# rex window move keeps a window's ID, so the attach reports the same window
# the mission had before 7b's detach.
check_eq_nonempty "the attached window keeps its ID across detach and attach" "${attach_window}" "${window2}"
check_eq_nonempty "the attach reported the tab's place" "$(printf '%s' "${attach_out}" | jq -r '.tab_index // empty' 2>/dev/null)" "$(tab_place "${attach_window}")"
check_eq_nonempty "the attached window is listed in the caller session" "$(rexc window ls -s "${caller_id}" --json 2>/dev/null | jq -r --arg w "${attach_window}" '.windows[] | select(.window_id == $w) | .window_id')" "${attach_window}"

# From a block with no mission, a mission key fails and says why.
rex_do no_mission sideShell "${caller_shell_block}"
check_eq "sideShell from a plain shell exits 1" "$?" "1"
check "its stderr says there is no mission" text_has "$(cat "${work_dirpath}/no_mission.err")" 'No AgenC mission in this pane'

# A session on another Rex server (#141). This script has one server, so a copy
# of agenc.lua with its on_remote tests forced true stands in for the second
# Mac: the command, its exit status and its output go through the hidden block
# as they would there. Choosing the other server, and the app moving to a tab
# on it, need two Macs and are not covered.
remote_lua_filepath="${work_dirpath}/agenc-remote.lua"
sed 's/^  if on_remote(ctx) then$/  if true then/' "${agenc_lua_filepath}" > "${remote_lua_filepath}"
check_eq "control: both branches of the copy are forced" "$(diff "${agenc_lua_filepath}" "${remote_lua_filepath}" | grep -c '^>')" "2"
remote_do() {
    rexc do "${remote_lua_filepath}" --action agenc_run "command=${2}" -s "${caller_id}" -b "${3}" \
        >/dev/null 2>"${work_dirpath}/${1}.err"
}
all_blocks() { rexc block ls -A -q --short=false 2>/dev/null | sort -u; }
caller_windows() { rexc window ls -s "${caller_id}" --json 2>/dev/null | jq -r '.windows[].window_id' | sort; }
blocks_before="$(all_blocks)"
check "control: the block list holds the caller's block" text_has "${blocks_before}" "${caller_shell_block}"
remote_do remote_fail sideShell "${caller_shell_block}"
check_eq "a failing command on the session's host exits 1" "$?" "1"
check "its reason reaches the person" text_has "$(cat "${work_dirpath}/remote_fail.err")" 'No AgenC mission in this pane'
check_eq "a failed command leaves no hidden block" "$(all_blocks)" "${blocks_before}"
windows_before="$(caller_windows)"
remote_do remote_create quickClaude "${caller_shell_block}"
check_eq "quickClaude on the session's host exits 0" "$?" "0"
check_eq "quickClaude opened one tab in the caller session" "$(comm -13 <(printf '%s\n' "${windows_before}") <(caller_windows) | grep -c '^window:')" "1"
check_eq "a create leaves only the mission's own block" "$(comm -13 <(printf '%s\n' "${blocks_before}") <(all_blocks) | grep -c '^block:')" "1"

# ---------------------------------------------------------------------------
# 7c. send-keys reaches the block as the right bytes
# ---------------------------------------------------------------------------
echo "--- 7c. send-keys ---"
cr_lines() { capture "${pane2}" | grep -cxE '<0d> *'; }
crs_before="$(cr_lines)"
agenct mission send-keys "${short2}" C-m >/dev/null
check_eq "send-keys C-m exits 0" "$?" "0"
one_more_cr() { [ "$(cr_lines)" -eq $((crs_before + 1)) ]; }
wait_until 5 one_more_cr
check "C-m reached the block as one \\r" one_more_cr
capture_before="$(capture "${pane2}")"
agenct mission send-keys "${short2}" "C-'" >/dev/null 2>&1
check_eq "send-keys C-' exits 1" "$?" "1"
sleep 1
check_eq "C-' sent nothing (the capture is unchanged)" "$(capture "${pane2}")" "${capture_before}"

# ---------------------------------------------------------------------------
# 7d. The palette falls back to an fzf layer when Rex cannot show its picker
# ---------------------------------------------------------------------------
echo "--- 7d. Palette fallback layer ---"
# Run through `rex do`, rex.ui.pick answers "unsupported" because the CLI
# client cannot show prompts; the palette action then opens `agenc rex palette`
# in a layer. (Rex for iOS 1.0.2 shows the native picker instead.)
# 7b's detachMission moved the mission's block to the pool and its
# attach-mission brought it back, so the session is wherever the block is now.
palette_do() {
    bounded 60 rex --autostart=false do "${agenc_lua_filepath}" --action agenc_palette -s "$(block_session "${pane2}")" -b "${pane2}" \
        >/dev/null 2>"${work_dirpath}/palette_do.err"
}
# Probe: what does rex.ui.pick answer here? A prompt-capable app would take
# the pick, and the fallback would never run.
cat > "${work_dirpath}/pick-probe.lua" <<'LUA'
rex.action{
  name = "pick_probe",
  title = "pick probe",
  run = function(ctx, args)
    local choice, why = rex.ui.pick{title = "probe", items = {{id = "a", title = "a"}}, timeout = 3}
    error("PICKWHY=" .. tostring(why or "answered"), 0)
  end,
}
LUA
bounded 30 rex --autostart=false do "${work_dirpath}/pick-probe.lua" --action pick_probe -s "$(block_session "${pane2}")" -b "${pane2}" \
    >/dev/null 2>"${work_dirpath}/pick_probe.err"
pick_why="$(sed -n 's/.*PICKWHY=\([a-z_]*\).*/\1/p' "${work_dirpath}/pick_probe.err" | head -1)"
check_ne "the rex.ui.pick probe ran and answered a reason" "${pick_why}" ""
if [ "${pick_why}" != "unsupported" ] && [ "${pick_why}" != "no_client" ]; then
    echo "SKIP: 7d: rex.ui.pick answered '${pick_why}', so a connected Rex app can show prompts and takes the pick before the fallback"
    pick_fallback_applies=0
else
    pick_fallback_applies=1
fi
if [ "${pick_fallback_applies}" -eq 1 ]; then
before="$(window_blocks "${window2}")"
palette_do
palette_status="$?"
check_eq "agenc_palette exits 0" "${palette_status}" "0"
[ "${palette_status}" -eq 0 ] || echo "INFO: palette_do stderr: $(cat "${work_dirpath}/palette_do.err")"
wait_until 10 has_floating "${window2}"
check "agenc_palette opened a floating layer in the mission's window" has_floating "${window2}"
palette_layer="$(floating_block "${window2}")"
palette_shows() { text_has "$(capture "${palette_layer}")" 'Side Shell'; }
wait_until 10 palette_shows
check "the layer lists the palette (Side Shell)" palette_shows
check "the layer's key column has no tmux 'prefix'" not text_has "$(capture "${palette_layer}")" 'prefix'
echo "INFO: palette layer capture:"; capture "${palette_layer}" | head -12 | sed 's/^/INFO:   /'
# Where the layer's process runs: its HOME and whether stdin is a terminal.
layer_pid="$(block_pid "${palette_layer}")"
echo "INFO: layer process pid=${layer_pid} tty='$(ps -o tty= -p "${layer_pid}" 2>/dev/null | tr -d ' ')'"
echo "INFO: layer HOME='$(ps eww -o command= -p "${layer_pid}" 2>/dev/null | tr ' ' '\n' | sed -n 's/^HOME=//p' | head -1)'"
rexc send -b "${palette_layer}" -- "Side Shell" >/dev/null
sleep 0.5
rexc send-key -b "${palette_layer}" enter >/dev/null
wait_until 10 not has_floating "${window2}"
check "choosing Side Shell closes the layer" not has_floating "${window2}"
side_appeared() { [ -n "$(new_block "${window2}" "${before}")" ]; }
wait_until 10 side_appeared
side_block="$(new_block "${window2}" "${before}")"
check "choosing Side Shell made a split in the mission's window" text_has "${side_block}" '^block:'
wait_until 10 side_in_agent_dir
check_eq_nonempty "the split's directory is the mission's agent directory (the caller's block reached dispatch)" "$(block_cwd "${side_block}")" "${mission2_agent_dirpath}"
rexc block close "${side_block}" >/dev/null 2>&1
if has_floating "${window2}"; then rexc block close "$(floating_block "${window2}")" >/dev/null 2>&1; fi

# Escape closes the layer and dispatches nothing.
before="$(window_blocks "${window2}")"
palette_do
check_eq "agenc_palette exits 0 the second time" "$?" "0"
wait_until 10 has_floating "${window2}"
palette_layer="$(floating_block "${window2}")"
wait_until 10 palette_shows
check "the second layer opened" has_floating "${window2}"
check "the second layer lists Side Shell" palette_shows
rexc send-key -b "${palette_layer}" escape >/dev/null
wait_until 10 not has_floating "${window2}"
check "escape closes the palette layer" not has_floating "${window2}"
sleep 1
check_eq "escape added no block" "$(window_blocks "${window2}")" "${before}"
if has_floating "${window2}"; then rexc block close "$(floating_block "${window2}")" >/dev/null 2>&1; fi
fi

report_timeouts "${timeouts_filepath}"
echo ""
echo "rex-smoke: ${passed} passed, ${failed} failed"
[ "${failed}" -eq 0 ]
