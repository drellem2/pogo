#!/bin/bash
# run-pids.sh — a test run notes the pid of each process it starts, and stops
# those and nothing else (mg-9827d).
#
# upgrade_boot_test.go, upgrade-smoke.sh and test-e2e.sh used to sweep up their
# fake agents with `pkill -f` on a string that is the same in every run, so one
# run's cleanup stopped another run's agents. The agents are started by a
# sandbox pogod, so the script never sees their pids; `run` below has each agent
# write its own down before it becomes the agent.
#
#   run-pids.sh run FILE CMD [ARG...]   record this process in FILE, exec CMD
#   run-pids.sh stop FILE               stop every process recorded in FILE
#
# Or source it for the functions.
#
# A pid is recorded with its start time and is signalled only while both still
# match: agents exit and respawn during a run, and the kernel may have given an
# old pid to somebody else's process by the time of the cleanup.

# run_pid_started PID — its start time; empty if it is gone or a zombie.
run_pid_started() {
    LC_ALL=C ps -o stat=,lstart= -p "$1" 2>/dev/null \
        | awk '$1 !~ /^Z/ { $1 = ""; sub(/^ +/, ""); print }'
}

# run_pid_record FILE PID
run_pid_record() {
    printf '%s %s\n' "$2" "$(run_pid_started "$2")" >> "$1"
}

# run_pid_signal SIG PID — signal PID, and its children too when it leads its
# own process group (every agent does: pogod starts each in its own session).
run_pid_signal() {
    if [ "$(ps -o pgid= -p "$2" 2>/dev/null | tr -d ' ')" = "$2" ]; then
        kill "-$1" -- "-$2" 2>/dev/null
    else
        kill "-$1" "$2" 2>/dev/null
    fi
}

# run_pids_live FILE — the recorded pids that are still the recorded process.
run_pids_live() {
    local pid started
    [ -f "$1" ] || return 0
    while read -r pid started; do
        # 0 and 1 are never ours, and `kill 0` would hit the caller's own group.
        [ "$pid" -gt 1 ] 2>/dev/null && [ -n "$started" ] || continue
        [ "$(run_pid_started "$pid")" = "$started" ] && echo "$pid"
    done < "$1"
    return 0
}

# run_pids_stop FILE — TERM, up to 2s to exit, then KILL.
run_pids_stop() {
    local pid
    for pid in $(run_pids_live "$1"); do run_pid_signal TERM "$pid"; done
    for _ in 1 2 3 4 5 6 7 8 9 10; do
        [ -n "$(run_pids_live "$1")" ] || return 0
        sleep 0.2
    done
    for pid in $(run_pids_live "$1"); do run_pid_signal KILL "$pid"; done
    return 0
}

# run_port_daemons PORT BIN_DIR — pids listening on PORT whose executable is in
# BIN_DIR. For a daemon the `pogo` CLI started, whose pid the script never saw.
# The port alone is not enough: another run may have taken the same one.
run_port_daemons() {
    local pid dir
    command -v lsof >/dev/null 2>&1 || return 0
    dir="$(cd "$2" 2>/dev/null && pwd -P)" || return 0
    for pid in $(lsof -nP -iTCP:"$1" -sTCP:LISTEN -t 2>/dev/null); do
        lsof -a -p "$pid" -d txt -Fn 2>/dev/null | grep -qF "n$dir/" && echo "$pid"
    done
    return 0
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    case "${1:-}" in
        run)
            [ "$#" -ge 3 ] || { echo "usage: run-pids.sh run FILE CMD [ARG...]" >&2; exit 2; }
            run_pid_record "$2" "$$"
            shift 2
            exec "$@"
            ;;
        stop)
            [ "$#" -eq 2 ] || { echo "usage: run-pids.sh stop FILE" >&2; exit 2; }
            run_pids_stop "$2"
            ;;
        *)
            echo "usage: run-pids.sh run FILE CMD [ARG...] | stop FILE" >&2
            exit 2
            ;;
    esac
fi
