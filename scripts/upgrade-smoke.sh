#!/usr/bin/env bash
#
# upgrade-smoke.sh — live v0.3.0 -> v0.4.0 upgrade smoke for the role-rename
# migration guard. This is the release gate for any pogo version that ships a
# change to a role-name default (mg-ce47 flipped coordinator mayor->ringmaster
# and worker polecat->pogocat; mg-2c17 flipped the coordinator half back, so the
# shipped defaults are mayor/pogocat today).
#
# NOTE on what still diverges. The guard is only observable where the SHIPPED
# default differs from the FROZEN legacy name it pins. Since mg-2c17 the
# coordinator default is "mayor" — the same string the guard pins — so the
# coordinator assertions below no longer distinguish a pinned install from a
# fresh one. The WORKER (legacy "polecat", shipped "pogocat") still does, and it
# is what gives Phases A/B/C their teeth. The coordinator assertions are kept as
# cheap regression cover, not as the divergence proof.
#
# The guard (internal/config/migrate.go) pins the frozen legacy role names into
# an existing install's config.toml so the flip only reaches fresh installs. The
# guard being correct is not enough: both binaries must RUN it before they
# resolve a role name, or they spend their first boot holding the new names
# while writing the old ones to disk (mg-bc47). This script exercises both of
# those pin sites against real binaries, on a real config.toml, in a throwaway
# sandbox.
#
#   Phase A  `pogo install` pin site      (cmd/pogo/main.go, pinAndResolveRoles)
#   Phase B  pogod boot pin site          (cmd/pogod/main.go, pinAndResolveRoles)
#   Phase C  fresh install adopts the new defaults, worker identifiers frozen
#   Phase D  in-process frozen-identifier guard (internal/agent)
#
# Every phase runs under a sandboxed HOME / XDG_CONFIG_HOME / POGO_HOME and a
# private port, so the machine's live daemon, config and crew are never touched.
#
# Usage:  ./scripts/upgrade-smoke.sh
# Exit:   0 = gate passes, 1 = gate fails (do not publish)

set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SMOKE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/pogo-upgrade-smoke.XXXXXX")"
BIN_DIR="$SMOKE_DIR/bin"

# Each agent and daemon this run starts is noted here by pid, and cleanup stops
# only those: a second copy of this script may be running (mg-9827d).
# shellcheck source=lib/run-pids.sh
source "$REPO_ROOT/scripts/lib/run-pids.sh"
AGENT_PIDS="$SMOKE_DIR/agent.pids"
DAEMON_PIDS="$SMOKE_DIR/daemon.pids"
AGENT_COMMAND="$REPO_ROOT/scripts/lib/run-pids.sh run $AGENT_PIDS sleep 3600"

FAILURES=0

cleanup() {
    # Daemons first: a live pogod would respawn a stopped agent.
    run_pids_stop "$DAEMON_PIDS"
    run_pids_stop "$AGENT_PIDS"
    rm -rf "$SMOKE_DIR"
}
trap cleanup EXIT

say()  { printf '\n\033[1m%s\033[0m\n' "$*"; }
info() { printf '  %s\n' "$*"; }

pass() { printf '  \033[32mPASS\033[0m %s\n' "$1"; }
fail() { printf '  \033[31mFAIL\033[0m %s\n' "$1"; FAILURES=$((FAILURES + 1)); }

# has <haystack> <needle>. A here-string, not `printf | grep -q`: grep exits at the
# first match, and under pipefail the SIGPIPE that gives printf on a prompt larger
# than the pipe buffer turns a match into "not found" — which failed
# expect_contains and, worse, passed expect_absent (mg-d4852).
has() { grep -qF -- "$2" <<<"$1"; }

# expect_contains <label> <haystack> <needle>
expect_contains() {
    if has "$2" "$3"; then pass "$1"; else
        fail "$1 — expected to find: $3"
    fi
}

# expect_absent <label> <haystack> <needle>
expect_absent() {
    if has "$2" "$3"; then
        fail "$1 — found forbidden string: $3"
    else pass "$1"; fi
}

# free_port prints a loopback TCP port that nothing is listening on.
#
# It deliberately does NOT bind :0. That returns a port from the OS ephemeral
# range (49152-65535 on macOS), which is exactly the range the kernel hands out
# to transient outbound connections — so between our close() and the daemon's
# bind(), an unrelated process can take it. Scanning a fixed range well below
# the ephemeral one leaves only the (much smaller) window of another smoke run
# racing us, and PORT_SEQ keeps the phases within one run from colliding.
PORT_SEQ=0
free_port() {
    local base=$(( 20000 + (($$ * 7) % 8000) ))
    local p
    for _ in $(seq 1 200); do
        p=$(( base + PORT_SEQ ))
        PORT_SEQ=$(( PORT_SEQ + 1 ))
        [ "$p" -gt 29999 ] && { base=20000; PORT_SEQ=0; continue; }
        if ! lsof -ti "tcp:$p" >/dev/null 2>&1; then
            printf '%s' "$p"
            return 0
        fi
    done
    echo "free_port: no free port in 20000-29999" >&2
    return 1
}

# new_sandbox <name> — prints the sandbox root. Creates state/, ws/, .config/.
new_sandbox() {
    local sb="$SMOKE_DIR/$1"
    mkdir -p "$sb/state" "$sb/.config" "$sb/ws"
    printf '%s' "$sb"
}

# in_sandbox <sandbox> <port> <cmd...> — run a command with every state path
# redirected into the sandbox and the daemon port made private.
in_sandbox() {
    local sb="$1" port="$2"; shift 2
    ( cd "$sb/ws" && env \
        HOME="$sb" \
        XDG_CONFIG_HOME="$sb/.config" \
        POGO_HOME="$sb/state" \
        POGO_PORT="$port" \
        PATH="$BIN_DIR:$PATH" \
        "$@" 2>&1 )
}

# wait_for_log <file> <needle> <seconds>
wait_for_log() {
    local file="$1" needle="$2" deadline=$(( SECONDS + $3 ))
    while [ "$SECONDS" -lt "$deadline" ]; do
        if [ -f "$file" ] && grep -qF -- "$needle" "$file"; then return 0; fi
        sleep 0.2
    done
    return 1
}

# kill_daemon_on <port> — stop the pogod built by this run that listens there.
kill_daemon_on() {
    local pid
    for pid in $(run_port_daemons "$1" "$BIN_DIR"); do
        run_pid_record "$DAEMON_PIDS" "$pid"
    done
    run_pids_stop "$DAEMON_PIDS"
}

# The v0.3.0-era config: an [agents] table that predates the role keys entirely.
# This is the exact shape the guard exists to upgrade.
seed_v030_config() {
    local sb="$1" port="$2" autostart="$3"
    cat > "$sb/state/config.toml" <<EOF
[server]
port = $port

[agents]
autostart = $autostart
EOF
    if [ "$autostart" = "true" ]; then
        printf 'command = "%s"\n' "$AGENT_COMMAND" >> "$sb/state/config.toml"
    fi
}

# ---------------------------------------------------------------------------

say "pogo upgrade smoke — v0.3.0 -> $(grep -o '"[0-9.]*"' "$REPO_ROOT/internal/version/version.go" | head -1 | tr -d '"')"
info "repo:    $REPO_ROOT"
info "sandbox: $SMOKE_DIR"

say "Building pogo + pogod from this tree"
mkdir -p "$BIN_DIR"
if ! (cd "$REPO_ROOT" && go build -o "$BIN_DIR/pogo" ./cmd/pogo && go build -o "$BIN_DIR/pogod" ./cmd/pogod); then
    fail "build"
    exit 1
fi
info "built $BIN_DIR/pogo, $BIN_DIR/pogod"

# --- Phase A: `pogo install` pin site --------------------------------------
#
# main() resolves role names from config.Load() at startup, which fills a
# role-key-less [agents] with the LIVE Default* consts (ringmaster/pogocat).
# `pogo install` must pin the frozen legacy names and RE-resolve before it
# synthesizes prompts or prints its next steps. The "pogo agent start <name>"
# line is printed from agent.CoordinatorName() — the process-wide name that only
# pinAndResolveRoles sets — so it is a precise, daemon-independent probe of this
# pin site.

say "Phase A — upgrade via \`pogo install\` (cmd/pogo/main.go pin site)"
SB_A="$(new_sandbox sbA)"
PORT_A="$(free_port)"
seed_v030_config "$SB_A" "$PORT_A" false
info "seeded v0.3.0-style config.toml (no coordinator/worker keys):"
sed 's/^/    | /' "$SB_A/state/config.toml"

info "\$ pogo install"
OUT_A="$(in_sandbox "$SB_A" "$PORT_A" "$BIN_DIR/pogo" install)"
printf '%s\n' "$OUT_A" | sed 's/^/    | /'
kill_daemon_on "$PORT_A"

expect_contains "A1 install resolves coordinator to 'mayor'"      "$OUT_A" "pogo agent start mayor"
expect_absent   "A2 install never names 'ringmaster'"             "$OUT_A" "ringmaster"

CFG_A="$(cat "$SB_A/state/config.toml")"
expect_contains "A3 config pinned coordinator = \"mayor\""        "$CFG_A" 'coordinator = "mayor"'
expect_contains "A4 config pinned worker = \"polecat\""           "$CFG_A" 'worker = "polecat"'

# The installed prompt FILES keep their {{.Coordinator}}/{{.Worker}} placeholders
# — role names are expanded at synthesis, not at write time — so grepping the
# files on disk proves nothing. `pogo agent prompt show` runs the real synthesis
# path against the pinned config, which is what the agent harness will read.
PROSE_A="$(in_sandbox "$SB_A" "$PORT_A" "$BIN_DIR/pogo" agent prompt show mayor)"
expect_contains "A5 synthesized prose names the coordinator 'mayor'" "$PROSE_A" "You are the mayor —"
expect_contains "A6 synthesized prose names the worker 'polecat'"    "$PROSE_A" "spawn polecats (disposable worker agents)"
expect_absent   "A7 synthesized prose free of 'ringmaster'"          "$PROSE_A" "ringmaster"
expect_absent   "A8 synthesized prose free of 'pogocat'"             "$PROSE_A" "pogocat"

if in_sandbox "$SB_A" "$PORT_A" "$BIN_DIR/pogo" agent prompt show ringmaster >/dev/null 2>&1; then
    fail "A9 'ringmaster' resolves as coordinator on an install pinned to 'mayor'"
else
    pass "A9 'ringmaster' does not resolve on an install pinned to 'mayor'"
fi

# --- Phase B: pogod boot pin site ------------------------------------------
#
# pogod pins and re-resolves immediately after config.Load(), before prompt
# refresh, crew auto-start, the stall watcher, or refinery coordinator mail read
# a role name. The auto-start sweep names the agent after the coordinator, so the
# boot log is the probe.

say "Phase B — upgrade via pogod boot (cmd/pogod/main.go pin site)"
SB_B="$(new_sandbox sbB)"
PORT_B="$(free_port)"
seed_v030_config "$SB_B" "$PORT_B" true
info "seeded v0.3.0-style config.toml (no coordinator/worker keys, autostart on):"
sed 's/^/    | /' "$SB_B/state/config.toml"

LOG_B="$SB_B/pogod.log"
info "\$ pogod -port $PORT_B"
( cd "$SB_B/ws" && exec env \
    HOME="$SB_B" XDG_CONFIG_HOME="$SB_B/.config" POGO_HOME="$SB_B/state" \
    POGO_PORT="$PORT_B" PATH="$BIN_DIR:$PATH" \
    "$BIN_DIR/pogod" -port "$PORT_B" >"$LOG_B" 2>&1 ) &
run_pid_record "$DAEMON_PIDS" "$!"
# Suppress bash's "Terminated: 15" job notice when we SIGTERM the daemon below.
disown 2>/dev/null || true

if ! wait_for_log "$LOG_B" "auto-started " 60; then
    fail "B0 pogod never auto-started an agent within 60s"
    sed 's/^/    | /' "$LOG_B"
else
    kill_daemon_on "$PORT_B"
    run_pids_stop "$AGENT_PIDS"

    LOGS_B="$(cat "$LOG_B")"
    printf '%s\n' "$LOGS_B" | grep -E 'auto-started|stall watcher|pinned' | sed 's/^/    | /'

    # Bare literals throughout: comparing against config.DefaultCoordinator would
    # make these follow a future default flip instead of catching it.
    expect_contains "B1 boot 1 auto-started coordinator as 'mayor'"   "$LOGS_B" "auto-started mayor"
    expect_absent   "B2 boot 1 did not auto-start 'ringmaster'"       "$LOGS_B" "auto-started ringmaster"
    # Paired positive/negative: an absence assertion alone also passes when the
    # watcher never arms at all, or when the log line's format drifts.
    expect_contains "B3 stall watcher armed on 'mayor'"              "$LOGS_B" "stall watcher enabled (agent=mayor"
    expect_absent   "B4 stall watcher not armed on 'ringmaster'"     "$LOGS_B" "stall watcher enabled (agent=ringmaster"

    CFG_B="$(cat "$SB_B/state/config.toml")"
    expect_contains "B5 config pinned coordinator = \"mayor\""        "$CFG_B" 'coordinator = "mayor"'
    expect_contains "B6 config pinned worker = \"polecat\""           "$CFG_B" 'worker = "polecat"'
fi

# --- Phase C: fresh install + frozen worker identifiers ---------------------
#
# The mirror image of Phase A: a machine with no config.toml and no stamped
# prompts is a FRESH install and is meant to adopt the new defaults. If this
# phase passed with the frozen legacy names throughout, the guard would be
# pinning everywhere and the flip would be dead code. Since mg-2c17 the
# coordinator default and the pinned legacy name are both "mayor", so the WORKER
# ("pogocat" fresh vs "polecat" pinned) is the assertion that carries that proof
# — see C4 against A6.
#
# It also proves the flip moves DISPLAY prose only. Under the new defaults the
# worker is called a "pogocat" in prose while every load-bearing identifier
# stays "polecat": the prompt-file names (mayor.md, templates/polecat.md), the
# template lookup key, and the spawn subcommand. Phase D covers the branch prefix.

say "Phase C — fresh install adopts the new defaults; worker identifiers frozen"
SB_C="$(new_sandbox sbC)"
PORT_C="$(free_port)"
info "no config.toml, no stamped prompts (fresh machine)"

info "\$ pogo install"
OUT_C="$(in_sandbox "$SB_C" "$PORT_C" "$BIN_DIR/pogo" install)"
printf '%s\n' "$OUT_C" | sed 's/^/    | /'
kill_daemon_on "$PORT_C"

expect_contains "C1 fresh install resolves coordinator to 'mayor'"      "$OUT_C" "pogo agent start mayor"
expect_absent   "C2 fresh install never names 'ringmaster'"             "$OUT_C" "ringmaster"

PROSE_C="$(in_sandbox "$SB_C" "$PORT_C" "$BIN_DIR/pogo" agent prompt show mayor)"
expect_contains "C3 fresh prose names the coordinator 'mayor'"          "$PROSE_C" "You are the mayor —"
expect_contains "C4 fresh prose names the worker 'pogocat'"             "$PROSE_C" "spawn pogocats (disposable worker agents)"

# --- frozen worker identifiers, observed on the live binary under the NEW defaults

# The coordinator prompt FILE is always mayor.md; only the agent NAME it starts
# under follows [agents] coordinator (mechanism vs policy, prompt.go ListPrompts).
# With the mg-2c17 default the name and the stem coincide, so these two say less
# than they did; the filename-does-not-follow-the-name property is proved against
# a genuinely renamed coordinator by TestSynthesizePromptResolvesConfiguredCoordinator.
LS_C="$(ls "$SB_C/state/agents")"
expect_contains "C5 coordinator prompt file stays mayor.md"             "$LS_C" "mayor.md"
expect_absent   "C6 no ringmaster.md left behind by the mg-ce47 flip"   "$LS_C" "ringmaster.md"

LS_TMPL_C="$(ls "$SB_C/state/agents/templates")"
expect_contains "C7 worker template stays templates/polecat.md"         "$LS_TMPL_C" "polecat.md"
expect_absent   "C8 no templates/pogocat.md"                            "$LS_TMPL_C" "pogocat.md"

# The template lookup KEY is frozen at "polecat" even though the prose it renders
# now says "pogocat" — the whole point of the display/identifier split.
TMPL_C="$(in_sandbox "$SB_C" "$PORT_C" "$BIN_DIR/pogo" agent prompt show polecat)"
expect_contains "C9 template key 'polecat' still resolves"              "$TMPL_C" "You are an ephemeral pogocat"
if in_sandbox "$SB_C" "$PORT_C" "$BIN_DIR/pogo" agent prompt show pogocat >/dev/null 2>&1; then
    fail "C10 template key 'pogocat' resolves — the display name reached the lookup key"
else
    pass "C10 template key 'pogocat' does not resolve — display name stayed out of the key"
fi

# The build-pr template names no branch: workers push the one pogod checked out
# for them. The prefix pogod gives it is gitgc.BranchPrefix, which D1 pins.
BUILDPR_C="$(in_sandbox "$SB_C" "$PORT_C" "$BIN_DIR/pogo" agent prompt show polecat-build-pr)"
expect_contains "C11 build-pr pushes the branch pogod checked out"      "$BUILDPR_C" 'git push origin "$BRANCH"'
expect_absent   "C12 no pogocat- branch prefix"                        "$BUILDPR_C" "origin pogocat-"

HELP_C="$(in_sandbox "$SB_C" "$PORT_C" "$BIN_DIR/pogo" agent --help)"
expect_contains "C13 spawn subcommand stays \`spawn-polecat\`"          "$HELP_C" "spawn-polecat"
expect_absent   "C14 no \`spawn-pogocat\` subcommand"                   "$HELP_C" "spawn-pogocat"

# --- Phase D: in-process frozen-identifier guard ---------------------------
#
# The remaining five load-bearing identifiers (gitgc.BranchPrefix, the polecats
# dir, TypePolecat, the cat- event-actor prefix, POGO_ROLE) are in-process
# values with no CLI surface. The repo's round-trip guard (mg-d582) renames the
# worker to "pogocat" and asserts each stays frozen; run it here so the gate
# covers all of them.

say "Phase D — frozen worker identifiers (BranchPrefix, polecats dir, TypePolecat, cat- actor, POGO_ROLE)"

# BUDGETED, and routed through go-test-budget.sh rather than carrying a bare
# -timeout (mg-37d4). This invocation had no bound at all, so it inherited Go's
# default 10 minutes — and Go implements a timeout by PANICKING, so a slow run
# here ended in a ten-minute wait followed by an unlabelled goroutine dump. That
# is the same defect as gh#107's `test.sh` case, in a worse place to read it:
# this script runs as an UPGRADE check, where a long hang ending in a dump is
# most likely to be read as "the upgrade broke something" rather than "a test
# was slow". A panic dump and a timeout demand opposite responses; before this
# they were the same token. go-test-budget.sh is what makes them different — it
# names the package and the budget in words at the tail of the output.
#
# WHY 2m, AND WHY NOT THE GATE'S 20m. The gate budget bounds `./...` — every
# package, with internal/agent the slowest at 268.7s isolated. THIS site runs
# ONE test under -run, which is a different workload by three orders of
# magnitude: measured 0.206s / 0.216s / 0.222s / 0.226s / 0.250s / 0.336s over
# 7 runs at host load 10-18 (2026-08-10, this branch). Copying 20m here would
# have bounded a fifth of a second with twenty minutes.
#
# Note what -timeout does and does not cover: it bounds the TEST BINARY, not the
# compile. Cold-cache cost here is ~8.1s wall of which 0.216s is execution
# (measured with an isolated GOCACHE), so the budget is sized against ~0.3s of
# work and the compile is outside it either way.
#
# 2m is ~360x the slowest sample. Applying the load^0.46 response mg-a465 fitted
# to internal/refinery, from load 18 to the load 174 this host has recorded,
# gives ~0.9s — still ~130x under budget. So this cannot fire on contention, it
# fires only on a genuine wedge, and it surfaces one 5x sooner than Go's silent
# default. It also sits well clear of go-test-budget.sh's 60s floor rather than
# resting on it.
info "\$ POGO_GO_TEST_TIMEOUT=2m scripts/go-test-budget.sh ./internal/agent -run TestWorkerRenameFreezesIdentifiers -count=1 -v"
if OUT_D="$(cd "$REPO_ROOT" && POGO_GO_TEST_TIMEOUT=2m bash scripts/go-test-budget.sh ./internal/agent -run TestWorkerRenameFreezesIdentifiers -count=1 -v 2>&1)"; then
    printf '%s\n' "$OUT_D" | grep -E '^(=== RUN|--- PASS|--- FAIL|ok|FAIL|PASS)' | sed 's/^/    | /'
    pass "D1 all five frozen worker identifiers unchanged under a display rename"
else
    printf '%s\n' "$OUT_D" | sed 's/^/    | /'
    fail "D1 frozen-identifier guard failed"
fi

# ---------------------------------------------------------------------------

say "Result"
if [ "$FAILURES" -eq 0 ]; then
    printf '  \033[32mUPGRADE SMOKE PASSED\033[0m — v0.3.0 installs upgrade to this build keeping mayor/polecat.\n\n'
    exit 0
fi
printf '  \033[31mUPGRADE SMOKE FAILED\033[0m — %d assertion(s) failed. DO NOT PUBLISH.\n\n' "$FAILURES"
exit 1
