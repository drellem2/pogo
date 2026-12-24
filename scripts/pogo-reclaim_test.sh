#!/usr/bin/env bash
# Tests for scripts/launchd/pogo-reclaim.sh — the size-triggered Go module
# cache reclaim (mg-b7c3).
#
# ---------------------------------------------------------------------------
# THE ASSERTIONS THIS SUITE EXISTS FOR
# ---------------------------------------------------------------------------
# The ticket's complaint is MISATTRIBUTION: a full disk that presents as a
# broken branch. A reclaim job is an artifact of the same kind as the defect it
# remedies, so the failure available to it is misattribution in the other
# direction — a job that ran, wrote a reassuring line, and left the disk full.
# Sections 2 and 6 are the two shapes of that, and everything else is scaffolding
# around them:
#
#   §2  Disk low, cache SMALL. The reclaim cannot help. It must NOT run
#       `go clean`, must NOT exit 0, and must say in words that the module cache
#       is not what is filling the volume. A free-space-only trigger passes this
#       section by deleting a 680M cache and reporting success, which is the
#       exact reading that costs a morning of wrong diagnosis.
#   §6  Disk low, cache LARGE, reclaim SUCCEEDS, disk STILL low. The job did
#       everything it can do and the condition persists. It must say so rather
#       than let a successful reclaim stand as "the disk is handled".
#
# Section 3 is the other half of the AND: a large cache on a healthy disk must
# not be deleted, and the `du` that would measure it must not even be paid.
#
# Nothing here stubs the script's logic. `df`, `du`, `go`, `pgrep`, `pogo` and
# `mg` are replaced by recording stubs on PATH — the real script runs, takes
# real branches, and every assertion is on what it did and what it said.
set -u

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SCRIPT="$HERE/launchd/pogo-reclaim.sh"

# shellcheck source=/dev/null
source "$HERE/pogo-sandbox"
pogo_sandbox_create reclaim
trap pogo_sandbox_down EXIT
pogo_sandbox_isolate

PASS=0
FAIL=0
pass() { PASS=$((PASS + 1)); echo "  PASS: $1"; }
fail() { FAIL=$((FAIL + 1)); echo "  FAIL: $1" >&2; }

echo "=== pogo-reclaim.sh tests ==="

if [ ! -x "$SCRIPT" ]; then
    echo "  FAIL: $SCRIPT is missing or not executable" >&2
    echo "=== 0 passed, 1 failed ==="
    exit 1
fi

WORK=""
STUBS=""
OUT=""
RC=0

GB=1048576 # KB in a GiB

# fixture resets the canned world. Every knob is a file so a test can rewrite
# one line and re-run without rebuilding the stubs.
#
#   free/total/used   what `df -Pk` reports, in KB
#   cache             what `du -sk` reports, in KB ("" = du fails)
#   clean_rc          exit code of `go clean -modcache`
#   clean_frees       KB that free space gains when the clean succeeds
#   trim_frees        KB that free space gains once the build-cache trim has
#                     removed gocache/00/old1-a (the trim itself is REAL: a real
#                     `find -delete` against real files with real mtimes)
#   du.map            "<path>\t<kb>" rows for any path other than the module
#                     cache; kb "hang" makes that du sleep past any bound,
#                     kb "real" runs the system du on the path
fixture() {
    WORK="$(mktemp -d)"
    STUBS="$WORK/bin"
    mkdir -p "$STUBS" "$WORK/modcache" "$WORK/state"
    : > "$WORK/du.map"

    # A real Go build cache, laid out as Go lays it out. Ages in seconds.
    local gc="$WORK/gocache"
    mkdir -p "$gc/00" "$gc/ab" "$gc/fuzz"
    printf '%s\n' "This directory holds cached build artifacts from the Go build system." > "$gc/README"
    echo 1700000000 > "$gc/trim.txt"
    for f in 00/old1-a 00/old1-d ab/stale-d ab/new-a 00/notanentry fuzz/old-a; do echo x > "$gc/$f"; done
    age() { perl -e '$t = time - shift; utime $t, $t, @ARGV' "$@"; }
    age $((3 * 86400)) "$gc/00/old1-a" "$gc/00/old1-d" "$gc/00/notanentry" "$gc/fuzz/old-a" "$gc/README" "$gc/trim.txt"
    age $((25 * 3600)) "$gc/ab/stale-d"
    age $((60 * 60)) "$gc/ab/new-a" # used an hour ago: today's working set

    echo "0" > "$WORK/clean_rc"
    echo "0" > "$WORK/clean_frees"
    echo "[]" > "$WORK/refinery.json"
    : > "$WORK/calls.log"
    : > "$WORK/mail.log"

    cat > "$STUBS/df" <<'EOF'
#!/usr/bin/env bash
echo "df $*" >> "$WORK_DIR/calls.log"
[ -s "$WORK_DIR/df.broken" ] && { echo "df: nope" >&2; exit 1; }
free="$(cat "$WORK_DIR/free")"
total="$(cat "$WORK_DIR/total")"
if [ -s "$WORK_DIR/trim_frees" ] && [ ! -e "$WORK_DIR/gocache/00/old1-a" ]; then
    free=$((free + $(cat "$WORK_DIR/trim_frees")))
fi
if [ -s "$WORK_DIR/used" ]; then used="$(cat "$WORK_DIR/used")"; else used=$((total - free)); fi
echo "Filesystem 1024-blocks Used Available Capacity Mounted-on"
echo "/dev/fake $total $used $free 99% /Fake/Volume"
EOF

    cat > "$STUBS/du" <<'EOF'
#!/usr/bin/env bash
echo "du $*" >> "$WORK_DIR/calls.log"
for a in "$@"; do
    case "$a" in -*) continue ;; esac
    if [ "$a" = "$WORK_DIR/modcache" ]; then
        kb="$(cat "$WORK_DIR/cache" 2>/dev/null)"
        [ -z "$kb" ] && { echo "du: cannot read" >&2; exit 1; }
    else
        kb="$(awk -F '\t' -v p="$a" '$1 == p { print $2 }' "$WORK_DIR/du.map")"
        [ -z "$kb" ] && kb=0
    fi
    [ "$kb" = hang ] && exec sleep 30
    [ "$kb" = real ] && kb="$(/usr/bin/du -sk "$a" | awk '{ print $1 }')"
    printf '%s\t%s\n' "$kb" "$a"
done
EOF

    cat > "$STUBS/sysctl" <<'EOF'
#!/usr/bin/env bash
[ "$*" = "-n vm.swapusage" ] && cat "$WORK_DIR/swap"
EOF
    echo "total = 5120.00M  used = 3737.56M  free = 1382.44M  (encrypted)" > "$WORK/swap"

    # top answers only the exact question the script should ask, in top's layout:
    # a header block, then the row. $WORK/top holds "MEM CMPRS"; absent = fails.
    cat > "$STUBS/top" <<'EOF'
#!/usr/bin/env bash
echo "top $*" >> "$WORK_DIR/calls.log"
[ "$*" = "-l 1 -pid 88395 -stats pid,command,mem,cmprs" ] && [ -s "$WORK_DIR/top" ] || { echo "top: nope" >&2; exit 1; }
printf 'Processes: 443 total\nPhysMem: 31G used (8824M wired, 14G compressor), 213M unused.\n\n'
printf 'PID    COMMAND   MEM CMPRS\n88395  fseventsd %s\n' "$(cat "$WORK_DIR/top")"
EOF

    cat > "$STUBS/go" <<'EOF'
#!/usr/bin/env bash
echo "go $*" >> "$WORK_DIR/calls.log"
case "$1 ${2:-}" in
    "env GOMODCACHE") echo "$WORK_DIR/modcache" ;;
    "env GOCACHE") echo "$WORK_DIR/gocache" ;;
    "clean -modcache")
        rc="$(cat "$WORK_DIR/clean_rc")"
        if [ "$rc" = "0" ]; then
            free="$(cat "$WORK_DIR/free")"
            echo $((free + $(cat "$WORK_DIR/clean_frees"))) > "$WORK_DIR/free"
            echo 0 > "$WORK_DIR/cache"
        else
            echo "go: clean failed" >&2
        fi
        exit "$rc" ;;
    *) exit 0 ;;
esac
EOF

    cat > "$STUBS/pgrep" <<'EOF'
#!/usr/bin/env bash
echo "pgrep $*" >> "$WORK_DIR/calls.log"
name="${!#}"
if [ -s "$WORK_DIR/pgrep.$name" ]; then cat "$WORK_DIR/pgrep.$name"; exit 0; fi
exit 1
EOF

    cat > "$STUBS/pogo" <<'EOF'
#!/usr/bin/env bash
echo "pogo $*" >> "$WORK_DIR/calls.log"
if [ "$1 $2" = "refinery queue" ]; then
    # The CLI writes advisories to stderr; emit one unconditionally so a reader
    # that folds stderr into the JSON fails this suite rather than the box.
    echo "advisory: this is stderr and must not reach the parser" >&2
    cat "$WORK_DIR/refinery.json" 2>/dev/null
fi
if [ "$1 $2" = "config get" ]; then
    # Not mayor/human, so a name read from config cannot pass for the fallback.
    [ -s "$WORK_DIR/config.broken" ] && { cat "$WORK_DIR/config.broken"; exit "$(cat "$WORK_DIR/config_rc")"; }
    case "$3" in
        agents.coordinator) echo coord ;;
        agents.escalation_box) echo person ;;
        *) exit 1 ;;
    esac
fi
exit 0
EOF

    cat > "$STUBS/mg" <<'EOF'
#!/usr/bin/env bash
{ echo "mg $*"; echo "--- body ---"; cat; } >> "$WORK_DIR/mail.log"
[ -e "$WORK_DIR/mg_refuses.$3" ] && exit 3
exit "$(cat "$WORK_DIR/mg_rc" 2>/dev/null || echo 0)"
EOF

    chmod +x "$STUBS"/*
    echo 0 > "$WORK/mg_rc"
}

# run invokes the real script against the canned world.
run() {
    OUT="$(
        WORK_DIR="$WORK" \
        PATH="$STUBS:$PATH" \
        POGO_RECLAIM_STATE_DIR="$WORK/state" \
        POGO_RECLAIM_FREE_FLOOR_GB="${FREE_FLOOR:-20}" \
        POGO_RECLAIM_CACHE_FLOOR_GB="${CACHE_FLOOR:-5}" \
        POGO_RECLAIM_CRITICAL_FREE_GB="${CRITICAL_FREE:-2}" \
        POGO_HOME="$WORK/pogo" \
        POGO_RECLAIM_TMPDIR="$WORK/tmp" \
        POGO_RECLAIM_CLAUDE_TMP="$WORK/claude" \
        POGO_RECLAIM_DOCKER_RAW="$WORK/Docker.raw" \
        env "$@" bash "$SCRIPT" 2>&1
    )"
    RC=$?
}

cleanup() { [ -n "$WORK" ] && rm -rf "$WORK"; }

called() { grep -q "^$1" "$WORK/calls.log"; }
# mails counts attempted sends; mails_to NAME counts those to one recipient.
mails() { grep -c '^mg mail send ' "$WORK/mail.log"; }
mails_to() { grep -c "^mg mail send $1 " "$WORK/mail.log"; }
gc_has() { [ -e "$WORK/gocache/$1" ]; }
du_map() { printf '%s\t%s\n' "$1" "$2" >> "$WORK/du.map"; }

# ---------------------------------------------------------------------------
# 1. HEALTHY DISK — the steady state, and the case that must cost nothing
# ---------------------------------------------------------------------------
# The interval fires 48 times a day. If a fire on a healthy box paid for a `du`
# of a multi-gigabyte tree, the sampling rate would be the cost. So this asserts
# the ORDER of the measurements, not just the verdict: `du` must never run.
echo "-- 1. healthy disk: above the free floor --"
fixture
echo $((200 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache" # large cache — and irrelevant, because ANDed
run
[ "$RC" -eq 0 ] && pass "exits 0" || fail "expected 0, got $RC"
called "du -sk $WORK/modcache" && fail "measured the module cache on a healthy disk (that du must be paid only when the disk is low)" || pass "never paid for the module-cache du"
called "du -sk $WORK/gocache" && pass "paid exactly the build-cache cap du (the cap arm is on by default)" || fail "the cap arm did not measure the build cache"
gc_has 00/old1-a && pass "under the cap: trimmed nothing on a healthy disk" || fail "trimmed the build cache on a healthy disk with the cache under its cap"
cleanup

echo "-- 1b. healthy disk with the cap arm off: one df, and no du at all --"
fixture
echo $((200 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
run POGO_RECLAIM_BUILDCACHE_CAP_GB=0
[ "$RC" -eq 0 ] && pass "exits 0" || fail "expected 0, got $RC"
called du && fail "paid for a du on a healthy disk with the cap disabled" || pass "never paid for any du"
called "go clean" && fail "reclaimed a 7G cache on a box with 200G free" || pass "did not reclaim"
case "$OUT" in *"above the floor"*) pass "says why it did nothing" ;; *) fail "no explanation: $OUT" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 2. THE MISATTRIBUTION CASE — disk low, cache small
# ---------------------------------------------------------------------------
# This is this box on 2026-08-12 after a manual clean: 99% full, 680M cache.
# A free-space-only trigger fires here, deletes 680M, exits 0 and logs a success.
# Every full-disk build failure after that gets attributed to the branch.
echo "-- 2. CANNOT HELP: disk low, cache small --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache" # 680M, the measured plateau
run
[ "$RC" -eq 4 ] && pass "exits 4 (CANNOT HELP), not 0" || fail "expected 4, got $RC — a reassuring exit 0 here is the defect"
called "go clean" && fail "ran go clean for 680M against a 453G fill" || pass "refused to fire"
case "$OUT" in *"is NOT what is filling this volume"*) pass "names the cache as not the cause" ;; *) fail "did not say the cache is not the cause: $OUT" ;; esac
case "$OUT" in *"needs somebody to clear it, not a cron"*) pass "says what it cannot do" ;; *) fail "no cannot-fix statement" ;; esac
case "$OUT" in *"680M"*) pass "quotes the measured cache size" ;; *) fail "no cache size in output" ;; esac
[ "$(mails_to coord) $(mails_to person) $(mails)" = "1 0 1" ] && pass "one mail, to the coordinator, none to the escalation box" || fail "wrong recipients: $(grep '^mg ' "$WORK/mail.log")"
grep -q "^mg mail send coord --from=pogo-reclaim " "$WORK/mail.log" && pass "the sender is pogo-reclaim, not the coordinator itself" || fail "wrong sender: $(grep '^mg ' "$WORK/mail.log")"
grep -q "NOT an account of the volume" "$WORK/mail.log" && pass "the mail carries the scope caveat too" || fail "the caveat did not travel into the mail"
cleanup

echo "-- 2b. a DRY RUN of the CANNOT HELP case mails nobody (mg-ae217) --"
# §2 above is the positive control: the same world, not a dry run, does mail.
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
run POGO_RECLAIM_DRY_RUN=1
[ "$RC" -eq 4 ] && pass "a dry run still reports the verdict it would reach (4)" || fail "expected 4, got $RC: $OUT"
[ -s "$WORK/mail.log" ] && fail "a dry run sent a real alert: $(head -1 "$WORK/mail.log")" || pass "a dry run sent no mail"
[ -e "$WORK/state/last_alert" ] && fail "a dry run stamped the alert cooldown, silencing the next real alert" || pass "a dry run left the cooldown stamp alone"
case "$OUT" in *"DRY RUN: alert NOT sent"*"mail coord"*) pass "says which alert it would have sent" ;; *) fail "the suppressed alert is not in the log: $OUT" ;; esac
case "$OUT" in *"alert sent to"*) fail "the log claims an alert was sent" ;; *) pass "the log does not claim a send" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 3. THE RECLAIM ITSELF — disk low, cache large
# ---------------------------------------------------------------------------
# The condition that produced the ticket: 571 MiB free, 7.3G cache.
echo "-- 3. reclaim: disk low, cache large --"
fixture
echo $((10 * GB)) > "$WORK/free" # below the 20G floor, above the 2G critical
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB + 300 * 1024)) > "$WORK/cache"
echo $((7 * GB)) > "$WORK/clean_frees"
run
[ "$RC" -eq 0 ] && pass "exits 0" || fail "expected 0, got $RC: $OUT"
called "go clean -modcache" && pass "ran go clean -modcache" || fail "did not reclaim"
case "$OUT" in *"reclaimed 7.0G"*) pass "reports the reclaimed amount from a re-measurement, not from the du" ;; *) fail "no reclaimed figure: $OUT" ;; esac
case "$OUT" in *"WHAT THIS DOES NOT FIX"*) pass "prints the scope note on a SUCCESSFUL run" ;; *) fail "the caveat is missing from the success path — which is the path that gets read" ;; esac
case "$OUT" in *"HEADROOM, NOT A FIX"*) pass "says headroom, not a fix" ;; *) fail "no headroom/fix distinction" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 4. THE SCOPE NOTE IS COMPUTED, NOT A FIXED SENTENCE
# ---------------------------------------------------------------------------
# A hardcoded "the volume is still 99% full" would be right today and wrong
# forever after, and a caveat that has gone stale is worse than none: it is a
# false statement in the place a reader looks for the true one. So the same code
# path must produce different numbers for different fills.
echo "-- 4. the scope note reports THIS run's numbers --"
fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo $((7 * GB)) > "$WORK/clean_frees"
run
NOTE_A="$(printf '%s\n' "$OUT" | grep '% capacity:' | head -1)"
cleanup

fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo $((300 * GB)) > "$WORK/clean_frees" # a fill that mostly went away
run
NOTE_B="$(printf '%s\n' "$OUT" | grep '% capacity:' | head -1)"
cleanup

if [ -n "$NOTE_A" ] && [ -n "$NOTE_B" ] && [ "$NOTE_A" != "$NOTE_B" ]; then
    pass "two different fills produce two different statements"
    echo "      A: $NOTE_A"
    echo "      B: $NOTE_B"
else
    fail "the scope note did not vary with the fill (A='$NOTE_A' B='$NOTE_B')"
fi

# ---------------------------------------------------------------------------
# 5. IN-FLIGHT BUILDS
# ---------------------------------------------------------------------------
# `go clean -modcache` deletes trees a running build is READING. A build that
# loses them fails with a missing-file error — which reads like a broken branch,
# i.e. this ticket's own complaint, caused by this ticket's own fix.
echo "-- 5. deferral while something is building --"
fixture
echo $((10 * GB)) > "$WORK/free" # low, but well above the 2G critical floor
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo "4242" > "$WORK/pgrep.go"
run
[ "$RC" -eq 5 ] && pass "exits 5 (DEFERRED)" || fail "expected 5, got $RC"
called "go clean" && fail "deleted the module cache out from under a running build" || pass "did not touch the cache"
case "$OUT" in *"DEFERRED"*) pass "says it deferred and why" ;; *) fail "no deferral line: $OUT" ;; esac
cleanup

echo "-- 5a. the in-flight probe cannot be blind to its own ancestors (mg-19e4) --"
# `pgrep` excludes the calling process AND ALL OF ITS ANCESTORS unless passed -a
# (man pgrep). This count is a DEFER-GUARD, so the direction of that error is
# the dangerous one: a reclaim running underneath a build is told nothing is
# building and deletes the module cache the compile is reading — this suite's
# §5 complaint, produced by §5's own remedy.
#
# THE CONTROL IS LIVE, not stubbed, because the property under test belongs to
# the real pgrep and nothing about a stub could establish it. A symlink to
# /bin/sh gives an ancestor with a unique exact process name, so the two
# readings differ only in the flag.
ANC_DIR="$(mktemp -d)"
ln -sf /bin/sh "$ANC_DIR/pogoreclaimanc"
ANC_OUT="$("$ANC_DIR/pogoreclaimanc" -c 'echo "plain=$(pgrep -x pogoreclaimanc | wc -l | tr -d " ") ancestors=$(pgrep -ax pogoreclaimanc | wc -l | tr -d " ")"' 2>/dev/null)"
case "$ANC_OUT" in
    "plain=0 ancestors="[1-9]*)
        pass "premise: pgrep -x reports 0 for a process that IS the caller's ancestor, while pgrep -ax finds it ($ANC_OUT)" ;;
    *)
        fail "the ancestor-exclusion control did not reproduce ($ANC_OUT) — the -a below may be load-bearing for a reason this box no longer exhibits, or may have stopped being needed" ;;
esac
rm -rf "$ANC_DIR"

# And the script must actually pass the flag. The stub records its whole argv,
# so this reads the invocation rather than the source: a rewrite that keeps the
# comment and drops the flag fails here.
fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
run
called "pgrep -ax go" \
    && pass "the in-flight process check asks pgrep to include ANCESTORS — without -a a reclaim under a build reads as a quiet box" \
    || fail "the in-flight check ran pgrep without -a: $(grep '^pgrep' "$WORK/calls.log" | tr '\n' ' ')"
cleanup

echo "-- 5b. deferral on an in-flight refinery merge --"
fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
cat > "$WORK/refinery.json" <<'EOF'
[{"id":"mr-1","status":"processing"},{"id":"mr-2","status":"queued"}]
EOF
run
[ "$RC" -eq 5 ] && pass "exits 5 on a processing MR" || fail "expected 5, got $RC: $OUT"
called "go clean" && fail "ran a modcache clean during a merge gate" || pass "did not touch the cache"
case "$OUT" in *"refinery merge"*) pass "names the refinery as the reason" ;; *) fail "did not name the merge: $OUT" ;; esac
cleanup

echo "-- 5c. the critical floor overrides the deferral --"
fixture
echo $((1 * GB / 2)) > "$WORK/free" # ~500M — the observed 571 MiB
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo $((7 * GB)) > "$WORK/clean_frees"
echo "4242" > "$WORK/pgrep.go"
run
[ "$RC" -eq 0 ] && pass "reclaims anyway below the critical floor" || fail "expected 0, got $RC: $OUT"
called "go clean -modcache" && pass "ran the clean" || fail "deferred at 500M free — the in-flight build fails either way"
case "$OUT" in *"NOT deferring"*) pass "states the override" ;; *) fail "override not stated: $OUT" ;; esac
cleanup

echo "-- 5d. an unanswerable in-flight check proceeds and SAYS SO --"
# Deferring forever on a question that cannot be answered is how the disk fills:
# a full volume breaks EVERY build, an ill-timed clean breaks one. So the tie is
# broken toward proceeding — but the log must not then read as a clean check.
fixture
echo $((10 * GB)) > "$WORK/free" # above the critical floor, so the check is REACHED
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo $((7 * GB)) > "$WORK/clean_frees"
rm -f "$WORK/refinery.json" # daemon down: the query returns nothing
run
[ "$RC" -eq 0 ] && pass "daemon down: proceeds rather than blocking" || fail "expected 0, got $RC: $OUT"
case "$OUT" in *"in-flight check PARTIAL"*) pass "reports the check as PARTIAL rather than passing silently" ;; *) fail "silently treated an unmade check as a pass: $OUT" ;; esac
cleanup

fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo $((7 * GB)) > "$WORK/clean_frees"
rm -f "$STUBS/pogo" # the CLI is not installed at all
run PATH="$STUBS:/usr/bin:/bin"
[ "$RC" -eq 0 ] && pass "no \`pogo\` on PATH: proceeds" || fail "expected 0, got $RC: $OUT"
case "$OUT" in *"\`pogo\` is not on PATH"*) pass "names the missing CLI" ;; *) fail "did not name what was missing: $OUT" ;; esac
cleanup

echo "-- 5e. the queue parse reads STDOUT ONLY --"
# The CLI writes advisories to stderr (the stub emits one on every call). A
# reader that folds them into the JSON gets an unparseable blob, which renders
# as "no MRs" — a deferral check that silently stops deferring.
fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
cat > "$WORK/refinery.json" <<'JSON'
[{"id":"mr-1","status":"processing"}]
JSON
run
[ "$RC" -eq 5 ] && pass "still sees the processing MR through the stderr advisory" || fail "expected 5, got $RC: $OUT"
cleanup

# ---------------------------------------------------------------------------
# 6. THE RECLAIM WORKED AND THE DISK IS STILL FULL
# ---------------------------------------------------------------------------
# The second shape of "but we installed the cron". Everything succeeded and the
# condition persists.
echo "-- 6. still below the floor after a successful reclaim --"
fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo $((7 * GB)) > "$WORK/clean_frees" # 8G free afterwards: still under the 20G floor
run
[ "$RC" -eq 0 ] && pass "exits 0 — the reclaim genuinely succeeded" || fail "expected 0, got $RC"
case "$OUT" in *"STILL BELOW THE FLOOR"*) pass "says the reclaim was not enough" ;; *) fail "a successful reclaim that fixed nothing reported only success: $OUT" ;; esac
[ "$(mails_to coord) $(mails)" = "1 1" ] && pass "told the coordinator, and only the coordinator" || fail "nobody was told the reclaim was not enough"
cleanup

# ---------------------------------------------------------------------------
# 7. THINGS THAT CANNOT BE MEASURED MUST NOT RENDER AS A PASS
# ---------------------------------------------------------------------------
echo "-- 7. unknowns --"
fixture
echo $((1 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
rm -f "$STUBS/go"
run PATH="$STUBS:/usr/bin:/bin"
[ "$RC" -eq 3 ] && pass "no \`go\`: exits 3 UNKNOWN" || fail "expected 3, got $RC: $OUT"
case "$OUT" in *UNKNOWN*) pass "says UNKNOWN" ;; *) fail "did not say UNKNOWN" ;; esac
cleanup

fixture
echo $((1 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo "x" > "$WORK/df.broken"
run
[ "$RC" -eq 3 ] && pass "unreadable df: exits 3 UNKNOWN" || fail "expected 3, got $RC: $OUT"
cleanup

fixture
echo $((1 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
: > "$WORK/cache" # du fails
run
[ "$RC" -eq 3 ] && pass "unreadable du: exits 3, not 0 and not 4" || fail "expected 3, got $RC: $OUT"
case "$OUT" in *"did not establish whether the cache is why"*) pass "distinguishes 'could not measure' from 'the cache is innocent'" ;; *) fail "an unmeasured cache read as a verdict: $OUT" ;; esac
cleanup

fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo "1" > "$WORK/clean_rc"
run
[ "$RC" -eq 1 ] && pass "a failed go clean exits 1" || fail "expected 1, got $RC: $OUT"
case "$OUT" in *"was NOT reclaimed"*) pass "does not claim a reclaim that did not happen" ;; *) fail "reported a reclaim after a failed clean: $OUT" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 8. THE ALERT IS RATE-LIMITED
# ---------------------------------------------------------------------------
# A disk that stays full is the normal case for the cannot-help verdict, and a
# mail every 30 minutes is how a true signal gets filtered into a mail rule.
echo "-- 8. alert cooldown --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
run
FIRST="$(grep -c 'mg mail send' "$WORK/mail.log")"
run
SECOND="$(grep -c 'mg mail send' "$WORK/mail.log")"
[ "$FIRST" -eq 1 ] && [ "$SECOND" -eq 1 ] && pass "the second fire within the cooldown sends nothing" || fail "sent $FIRST then $SECOND mails"
case "$OUT" in *"alert to coord suppressed"*) pass "logs the suppression rather than going quiet" ;; *) fail "suppressed silently" ;; esac
run POGO_RECLAIM_ALERT_COOLDOWN=0
THIRD="$(grep -c 'mg mail send' "$WORK/mail.log")"
[ "$THIRD" -eq 2 ] && pass "sends again once the cooldown elapses" || fail "expected 2 mails, got $THIRD"
cleanup

echo "-- 8b. a mail that could not be sent is not recorded as sent --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
echo 1 > "$WORK/mg_rc"
run
case "$OUT" in *"alert NOT SENT"*) pass "says nobody was told" ;; *) fail "a failed send read as a send: $OUT" ;; esac
echo 0 > "$WORK/mg_rc"
run
grep -q "mg mail send" "$WORK/mail.log" && pass "retries on the next fire (the cooldown stamp was not written)" || fail "a failed send burned the cooldown"
cleanup

# ---------------------------------------------------------------------------
# 8c-8i. WHO IS MAILED (mg-5b7d4)
# ---------------------------------------------------------------------------
# §2 is the ordinary case: one mail to the coordinator, none to a person.
# low_world FREE_KB: a low disk this job cannot fix, at that much free space.
low_world() {
    fixture
    echo "$1" > "$WORK/free"
    echo $((460 * GB)) > "$WORK/total"
    echo $((680 * 1024)) > "$WORK/cache"
}

echo "-- 8c. critical: both are mailed, even inside the ordinary mail's cooldown --"
low_world $((7 * GB))
run
[ "$(mails_to coord) $(mails_to person)" = "1 0" ] && pass "control: the ordinary mail went out and started its cooldown" || fail "control: $(grep '^mg ' "$WORK/mail.log")"
echo $((1 * GB)) > "$WORK/free"
run
[ "$(mails_to coord) $(mails_to person)" = "2 1" ] && pass "critical mails both, 0s after the ordinary mail" || fail "expected 2 and 1: $OUT"
grep "^mg mail send person " "$WORK/mail.log" | grep -q "subject=CRITICAL: disk low" && pass "the subject says CRITICAL" || fail "the subject does not say CRITICAL"
grep -q "Only 1.0G is free, below the 2.0G critical floor" "$WORK/mail.log" && pass "the body says why" || fail "no reason in the body"
run
[ "$(mails)" -eq 3 ] && pass "the critical mail has a cooldown of its own" || fail "a second critical fire mailed again: $(mails)"
run POGO_RECLAIM_ALERT_COOLDOWN=0
[ "$(mails)" -eq 3 ] && pass "which the ordinary cooldown knob does not move" || fail "the ordinary knob moved the critical cooldown"
run POGO_RECLAIM_CRITICAL_ALERT_COOLDOWN=0
[ "$(mails_to coord) $(mails_to person)" = "3 2" ] && pass "and POGO_RECLAIM_CRITICAL_ALERT_COOLDOWN does" || fail "expected 3 and 2: $(grep '^mg ' "$WORK/mail.log")"
echo $((7 * GB)) > "$WORK/free"
run
[ "$(mails)" -eq 5 ] && pass "back above the critical floor: no ordinary mail on the heels of the critical one" || fail "mailed again: $OUT"
cleanup

echo "-- 8d. critical: a refused recipient does not cost the other one its mail --"
low_world $((1 * GB))
touch "$WORK/mg_refuses.coord"
run
case "$OUT" in *"\`mg mail send coord\` failed"*"alert sent to person"*) pass "the escalation box is mailed when the coordinator's send fails" ;; *) fail "$OUT" ;; esac
rm "$WORK/mg_refuses.coord"
run
[ "$(mails_to coord) $(mails_to person)" = "2 1" ] && pass "the next fire retries only the send that failed" || fail "expected 2 and 1: $(grep '^mg ' "$WORK/mail.log")"
cleanup

echo "-- 8e. config unreadable: a mail still goes out, and the log says to whom and why --"
for how in "1|error: unknown command|failed or is unavailable" "0|Usage: pogo [command]|unusable value"; do
    IFS='|' read -r crc text why <<< "$how"
    low_world $((7 * GB))
    echo "$text" > "$WORK/config.broken"
    echo "$crc" > "$WORK/config_rc"
    run
    [ "$(mails_to mayor) $(mails)" = "1 1" ] && pass "$why: one mail, to the fallback coordinator" || fail "$why: $(grep '^mg ' "$WORK/mail.log")"
    case "$OUT" in *"could not read [agents] coordinator ("*"$why"*") — alerting the fallback 'mayor'"*"alert sent to mayor"*) pass "$why: logged with the recipient" ;; *) fail "$why: not logged: $OUT" ;; esac
    echo $((1 * GB)) > "$WORK/free"
    run
    [ "$(mails_to mayor) $(mails_to human)" = "2 1" ] && pass "$why: critical falls back to both names" || fail "$why: $(grep '^mg ' "$WORK/mail.log")"
    cleanup
done
low_world $((7 * GB))
rm "$STUBS/pogo"
run PATH="$STUBS:/usr/bin:/bin"
[ "$(mails_to mayor) $(mails)" = "1 1" ] && pass "no pogo CLI: one mail, to the fallback coordinator" || fail "no pogo CLI: $OUT"
case "$OUT" in *"(no pogo CLI on PATH) — alerting the fallback 'mayor'"*) pass "no pogo CLI: logged with the recipient" ;; *) fail "no pogo CLI: not logged: $OUT" ;; esac
cleanup

echo "-- 8f. explicit recipients win over config; one box is never mailed twice --"
low_world $((1 * GB))
run POGO_RECLAIM_ALERT_TO=pm-x POGO_RECLAIM_ESCALATION_BOX=ops
[ "$(mails_to pm-x) $(mails_to ops) $(mails)" = "1 1 2" ] && pass "both overrides are used" || fail "$(grep '^mg ' "$WORK/mail.log")"
cleanup
low_world $((1 * GB))
run POGO_RECLAIM_ALERT_TO=person
[ "$(mails_to person) $(mails)" = "1 1" ] && pass "coordinator and escalation box the same: one mail" || fail "$(grep '^mg ' "$WORK/mail.log")"
cleanup

echo "-- 8g. critical is reported on the exits that otherwise only log --"
# Each at 1G and, as the control, at 7G, where these exits have never mailed.
for free in 1 7; do
    [ "$free" = 1 ] && want="1 1" || want="0 0"
    low_world $((free * GB))
    : > "$WORK/cache" # du fails
    run
    [ "$RC $(mails_to coord) $(mails_to person)" = "3 $want" ] && pass "${free}G, cache unreadable: exit 3, mails $want" || fail "${free}G: rc $RC: $OUT"
    cleanup
    low_world $((free * GB))
    echo hang > "$WORK/cache"
    run POGO_RECLAIM_DU_TIMEOUT_SEC=1
    [ "$RC $(mails_to coord) $(mails_to person)" = "3 $want" ] && pass "${free}G, cache du timed out: exit 3, mails $want" || fail "${free}G: rc $RC: $OUT"
    cleanup
    low_world $((free * GB))
    echo $((7 * GB)) > "$WORK/cache"
    echo 1 > "$WORK/clean_rc"
    run
    [ "$RC $(mails_to coord) $(mails_to person)" = "1 $want" ] && pass "${free}G, go clean failed: exit 1, mails $want" || fail "${free}G: rc $RC: $OUT"
    cleanup
done

echo "-- 8h. the level that counts is the one after the reclaim --"
low_world $((1 * GB))
echo $((7 * GB)) > "$WORK/cache"
echo $((7 * GB)) > "$WORK/clean_frees"
run
[ "$(mails_to coord) $(mails_to person)" = "1 0" ] && pass "reclaimed from 1G to 8G: the coordinator only" || fail "$(grep '^mg ' "$WORK/mail.log")"
cleanup

echo "-- 8i. a critical dry run mails nobody and names both --"
low_world $((1 * GB))
run POGO_RECLAIM_DRY_RUN=1
[ "$(mails)" -eq 0 ] && [ -z "$(ls "$WORK/state")" ] && pass "no mail, no stamp" || fail "mailed or stamped: $(ls "$WORK/state")"
case "$OUT" in *"would mail coord: CRITICAL"*"would mail person: CRITICAL"*) pass "names both recipients" ;; *) fail "$OUT" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 9. CONCURRENCY AND DRY RUN
# ---------------------------------------------------------------------------
echo "-- 9. lock and dry-run --"
fixture
echo $((1 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
mkdir -p "$WORK/state/reclaim.lock.d" # a fire already in progress
run
[ "$RC" -eq 0 ] && pass "a held lock exits 0" || fail "expected 0, got $RC"
called "go clean" && fail "two concurrent go clean runs against one cache" || pass "did not run a second clean"
cleanup

fixture
echo $((1 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
run POGO_RECLAIM_DRY_RUN=1
[ "$RC" -eq 0 ] && pass "dry run exits 0" || fail "expected 0, got $RC"
called "go clean" && fail "a dry run deleted the cache" || pass "dry run removed nothing"
case "$OUT" in *"DRY RUN"*) pass "labels itself a dry run" ;; *) fail "unlabelled dry run" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 10. THE STATIC-COPY TRAP
# ---------------------------------------------------------------------------
# launchd runs ~/.pogo/bin/pogo-reclaim.sh, which a merge does not refresh. The
# only way a log can answer "which version ran" is if the run says so itself.
echo "-- 10. every fire identifies the copy that ran --"
fixture
echo $((200 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
run
case "$OUT" in *"runner: $SCRIPT"*) pass "logs its own path" ;; *) fail "no runner line: $OUT" ;; esac
case "$OUT" in *"install-reclaim"*) pass "names the command that refreshes the static copy" ;; *) fail "the static-copy remedy is not in the log" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 11. THE PERCENTAGE MUST BE THE ONE `df` PRINTS
# ---------------------------------------------------------------------------
# Found by running the real script against the real box rather than by reading
# it. On APFS the volume reserves space, so total != used + available: this host
# measured 415.1G used of a 460.4G volume with 7.0G free. used/total is 90%;
# `df -h` prints 99%, because df's Capacity column is used/(used+available) and
# rounds UP.
#
# A log line reading "90% used" while every operator's `df -h` says 99% is an
# instrument arguing with the tool it exists to agree with, on the single number
# the whole alarm turns on — and 90% reads as comfortable.
echo "-- 11. capacity matches df, not used/total --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((415 * GB)) > "$WORK/used" # APFS: 415 + 7 != 460
echo $((680 * 1024)) > "$WORK/cache"
run
case "$OUT" in
    *"99% capacity"*) pass "reports 99% — df's denominator, rounded up as df does" ;;
    *"90%"*) fail "reported 90% (used/total): comfortable, and nine points from what df prints" ;;
    *) fail "no capacity figure: $OUT" ;;
esac
case "$OUT" in *"% used"*) fail "still calls it '% used' — the number is a capacity, and the label is what makes it comparable" ;; *) pass "labels it capacity" ;; esac
cleanup

# ---------------------------------------------------------------------------
# 12. THE BUILD-CACHE ARM (mg-925f7): an age trim, never `go clean -cache`
# ---------------------------------------------------------------------------
# The trim runs a REAL `find -delete` against a fixture laid out as Go lays out
# its cache, with real mtimes. What it must delete: *-a/*-d entries in the
# two-hex shards older than 24h. What it must not: an entry a build used an
# hour ago, Go's own README/trim.txt, a non-entry file, the fuzz cache.
echo "-- 12. low disk: the build-cache trim runs first, and can be enough --"
fixture
echo $((10 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
echo $((15 * GB)) > "$WORK/trim_frees" # 25G free afterwards: above the 20G floor
run
[ "$RC" -eq 0 ] && pass "exits 0 once the trim brings free space above the floor" || fail "expected 0, got $RC: $OUT"
gc_has 00/old1-a || gc_has 00/old1-d || gc_has ab/stale-d && fail "left an entry older than 24h in place" || pass "removed every entry older than 24h (3d and 25h)"
gc_has ab/new-a && pass "kept the entry a build used an hour ago" || fail "deleted today's working set"
gc_has README && gc_has trim.txt && pass "kept Go's README and trim.txt" || fail "deleted Go's own bookkeeping"
gc_has 00/notanentry && gc_has fuzz/old-a && pass "kept the non-entry file and the fuzz cache" || fail "deleted outside the *-a/*-d shard entries"
called "go clean -cache" && fail "ran go clean -cache" || pass "never ran go clean -cache"
called "du -sk $WORK/modcache" && fail "measured the module cache after the trim had already fixed the disk" || pass "did not pay for the module-cache du"
case "$OUT" in *"removed 3 entries unused for >24h"*) pass "says how many entries it removed and the age" ;; *) fail "no trim count: $OUT" ;; esac
case "$OUT" in *"brought free space above the floor"*) pass "says the trim was enough" ;; *) fail "did not say why it stopped: $OUT" ;; esac
cleanup

echo "-- 12a. low disk: the trim is not enough, the module cache is small -> CANNOT HELP --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
echo $((2 * GB)) > "$WORK/trim_frees"
run
[ "$RC" -eq 4 ] && pass "exits 4 only after the trim has done what it can" || fail "expected 4, got $RC: $OUT"
gc_has 00/old1-a && fail "reached CANNOT HELP without trimming" || pass "trimmed before the verdict"
grep -q "Go build-cache trim on this fire: removed 3 entries" "$WORK/mail.log" && pass "the alert says what the trim did" || fail "the alert does not say what the build-cache trim did"
grep -q "7.0G -> 9.0G" "$WORK/mail.log" && pass "the alert quotes the trim's measured free-space change" || fail "no before/after free figure in the alert"
cleanup

echo "-- 12b. a build in flight does NOT defer the trim (mg-ae217), and the alert still goes out --"
# The trim used to defer on any live `go` process. On this box that was ~45% of
# samples (2026-11-06), so the arm mostly did nothing. Go's own Trim deletes by
# age beside running builds, and an entry a build uses is under 1h old.
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
echo "4242" > "$WORK/pgrep.go"
run
[ "$RC" -eq 4 ] && pass "exits 4 (CANNOT HELP): a running build no longer turns the verdict into DEFERRED" || fail "expected 4, got $RC: $OUT"
gc_has 00/old1-a && fail "a running build deferred the age trim" || pass "trimmed the >24h entries while a build was running"
gc_has ab/new-a && pass "kept the entry a build used an hour ago, build or no build" || fail "deleted today's working set under a running build"
case "$OUT" in *"build-cache trim DEFERRED"*) fail "the trim still logs DEFERRED: $OUT" ;; *) pass "the trim does not log DEFERRED" ;; esac
grep -q "Go build-cache trim on this fire: removed 3 entries" "$WORK/mail.log" && pass "the alert says what the trim did" || fail "the trim result did not reach the alert"
cleanup

echo "-- 12b2. ...while the module-cache reclaim STILL defers for that build --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo "4242" > "$WORK/pgrep.go"
run
[ "$RC" -eq 5 ] && pass "exits 5: the module-cache reclaim deferred" || fail "expected 5, got $RC: $OUT"
called "go clean" && fail "ran go clean -modcache under a running build" || pass "did not run go clean -modcache under a running build"
gc_has 00/old1-a && fail "the build-cache trim deferred too" || pass "the build-cache trim ran on the same fire"
cleanup

echo "-- 12c. the critical floor overrides the module-cache deferral, stated once --"
fixture
echo $((1 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
echo "4242" > "$WORK/pgrep.go"
run
gc_has 00/old1-a && fail "did not trim at 1G free" || pass "trims at 1G free"
called "go clean -modcache" && pass "reclaims the module cache anyway below the critical floor" || fail "deferred the module-cache reclaim at 1G free: $OUT"
[ "$(printf '%s\n' "$OUT" | grep -c 'NOT deferring')" -eq 1 ] && pass "states the override once" || fail "the override was stated $(printf '%s\n' "$OUT" | grep -c 'NOT deferring') times"
cleanup

echo "-- 12d. a GOCACHE without Go's README is refused, not trimmed --"
fixture
rm -f "$WORK/gocache/README"
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
run
gc_has 00/old1-a && pass "deleted nothing from an untrusted directory" || fail "ran find -delete in a directory that is not provably a Go build cache"
case "$OUT" in *"REFUSED"*"no Go build-cache README"*) pass "says why it refused" ;; *) fail "silent refusal: $OUT" ;; esac
cleanup

echo "-- 12e. the cap arm: an over-cap cache is trimmed on a healthy disk --"
fixture
echo $((200 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
du_map "$WORK/gocache" $((45 * GB))
run
[ "$RC" -eq 0 ] && pass "exits 0" || fail "expected 0, got $RC: $OUT"
gc_has 00/old1-a && fail "an over-cap cache was not trimmed" || pass "trimmed an over-cap cache"
gc_has ab/new-a && pass "the cap arm kept today's working set too" || fail "the cap arm deleted today's working set"
case "$OUT" in *"over its 40.0G cap"*) pass "names the cap" ;; *) fail "did not name the cap: $OUT" ;; esac
called "du -sk $WORK/modcache" && fail "a healthy-disk fire measured the module cache" || pass "did not touch the module-cache arm"
cleanup

fixture
echo $((200 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
du_map "$WORK/gocache" $((45 * GB))
run POGO_RECLAIM_BUILDCACHE_CAP_GB=50
gc_has 00/old1-a && pass "the cap is configurable (45G under a 50G cap: untouched)" || fail "ignored POGO_RECLAIM_BUILDCACHE_CAP_GB"
cleanup

echo "-- 12f. the free floor is configurable for the trim too --"
fixture
echo $((30 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
FREE_FLOOR=40 run POGO_RECLAIM_ALERT_COOLDOWN=999999
gc_has 00/old1-a && fail "30G free under a 40G floor did not trim" || pass "POGO_RECLAIM_FREE_FLOOR_GB moves the trim's trigger"
cleanup

echo "-- 12g. dry run and the age knob --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((7 * GB)) > "$WORK/cache"
run POGO_RECLAIM_DRY_RUN=1
gc_has 00/old1-a && gc_has ab/stale-d && pass "a dry run deleted nothing from the build cache" || fail "a dry run trimmed the build cache"
case "$OUT" in *"DRY RUN: would remove 3 build-cache entries"*) pass "a dry run counts what it would remove" ;; *) fail "no dry-run count: $OUT" ;; esac
cleanup

fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
run POGO_RECLAIM_BUILDCACHE_AGE_HOURS=48
gc_has ab/stale-d && ! gc_has 00/old1-a && pass "AGE_HOURS=48 keeps a 25h entry and removes a 3d one" || fail "the age knob was not honoured"
cleanup

fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
run POGO_RECLAIM_BUILDCACHE_AGE_HOURS=0
gc_has ab/new-a && pass "AGE_HOURS=0 is clamped: an entry used an hour ago survives" || fail "an age under Go's 1h mtime refresh deleted a live entry"
cleanup

# ---------------------------------------------------------------------------
# 13. THE CONSUMER REPORT IS MEASURED ON THE FIRE, NOT QUOTED FROM AUGUST
# ---------------------------------------------------------------------------
# The alert used to quote "Library 73G, tools 15G, ..." measured 2026-08-12, and
# was still mailing it in November. It must now be a du taken on the fire, of
# the paths pogo and its agents write to — and it must not pretend the list
# accounts for the volume (swap in /System/Volumes/VM, pogo#258, is invisible
# to any du of the Data volume).
echo "-- 13. live per-path du in the alert --"
fixture
mkdir -p "$WORK/pogo/polecats" "$WORK/pogo/refinery" "$WORK/claude" "$WORK/tmp/TestFoo123" "$WORK/tmp/go-build42" "$WORK/tmp/tmp.abc"
du_map "$WORK/gocache" $((12 * GB))
du_map "$WORK/pogo/polecats" $((15 * GB))
du_map "$WORK/pogo/refinery" $((3 * GB))
du_map "$WORK/claude" $((20 * GB))
du_map "$WORK/tmp" $((9 * GB))
du_map "$WORK/tmp/TestFoo123" $((1 * GB))
du_map "$WORK/tmp/go-build42" $((1 * GB))
du_map "$WORK/tmp/tmp.abc" $((6 * GB))
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
run
# row LABEL VALUE: some ONE line of the output names LABEL and carries VALUE.
row() { printf '%s\n' "$OUT" | grep -F -- "$1" | grep -qF -- "$2"; }
for spec in "Go build cache  $WORK/gocache|12.0G" "polecat worktrees  $WORK/pogo/polecats|15.0G" \
    "refinery  $WORK/pogo/refinery|3.0G" "Claude scratch root  $WORK/claude|20.0G" \
    "\$TMPDIR, all of it  $WORK/tmp|9.0G" "of which Go test fixtures (Test*, go-build*)|2.0G" \
    "of which mktemp -d dirs (tmp.*)|6.0G" "Go module cache  $WORK/modcache|680M" "~/.cache  |absent"; do
    row "${spec%|*}" "${spec##*|}" && pass "row: ${spec%%  *} = ${spec##*|}" || fail "no row '${spec%|*}' carrying '${spec##*|}': $OUT"
done
grep -qF "20.0G  Claude scratch root  $WORK/claude" "$WORK/mail.log" && grep -q "polecat worktrees" "$WORK/mail.log" && pass "the rows travel into the mail" || fail "the mail does not carry the live rows"
# 12 + 15 + 3 + 20 + 9 + 0.66 = 59.66G; the breakdown rows are not double-counted.
grep -q "The path rows sum to 59.7G of the 453.0G used; the other 393.3G is NOT attributed here" "$WORK/mail.log" \
    && pass "states the sum, the used figure and the unattributed rest (breakdown rows not double-counted)" \
    || fail "no sum/unattributed line: $(grep 'rows sum' "$WORK/mail.log")"
grep -q "NOT an account of the volume" "$WORK/mail.log" && pass "says the list is not an account of the volume" || fail "the list reads as a full account"
grep -q "/System/Volumes/VM" "$WORK/mail.log" && pass "names swap on the VM volume as invisible to this du" || fail "does not mention the VM volume"
grep -qF "3.6G  swap (memory written to disk)" "$WORK/mail.log" && pass "swap is a row, read from sysctl vm.swapusage" || fail "no swap row"
grep -q "2026-08-12\|Library 73G" "$WORK/mail.log" && fail "still mails the hardcoded August list" || pass "the August list is gone from the mail"
case "$OUT" in *"Library 73G"*) fail "still logs the hardcoded August list" ;; *) pass "the August list is gone from the log" ;; esac
[ "$(grep -c "^du -sk $WORK/claude" "$WORK/calls.log")" -eq 1 ] && pass "each path is measured once per fire, though the log and the mail both print it" || fail "measured the same path $(grep -c "^du -sk $WORK/claude" "$WORK/calls.log") times"
cleanup

echo "-- 13a. a du that hangs is bounded and reported, never a size --"
fixture
mkdir -p "$WORK/claude"
du_map "$WORK/claude" hang
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
T0="$(date +%s)"
run POGO_RECLAIM_DU_TIMEOUT_SEC=1
T1="$(date +%s)"
[ "$RC" -eq 4 ] && pass "the fire completes with its verdict" || fail "expected 4, got $RC: $OUT"
[ $((T1 - T0)) -lt 15 ] && pass "bounded: $((T1 - T0))s, not the stub's 30s" || fail "took $((T1 - T0))s — the du was not bounded"
row "Claude scratch root  $WORK/claude" "TIMED OUT after 1s" && pass "reports the timed-out row as TIMED OUT" || fail "the hung row was not reported: $OUT"
grep -q "sum to at least" "$WORK/mail.log" && pass "the sum is a lower bound when a row is unmeasured" || fail "the sum reads as exact despite a missing row"
cleanup

echo "-- 13b. the module-cache du is bounded too, and paid once per fire (mg-ae217) --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((680 * 1024)) > "$WORK/cache"
run
[ "$RC" -eq 4 ] && pass "control: the fire reaches its verdict" || fail "expected 4, got $RC: $OUT"
[ "$(grep -c "^du -sk $WORK/modcache\$" "$WORK/calls.log")" -eq 1 ] && pass "the module cache is walked once, though the verdict and the report both use it" \
    || fail "walked the module cache $(grep -c "^du -sk $WORK/modcache\$" "$WORK/calls.log") times"
grep -qF "680M  Go module cache  $WORK/modcache" "$WORK/mail.log" && pass "the report row carries step 2's measurement" || fail "no module-cache row in the mail"
cleanup

fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo hang > "$WORK/cache"
T0="$(date +%s)"
run POGO_RECLAIM_DU_TIMEOUT_SEC=1
T1="$(date +%s)"
[ "$RC" -eq 3 ] && pass "a hung module-cache du exits 3 UNKNOWN" || fail "expected 3, got $RC: $OUT"
[ $((T1 - T0)) -lt 15 ] && pass "bounded: $((T1 - T0))s, not the stub's 30s" || fail "took $((T1 - T0))s — the module-cache du was not bounded"
case "$OUT" in *"measuring $WORK/modcache TIMED OUT after 1s"*) pass "says the measurement timed out" ;; *) fail "the timeout is not named: $OUT" ;; esac
called "go clean" && fail "reclaimed a cache it could not measure" || pass "did not reclaim an unmeasured cache"
cleanup

echo "-- 13c. Docker's disk file and ~/.pogo/agents (drellem2/pogo#315) --"
fixture
mkdir -p "$WORK/pogo/agents"
: > "$WORK/Docker.raw"
du_map "$WORK/pogo/agents" $((2 * GB))
du_map "$WORK/Docker.raw" $((16 * GB))
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((1 * GB)) > "$WORK/cache"
run
[ "$RC" -eq 4 ] && pass "the fire reaches its verdict" || fail "expected 4, got $RC: $OUT"
grep -qF "2.0G  agent folders  $WORK/pogo/agents" "$WORK/mail.log" && pass "the mail has the agents row with its size" || fail "no agents row of 2.0G in the mail"
grep -qF "16.0G  Docker Desktop's disk file  $WORK/Docker.raw" "$WORK/mail.log" && pass "the mail has the Docker row with its size" || fail "no Docker row of 16.0G in the mail"
# 1 + 2 + 16: each new row is in the sum exactly once.
grep -q "The path rows sum to 19.0G of the 453.0G used" "$WORK/mail.log" && pass "each row is in the sum once" || fail "wrong sum: $(grep 'rows sum' "$WORK/mail.log")"
cleanup

echo "-- 13d. no Docker on the box: the row reads absent and nothing fails --"
fixture
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((1 * GB)) > "$WORK/cache"
run
[ "$RC" -eq 4 ] && pass "the fire reaches the same verdict without Docker" || fail "expected 4, got $RC: $OUT"
row "Docker Desktop's disk file  $WORK/Docker.raw" "absent" && pass "the Docker row reads absent" || fail "no absent Docker row: $OUT"
grep -q "The path rows sum to 1.0G of the 453.0G used" "$WORK/mail.log" && pass "absent adds nothing, and is not counted as unmeasured" || fail "wrong sum: $(grep 'rows sum' "$WORK/mail.log")"
cleanup

echo "-- 13e. a sparse Docker file shows its allocated size, read by the real du --"
fixture
# 2G apparent, 3M written.
perl -e 'open F, ">", shift or die; print F "x" x (3 << 20); truncate F, 2 << 30 or die; close F or die' "$WORK/Docker.raw"
APPARENT_KB=$(($(wc -c < "$WORK/Docker.raw") / 1024))
ALLOC_KB="$(/usr/bin/du -sk "$WORK/Docker.raw" | awk '{ print $1 }')"
[ "$APPARENT_KB" -eq $((2 * GB)) ] && [ "$ALLOC_KB" -lt $((100 * 1024)) ] && pass "control: the fixture is sparse (${ALLOC_KB}K allocated, ${APPARENT_KB}K apparent)" \
    || fail "the fixture is not sparse (${ALLOC_KB}K allocated, ${APPARENT_KB}K apparent), so this section proves nothing"
du_map "$WORK/Docker.raw" real
echo $((7 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
echo $((1 * GB)) > "$WORK/cache"
run
row "Docker Desktop's disk file  $WORK/Docker.raw" "$((ALLOC_KB / 1024))M  Docker" && pass "the row carries the allocated size" || fail "the Docker row is not $((ALLOC_KB / 1024))M: $(printf '%s\n' "$OUT" | grep Docker)"
row "Docker Desktop's disk file  $WORK/Docker.raw" "2.0G" && fail "the row carries the apparent size" || pass "the row does not carry the apparent size"
cleanup

# ---------------------------------------------------------------------------
# 13f. SIZE DECIDES THE ORDER AND THE SUBJECT (mg-1251f)
# ---------------------------------------------------------------------------
# On 2026-12-24 the mail opened with 5G of Go caches and left 14.4G of swap to a
# footnote. mail_line TEXT is the line TEXT is on in the mail, 0 if absent.
mail_line() { grep -nF -- "$1" "$WORK/mail.log" | head -1 | cut -d: -f1 | grep . || echo 0; }
subject() { grep -o -- '--subject=.*' "$WORK/mail.log" | head -1 | sed 's/^--subject=//; s/ --body-file -$//'; }
swap_world() { # SWAP_USED TOP_ROW
    fixture
    du_map "$WORK/gocache" $((2 * GB))
    echo $((7 * GB)) > "$WORK/free"
    echo $((460 * GB)) > "$WORK/total"
    echo $((3 * GB)) > "$WORK/cache"
    echo "total = 17408.00M  used = $1  free = 1004.50M  (encrypted)" > "$WORK/swap"
    echo 88395 > "$WORK/pgrep.fseventsd"
    [ -n "$2" ] && echo "$2" > "$WORK/top"
}

echo "-- 13f. large swap and large fseventsd come first, and the subject names swap --"
swap_world 15360.00M "34G 30G"
run
[ "$RC" -eq 4 ] && pass "the verdict is unchanged (4)" || fail "expected 4, got $RC: $OUT"
SW="$(mail_line "15.0G  swap (memory written to disk)")"
FS="$(mail_line "34.0G      memory held by fseventsd")"
MC="$(mail_line "3.0G  Go module cache")"
BC="$(mail_line "2.0G  Go build cache")"
[ "$SW" -gt 0 ] && [ "$SW" -lt "$FS" ] && [ "$FS" -lt "$MC" ] && [ "$MC" -lt "$BC" ] \
    && pass "order: swap, fseventsd (MEM, not CMPRS), then the Go rows by size" || fail "order is swap=$SW fseventsd=$FS mod=$MC build=$BC: $(cat "$WORK/mail.log")"
case "$(subject)" in "disk low on "*": 15G is swap") pass "subject: $(subject)" ;; *) fail "the subject does not name swap: $(subject)" ;; esac
grep -q "macOS file-change service.*sudo killall fseventsd.*macOS restarts it" "$WORK/mail.log" && pass "says what fseventsd is and how to free the memory" || fail "no plain-words fseventsd note"
grep -q "The path rows sum to 5.0G of" "$WORK/mail.log" && grep -q "Swap is not in that sum" "$WORK/mail.log" && pass "swap and fseventsd are outside the sum, and the mail says so of swap" || fail "wrong sum: $(grep 'rows sum' "$WORK/mail.log")"
grep -qE "mg-[0-9a-f]{4}|pogo#[0-9]" "$WORK/mail.log" && fail "a ticket id is in the mail: $(grep -E 'mg-[0-9a-f]{4}|pogo#[0-9]' "$WORK/mail.log")" || pass "no ticket id in the mail"
cleanup

echo "-- 13g. control: small swap adds no fseventsd row and is not in the subject --"
swap_world 3737.56M "34G 30G"
run
grep -q "fseventsd" "$WORK/mail.log" && fail "an fseventsd row with swap under its floor" || pass "no fseventsd row"
called top && fail "paid for top with swap under its floor" || pass "did not run top"
case "$(subject)" in "") fail "no mail was sent" ;; *swap* | *Go* | *:*) fail "the subject names a cause that is under its floor: $(subject)" ;; *) pass "subject: $(subject)" ;; esac
[ "$(mail_line "3.6G  swap")" -gt 0 ] && [ "$(mail_line "3.6G  swap")" -lt "$(mail_line "3.0G  Go module cache")" ] && pass "swap is still a row, in its place by size" || fail "the small swap row is missing or misplaced"
run POGO_RECLAIM_SWAP_FLOOR_GB=3 POGO_RECLAIM_ALERT_COOLDOWN=0
grep -q "34.0G      memory held by fseventsd" "$WORK/mail.log" && pass "POGO_RECLAIM_SWAP_FLOOR_GB moves the floor" || fail "the swap floor is not configurable"
cleanup

echo "-- 13h. a small fseventsd gets a row and no advice --"
swap_world 15360.00M "512M+ 30M"
run
grep -q "512M      memory held by fseventsd" "$WORK/mail.log" && pass "the row is there, top's trailing + and all" || fail "no 512M fseventsd row"
grep -q "killall" "$WORK/mail.log" && fail "suggests killing a small fseventsd" || pass "no killall advice"
cleanup

echo "-- 13i. unreadable top or swap prints not measured, never 0 --"
for how in "top fails" "no fseventsd process" "top hangs"; do
    swap_world 15360.00M ""
    [ "$how" = "no fseventsd process" ] && rm -f "$WORK/pgrep.fseventsd"
    [ "$how" = "top hangs" ] && printf '#!/usr/bin/env bash\nexec sleep 120\n' > "$STUBS/top"
    run POGO_RECLAIM_DU_TIMEOUT_SEC=5
    grep -qE "not measured +memory held by fseventsd" "$WORK/mail.log" && pass "$how: not measured" || fail "$how: $(grep fseventsd "$WORK/mail.log")"
    grep -q "killall" "$WORK/mail.log" && fail "$how: advises on a size nobody read" || pass "$how: no advice"
    cleanup
done
for reading in "" "garbage" "total = 1.00M  used = ?  free = 1.00M"; do
    swap_world 1.00M "34G 30G"
    echo "$reading" > "$WORK/swap"
    run
    grep -qE "not measured +swap" "$WORK/mail.log" && pass "swap reading '$reading': not measured" || fail "swap reading '$reading': $(grep swap "$WORK/mail.log")"
    case "$(subject)" in "" | *swap*) fail "subject after an unread swap: '$(subject)'" ;; *) pass "the subject does not name swap" ;; esac
    cleanup
done

echo "-- 13j. the subject names the largest thing, whatever it is --"
swap_world 15360.00M "34G 30G"
mkdir -p "$WORK/pogo/polecats"
du_map "$WORK/pogo/polecats" $((40 * GB))
run
case "$(subject)" in *": 40G is polecat worktrees") pass "subject: $(subject)" ;; *) fail "expected polecat worktrees: $(subject)" ;; esac
[ "$(mail_line "40.0G  polecat worktrees")" -lt "$(mail_line "15.0G  swap")" ] && pass "and it is above swap" || fail "polecat worktrees are not above swap"
cleanup

echo "-- 13k. after a module-cache reclaim the report measures what is left --"
swap_world 15360.00M "34G 30G"
echo $((30 * GB)) > "$WORK/cache"
echo $((1 * GB)) > "$WORK/clean_frees"
run
[ "$RC" -eq 0 ] && called "go clean -modcache" && pass "control: the reclaim ran" || fail "no reclaim, rc $RC"
case "$(subject)" in "disk still low on "*": 15G is swap") pass "subject: $(subject)" ;; *) fail "the subject names the cache that was just deleted, or no cause: $(subject)" ;; esac
grep -q "30.0G  Go module cache" "$WORK/mail.log" && fail "reports the deleted cache at its old size" || pass "the deleted cache is not reported at its old size"
grep -qE "mg-[0-9a-f]{4}|pogo#[0-9]" "$WORK/mail.log" && fail "a ticket id is in the mail" || pass "no ticket id in this mail either"
cleanup

# ---------------------------------------------------------------------------
# 14. "MERGED IS NOT LIVE" CAN BE CHECKED BY A HASH
# ---------------------------------------------------------------------------
echo "-- 14. the runner line carries the copy's sha256 --"
fixture
echo $((200 * GB)) > "$WORK/free"
echo $((460 * GB)) > "$WORK/total"
run
SHA="$(shasum -a 256 "$SCRIPT" 2>/dev/null || sha256sum "$SCRIPT")"
SHA="${SHA%% *}"
case "$OUT" in *"runner: $SCRIPT"*"sha256 $SHA"*) pass "logs sha256 $SHA" ;; *) fail "no sha256 on the runner line: $OUT" ;; esac
cleanup

echo "=== $PASS passed, $FAIL failed ==="
[ "$FAIL" -eq 0 ] || exit 1
