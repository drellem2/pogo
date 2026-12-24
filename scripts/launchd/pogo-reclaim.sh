#!/usr/bin/env bash
# pogo-reclaim.sh — SIZE-TRIGGERED reclaim of the Go module cache (mg-b7c3),
# with an age trim of the Go BUILD cache ahead of it (mg-925f7).
#
# ---------------------------------------------------------------------------
# WHAT PROMPTED IT, MEASURED
# ---------------------------------------------------------------------------
#     /dev/disk3s5   460Gi   422Gi   571Mi   100%   /System/Volumes/Data
#     /Users/daniel/go/pkg/mod   7.3G
#
# `./build.sh` in a polecat worktree failed at Step 2 with
# `link: mapping output file failed: no space left on device` across ~40
# packages. The refinery runs the same ./build.sh as its merge gate, so at that
# fill level every merge on the box was one build away from failing — and it
# fails as a compile/link error that reads like a broken branch.
#
# The expensive part was never the outage. It was that the outage was
# MISATTRIBUTED. Everything in this script that is not the `go clean` exists to
# stop it being misattributed in the other direction: as "we installed the cron,
# so the disk is handled".
#
# ===========================================================================
# IF YOU ARE READING THIS BECAUSE THE JOB HAS NEVER ONCE DONE ANYTHING
# ===========================================================================
# That is very likely the CORRECT outcome, not a broken cron. Read this before
# concluding the job is misconfigured.
#
# On the host this was written for, every sample exits 4 (CANNOT HELP): the
# volume sits at ~99% capacity, so the free-space arm is satisfied CONTINUOUSLY,
# while the module cache sits at ~680M — far under the 5G floor. Both arms must
# hold, so the reclaim never fires, and it should not: deleting 680M off a 415G
# fill returns 680M and costs a full re-download.
#
# AND THAT IS NOT A HYPOTHETICAL. The volume was watched dropping on 2026-08-12
# and the module cache was measured NOT to be the grower:
#
#     11:51Z   6.9 GiB free
#     12:19Z   5.6 GiB free     -1.3 GiB in 28 min, 6 polecats running
#
#     ~/go/pkg/mod            680M   UNCHANGED  <- what this job reclaims
#     ~/Library/Caches/go-build 34G  UNCHANGED  <- see below
#     ~/.pogo/polecats         4.3G  (2.6G of it one stale worktree)
#     ~/.pogo/refinery         2.1G
#     /var/folders/.../go-build*     accumulating, ~100M per build
#
# THE JOB IS ANSWERING A QUESTION, AND ON THIS BOX THE ANSWER IS "NOT ME". It
# starts acting the moment either input changes — when the cache accumulates
# past 5G (a slow fuse; see the plateau measurement below), or when someone
# reclaims part of the ~414G this job does not own and the free-space arm stops
# being trivially true.
#
# ---------------------------------------------------------------------------
# THE BUILD CACHE: TRIMMED BY AGE UNDER PRESSURE, NEVER WIPED (mg-925f7)
# ---------------------------------------------------------------------------
# There are TWO Go caches on this box and they differ by a factor of fifty:
#
#     ~/go/pkg/mod                680M   the MODULE cache   <- `go clean -modcache`
#     ~/Library/Caches/go-build  34-53G  the BUILD cache    <- the age trim below
#
# Until mg-925f7 this job left the build cache alone, and said so on every fire,
# because the only tool on offer was `go clean -cache`: it discards every
# compiled package on the box, so the next `./build.sh` — which IS the
# refinery's merge gate — recompiles the world. That reasoning still stands, and
# this job still never runs `go clean -cache`.
#
# What changed is the measurement (drellem2/pogo#282, triage mg-2fa77): the
# cache was never unbounded in Go's sense. Go trims entries unused for 5 days on
# its own, and the trim had run that day, yet the whole 53G was under 3 days old
# (38.7G of it used in the last day). The working set was inflated because,
# without -trimpath, every polecat worktree caches a private copy of pogo's
# packages. Change A of #282 (mg-b69a6) attacks that at the source; this arm is
# the backstop for the days that is not enough.
#
# THE ARM. When free space is below FREE_FLOOR_GB, or the build cache is over
# BUILDCACHE_CAP_GB, delete the cache entries (`??/*-a`, `??/*-d`) whose mtime is
# older than BUILDCACHE_AGE_HOURS (24). It runs BEFORE the module-cache decision,
# so the exit-4 CANNOT HELP verdict is only reached once this has done what it
# can.
#
# WHY AN AGE TRIM IS SAFE WHERE `go clean -cache` IS NOT. Go refreshes an
# entry's mtime every time a build USES it, at most once per hour
# (cmd/go/internal/cache: mtimeInterval = 1h). An entry untouched for 24h has
# not been read by any build in 23h, so the gate's working set — everything a
# merge built today — survives. A deleted entry is an ordinary cache miss, not
# an error. The age is clamped to at least 2h so a knob turned too far cannot
# reach entries Go has not yet had the chance to refresh.
#
# IT DOES NOT WAIT FOR RUNNING BUILDS (mg-ae217). It used to defer whenever any
# `go`, `compile` or `link` process was alive, the same test the module-cache
# arm uses. Sampled on this box on 2026-11-06 (every 6s for 10 min, 22 agents
# up): 45 of 100 samples had a `go` process alive. So the arm deferred on about
# half of all fires, and most on exactly the busy hours that fill the disk. The
# arm existed, and it mostly did nothing.
# The deferral also protected nothing that Go does not already leave exposed.
# Go's own Trim (cmd/go/internal/cache, called from every `go` command's Close)
# deletes `-a`/`-d` entries by mtime in exactly this way, with no lock against
# other `go` processes running beside it. Any entry a running build has used
# carries an mtime under 1h old, and this arm's floor is 2h. What remains is the
# race Go itself accepts: an entry is first read in the instant between `find`
# reading its mtime and deleting it. The result is a cache miss or, at worst, one
# failed build. The module-cache arm STILL defers: `go clean -modcache` deletes
# source trees regardless of their age.
#
# It also refuses to delete anything from a directory without Go's own README
# ("This directory holds cached build artifacts from the Go build system"), so a
# GOCACHE that resolves somewhere unexpected — $HOME, say — is a log line, not a
# `find -delete` across someone's files.
#
# The exit-4 log line and the alert say what the trim did on every fire. This
# block exists because an exit code whose normal state looks like a failure
# needs its explanation UPSTREAM of the log line: the person diagnosing it is
# reading the code.
#
# ---------------------------------------------------------------------------
# WHY THE TRIGGER IS TWO NUMBERS, ANDed
# ---------------------------------------------------------------------------
# Free space and cache size are different triggers and they fail differently:
#
#   free space   is the one that maps to the OBSERVED DAMAGE. A build fails
#                because the volume is full, not because a cache is large.
#   cache size   is the one that maps to WHAT THE RECLAIM CAN RETURN. Deleting
#                a 200M cache off a full disk returns 200M and a re-download.
#
# Either one alone is wrong in a way that is worse than useless:
#
#   free-space alone   fires on a full disk whose cache is small, deletes
#                      almost nothing, exits 0, and writes a log line that reads
#                      like the disk was handled. That is the misattribution
#                      this ticket was filed about, reproduced by its own fix.
#   cache-size alone   fires on a box with 300G free because the cache crossed
#                      5G, throwing away a cache that costs a network round to
#                      rebuild, for headroom nobody needed.
#
# (That AND is the MODULE-cache trigger. The build-cache arm is an OR — low
# disk, or cache over its cap — because what it deletes is only entries no build
# has used in a day, so firing it on a healthy box costs nothing a build needs.)
#
# So both must hold. When free space is low and the cache is NOT large, this
# script does not shrug — it exits 4 and says, in the log and in a mail, that
# the Go module cache is not what is filling this disk.
#
# ---------------------------------------------------------------------------
# WHY A PERIODIC FIRE ARMS A SIZE TRIGGER, AND NOT A CALENDAR ONE
# ---------------------------------------------------------------------------
# launchd has no size trigger. It has StartInterval, StartCalendarInterval and
# WatchPaths, and a directory's SIZE changing is not a WatchPaths event. So the
# schedule here is a SAMPLER and the size is the TRIGGER: launchd wakes this
# script every 30 minutes (StartCalendarInterval at :00 and :30 — StartInterval
# never fired on the reference box, mg-d8160), and the script decides.
#
# That ordering is why the sampler is cheap. `df` on the volume runs first and
# costs nothing; the `du` of a multi-gigabyte tree is only paid on a fire that
# has already established the disk is low. In the steady state — the state this
# job is in almost always — a fire is one `df` and one log line.
#
# ---------------------------------------------------------------------------
# WHY IT CHECKS FOR BUILDS IN FLIGHT
# ---------------------------------------------------------------------------
# `go clean -modcache` is not free and it is not merely slow. It DELETES module
# source trees that a concurrent `go build` is reading, so a build racing this
# script does not get slower — it fails, with a missing-file error that reads
# like a broken branch. Which is this ticket's own complaint.
#
# So the module-cache reclaim defers while a build is running. The build-cache
# trim does not (mg-ae217; see "IT DOES NOT WAIT FOR RUNNING BUILDS"). Two
# honest limits on that check:
#
#   - It covers the refinery queue and any `go`/`compile`/`link` process on the
#     box. It does NOT know about a build that is about to start one second
#     from now. The race is narrowed, not closed.
#   - If the deferral check cannot be MADE (no `pogo` on PATH, daemon down), it
#     proceeds and says so. Deferring forever on an unanswerable question is how
#     the disk fills, and a full disk breaks every build rather than one.
#
# Below POGO_RECLAIM_CRITICAL_FREE_GB the deferral is skipped outright: at
# 571 MiB free the in-flight build is going to fail whether or not this script
# runs, and the next one after it too.
#
# ---------------------------------------------------------------------------
# THIS FILE IS A STATIC COPY ONCE INSTALLED
# ---------------------------------------------------------------------------
# launchd runs ~/.pogo/bin/pogo-reclaim.sh, which `pogo service install-reclaim`
# copies out of the repo. A merge to main does NOT refresh it. A fix to this file
# is not live on the box until install-reclaim is re-run — the same standing trap
# the nightly deploy runner has. The `runner:` line at the top of every fire logs
# the path and mtime of the copy that ACTUALLY RAN, so a log can answer "which
# version was this" without anybody trusting main.
#
# ---------------------------------------------------------------------------
# EXIT CODES
# ---------------------------------------------------------------------------
#   0  nothing to do (above the floor), or a reclaim that happened
#   1  the reclaim ran and failed
#   3  UNKNOWN — could not measure (no `go`, unreadable df/du). Never a pass.
#   4  CANNOT HELP — disk is low, the build-cache trim has done what it can, and
#      the module cache is not what is filling it
#   5  DEFERRED — the module-cache reclaim is due, a build is in flight, and free
#      space is not yet critical. (The build-cache trim never defers since
#      mg-ae217, so a CANNOT HELP fire is always 4.)

set -u

# --- knobs -----------------------------------------------------------------
#
# THE MEASUREMENT THE CACHE FLOOR IS SET AGAINST (mayor, 2026-08-12):
#
#     11:35Z  go clean -modcache   free 7.7 GiB   modcache gone
#     11:45Z  after ~1 gate run    free 6.9 GiB   modcache 680M
#     11:47Z  gate still running   free 6.9 GiB   modcache 680M   <- FLAT
#     11:57Z  under a full gate    free 7.0 GiB   modcache 680M   <- STILL FLAT
#
# 680M after one build, flat across THREE readings spanning a full gate run —
# so the plateau holds under load, not only at rest. That is strong enough to
# design against and NOT strong enough to call a measured steady state, so it is
# quoted here as what it is rather than as "the working set is 680M".
#
# What it settles is the question that actually decides the cache floor: whether
# the pre-clean 7.3G was mostly LIVE working set or mostly STALE accumulation
# (old module versions, superseded toolchains). If it were live, a reclaim would
# be self-consuming and any high floor would never fire before the volume filled
# again. The plateau says accumulation, which makes this a maintenance measure
# with a long fuse rather than a bailing bucket — and makes a floor set well
# above the working set the right shape.
#
# Defaults, and why these numbers:
#
#   FREE_FLOOR_GB=20    The fleet builds the same Go tree in several polecat
#                       worktrees at once; the observed failure was a LINK,
#                       which maps the whole output file. 20G of a 460G volume
#                       (4.3%) leaves room for several concurrent builds plus
#                       the scratch the fleet writes, and is far enough above
#                       the observed 571 MiB to fire well before damage.
#   CACHE_FLOOR_GB=5    ~7.5x the 680M reading above, so ordinary build traffic
#                       cannot reach it and only accumulation can. Below this
#                       floor the reclaim returns less than the re-download
#                       costs and would mostly produce a log line overstating
#                       what happened. The pre-clean 7.3G was above it, so the
#                       condition that produced this ticket would have fired.
#   CRITICAL_FREE_GB=2  The "the build is doomed anyway" line. Above it, an
#                       in-flight build wins the tie; below it, the reclaim does,
#                       and the low-disk mail also goes to the escalation box.
#
# WHAT THESE TWO NUMBERS MEAN ON THIS HOST TODAY, stated because it is not the
# design's steady state: the volume is at 99% with ~6.9 GiB free, so the
# free-space arm is satisfied CONTINUOUSLY and the cache-size arm is the one
# actually deciding. Every sample therefore reaches the `du` and exits 4
# (CANNOT HELP) while the cache sits at 680M — which is the true answer, not a
# malfunction. It stops being the answer when someone reclaims some part of the
# ~414G this job does not own.
FREE_FLOOR_GB="${POGO_RECLAIM_FREE_FLOOR_GB:-20}"
CACHE_FLOOR_GB="${POGO_RECLAIM_CACHE_FLOOR_GB:-5}"
CRITICAL_FREE_GB="${POGO_RECLAIM_CRITICAL_FREE_GB:-2}"
ALERT_COOLDOWN_SEC="${POGO_RECLAIM_ALERT_COOLDOWN:-86400}"
# Who is mailed (mg-5b7d4). Low disk goes to the fleet's coordinator: agents fill
# the disk and agents can clear it. Below CRITICAL_FREE_GB the escalation box, the
# one a person reads, is mailed as well: a full disk stops the fleet, and the
# coordinator may be down with it. The critical mail has its own cooldown, so an
# ordinary mail sent earlier cannot suppress it.
#
# Unset, both names are read from config by resolve_alert_recipients. The values
# here are what it falls back to, the same two pogo-deploy.sh uses.
CRITICAL_ALERT_COOLDOWN_SEC="${POGO_RECLAIM_CRITICAL_ALERT_COOLDOWN:-86400}"
ALERT_TO="${POGO_RECLAIM_ALERT_TO:-mayor}"
ESCALATION_BOX="${POGO_RECLAIM_ESCALATION_BOX:-human}"
# Not an agent's name: from the coordinator, this would be the coordinator
# mailing itself. mg does not require a sender to have a mailbox.
ALERT_FROM="${POGO_RECLAIM_ALERT_FROM:-pogo-reclaim}"
DRY_RUN="${POGO_RECLAIM_DRY_RUN:-0}"

# Build-cache arm (mg-925f7). See "THE BUILD CACHE" in the header.
#
#   BUILDCACHE_AGE_HOURS=24  Entries whose mtime is older than this are trimmed.
#                            Go refreshes mtime on use at most hourly, so 24h is
#                            "no build has used it today". Clamped to >= 2.
#   BUILDCACHE_CAP_GB=40     Over this, the trim runs even on a healthy disk.
#                            0 disables the cap arm, and with it the one `du` a
#                            healthy-disk fire pays. 40G sits under the 53G
#                            measured on 2026-11-04 and well over what a
#                            -trimpath gate should need.
#   DU_TIMEOUT_SEC=60        Bound on EACH `du` this script runs: the consumer
#                            report, the cap check, and the module-cache size
#                            (mg-ae217). A `du` that runs out is reported as
#                            such, never as a size.
BUILDCACHE_AGE_HOURS="${POGO_RECLAIM_BUILDCACHE_AGE_HOURS:-24}"
BUILDCACHE_CAP_GB="${POGO_RECLAIM_BUILDCACHE_CAP_GB:-40}"
DU_TIMEOUT_SEC="${POGO_RECLAIM_DU_TIMEOUT_SEC:-60}"
#
# What the report and the mail subject say about size (mg-1251f). None of these
# changes what is deleted or when the mail is sent.
#
#   SWAP_FLOOR_GB=8          Swap used over this adds the fseventsd row and lets
#                            swap be named in the subject.
#   FSEVENTSD_FLOOR_GB=8     fseventsd memory over this adds the plain-words
#                            note on what it is and how to free it.
#   CAUSE_FLOOR_GB=8         A measured path must be over this to be named in
#                            the subject.
SWAP_FLOOR_GB="${POGO_RECLAIM_SWAP_FLOOR_GB:-8}"
FSEVENTSD_FLOOR_GB="${POGO_RECLAIM_FSEVENTSD_FLOOR_GB:-8}"
CAUSE_FLOOR_GB="${POGO_RECLAIM_CAUSE_FLOOR_GB:-8}"
case "$BUILDCACHE_AGE_HOURS" in '' | *[!0-9]*) BUILDCACHE_AGE_HOURS=24 ;; esac
[ "$BUILDCACHE_AGE_HOURS" -lt 2 ] && BUILDCACHE_AGE_HOURS=2
case "$DU_TIMEOUT_SEC" in '' | *[!0-9]* | 0) DU_TIMEOUT_SEC=60 ;; esac

STATE_DIR="${POGO_RECLAIM_STATE_DIR:-${POGO_HOME:-$HOME/.pogo}/reclaim}"
LOCK_DIR="$STATE_DIR/reclaim.lock.d"
ALERT_STAMP="$STATE_DIR/last_alert"
# One stamp per recipient of the critical mail, so a send that failed is retried
# on the next fire without repeating the one that worked.
CRITICAL_STAMP="$STATE_DIR/last_alert_critical"
ESCALATION_STAMP="$STATE_DIR/last_alert_escalation"
STALE_LOCK_MIN=30

EXIT_OK=0
EXIT_FAILED=1
EXIT_UNKNOWN=3
EXIT_CANNOT_HELP=4
EXIT_DEFERRED=5

ts() { date -u +%Y-%m-%dT%H:%M:%SZ; }
log() { echo "[$(ts)] pogo-reclaim: $*"; }

# --- measurement -----------------------------------------------------------

# kb_from_gb converts a (possibly fractional) GB threshold to KB.
kb_from_gb() { awk -v g="$1" 'BEGIN { printf "%d", g * 1024 * 1024 }'; }

# human_kb renders KB the way df -h does, so a log line can be compared against
# what an operator types by hand.
human_kb() {
    awk -v k="$1" 'BEGIN {
        if (k >= 1048576) printf "%.1fG", k / 1048576;
        else if (k >= 1024) printf "%.0fM", k / 1024;
        else printf "%dK", k;
    }'
}

# capacity_pct(used_kb, free_kb) reproduces the Capacity column of `df`, which
# is used/(used+available) and NOT used/total.
#
# On APFS those differ by a lot, because the volume reserves space that is in
# neither figure: this box measured 415.1G used of a 460.4G volume with 7.0G
# available — 90% by total, 98% by capacity, and `df -h` prints 99%. A log line
# that said 90% while every operator's `df -h` said 99% would be an instrument
# arguing with the tool it exists to agree with, on the one number the whole
# alarm turns on.
# It also ROUNDS UP, as BSD df does — `(used * 100 + d - 1) / d`. Rounding to
# nearest left this box reading 98% against df's 99%, and one point of daylight
# is enough for a reader to wonder which of the two is lying.
capacity_pct() {
    awk -v u="$1" -v f="$2" 'BEGIN { d = u + f; if (d <= 0) printf "?"; else printf "%d", int((u * 100 + d - 1) / d) }'
}

# df_field reads one column of `df -Pk`. -P is the POSIX form: it guarantees one
# physical line per filesystem, so a long device name cannot wrap the row and
# shift every column by one.
df_field() {
    local path="$1" col="$2"
    df -Pk "$path" 2>/dev/null | awk -v c="$col" 'NR == 2 { print $c }'
}

# bounded CMD ARG... runs CMD under the DU_TIMEOUT_SEC bound; 142 = it ran out.
#
# The bound is perl's alarm(), which survives exec: macOS ships no `timeout`,
# and a background watchdog leaves a `sleep` behind every time the command wins
# the race. SIGALRM's default action kills it; the shell sees 128+14 = 142.
bounded() {
    if command -v perl >/dev/null 2>&1; then
        perl -e 'alarm shift @ARGV; exec @ARGV or exit 127' "$DU_TIMEOUT_SEC" "$@" 2>/dev/null
    else
        "$@" 2>/dev/null
    fi
}

# kb_from_size prints the KB in a size as `sysctl vm.swapusage` or `top` writes
# it (3737.56M, 34G, 512K, 0B, and top's trailing + or -). Anything else prints
# nothing and returns 1, so an unreadable size cannot pass for 0.
kb_from_size() {
    printf '%s\n' "$1" | awk '
        /^[0-9]+(\.[0-9]+)?[BKMGT][+-]?$/ {
            n = $0 + 0; sub(/[+-]$/, ""); u = substr($0, length($0))
            m = u == "T" ? 1073741824 : u == "G" ? 1048576 : u == "M" ? 1024 : u == "K" ? 1 : 1 / 1024
            printf "%d", n * m; ok = 1
        }
        END { exit !ok }'
}

# bounded_du PATH... prints the total KB of PATHs, with the whole `du` bounded
# by DU_TIMEOUT_SEC (mg-925f7). Returns 0 with a number, 2 if the bound ran out,
# 1 if no number came back.
#
# A du that exits non-zero but still printed a total (an unreadable entry
# somewhere in a polecat's tree) is a reading of what it could read and is
# returned as one: refusing it would turn every permission-denied file into a
# missing row.
bounded_du() {
    local out rc
    out="$(bounded du -sk "$@")"
    rc=$?
    [ "$rc" -eq 142 ] && return 2
    out="$(printf '%s\n' "$out" | awk '$1 ~ /^[0-9]+$/ { s += $1; n++ } END { if (n) printf "%d", s }')"
    [ -n "$out" ] || return 1
    printf '%s' "$out"
}

# --- the live consumer report (mg-925f7) -----------------------------------
# Replaces a list hardcoded on 2026-08-12 ("Library 73G, tools 15G, ...") that
# was still being mailed, verbatim, three months later — a figure that has gone
# stale is worse than none, because it sits where a reader looks for the true
# one. Each row is a `du` of a path pogo (or a pogo-spawned agent) writes to,
# taken on THIS fire and bounded by DU_TIMEOUT_SEC.
#
# WHAT IT IS NOT: an account of the volume. It names the paths this job knows
# to look at, and says how much of the volume's used space they add up to, and
# that the rest is unattributed. On 2026-11-05 the largest grower on this box
# was swap in /System/Volumes/VM (pogo#258): APFS volumes share a container, so
# swap takes free space from the Data volume while appearing in no `du` of it.
# So swap is a row of its own, from `sysctl vm.swapusage`, sorted by size among
# the paths and kept out of their sum (mg-1251f). It used to be a footnote under
# a list that opened with the Go caches, and the mail read as being about them.
#
# Computed lazily and once per fire: only the low-disk paths pay for it.
POGO_DIR="${POGO_HOME:-$HOME/.pogo}"
REPORT_TMPDIR="${POGO_RECLAIM_TMPDIR:-${TMPDIR:-$(getconf DARWIN_USER_TEMP_DIR 2>/dev/null)}}"
REPORT_TMPDIR="${REPORT_TMPDIR%/}"
CLAUDE_TMP="${POGO_RECLAIM_CLAUDE_TMP:-/private/tmp/claude-$(id -u 2>/dev/null)}"
# Docker Desktop's disk file (pogo#315). It is SPARSE: `du -sk` reads the blocks
# it has allocated, which is what it takes from the volume. Its apparent size
# (`ls -l`, `stat`) is the disk's configured limit, so never report that.
DOCKER_RAW="${POGO_RECLAIM_DOCKER_RAW:-$HOME/Library/Containers/com.docker.docker/Data/vms/0/data/Docker.raw}"
CONSUMER_ROWS=""
CONSUMER_ROW_KEY=0
CONSUMER_SUM_KB=0
CONSUMER_UNMEASURED=0
CAUSE_KB=0
CAUSE_NAME=""
FSEVENTSD_NOTE=""

# add_row KEY INDENT CELL LABEL stores one row for consumer_report to print,
# largest KEY (KB) first. KEY -1 is an unmeasured row and -2 an absent path:
# both print after every measured one. An INDENT=1 row takes the KEY of the row
# above it, so the (stable) sort keeps it there.
add_row() {
    local pad=""
    if [ "$2" = 0 ]; then CONSUMER_ROW_KEY="$1"; else pad="    "; fi
    CONSUMER_ROWS="$CONSUMER_ROWS$CONSUMER_ROW_KEY"$'\t'"$(printf '  %8s  %s%s' "$3" "$pad" "$4")"$'\n'
}

# note_cause KB FLOOR_GB NAME keeps the largest thing over its floor, which is
# what the mail's subject names.
note_cause() {
    if [ "$1" -gt "$(kb_from_gb "$2")" ] && [ "$1" -gt "$CAUSE_KB" ]; then
        CAUSE_KB="$1"
        CAUSE_NAME="$3"
    fi
}

# consumer_row LABEL INDENT PATH... appends one row. Nonexistent PATHs are
# dropped (an unmatched glob arrives as its own literal text); none left reads
# "absent". INDENT=1 marks a breakdown of the row above it, which is not added
# to the sum, so a nested path is never counted twice.
consumer_row() {
    local label="$1" indent="$2" kb rc cell key=-1 p n=0
    shift 2
    local paths=()
    for p in "$@"; do
        [ -e "$p" ] && { paths[$n]="$p"; n=$((n + 1)); }
    done
    if [ "$n" -eq 0 ]; then
        cell="absent"
        key=-2
    else
        kb="$(bounded_du "${paths[@]}")"
        rc=$?
        case "$rc" in
            0)
                cell="$(human_kb "$kb")"
                key="$kb"
                if [ "$indent" = 0 ]; then
                    CONSUMER_SUM_KB=$((CONSUMER_SUM_KB + kb))
                    note_cause "$kb" "$CAUSE_FLOOR_GB" "${label%%  *}"
                fi
                ;;
            2)
                cell="TIMED OUT after ${DU_TIMEOUT_SEC}s — size unknown"
                [ "$indent" = 0 ] && CONSUMER_UNMEASURED=$((CONSUMER_UNMEASURED + 1))
                ;;
            *)
                cell="could not be measured"
                [ "$indent" = 0 ] && CONSUMER_UNMEASURED=$((CONSUMER_UNMEASURED + 1))
                ;;
        esac
    fi
    # Size first, so a long path cannot push the number out of its column.
    add_row "$key" "$indent" "$cell" "$label"
}

# swap_rows adds the swap row and, when swap is over its floor, fseventsd's
# memory under it. A size that cannot be read says "not measured": 0 would tell
# the reader swap is not the problem.
#
# fseventsd's size is top's MEM column, not `ps` rss: rss leaves out what is
# compressed or swapped (13G against top's 34G, 2026-12-24). It is memory and
# may be the same bytes as the swap above it, so it is never summed or named as
# the cause. What makes it grow is not known (pogo#258); the mail does not guess.
swap_rows() {
    local label="swap (memory written to disk)" kb pid
    kb="$(kb_from_size "$(LC_ALL=C sysctl -n vm.swapusage 2>/dev/null | sed -n 's/.*used = *\([^ ]*\).*/\1/p')")"
    if [ -z "$kb" ]; then
        add_row -1 0 "not measured" "$label"
        return 0
    fi
    add_row "$kb" 0 "$(human_kb "$kb")" "$label"
    note_cause "$kb" "$SWAP_FLOOR_GB" "swap"
    [ "$kb" -gt "$(kb_from_gb "$SWAP_FLOOR_GB")" ] || return 0

    label="memory held by fseventsd (may be part of the swap above)"
    kb=""
    # -a for the reason builds_in_flight gives.
    pid="$(pgrep -ax fseventsd 2>/dev/null | head -1)"
    [ -n "$pid" ] && kb="$(kb_from_size "$(bounded top -l 1 -pid "$pid" -stats pid,command,mem,cmprs |
        awk -v p="$pid" '$1 == p { print $(NF - 1); exit }')")"
    if [ -z "$kb" ]; then
        add_row -1 1 "not measured" "$label"
        return 0
    fi
    add_row "$kb" 1 "$(human_kb "$kb")" "$label"
    [ "$kb" -gt "$(kb_from_gb "$FSEVENTSD_FLOOR_GB")" ] &&
        FSEVENTSD_NOTE="fseventsd is the macOS file-change service, and it holds $(human_kb "$kb") of memory. \`sudo killall fseventsd\` frees that memory; macOS restarts it."
    return 0
}

# measure_consumers takes the rows, once per fire. It must run in the MAIN
# shell — not inside $(...) or a pipe — or the rows it takes are thrown away
# with the subshell and the next caller pays for every `du` again.
CONSUMERS_MEASURED=0
MODCACHE_KB_KNOWN=""
measure_consumers() {
    local t
    if [ "$CONSUMERS_MEASURED" = 0 ]; then
        CONSUMERS_MEASURED=1
        swap_rows
        consumer_row "Go build cache  ${GOCACHE_DIR:-<unknown>}" 0 ${GOCACHE_DIR:+"$GOCACHE_DIR"}
        if [ -n "$MODCACHE_KB_KNOWN" ]; then
            # Step 2 already walked it, under the same bound; walking it again
            # would double the one cost this report most needs to keep down.
            add_row "$MODCACHE_KB_KNOWN" 0 "$(human_kb "$MODCACHE_KB_KNOWN")" "Go module cache  $MODCACHE"
            CONSUMER_SUM_KB=$((CONSUMER_SUM_KB + MODCACHE_KB_KNOWN))
            note_cause "$MODCACHE_KB_KNOWN" "$CAUSE_FLOOR_GB" "Go module cache"
        else
            consumer_row "Go module cache  $MODCACHE" 0 "$MODCACHE"
        fi
        consumer_row "polecat worktrees  $POGO_DIR/polecats" 0 "$POGO_DIR/polecats"
        consumer_row "refinery  $POGO_DIR/refinery" 0 "$POGO_DIR/refinery"
        consumer_row "agent folders  $POGO_DIR/agents" 0 "$POGO_DIR/agents"
        consumer_row "Docker Desktop's disk file  $DOCKER_RAW" 0 "$DOCKER_RAW"
        consumer_row "Claude scratch root  $CLAUDE_TMP" 0 "$CLAUDE_TMP"
        consumer_row "~/.cache  $HOME/.cache" 0 "$HOME/.cache"
        if [ -n "$REPORT_TMPDIR" ]; then
            t="$REPORT_TMPDIR"
            consumer_row "\$TMPDIR, all of it  $t" 0 "$t"
            # Go's t.TempDir() names its dirs after the test (TestFoo123/), and
            # go build/test work dirs are go-build*; mktemp -d makes tmp.* —
            # including the unattributed tmp.*/w copies of 2026-11-04.
            consumer_row "of which Go test fixtures (Test*, go-build*)" 1 "$t"/Test* "$t"/go-build*
            consumer_row "of which mktemp -d dirs (tmp.*)" 1 "$t"/tmp.*
        fi
    fi
}

# consumer_report USED_KB prints the rows measure_consumers took, largest first.
# USED_KB is the volume's used figure from this fire's df, so the unattributed
# remainder is this fire's too.
consumer_report() {
    local used_kb="$1" rest
    printf 'Measured on this fire, largest first (each path by du -sk, bounded at %ss):\n' "$DU_TIMEOUT_SEC"
    printf '%s' "$CONSUMER_ROWS" | sort -s -t "$(printf '\t')" -k1,1nr | cut -f2-
    [ -n "$FSEVENTSD_NOTE" ] && printf '%s\n' "$FSEVENTSD_NOTE"
    rest=$((used_kb - CONSUMER_SUM_KB))
    [ "$rest" -lt 0 ] && rest=0
    if [ "$CONSUMER_UNMEASURED" -gt 0 ]; then
        printf 'The path rows sum to at least %s of the %s used (%s row(s) could not be measured).\n' \
            "$(human_kb "$CONSUMER_SUM_KB")" "$(human_kb "$used_kb")" "$CONSUMER_UNMEASURED"
    else
        printf 'The path rows sum to %s of the %s used; the other %s is NOT attributed here.\n' \
            "$(human_kb "$CONSUMER_SUM_KB")" "$(human_kb "$used_kb")" "$(human_kb "$rest")"
    fi
    echo "Swap is not in that sum: it is on another volume (/System/Volumes/VM) that shares this one's free space."
    echo "This is the list of paths this job knows to look at, NOT an account of the volume."
}

# alert_subject PREFIX names the largest cause, when something is over its floor.
alert_subject() {
    local s
    s="$1 on $(hostname -s 2>/dev/null || echo this host)"
    [ -n "$CAUSE_NAME" ] && s="$s: $(awk -v k="$CAUSE_KB" 'BEGIN { printf "%.0fG", k / 1048576 }') is $CAUSE_NAME"
    printf '%s' "$s"
}

# --- lock ------------------------------------------------------------------
# Atomic mkdir, portable (macOS has no /usr/bin/flock). A `du` of a large cache
# plus a `go clean` can outlast the 30-minute sampling interval on a loaded box,
# and two concurrent `go clean -modcache` runs against one cache is not a state
# worth reasoning about.
mkdir -p "$STATE_DIR" 2>/dev/null
acquire_lock() {
    if mkdir "$LOCK_DIR" 2>/dev/null; then return 0; fi
    if find "$LOCK_DIR" -maxdepth 0 -type d -mmin +"$STALE_LOCK_MIN" 2>/dev/null | grep -q .; then
        log "reclaiming stale lock (>${STALE_LOCK_MIN}min old)"
        rm -rf "$LOCK_DIR"
        mkdir "$LOCK_DIR" 2>/dev/null && return 0
    fi
    return 1
}
if ! acquire_lock; then
    log "lock held; a previous fire is still running — exiting 0"
    exit "$EXIT_OK"
fi
trap 'rmdir "$LOCK_DIR" 2>/dev/null || true' EXIT

# --- which copy of this script is running ----------------------------------
# The static-copy trap, answered in the log rather than in a doc. `stat -f` is
# BSD/macOS; the GNU spelling is the fallback so the line is still emitted when
# this runs from a checkout on Linux.
#
# The sha256 (mg-925f7) is what makes "is the merged fix live" a comparison
# rather than a judgement about an mtime: `shasum -a 256
# scripts/launchd/pogo-reclaim.sh` on main against this line in the log.
runner_mtime() {
    stat -f '%Sm' -t '%Y-%m-%dT%H:%M:%SZ' "$1" 2>/dev/null ||
        stat -c '%y' "$1" 2>/dev/null ||
        echo unknown
}
runner_sha() {
    local s
    s="$(shasum -a 256 "$1" 2>/dev/null || sha256sum "$1" 2>/dev/null)"
    s="${s%% *}"
    echo "${s:-unknown}"
}
log "runner: $0 (mtime $(runner_mtime "$0"), sha256 $(runner_sha "$0")) — a merge does NOT refresh this copy; \`pogo service install-reclaim\` does"


# --- where is the cache ----------------------------------------------------
if [ -n "${POGO_RECLAIM_MODCACHE:-}" ]; then
    MODCACHE="$POGO_RECLAIM_MODCACHE"
elif command -v go >/dev/null 2>&1; then
    MODCACHE="$(go env GOMODCACHE 2>/dev/null)"
else
    # UNKNOWN, stated. Without `go` there is no reclaim to perform either, so
    # this is not a case where proceeding is an option — but it must not render
    # as "checked, nothing to do".
    log "UNKNOWN: \`go\` is not on PATH ($PATH) — cannot locate the module cache and could not reclaim it if it were found"
    exit "$EXIT_UNKNOWN"
fi

if [ -z "$MODCACHE" ] || [ ! -d "$MODCACHE" ]; then
    # An absent cache is genuinely nothing to do — but say which path was
    # checked, because a wrong GOMODCACHE reads exactly like an empty one.
    log "module cache not present at '${MODCACHE:-<empty>}' — nothing to reclaim"
    exit "$EXIT_OK"
fi

# --- where is the BUILD cache (mg-925f7) -----------------------------------
# GOCACHE_OK=1 only for a directory that carries Go's own README. Anything else
# leaves the build-cache arm off and says why in BUILD_STATUS — a GOCACHE that
# resolved to the wrong place must be a log line, not a `find -delete`.
GOCACHE_README_MARK="cached build artifacts from the Go build system"
if [ -n "${POGO_RECLAIM_BUILDCACHE:-}" ]; then
    GOCACHE_DIR="$POGO_RECLAIM_BUILDCACHE"
else
    GOCACHE_DIR="$(go env GOCACHE 2>/dev/null)"
fi
GOCACHE_OK=0
BUILD_STATUS="not attempted"
if [ -z "$GOCACHE_DIR" ] || [ "$GOCACHE_DIR" = "off" ]; then
    BUILD_STATUS="not attempted: the build cache is not located (go env GOCACHE = '${GOCACHE_DIR:-<empty>}')"
    GOCACHE_DIR=""
elif [ ! -d "$GOCACHE_DIR" ]; then
    BUILD_STATUS="not attempted: no build cache at $GOCACHE_DIR"
elif ! grep -qF "$GOCACHE_README_MARK" "$GOCACHE_DIR/README" 2>/dev/null; then
    BUILD_STATUS="REFUSED: $GOCACHE_DIR has no Go build-cache README ('$GOCACHE_README_MARK'), so it is not trusted as one and nothing in it was deleted"
else
    GOCACHE_OK=1
fi

# --- is anything building right now ---------------------------------------
#
# Returns 0 and sets IN_FLIGHT_WHY when something is building. `pgrep -x` matches
# the EXACT process name; `pgrep -f` is never used here, because a pattern
# matched against full command lines matches half the fleet (see the standing
# rule about unanchored pkill on this box).
#
# `-a` IS LOAD-BEARING (mg-19e4). Without it pgrep excludes the calling process
# and every one of its ANCESTORS (man pgrep), so a reclaim running underneath a
# build is told nothing is building — and this count is a defer-guard, so the
# wrong answer here is the one that deletes the module cache out from under the
# compile that is reading it. Measured on this box from a shell spawned by a
# `go test`: `pgrep -x go` returned EMPTY while `pgrep -ax go` and `ps` both
# found the one `go` process, which was the shell's own ancestor.
#
# ON THE LAUNCHD PATH THIS WAS ALREADY CORRECT, and that is worth recording
# rather than leaving ambiguous: com.pogo.reclaim execs this script directly, so
# its ancestor chain is launchd and this bash and nothing else — never a `go`,
# `compile` or `link`. The exposure is the operator's manual run (README's
# dry-run line) and any future caller that reaches this script from inside a
# build. `-a` is bought cheaply: it also stops excluding the CALLER, but the
# caller is `pgrep`, which cannot match any of these three names, so the only
# rows it can add are true ones — and the error it can introduce is an
# over-count, which defers a reclaim rather than firing one.
IN_FLIGHT_WHY=""
builds_in_flight() {
    local n name
    for name in go compile link; do
        n="$(pgrep -ax "$name" 2>/dev/null | wc -l | tr -d ' ')"
        if [ "${n:-0}" -gt 0 ]; then
            IN_FLIGHT_WHY="$n process(es) named '$name' are running"
            return 0
        fi
    done
    if command -v pogo >/dev/null 2>&1; then
        # STDOUT ONLY: the CLI writes advisories to stderr, and folding them into
        # the JSON makes the parse fail in a way that reads as "no MRs".
        local q processing
        q="$(pogo refinery queue --json 2>/dev/null)"
        if [ -n "$q" ]; then
            if command -v jq >/dev/null 2>&1; then
                processing="$(printf '%s' "$q" | jq -r '[.[] | select(.status == "processing")] | length' 2>/dev/null)"
            else
                processing="$(printf '%s' "$q" | grep -c '"status": *"processing"')"
            fi
            case "${processing:-}" in '' | *[!0-9]*) processing=0 ;; esac
            if [ "$processing" -gt 0 ]; then
                IN_FLIGHT_WHY="$processing refinery merge(s) are processing"
                return 0
            fi
        else
            # Not a pass and not a block: say the check could not be made, and
            # let the caller decide. Silence here would be indistinguishable
            # from a quiet queue.
            IN_FLIGHT_WHY=""
            log "  in-flight check PARTIAL: \`pogo refinery queue --json\` returned nothing (daemon down?) — only the process check was made"
        fi
    else
        log "  in-flight check PARTIAL: \`pogo\` is not on PATH — only the process check was made"
    fi
    return 1
}


# defer_for_builds answers "should a deletion wait for a running build", once
# per fire. Only the module-cache arm asks now: the build-cache arm stopped
# deferring in mg-ae217 (see the header).
INFLIGHT_ASKED=0
INFLIGHT=0
CRITICAL_LOGGED=0
defer_for_builds() {
    if [ "$FREE_KB" -lt "$CRITICAL_FREE_KB" ]; then
        if [ "$CRITICAL_LOGGED" = 0 ]; then
            log "free space $(human_kb "$FREE_KB") is below the critical floor $(human_kb "$CRITICAL_FREE_KB") — NOT deferring for in-flight builds; at this level they fail with or without this run"
            CRITICAL_LOGGED=1
        fi
        return 1
    fi
    if [ "$INFLIGHT_ASKED" = 0 ]; then
        INFLIGHT_ASKED=1
        if builds_in_flight; then INFLIGHT=1; fi
    fi
    [ "$INFLIGHT" = 1 ]
}

# --- step 1: the cheap measurement -----------------------------------------
# The volume that holds the CACHE, because that is the only volume this job can
# return space to. On this box it is also the boot volume, which is where the
# damage was observed; on a box where they differ, a full boot volume is outside
# what this script can do anything about and it must not claim otherwise.
read_df() {
    FREE_KB="$(df_field "$MODCACHE" 4)"
    TOTAL_KB="$(df_field "$MODCACHE" 2)"
    USED_KB="$(df_field "$MODCACHE" 3)"
}
read_df
MOUNT="$(df -Pk "$MODCACHE" 2>/dev/null | awk 'NR == 2 { print $6 }')"

case "$FREE_KB" in
    '' | *[!0-9]*)
        log "UNKNOWN: could not read free space for $MODCACHE (df -Pk returned '${FREE_KB:-<empty>}')"
        exit "$EXIT_UNKNOWN"
        ;;
esac

FREE_FLOOR_KB="$(kb_from_gb "$FREE_FLOOR_GB")"
CACHE_FLOOR_KB="$(kb_from_gb "$CACHE_FLOOR_GB")"
CRITICAL_FREE_KB="$(kb_from_gb "$CRITICAL_FREE_GB")"
BUILDCACHE_CAP_KB="$(kb_from_gb "$BUILDCACHE_CAP_GB")"

log "volume $MOUNT: $(human_kb "$FREE_KB") free of $(human_kb "$TOTAL_KB") ($(capacity_pct "$USED_KB" "$FREE_KB")% capacity); free floor $(human_kb "$FREE_FLOOR_KB")"

# --- step 1b: the build-cache arm (mg-925f7) -------------------------------
# Fires on low disk OR an over-cap cache. Runs before the module-cache verdict,
# so CANNOT HELP is only ever said after this has done what it can.
LOW_DISK=0
[ "$FREE_KB" -lt "$FREE_FLOOR_KB" ] && LOW_DISK=1

# build_cache_trim deletes cache entries no build has used for
# BUILDCACHE_AGE_HOURS. Sets BUILD_STATUS to one sentence saying what happened,
# which every later log line and alert quotes.
build_cache_trim() {
    local why="$1" n before after rc mmin
    mmin=$((BUILDCACHE_AGE_HOURS * 60))
    if [ "$GOCACHE_OK" != 1 ]; then
        log "build-cache trim: $BUILD_STATUS"
        return 0
    fi
    # No in-flight deferral here (mg-ae217): see "IT DOES NOT WAIT FOR RUNNING
    # BUILDS" in the header.
    # Entries only: the two-hex-digit shards, *-a (action) and *-d (output).
    # Never README, trim.txt, testexpire.txt or fuzz/ — Go's own bookkeeping.
    if [ "$DRY_RUN" != "0" ]; then
        n="$(find "$GOCACHE_DIR" -mindepth 2 -maxdepth 2 -type f -path "$GOCACHE_DIR/[0-9a-f][0-9a-f]/*" \( -name '*-a' -o -name '*-d' \) -mmin +"$mmin" -print 2>/dev/null | wc -l | tr -d ' ')"
        BUILD_STATUS="DRY RUN: would remove $n build-cache entries older than ${BUILDCACHE_AGE_HOURS}h from $GOCACHE_DIR ($why)"
        log "build-cache trim: $BUILD_STATUS"
        return 0
    fi
    before="$FREE_KB"
    log "build-cache trim ($why): removing entries of $GOCACHE_DIR unused for >${BUILDCACHE_AGE_HOURS}h — not \`go clean -cache\`; today's working set stays"
    # The list goes to a file, not a pipe, so find's own exit status survives.
    find "$GOCACHE_DIR" -mindepth 2 -maxdepth 2 -type f -path "$GOCACHE_DIR/[0-9a-f][0-9a-f]/*" \( -name '*-a' -o -name '*-d' \) -mmin +"$mmin" -print -delete >"$STATE_DIR/trim.list" 2>/dev/null
    rc=$?
    n="$(wc -l <"$STATE_DIR/trim.list" 2>/dev/null | tr -d ' ')"
    rm -f "$STATE_DIR/trim.list"
    read_df
    after="$FREE_KB"
    case "$after" in '' | *[!0-9]*) after="$before"; FREE_KB="$before" ;; esac
    BUILD_STATUS="removed $n entries unused for >${BUILDCACHE_AGE_HOURS}h from $GOCACHE_DIR; free space went $(human_kb "$before") -> $(human_kb "$after")"
    [ "$rc" -ne 0 ] && BUILD_STATUS="$BUILD_STATUS (find exited $rc: some entries could not be removed)"
    log "build-cache trim: $BUILD_STATUS"
}

if [ "$LOW_DISK" = 0 ]; then
    # Healthy disk. The only reason to go further is the cap, and the cap is
    # the one `du` a healthy-disk fire pays — set the cap to 0 to remove it.
    if [ "$BUILDCACHE_CAP_KB" -gt 0 ] && [ "$GOCACHE_OK" = 1 ]; then
        GOCACHE_KB="$(bounded_du "$GOCACHE_DIR")"
        case $? in
            0)
                if [ "$GOCACHE_KB" -gt "$BUILDCACHE_CAP_KB" ]; then
                    log "build cache $GOCACHE_DIR: $(human_kb "$GOCACHE_KB") is over its $(human_kb "$BUILDCACHE_CAP_KB") cap"
                    build_cache_trim "cache over its cap"
                    exit "$EXIT_OK"
                fi
                log "build cache $GOCACHE_DIR: $(human_kb "$GOCACHE_KB"), under its $(human_kb "$BUILDCACHE_CAP_KB") cap"
                ;;
            2) log "build cache $GOCACHE_DIR: cap check TIMED OUT after ${DU_TIMEOUT_SEC}s — size unknown, not trimmed on the cap arm this fire" ;;
            *) log "build cache $GOCACHE_DIR: cap check could not measure it — size unknown, not trimmed on the cap arm this fire" ;;
        esac
    fi
    log "free space is above the floor — nothing to do (the module cache was not measured; that \`du\` is only paid when the disk is low)"
    exit "$EXIT_OK"
fi

build_cache_trim "free space below the floor"
if [ "$FREE_KB" -ge "$FREE_FLOOR_KB" ]; then
    log "the build-cache trim brought free space above the floor ($(human_kb "$FREE_KB") >= $(human_kb "$FREE_FLOOR_KB")) — the module cache was not measured"
    exit "$EXIT_OK"
fi

# --- alerts ----------------------------------------------------------------
# read_config_name KEY prints the resolved value of KEY from `pogo config get`,
# or prints why it could not and returns 1. Same reading as pogo-deploy.sh: the
# CLI reads the config files itself, so it answers while pogod is down, and only
# a single token of mailbox-name characters is accepted as a recipient.
read_config_name() {
    local out
    command -v pogo >/dev/null 2>&1 || { printf 'no pogo CLI on PATH'; return 1; }
    out="$(bounded pogo config get "$1")" || { printf '`pogo config get` failed or is unavailable'; return 1; }
    case "$out" in
        '' | *[!A-Za-z0-9._@-]*) printf 'unusable value'; return 1 ;;
    esac
    printf '%s' "$out"
}

# resolve_alert_recipients settles ALERT_TO and ESCALATION_BOX. A name that
# cannot be read keeps its fallback and the log says so: a mis-routed alert is
# better than none. An explicit POGO_RECLAIM_* value is never overridden.
resolve_alert_recipients() {
    local v
    if [ -z "${POGO_RECLAIM_ALERT_TO:-}" ]; then
        if v="$(read_config_name agents.coordinator)"; then
            ALERT_TO="$v"
        else
            log "alert: could not read [agents] coordinator ($v) — alerting the fallback '$ALERT_TO'"
        fi
    fi
    if [ -z "${POGO_RECLAIM_ESCALATION_BOX:-}" ]; then
        if v="$(read_config_name agents.escalation_box)"; then
            ESCALATION_BOX="$v"
        else
            log "alert: could not read [agents] escalation_box ($v) — the fallback for a critical alert is '$ESCALATION_BOX'"
        fi
    fi
}

write_stamp() { date +%s > "$1.tmp" && mv "$1.tmp" "$1"; }

# send_alert TO STAMP COOLDOWN_SEC SUBJECT BODY mails one recipient, at most once
# per cooldown, so a disk that stays full does not deliver a mail every 30
# minutes — which is how a real signal gets filtered into a rule. Returns 0 only
# when a mail was sent. Best-effort: a box without `mg` still gets the full log.
send_alert() {
    local to="$1" stamp="$2" cooldown="$3" subject="$4" body="$5" now last=0
    # A dry run is a question about what this job WOULD do; a mail is a thing it
    # DID (mg-ae217). It must not fire, and must not stamp the cooldown either,
    # or a dry run would silence the next real alert for a day.
    if [ "$DRY_RUN" != "0" ]; then
        log "DRY RUN: alert NOT sent — a real fire would mail $to: $subject"
        return 1
    fi
    now="$(date +%s)"
    [ -f "$stamp" ] && last="$(cat "$stamp" 2>/dev/null || echo 0)"
    case "$last" in '' | *[!0-9]*) last=0 ;; esac
    if [ $((now - last)) -lt "$cooldown" ]; then
        log "alert to $to suppressed (last sent $((now - last))s ago, cooldown ${cooldown}s) — this log is the full record"
        return 1
    fi
    if ! command -v mg >/dev/null 2>&1; then
        log "alert to $to NOT SENT: \`mg\` is not on PATH ($PATH)"
        return 1
    fi
    if printf '%s\n' "$body" | mg mail send "$to" --from="$ALERT_FROM" --subject="$subject" --body-file - >/dev/null 2>&1; then
        write_stamp "$stamp"
        log "alert sent to $to: $subject"
        return 0
    fi
    log "alert NOT SENT: \`mg mail send $to\` failed"
    return 1
}

is_critical() { [ "$1" -lt "$CRITICAL_FREE_KB" ]; }

# alert FREE_KB SUBJECT BODY mails the coordinator, and below the critical floor
# the escalation box too.
alert() {
    local free_kb="$1" subject="$2" body="$3"
    resolve_alert_recipients
    if is_critical "$free_kb"; then
        subject="CRITICAL: $subject"
        body="$(printf '%s\n' \
            "Only $(human_kb "$free_kb") is free, below the $(human_kb "$CRITICAL_FREE_KB") critical floor. A full disk stops the fleet." \
            "This mail goes to $ALERT_TO, who should clear it, and to $ESCALATION_BOX in case $ALERT_TO is down." \
            "" "$body")"
        # The critical mail says all the ordinary one would, so it starts the
        # ordinary cooldown too.
        send_alert "$ALERT_TO" "$CRITICAL_STAMP" "$CRITICAL_ALERT_COOLDOWN_SEC" "$subject" "$body" && write_stamp "$ALERT_STAMP"
        [ "$ESCALATION_BOX" = "$ALERT_TO" ] ||
            send_alert "$ESCALATION_BOX" "$ESCALATION_STAMP" "$CRITICAL_ALERT_COOLDOWN_SEC" "$subject" "$body"
    else
        send_alert "$ALERT_TO" "$ALERT_STAMP" "$ALERT_COOLDOWN_SEC" "$subject" "$body"
    fi
    [ "$DRY_RUN" = "0" ] || printf '%s\n' "$body" | sed 's/^/  | /'
    return 0
}

# alert_if_critical WHY is for the exits that otherwise only log: a fire that
# could not measure or could not reclaim. Below the critical floor that silence
# would leave a full disk unreported.
alert_if_critical() {
    is_critical "$FREE_KB" || return 0
    measure_consumers
    alert "$FREE_KB" "$(alert_subject "disk low")" \
        "$(printf '%s\n' "$1" "" "$(consumer_report "$USED_KB")" "" \
            "Go build-cache trim on this fire: $BUILD_STATUS." \
            "Full log: ${POGO_RECLAIM_LOG:-~/Library/Logs/pogo/pogo-reclaim.log}")"
}

# --- step 2: the expensive measurement -------------------------------------
# Bounded like every other `du` here (mg-ae217): it was the one uncapped walk on
# the low-disk path, so a report's worst case was 7 bounded walks PLUS however
# long this one took. Its number is reused for the consumer report's module-cache
# row, so the tree is walked once per fire, not twice.
CACHE_KB="$(bounded_du "$MODCACHE")"
case $? in
    0) ;;
    2)
        log "UNKNOWN: measuring $MODCACHE TIMED OUT after ${DU_TIMEOUT_SEC}s — free space IS below the floor and this fire did not establish whether the cache is why"
        alert_if_critical "Nothing was reclaimed: measuring the Go module cache timed out after ${DU_TIMEOUT_SEC}s."
        exit "$EXIT_UNKNOWN"
        ;;
    *)
        log "UNKNOWN: could not measure $MODCACHE (du -sk returned no size) — free space IS below the floor and this fire did not establish whether the cache is why"
        alert_if_critical "Nothing was reclaimed: the size of the Go module cache could not be read."
        exit "$EXIT_UNKNOWN"
        ;;
esac
MODCACHE_KB_KNOWN="$CACHE_KB"
log "module cache $MODCACHE: $(human_kb "$CACHE_KB"); cache floor $(human_kb "$CACHE_FLOOR_KB")"

# scope_note is the sentence this ticket exists for as much as the `go clean`
# is. It is computed from the run's own numbers rather than fixed, so it cannot
# quietly become wrong as the box changes.
scope_note() {
    local free_kb="$1" total_kb="$2" used_kb="$3" reclaimed_kb="${4:-0}"
    measure_consumers
    echo "  WHAT THIS DOES NOT FIX:"
    if [ "$reclaimed_kb" -gt 0 ]; then
        echo "    This job reclaimed $(human_kb "$reclaimed_kb") — the Go module cache, one directory."
    else
        echo "    This job trims the Go build cache by age and reclaims the Go module cache. That is two directories."
    fi
    echo "    Build-cache trim on this fire: $BUILD_STATUS."
    echo "    $MOUNT is at $(capacity_pct "$used_kb" "$free_kb")% capacity: $(human_kb "$used_kb") used of $(human_kb "$total_kb"), $(human_kb "$free_kb") free."
    consumer_report "$used_kb" | sed 's/^/    /'
    echo "    A cache reclaim against a fill of this size buys HEADROOM, NOT A FIX. If this"
    echo "    job is firing repeatedly, the disk is filling from somewhere it does not own,"
    echo "    and the next full-disk build failure will still present as a broken branch."
}

if [ "$CACHE_KB" -lt "$CACHE_FLOOR_KB" ]; then
    # THE CASE THAT MUST NOT READ AS SUCCESS.
    #
    # Free space is below the floor, the build-cache trim has done what it can
    # (said in BUILD_STATUS), and the module cache is not why.
    # A free-space-only trigger would fire here, delete a small cache, exit 0,
    # and leave a log line that an operator reads as "the disk job ran". Every
    # subsequent full-disk build failure then gets attributed to the branch,
    # which is exactly the cost this ticket was filed to stop.
    log "CANNOT HELP: free space is below the floor and the Go module cache is NOT what is filling this volume."
    log "  cache $(human_kb "$CACHE_KB") < floor $(human_kb "$CACHE_FLOOR_KB"); reclaiming it would return $(human_kb "$CACHE_KB") of a $(human_kb "$USED_KB") fill and cost a full re-download."
    scope_note "$FREE_KB" "$TOTAL_KB" "$USED_KB" 0
    log "  Not firing \`go clean -modcache\`. This is a disk that needs somebody to clear it, not a cron."
    alert "$FREE_KB" "$(alert_subject "disk low")" \
        "$(printf '%s\n' \
            "$MOUNT is at $(capacity_pct "$USED_KB" "$FREE_KB")% capacity — $(human_kb "$FREE_KB") free of $(human_kb "$TOTAL_KB"), below the $(human_kb "$FREE_FLOOR_KB") floor." \
            "This is the case this job cannot fix." \
            "" \
            "$(consumer_report "$USED_KB")" \
            "" \
            "Go build-cache trim on this fire: $BUILD_STATUS." \
            "Go module cache: $(human_kb "$CACHE_KB"), under its $(human_kb "$CACHE_FLOOR_KB") floor, so it was left alone." \
            "" \
            "Why it matters now: ./build.sh is the refinery's merge gate, and on a full volume" \
            "it fails at the link step with 'no space left on device' — which reads like a" \
            "broken branch. Full log: ${POGO_RECLAIM_LOG:-~/Library/Logs/pogo/pogo-reclaim.log}")"
    exit "$EXIT_CANNOT_HELP"
fi

if defer_for_builds; then
    log "DEFERRED: $IN_FLIGHT_WHY. \`go clean -modcache\` deletes trees a running build is reading, so firing now would break that build with a missing-file error — the exact reading this job exists to prevent."
    log "  The next fire (every $((${POGO_RECLAIM_INTERVAL_SEC:-1800} / 60)) min) retries. Below $(human_kb "$CRITICAL_FREE_KB") free this deferral is skipped."
    exit "$EXIT_DEFERRED"
fi

# --- step 4: reclaim -------------------------------------------------------
if [ "$DRY_RUN" != "0" ]; then
    log "DRY RUN: would run \`go clean -modcache\` on $MODCACHE ($(human_kb "$CACHE_KB")); no files removed"
    scope_note "$FREE_KB" "$TOTAL_KB" "$USED_KB" 0
    exit "$EXIT_OK"
fi

log "reclaiming: go clean -modcache ($(human_kb "$CACHE_KB") in $MODCACHE)"
CLEAN_OUT="$(go clean -modcache 2>&1)"
CLEAN_RC=$?
[ -n "$CLEAN_OUT" ] && log "  go clean output: $CLEAN_OUT"

if [ "$CLEAN_RC" -ne 0 ]; then
    log "FAILED: \`go clean -modcache\` exited $CLEAN_RC — the cache was NOT reclaimed and the volume is still $(human_kb "$FREE_KB") free"
    alert_if_critical "\`go clean -modcache\` failed (exit $CLEAN_RC), so the Go module cache was not reclaimed."
    exit "$EXIT_FAILED"
fi

FREE_AFTER_KB="$(df_field "$MODCACHE" 4)"
USED_AFTER_KB="$(df_field "$MODCACHE" 3)"
case "${FREE_AFTER_KB:-}" in
    '' | *[!0-9]*)
        # The clean succeeded; only the post-measurement failed. Report what is
        # known and do not invent a reclaimed figure.
        log "reclaimed the module cache, but the post-run \`df\` could not be read — the reclaimed figure is UNKNOWN"
        exit "$EXIT_UNKNOWN"
        ;;
esac
# Step 2's size is of the cache just deleted; the report must measure what is left.
MODCACHE_KB_KNOWN=""
RECLAIMED_KB=$((FREE_AFTER_KB - FREE_KB))
[ "$RECLAIMED_KB" -lt 0 ] && RECLAIMED_KB=0

log "reclaimed $(human_kb "$RECLAIMED_KB"): $MOUNT went from $(human_kb "$FREE_KB") free to $(human_kb "$FREE_AFTER_KB") free"
scope_note "$FREE_AFTER_KB" "$TOTAL_KB" "$USED_AFTER_KB" "$RECLAIMED_KB"

if [ "$FREE_AFTER_KB" -lt "$FREE_FLOOR_KB" ]; then
    # The reclaim happened AND the disk is still below the floor. This is the
    # other half of the "we installed the cron" failure: the job worked, did
    # everything it can do, and the condition it was installed for persists.
    log "STILL BELOW THE FLOOR after a successful reclaim: $(human_kb "$FREE_AFTER_KB") free < $(human_kb "$FREE_FLOOR_KB"). This job has now done everything it can do."
    alert "$FREE_AFTER_KB" "$(alert_subject "disk still low")" \
        "$(printf '%s\n' \
            "$MOUNT is STILL at $(capacity_pct "$USED_AFTER_KB" "$FREE_AFTER_KB")% capacity — $(human_kb "$FREE_AFTER_KB") free of $(human_kb "$TOTAL_KB")," \
            "below the $(human_kb "$FREE_FLOOR_KB") floor. The reclaim worked and was not enough." \
            "" \
            "$(consumer_report "$USED_AFTER_KB")" \
            "" \
            "Go build-cache trim on this fire: $BUILD_STATUS." \
            "Go module cache: deleted on this fire, which returned $(human_kb "$RECLAIMED_KB")." \
            "" \
            "./build.sh is the refinery's merge gate; on a full volume it fails at the link" \
            "step with 'no space left on device', which reads like a broken branch." \
            "Full log: ${POGO_RECLAIM_LOG:-~/Library/Logs/pogo/pogo-reclaim.log}")"
fi

exit "$EXIT_OK"
