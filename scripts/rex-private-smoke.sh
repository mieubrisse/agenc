#!/usr/bin/env bash
# Runs scripts/rex-smoke.sh against a private, throwaway Rex server (#11), so
# the smoke never touches the developer's own Rex server or its sessions.
# `make rex-smoke` is the normal way in: it builds the binary first and tears
# the test env down afterwards.
#
# The runner:
#   - makes a short work directory W (macOS caps a Unix socket path at 104
#     bytes) holding the server's runtime dir, home, state, an empty init.lua,
#     and bin/claude, the stand-in from scripts/testdata;
#   - starts `rex server run` under `env -i`, with a PATH that puts W/bin first
#     and no AGENC_*, TMUX* or REX_* variable from the caller, so no block can
#     see the caller's mission (#29) or find the real claude;
#   - proves, before the smoke, that a block's `which -a claude` prints only
#     W/bin/claude, because a real claude would start real Claude Code sessions
#     on the developer's account;
#   - runs the smoke with REX_SERVER pointing at the private socket and exits
#     with the smoke's status;
#   - on exit, stops only the server it started, by its PID, and removes W.
#
# Every client rex call passes --autostart=false and an explicit REX_SERVER,
# so a mistake can neither start nor reach the default Rex server.
set -uo pipefail

script_dirpath="$(cd "$(dirname "${0}")" && pwd -P)"
repo_dirpath="$(cd "${script_dirpath}/.." && pwd -P)"
cd "${repo_dirpath}"

die() { echo "rex-private-smoke: ${1}" >&2; exit "${2:-2}"; }

rex_filepath="$(command -v rex)" || die "rex is required on PATH"
command -v jq >/dev/null || die "jq is required on PATH"

work_dirpath="$(mktemp -d /tmp/rexsmoke.XXXXXX)" || die "mktemp failed"
socket_filepath="${work_dirpath}/run/server.sock"
server_url="unix://${socket_filepath}"
server_pid=""
smoke_pid=""
cleaned_up=""

# stop_pid PID SECONDS: TERM a process this runner started (and the children
# it started), give it SECONDS to exit, then KILL it, and reap it.
stop_pid() {
    local pid="${1}" i=0
    kill -0 "${pid}" 2>/dev/null || { wait "${pid}" 2>/dev/null; return 0; }
    kill -TERM "${pid}" 2>/dev/null
    pkill -TERM -P "${pid}" 2>/dev/null
    while kill -0 "${pid}" 2>/dev/null && [ "${i}" -lt $((${2} * 2)) ]; do
        sleep 0.5; i=$((i + 1))
    done
    kill -0 "${pid}" 2>/dev/null && kill -KILL "${pid}" 2>/dev/null
    wait "${pid}" 2>/dev/null
    return 0
}

cleanup() {
    # A second Ctrl-C while this runs must not cut it short: that would leave
    # the private server running and W on disk. It runs once.
    trap '' INT TERM
    [ -z "${cleaned_up}" ] || return 0
    cleaned_up=1
    # The smoke first, while the Rex server is still up, so its own cleanup
    # (its Rex sessions, the test env's AgenC server) can run.
    if [ -n "${smoke_pid}" ] && kill -0 "${smoke_pid}" 2>/dev/null; then
        echo "rex-private-smoke: stopping the smoke (pid ${smoke_pid})"
        stop_pid "${smoke_pid}" 60
    fi
    if [ -n "${server_pid}" ]; then
        # The server saves nothing (--restore=false) but may take a moment to
        # close its blocks.
        stop_pid "${server_pid}" 10
        echo "rex-private-smoke: stopped private Rex server (pid ${server_pid})"
    fi
    case "${work_dirpath}" in
        /tmp/rexsmoke.??????) rm -r "${work_dirpath}" ;;
    esac
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# The caller may only name this runner's own server, never another.
if [ -n "${REX_SERVER:-}" ] && [ "${REX_SERVER}" != "${server_url}" ]; then
    die "REX_SERVER is set to '${REX_SERVER}'; refusing to run against any server but this runner's own (inside a Rex block, run: env -u REX_SERVER make rex-smoke)"
fi
if [ "${#socket_filepath}" -ge 100 ]; then
    die "socket path '${socket_filepath}' is ${#socket_filepath} bytes; macOS needs it under 104"
fi

mkdir -p "${work_dirpath}/run" "${work_dirpath}/home" "${work_dirpath}/state" "${work_dirpath}/bin"
: > "${work_dirpath}/init.lua"
cp "${script_dirpath}/testdata/rex-standin-claude" "${work_dirpath}/bin/claude"
chmod +x "${work_dirpath}/bin/claude"

server_log_filepath="${work_dirpath}/server.log"
env -i \
    HOME="${HOME}" USER="${USER:-$(id -un)}" LOGNAME="${LOGNAME:-$(id -un)}" \
    SHELL="${SHELL:-/bin/zsh}" TERM="${TERM:-xterm-256color}" LANG="${LANG:-en_US.UTF-8}" \
    REX_RUNTIME_DIR="${work_dirpath}/run" REX_HOME="${work_dirpath}/home" REX_CONFIG="${work_dirpath}/init.lua" \
    PATH="${work_dirpath}/bin:$(dirname "${rex_filepath}"):/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" \
    "${rex_filepath}" --autostart=false server run \
        --state-dir "${work_dirpath}/state" --restore=false --config "${work_dirpath}/init.lua" \
    > "${server_log_filepath}" 2>&1 &
server_pid=$!

# prex ARGS...: a rex client call that can reach only the private server.
prex() { REX_SERVER="${server_url}" "${rex_filepath}" --autostart=false "$@"; }

server_ready() {
    [ "$(prex whoami --json 2>/dev/null | jq -r '"\(.pid) \(.endpoint)"' 2>/dev/null)" = "${server_pid} ${server_url}" ]
}
i=0
until server_ready; do
    if ! kill -0 "${server_pid}" 2>/dev/null || [ "${i}" -ge 20 ]; then
        echo "rex-private-smoke: the private Rex server did not report pid ${server_pid} within 10 s; its log:" >&2
        cat "${server_log_filepath}" >&2
        exit 2
    fi
    sleep 0.5; i=$((i + 1))
done
echo "rex-private-smoke: private Rex server pid ${server_pid} at ${server_url}"

# The gate: a block on this server must find only the stand-in claude.
which_filepath="${work_dirpath}/which.out"
gate_id="$(prex new rexsmoke-gate --json 2>/dev/null | jq -r '.session_id')"
if [ -z "${gate_id}" ] || [ "${gate_id}" = "null" ]; then
    die "could not create the gate session on the private server"
fi
prex run -s "${gate_id}" --focus=false --wait -- sh -c "which -a claude > '${which_filepath}' 2>&1" >/dev/null 2>&1
prex kill "${gate_id}" >/dev/null 2>&1
which_out="$(cat "${which_filepath}" 2>/dev/null)"
if [ "${which_out}" != "${work_dirpath}/bin/claude" ]; then
    echo "rex-private-smoke: a block's 'which -a claude' must print only ${work_dirpath}/bin/claude; it printed:" >&2
    printf '%s\n' "${which_out}" >&2
    die "refusing to run the smoke, which would start a real claude"
fi
echo "rex-private-smoke: a block's claude is the stand-in (${which_out})"

# The smoke runs from the caller's environment minus anything that names a
# mission, tmux, or another Rex server.
unset_args=()
for name in $(compgen -e); do
    case "${name}" in
        AGENC_*|TMUX|TMUX_PANE|REX_BLOCK|REX_SERVER) unset_args+=(-u "${name}") ;;
    esac
done
env ${unset_args[@]+"${unset_args[@]}"} \
    REX_SERVER="${server_url}" REX_RUNTIME_DIR="${work_dirpath}/run" REX_HOME="${work_dirpath}/home" \
    REX_SMOKE_PRIVATE_SOCKET="${socket_filepath}" \
    "${script_dirpath}/rex-smoke.sh" &
smoke_pid=$!
# wait, not a foreground run, so an INT or TERM to this runner takes effect at
# once instead of after the smoke finishes.
wait "${smoke_pid}"
smoke_rc=$?
smoke_pid=""
exit "${smoke_rc}"
