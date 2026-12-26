#!/bin/bash
# End-to-end smoke test for pogo's declarative agent orchestration.
#
# Verifies that a fresh ~/.pogo (scaffolded by `pogo init` or `pogo install`)
# produces identical observable behavior to a hand-set-up profile:
#
#   1. `pogo init` (or `pogo install`) lays down agent prompts in ~/.pogo
#   2. `pogod` starts and the mayor crew agent comes up (auto if frontmatter
#      is wired through, manual fallback otherwise)
#   3. Mayor accepts mail
#   4. A polecat spawned for a trivial work item executes the polecat
#      protocol (claim → commit → push → submit → poll → done)
#   5. The refinery merges the polecat branch into main
#   6. The refinery rejects a branch whose quality gate fails
#   7. A killed crew agent is automatically restarted by pogod
#
# The test is hermetic: it runs against a temporary $HOME, a non-default
# POGO_PORT, and a fake agent (scripts/lib/fake-agent.sh) — no LLM calls,
# no Anthropic API keys, no contact with the real ~/.pogo. The only outside
# dependency is `mg` (macguffin) on $PATH; everything else is built fresh
# from this checkout.
#
# Usage:
#   scripts/test-e2e.sh                 # run the smoke test
#   POGO_E2E_KEEP=1 scripts/test-e2e.sh # keep sandbox dir on exit (for debug)
#   POGO_E2E_PORT=20000 scripts/test-e2e.sh
#
# Exit code: 0 on success, non-zero (and a FAIL message) otherwise.

set -u

# -----------------------------------------------------------------------------
# Configuration & sandbox setup
# -----------------------------------------------------------------------------

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

# shellcheck source=lib/run-pids.sh
source "$REPO_ROOT/scripts/lib/run-pids.sh"
# shellcheck source=lib/sandbox-daemon.sh
source "$REPO_ROOT/scripts/lib/sandbox-daemon.sh"

# Pick a port no other run has. Two copies that probed the same range could both
# choose one port, and the loser would then drive, and kill, the winner's daemon
# and mayor (mg-9827d); a reservation cannot be held twice.
TEST_PORT="${POGO_E2E_PORT:-}"
if [ -z "$TEST_PORT" ] || sandbox_port_in_use "$TEST_PORT"; then
    sandbox_port_reserve
    TEST_PORT="$SANDBOX_PORT"
fi

SANDBOX="$(mktemp -d -t pogo-e2e-XXXXXXXX)"
BIN_DIR="$SANDBOX/bin"
HOME_DIR="$SANDBOX/home"
TMP_DIR="$SANDBOX/tmp"
ORIGIN_REPO="$SANDBOX/origin.git"
WORK_REPO="$SANDBOX/work"
LOG_DIR="$SANDBOX/logs"
# Agents pogod starts for this run, noted by pid; cleanup stops only these.
AGENT_PIDS="$SANDBOX/agent.pids"
mkdir -p "$BIN_DIR" "$HOME_DIR" "$TMP_DIR" "$LOG_DIR"

# Preserve the user's real Go cache so `go install` doesn't fill the sandbox
# with read-only module-cache files (which then fail to rm during cleanup).
REAL_GOPATH="${GOPATH:-$HOME/go}"
REAL_GOMODCACHE="${GOMODCACHE:-$REAL_GOPATH/pkg/mod}"
REAL_GOCACHE="${GOCACHE:-$(go env GOCACHE 2>/dev/null || echo $HOME/Library/Caches/go-build)}"

# Critical isolation:
#   HOME       — drives ~/.pogo, ~/.macguffin, ~/.config/pogo
#   TMPDIR     — drives pogod's lockfile and agent-socket dir (both anchored
#                to os.TempDir()) so a sandboxed pogod can coexist with the
#                user's real one
#   POGO_HOME  — drives projects.json scanning; without isolation pogod
#                will read the user's ~/projects.json and start indexing
#                hundreds of repos, drowning the test in file-watcher noise
export HOME="$HOME_DIR"
export TMPDIR="$TMP_DIR"
export POGO_HOME="$HOME_DIR"
unset XDG_CONFIG_HOME
export POGO_PORT="$TEST_PORT"
export POGO_AGENT_COMMAND="$REPO_ROOT/scripts/lib/run-pids.sh run $AGENT_PIDS $REPO_ROOT/scripts/lib/fake-agent.sh {{.PromptFile}}"
export PATH="$BIN_DIR:$PATH"

# Keep Go's caches outside the sandbox.
export GOPATH="$REAL_GOPATH"
export GOMODCACHE="$REAL_GOMODCACHE"
export GOCACHE="$REAL_GOCACHE"

POGOD_PID=""
TESTS_RUN=0
TESTS_PASSED=0

# -----------------------------------------------------------------------------
# Helpers
# -----------------------------------------------------------------------------

cleanup() {
    local rc=$?
    echo
    echo "===== cleanup ====="
    if [ -n "$POGOD_PID" ] && kill -0 "$POGOD_PID" 2>/dev/null; then
        kill -TERM "$POGOD_PID" 2>/dev/null || true
        sleep 1
        kill -9 "$POGOD_PID" 2>/dev/null || true
    fi
    # Belt-and-braces: kill any pogod of this run still bound to the test port
    # (e.g. a parent-daemon that survived $POGOD_PID), and stop its agents.
    local pid
    for pid in $(run_port_daemons "$TEST_PORT" "$BIN_DIR"); do
        kill -9 "$pid" 2>/dev/null || true
    done
    run_pids_stop "$AGENT_PIDS"
    sandbox_port_release

    if [ -n "${POGO_E2E_KEEP:-}" ]; then
        echo "POGO_E2E_KEEP set — sandbox kept at: $SANDBOX"
    else
        # Make any read-only files (e.g. accidental Go module cache writes)
        # writable so rm -rf can succeed silently.
        chmod -R u+w "$SANDBOX" 2>/dev/null || true
        rm -rf "$SANDBOX" 2>/dev/null || true
    fi

    echo
    if [ "$TESTS_PASSED" -eq "$TESTS_RUN" ]; then
        echo "PASS: $TESTS_PASSED/$TESTS_RUN smoke checks"
    else
        echo "FAIL: $TESTS_PASSED/$TESTS_RUN smoke checks"
        rc=${rc:-1}
        [ "$rc" -eq 0 ] && rc=1
    fi
    exit "$rc"
}
trap cleanup EXIT INT TERM

step()    { echo; echo "===== $* ====="; }
note()    { echo "  - $*"; }
ok()      { TESTS_RUN=$((TESTS_RUN+1)); TESTS_PASSED=$((TESTS_PASSED+1)); echo "  PASS  $*"; }
soft()    { TESTS_RUN=$((TESTS_RUN+1)); TESTS_PASSED=$((TESTS_PASSED+1)); echo "  SKIP  $*"; }
hard()    { TESTS_RUN=$((TESTS_RUN+1)); echo "  FAIL  $*" >&2; }
die()     { echo "FATAL: $*" >&2; exit 1; }

dump_pogod_log() {
    if [ -f "$LOG_DIR/pogod.log" ]; then
        echo "----- pogod.log (tail) -----"
        tail -n 80 "$LOG_DIR/pogod.log" >&2 || true
        echo "----------------------------"
    fi
}

# Read a string-valued JSON field's value from stdin. Tolerates both compact
# ({"k":"v"}) and pretty-printed ({"k": "v"}) layouts that the various pogo
# CLI commands emit.
json_field() {
    grep -oE "\"$1\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" \
        | head -1 \
        | sed -E "s/^\"$1\"[[:space:]]*:[[:space:]]*\"([^\"]*)\"$/\1/"
}

# Match a "name": "<val>" pair without caring about whitespace.
json_has_name() {
    grep -qE "\"name\"[[:space:]]*:[[:space:]]*\"$1\""
}

http_get() {
    curl -sf "http://localhost:${TEST_PORT}$1"
}

# -----------------------------------------------------------------------------
# 1. Build pogo + pogod
# -----------------------------------------------------------------------------
step "1. build pogo + pogod into $BIN_DIR"

(
    cd "$REPO_ROOT"
    GOBIN="$BIN_DIR" go install ./cmd/pogo ./cmd/pogod
) || die "go install failed"

[ -x "$BIN_DIR/pogo" ]  || die "pogo binary not built"
[ -x "$BIN_DIR/pogod" ] || die "pogod binary not built"
command -v mg >/dev/null || die "mg not on PATH (install macguffin: go install github.com/drellem2/macguffin/cmd/mg@latest)"

# -----------------------------------------------------------------------------
# 2. Initialize sandbox profile
# -----------------------------------------------------------------------------
step "2. init sandbox: HOME=$HOME PORT=$TEST_PORT"

mg init >/dev/null || die "mg init failed in sandbox"

# Prefer the post-E2 'pogo init' command (which only scaffolds prompts —
# no daemon start, no mg init). Fall back to the narrow 'pogo agent prompt
# install' on older builds, which has the same scaffolding-only semantics.
# Avoid 'pogo install' here: it starts pogod itself and would race with the
# manual pogod start in step 3.
if pogo help 2>&1 | grep -qE '^[[:space:]]+init[[:space:]]'; then
    pogo init >/dev/null
    note "scaffolded ~/.pogo via 'pogo init'"
else
    pogo agent prompt install >/dev/null
    note "scaffolded ~/.pogo via 'pogo agent prompt install' (pogo init not available yet)"
fi

[ -f "$HOME/.pogo/agents/mayor.md" ]              && ok "mayor prompt present"               || hard "mayor.md missing"
[ -f "$HOME/.pogo/agents/templates/polecat.md" ]  && ok "polecat template present"           || hard "templates/polecat.md missing"

# Pin the coordinator's NAME to "mayor". mayor.md is mechanism (the file name
# stays put), but the coordinator agent's name comes from [agents] coordinator
# and defaults to DefaultCoordinatorName — which mg-2c17 restored to "mayor",
# though mg-ce47 had it at "ringmaster" and a future flip could move it again.
# The pin makes the suite independent of that: without a coordinator named
# "mayor", every "mayor" the script names resolves as an ordinary crew agent
# and is looked up at crew/mayor.md, which pogo init never scaffolds: `pogo
# agent start mayor` fails with "prompt file not found" and the crew legs of
# the suite (steps 3 and 8) can never run. Writing the config is also what enables
# pogod's prompt refresh + crew auto-start, so this exercises the production
# path rather than a config-less one no deployment uses.
mkdir -p "$HOME/.config/pogo"
cat > "$HOME/.config/pogo/config.toml" <<'EOF'
[agents]
coordinator = "mayor"
EOF

# -----------------------------------------------------------------------------
# 3. Start pogod
# -----------------------------------------------------------------------------
step "3. start pogod"

"$BIN_DIR/pogod" >"$LOG_DIR/pogod.log" 2>&1 &
POGOD_PID=$!

# Wait for /health.
for _ in $(seq 1 50); do
    if http_get /health >/dev/null 2>&1; then break; fi
    if ! kill -0 "$POGOD_PID" 2>/dev/null; then
        dump_pogod_log
        die "pogod exited before /health came up"
    fi
    sleep 0.2
done
sandbox_daemon_assert_owner "$POGOD_PID" "$TEST_PORT" "$LOG_DIR/pogod.log"
http_get /health >/dev/null && ok "pogod responds on /health" || { hard "pogod did not become healthy"; dump_pogod_log; }

# Mayor auto-start (only present once D1's frontmatter + pogod auto_start
# wiring has landed). Treat a manual fallback as a soft-pass so this script
# remains runnable on older states of main. The mayor inherits the
# POGO_AGENT_COMMAND we set above (fake-agent.sh).
sleep 2
if pogo agent list --json 2>/dev/null | json_has_name mayor; then
    ok "mayor auto-started from frontmatter"
    MAYOR_AUTOSTARTED=1
else
    START_OUT="$(pogo agent start mayor 2>&1)"
    START_RC=$?
    if [ "$START_RC" = "0" ]; then
        sleep 2
        LIST_OUT="$(pogo agent list --json 2>&1)"
        if printf '%s' "$LIST_OUT" | json_has_name mayor; then
            soft "mayor not auto-started; manual 'pogo agent start mayor' worked"
            MAYOR_AUTOSTARTED=0
        else
            note "agent start said: $START_OUT"
            note "agent list said: $LIST_OUT"
            hard "started mayor but it did not appear in agent list"
            MAYOR_AUTOSTARTED=0
        fi
    else
        note "agent start failed: $START_OUT"
        hard "could not start mayor at all"
        MAYOR_AUTOSTARTED=0
    fi
fi

# -----------------------------------------------------------------------------
# 4. Mayor accepts mail
# -----------------------------------------------------------------------------
step "4. mayor accepts mail"

# mg refuses mail to a name it has never seen, and pogod registers a mailbox for
# a polecat but not for the coordinator, so a fresh install has no mayor box.
# That is a product fault (mg-d2342); delete this line when it is fixed.
mg mail register mayor >/dev/null || hard "could not register the mayor mailbox"

mg mail send mayor --from=smoke --subject="hello" --body="ping from e2e smoke" >/dev/null \
    && ok "mg mail send → mayor succeeded" \
    || hard "mg mail send → mayor failed"

mg mail list mayor 2>&1 | grep -q "hello" \
    && ok "mayor's inbox shows the mail" \
    || hard "mayor's inbox did not contain the test mail"

# -----------------------------------------------------------------------------
# 5. Test repo with origin
# -----------------------------------------------------------------------------
step "5. set up test repo"

git init --bare -b main "$ORIGIN_REPO" >/dev/null
git init -b main "$WORK_REPO"          >/dev/null
(
    cd "$WORK_REPO"
    git config user.email smoke@pogo.test
    git config user.name  'Pogo Smoke'
    echo "# Smoke target" > README.md
    cat > test.sh <<'EOF'
#!/bin/bash
exit 0
EOF
    cat > build.sh <<'EOF'
#!/bin/bash
exit 0
EOF
    chmod +x test.sh build.sh
    git add README.md test.sh build.sh
    git commit -m "initial" >/dev/null
    git remote add origin "$ORIGIN_REPO"
    git push -q -u origin main
) || die "test repo setup failed"

note "origin: $ORIGIN_REPO"
note "work:   $WORK_REPO"

# -----------------------------------------------------------------------------
# 6. Polecat lifecycle: spawn → claim → commit → push → refinery merge → done
# -----------------------------------------------------------------------------
step "6. polecat handles a trivial work item"

# --repo, not --no-repo, and not the cwd: this item IS about a repo — $WORK_REPO
# is the checkout the spawn below hands the polecat. It was filed by cd-ing there
# and letting mg resolve the repo from the cwd, which is the shape that blocked
# the merge queue from the two Go fixtures mg-8595 fixed. It survived only
# because $SANDBOX is a mktemp path rather than one of the ephemeral pogo trees
# mg refuses; naming the repo does not depend on that (mg-1eb6).
WI_OUT="$(mg new --type=task --priority=medium --repo="$WORK_REPO" "smoke trivial work" 2>&1)"
WI_ID="$(printf '%s' "$WI_OUT" | grep -oE 'mg-[a-f0-9]+' | head -1)"
[ -n "$WI_ID" ] || { hard "could not create work item: $WI_OUT"; WI_ID=""; }

if [ -n "$WI_ID" ]; then
    note "work item: $WI_ID"
    POLECAT_NAME="${WI_ID#mg-}"
    # --template: "task" has no route in the worker-template map, and pogod
    # refuses an unrouted type rather than guess the build worker.
    pogo agent spawn-polecat "$POLECAT_NAME" \
        --template=polecat \
        --task="smoke trivial work" \
        --body="The fake agent handles this mechanically." \
        --id="$WI_ID" \
        --repo="$WORK_REPO" \
        --branch=main >/dev/null \
        && ok "polecat $POLECAT_NAME spawned" \
        || hard "polecat spawn failed"

    # Wait for the work item to be marked done by the polecat.
    DONE=0
    for _ in $(seq 1 60); do
        if mg show "$WI_ID" 2>/dev/null | grep -qE '^Status:[[:space:]]+(done|archived)'; then
            DONE=1; break
        fi
        sleep 2
    done
    [ "$DONE" = "1" ] && ok "work item $WI_ID marked done" || hard "work item $WI_ID not done within timeout"

    # Cross-check via the refinery: the merge request should be in the merged
    # state. The refinery emits a JSON array, one MR per object — split on
    # objects so we can inspect the one whose branch matches.
    HISTORY_JSON="$(http_get /refinery/history 2>/dev/null || true)"
    MR_LINE="$(printf '%s' "$HISTORY_JSON" \
        | tr '}' '\n' \
        | grep "polecat-${POLECAT_NAME}" \
        | head -1)"
    if [ -n "$MR_LINE" ]; then
        STATUS="$(printf '%s' "$MR_LINE" | json_field status)"
        if [ "$STATUS" = "merged" ]; then
            ok "refinery merged polecat-${POLECAT_NAME}"
        else
            hard "refinery did not merge polecat-${POLECAT_NAME} (status=${STATUS:-unknown})"
        fi
    else
        hard "refinery has no record of polecat-${POLECAT_NAME}"
    fi
fi

# -----------------------------------------------------------------------------
# 7. Refinery rejects a bad branch (quality gate fails)
# -----------------------------------------------------------------------------
step "7. refinery rejects a branch whose gate fails"

BAD_BRANCH="bad-branch-$$"
(
    cd "$WORK_REPO"
    # Refresh main in case section 6 advanced it via the refinery.
    git fetch -q origin main
    git checkout -q main
    git reset --hard -q origin/main
    git checkout -q -b "$BAD_BRANCH"
    cat > test.sh <<'EOF'
#!/bin/bash
echo "intentional gate failure" >&2
exit 1
EOF
    chmod +x test.sh
    git add test.sh
    git commit -q -m "test: intentionally break gate"
    git push -q origin "$BAD_BRANCH"
    git checkout -q main
) || die "could not push bad branch"

SUBMIT_OUT="$(pogo refinery submit "$BAD_BRANCH" \
    --repo="$WORK_REPO" --author=smoke --target=main --json 2>&1)"
BAD_MR="$(printf '%s' "$SUBMIT_OUT" | json_field id)"
[ -n "$BAD_MR" ] && ok "refinery accepted submit (id=$BAD_MR)" || hard "submit returned no id: $SUBMIT_OUT"

if [ -n "$BAD_MR" ]; then
    BAD_STATUS=""
    for _ in $(seq 1 45); do
        BAD_STATUS="$(http_get "/refinery/mr/$BAD_MR" 2>/dev/null | json_field status)"
        case "$BAD_STATUS" in
            merged) hard "bad branch was merged — gate not enforced!"; break ;;
            failed) ok "refinery rejected bad branch (status=failed)"; break ;;
        esac
        sleep 2
    done
    [ "$BAD_STATUS" = "failed" ] || [ "$BAD_STATUS" = "merged" ] || hard "refinery did not finalize bad branch (last status=${BAD_STATUS:-unknown})"
fi

# -----------------------------------------------------------------------------
# 8. Crew crash → pogod respawns
# -----------------------------------------------------------------------------
step "8. crew crash → pogod respawns mayor"

# Locate the mayor's PID from pogod's own /agents output — the authoritative
# source, and the only one that actually works.
#
# This used to `pgrep -f "pogo-crew-mayor"`, on the stated reasoning that it
# found "the actual leaf process (sleep, after fake-agent's exec)". That is
# backwards, and the lookup was dead: pogo-crew-<name> is a DISPLAY label
# (agent.ProcessName) surfaced in `pogo agent list` and the process_name JSON
# field. No process ever carries it in argv. fake-agent's `exec sleep 86400`
# is what *destroys* the argv, not what creates the name — a live mayor's
# command line is literally "sleep 86400", so `pgrep -f pogo-crew-mayor`
# returns empty against a healthy fleet (measured: rc=1, mg-710c).
#
# Scope the pid to the named agent. The old fallback took `head -1` over the
# whole document, which is whichever agent sorts first — often the step-6
# polecat, not the mayor. That would kill the wrong process and then compare
# the wrong pids.
agent_pid() {
    local pid
    pid="$(http_get /agents 2>/dev/null \
        | tr '{' '\n' \
        | grep "\"name\"[[:space:]]*:[[:space:]]*\"$1\"" \
        | grep -oE '"pid"[[:space:]]*:[[:space:]]*[0-9]+' \
        | grep -oE '[0-9]+$' \
        | head -1)"
    # An agent that is not running (stopped, parked, never spawned) is still
    # listed, but with pid 0. Never hand that back as a pid.
    #
    # This is load-bearing, not defensive dressing. 0 is not a process: to
    # kill(2) it means "every process in the caller's process group". So
    # `kill -0 0` SUCCEEDS, and `kill -9 0` would kill the test harness
    # itself. A parked mayor returning 0 therefore satisfies every check
    # below — non-empty, different from the old pid, and "alive" — and
    # reports a dead agent as a successful respawn. That is the exact
    # vacuous pass this test exists to not have; it was observed live by
    # parking the mayor and watching step 8 go green (mg-710c).
    [ -n "$pid" ] && [ "$pid" -gt 0 ] 2>/dev/null || return 0
    printf '%s' "$pid"
}

mayor_pid() { agent_pid mayor; }

MAYOR_PID="$(mayor_pid)"

if [ -z "$MAYOR_PID" ]; then
    hard "could not find mayor PID for crash test"
elif ! kill -0 "$MAYOR_PID" 2>/dev/null; then
    # Precondition: the thing we are about to kill must actually be running.
    # Without this, "it came back" is not a claim about respawn at all.
    hard "mayor pid=$MAYOR_PID is not alive before the crash test"
else
    note "killing mayor pid=$MAYOR_PID"
    kill -9 "$MAYOR_PID" 2>/dev/null || true
    # Give pogod's onExit + 2s backoff time to respawn.
    sleep 5
    # Re-read through the same name-scoped lookup. No second, looser fallback
    # here: an unscoped `head -1` would happily report some other agent's pid
    # as "the mayor came back" and turn a real regression green.
    NEW_PID="$(mayor_pid)"
    if [ -n "$NEW_PID" ] && [ "$NEW_PID" != "$MAYOR_PID" ] && kill -0 "$NEW_PID" 2>/dev/null; then
        ok "mayor respawned (was=$MAYOR_PID, now=$NEW_PID)"
    else
        hard "mayor not respawned after crash (was=$MAYOR_PID, now=${NEW_PID:-none})"
    fi
fi

# -----------------------------------------------------------------------------
# 9. Recovery agent: enqueue → drain → archive (no real kickstart)
# -----------------------------------------------------------------------------
# Exercises the tier-3 recovery script (mg-6749) end-to-end without
# touching the user's real launchctl / pogod. We:
#   - run pogo-recovery.sh directly (rather than via launchd) so the test
#     does not need to bootstrap a plist;
#   - point POGO_RECOVERY_DIR at the sandbox so we don't pollute the user's
#     ~/.pogo/recovery/;
#   - shadow `launchctl` via a stub on $PATH so the script's kickstart call
#     records the invocation and exits 0 instead of really restarting pogod;
#   - drive the script from `pogo recovery request` (the polecat-facing
#     entrypoint) to also cover the tmp+rename enqueue path.
step "9. recovery agent enqueue + drain (stubbed launchctl)"

REC_BASE="$SANDBOX/recovery"
mkdir -p "$REC_BASE/bin"
export POGO_RECOVERY_DIR="$REC_BASE/state"

# Stub launchctl: record the args we receive and exit 0.
LAUNCHCTL_LOG="$REC_BASE/launchctl.log"
cat > "$REC_BASE/bin/launchctl" <<EOF
#!/bin/bash
echo "\$@" >> "$LAUNCHCTL_LOG"
exit 0
EOF
chmod +x "$REC_BASE/bin/launchctl"

REC_SCRIPT="$REPO_ROOT/scripts/launchd/pogo-recovery.sh"
[ -x "$REC_SCRIPT" ] && ok "pogo-recovery.sh present + executable" || hard "pogo-recovery.sh missing or not executable"

# Step 9a: pogo recovery request enqueues a .req file via the temp+rename path.
REQ_OUT="$(pogo recovery request --reason="e2e-test" --requester="smoke" 2>&1)"
REQ_RC=$?
[ "$REQ_RC" = "0" ] && ok "pogo recovery request exited 0" || hard "pogo recovery request failed: $REQ_OUT"

QUEUE_DIR="$POGO_RECOVERY_DIR/queue"
PROCESSED_DIR="$POGO_RECOVERY_DIR/processed"
FAILED_DIR="$POGO_RECOVERY_DIR/failed"

REQ_COUNT="$(ls -1 "$QUEUE_DIR"/*.req 2>/dev/null | wc -l | tr -d ' ')"
[ "$REQ_COUNT" = "1" ] && ok ".req file landed in queue (count=$REQ_COUNT)" || hard "expected 1 .req in queue, got $REQ_COUNT"

# No .tmp files should be visible — atomic rename means we only ever see *.req.
TMP_COUNT="$(ls -1 "$QUEUE_DIR"/.tmp-* 2>/dev/null | wc -l | tr -d ' ')"
[ "$TMP_COUNT" = "0" ] && ok "no .tmp files leaked into queue" || hard "expected 0 .tmp files, got $TMP_COUNT"

# Step 9b: drive the recovery script with the stubbed launchctl on PATH.
PATH="$REC_BASE/bin:$PATH" bash "$REC_SCRIPT" >"$REC_BASE/run1.log" 2>&1
RUN1_RC=$?
[ "$RUN1_RC" = "0" ] && ok "recovery script run #1 exited 0" || { hard "recovery script run #1 rc=$RUN1_RC"; cat "$REC_BASE/run1.log" >&2; }

# After draining, queue is empty and the .req has moved to processed/.
LEFT="$(ls -1 "$QUEUE_DIR"/*.req 2>/dev/null | wc -l | tr -d ' ')"
[ "$LEFT" = "0" ] && ok "queue drained after run #1" || hard "queue not drained ($LEFT .req files remain)"

PROC_COUNT="$(ls -1 "$PROCESSED_DIR"/*.req 2>/dev/null | wc -l | tr -d ' ')"
[ "$PROC_COUNT" = "1" ] && ok ".req archived to processed/" || hard "expected 1 archived, got $PROC_COUNT"

# launchctl was called exactly once with kickstart -k against com.pogo.daemon.
KICK_LINES="$(grep -c "kickstart -k gui/.*/com.pogo.daemon" "$LAUNCHCTL_LOG" 2>/dev/null || echo 0)"
[ "$KICK_LINES" = "1" ] && ok "stubbed launchctl saw exactly one kickstart -k" || hard "expected 1 kickstart call, got $KICK_LINES (log: $(cat "$LAUNCHCTL_LOG" 2>/dev/null))"

# Recovery script must NEVER kill -9 pogod (acceptance criterion #4).
grep -q "kill -9" "$REC_SCRIPT" && hard "recovery script contains 'kill -9' (forbidden)" || ok "recovery script never uses kill -9"

# Step 9c: rate-limit. last_restart is fresh; second drain should defer.
pogo recovery request --reason="rate-limit-probe" --requester="smoke" >/dev/null
# Run it in its own process group (set -m): it leaves a backgrounded sleep+touch
# behind, and the group is the only handle on that once the script has exited.
set -m
PATH="$REC_BASE/bin:$PATH" bash "$REC_SCRIPT" >"$REC_BASE/run2.log" 2>&1 &
RUN2_PID=$!
set +m
wait "$RUN2_PID"
RUN2_RC=$?
kill -TERM -- "-$RUN2_PID" 2>/dev/null || true
[ "$RUN2_RC" = "0" ] && ok "recovery script run #2 exited 0" || hard "recovery script run #2 rc=$RUN2_RC"

# After the rate-limited run, the .req should still be in queue (deferred)
# and launchctl should have been called only the original 1 time.
DEFER_COUNT="$(ls -1 "$QUEUE_DIR"/*.req 2>/dev/null | wc -l | tr -d ' ')"
[ "$DEFER_COUNT" = "1" ] && ok "rate-limited request deferred in queue" || hard "expected 1 deferred .req, got $DEFER_COUNT"

KICK_LINES2="$(grep -c "kickstart -k gui/.*/com.pogo.daemon" "$LAUNCHCTL_LOG" 2>/dev/null || echo 0)"
[ "$KICK_LINES2" = "1" ] && ok "rate limit suppressed second kickstart (still 1 total)" || hard "expected 1 kickstart total after rate-limited run, got $KICK_LINES2"

# -----------------------------------------------------------------------------
# Done — cleanup runs in trap
# -----------------------------------------------------------------------------
step "smoke test complete"
echo "  ran $TESTS_RUN checks; $TESTS_PASSED passed"
