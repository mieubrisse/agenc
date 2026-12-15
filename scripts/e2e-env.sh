#!/usr/bin/env bash
# Runs a command in a sanitised environment, holding a per-checkout lock.
#
# Usage: E2E_LOCK_DIRPATH=<dirpath> scripts/e2e-env.sh <command...>
#
# `make e2e` runs through this so its result does not depend on who invoked it:
#   - every inherited AGENC_* variable, plus TMUX, TMUX_PANE and REX_BLOCK, is unset
#     (an AgenC mission sets several; they change what the suite sees);
#   - `rex` is hidden from PATH unless E2E_REX_LIVE=1, so the suite cannot
#     reach a developer's real Rex server and sees what CI sees;
#   - one run at a time per checkout (the lock), because two runs share one
#     test environment.
# Runs under macOS's bash 3.2 as well as Linux bash.
set -euo pipefail

if [ "$#" -eq 0 ]; then
    echo "usage: E2E_LOCK_DIRPATH=<dirpath> $0 <command...>" >&2
    exit 2
fi
if [ -z "${E2E_LOCK_DIRPATH:-}" ]; then
    echo "E2E_LOCK_DIRPATH must be set" >&2
    exit 2
fi

command_args=("$@")
lock_dirpath="${E2E_LOCK_DIRPATH}"
pid_filepath="${lock_dirpath}/pid"
scratch_dirpaths=()
holds_lock=false
child_pid=""

cleanup() {
    local d
    if [ "${#scratch_dirpaths[@]}" -gt 0 ]; then
        for d in "${scratch_dirpaths[@]}"; do
            rm -rf "${d}"
        done
    fi
    if [ "${holds_lock}" = true ]; then
        rm -rf "${lock_dirpath}"
        # Leave no empty per-checkout directory behind (a no-op if it holds anything).
        rmdir "$(dirname "${lock_dirpath}")" 2>/dev/null || true
    fi
}
trap cleanup EXIT
# Forward termination to the command, then let the EXIT trap release the lock.
on_signal() {
    if [ -n "${child_pid}" ]; then
        kill "$1" "${child_pid}" 2>/dev/null || true
        wait "${child_pid}" 2>/dev/null || true
    fi
    exit "$2"
}
trap 'on_signal -INT 130' INT
trap 'on_signal -TERM 143' TERM

# Take the lock before touching anything else.
refuse() {
    echo "another make e2e is already running in this checkout (pid $1); wait for it or stop it (lock: ${lock_dirpath})" >&2
    exit 1
}
mkdir -p "$(dirname "${lock_dirpath}")"
attempts=0
until mkdir "${lock_dirpath}" 2>/dev/null; do
    attempts=$((attempts + 1))
    if [ "${attempts}" -gt 5 ]; then
        refuse "unknown"
    fi
    # A holder creates the directory and then writes its PID, so a directory
    # with no PID yet is a lock being taken, not a stale one: wait for the PID
    # (up to 1s) and refuse if it never appears.
    holder_pid=""
    for _ in 1 2 3 4 5; do
        holder_pid="$(cat "${pid_filepath}" 2>/dev/null || true)"
        [ -n "${holder_pid}" ] && break
        sleep 0.2
    done
    if [ -z "${holder_pid}" ]; then
        refuse "unknown"
    fi
    if kill -0 "${holder_pid}" 2>/dev/null; then
        refuse "${holder_pid}"
    fi
    # Holder is dead: take the lock over. The rename is atomic, so of several
    # runs that see the same stale lock only one moves it; the rest find it gone
    # and go round again. If what we moved is not the stale lock we meant (a
    # live run took it over first), put it back and refuse.
    stale_dirpath="${lock_dirpath}.stale.$$"
    if mv "${lock_dirpath}" "${stale_dirpath}" 2>/dev/null; then
        moved_pid="$(cat "${stale_dirpath}/pid" 2>/dev/null || true)"
        if [ "${moved_pid}" = "${holder_pid}" ]; then
            rm -f "${stale_dirpath}/pid"
            rmdir "${stale_dirpath}"
        else
            mv "${stale_dirpath}" "${lock_dirpath}" 2>/dev/null || true
            refuse "${moved_pid:-unknown}"
        fi
    fi
done
holds_lock=true
echo "$$" > "${pid_filepath}"

# Read the opt-in before the AGENC_ sweep below removes it.
rex_live="${E2E_REX_LIVE:-}"

# Unset every AGENC_* variable, plus TMUX, TMUX_PANE and REX_BLOCK.
while IFS= read -r name; do
    unset "${name}"
done < <(compgen -e | grep -E '^(AGENC_|TMUX$|TMUX_PANE$|REX_BLOCK$)' || true)

# Replace each PATH entry holding an executable rex with a directory of symlinks
# to everything in it except rex. Entries that are relative, missing or without
# rex are kept as-is.
if [ "${rex_live}" != "1" ]; then
    new_path=""
    old_ifs="${IFS}"
    IFS=':'
    read -r -a path_entries <<< "${PATH}"
    IFS="${old_ifs}"
    first=true
    for entry in "${path_entries[@]}"; do
        if [ -f "${entry}/rex" ] && [ -x "${entry}/rex" ]; then
            scratch="$(mktemp -d)"
            scratch_dirpaths+=("${scratch}")
            for f in "${entry}"/* "${entry}"/.[!.]* "${entry}"/..?*; do
                [ -e "${f}" ] || [ -L "${f}" ] || continue
                base="$(basename "${f}")"
                [ "${base}" = "rex" ] && continue
                ln -s "${f}" "${scratch}/${base}"
            done
            entry="${scratch}"
        fi
        if [ "${first}" = true ]; then
            new_path="${entry}"
            first=false
        else
            new_path="${new_path}:${entry}"
        fi
    done
    export PATH="${new_path}"
fi

# Run in the background and wait, so a signal reaches the trap promptly.
set +e
"${command_args[@]}" &
child_pid=$!
wait "${child_pid}"
rc=$?
child_pid=""
exit "${rc}"
