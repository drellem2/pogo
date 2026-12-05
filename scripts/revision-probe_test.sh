#!/usr/bin/env bash
# Controls on scripts/revision-probe.sh — the EXTERNAL witness that the redeploy
# reached the daemon (mg-ce10).
#
# THE LOAD-BEARING CASE IS SECTION 5, and everything else is here to make its
# verdict interpretable. The rule this file guards is:
#
#     A detector for "X did not happen" must not be ACTIVATED BY X.
#
# driftwatch (mg-5bd2) reports the running daemon's revision age correctly and
# ships entirely inside pogod — which the redeploy installs. So on a night the
# redeploy fails, the alarm for the failed redeploy is dark. This probe is the
# independent witness, and it is only independent for as long as it touches
# nothing the deploy provides. Section 5 puts POISONED `go`, `pogo`, `pogod` and
# `jq` first on PATH and asserts the probe still reaches its verdict and that no
# marker was written. An exit-code-only assertion would pass against a probe that
# shelled out to a `pogo` that happened to agree.
#
# Section 6 is the second-order version of the same defect and the reason this
# probe does not simply run `git rev-parse origin/main`: a remote-tracking ref is
# refreshed by a fetch, and in deploy-src the thing that fetches is the deploy
# runner. On a night the deploy never fires, that ref does not advance either, so
# a probe keyed to it compares two stale numbers, finds them equal and reports
# health. The section stages exactly that state and asserts the two ref sources
# DISAGREE — the local one says OK, the default says diverged.
#
# The daemon is a stub HTTP server rather than a real pogod, deliberately: the
# probe's subject is a revision string it cannot control, and a real daemon can
# only ever report the one revision the test binary was built from. Every case
# below needs a different one.

set -uo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# shellcheck source=/dev/null
source "$HERE/pogo-sandbox"

RESULTS_FILE=$(mktemp)
pogo_sandbox_create revprobe
SANDBOX="$POGO_SANDBOX_DIR"

STUB_PID=""
cleanup() {
    if [ -n "$STUB_PID" ]; then
        kill "$STUB_PID" 2>/dev/null
        wait "$STUB_PID" 2>/dev/null
    fi
    pogo_sandbox_down
    rm -f "$RESULTS_FILE"
}
trap cleanup EXIT

pass() { echo "PASS: $1"; echo "PASS: $1" >> "$RESULTS_FILE" || { echo "LEDGER WRITE FAILED: $1"; exit 1; }; }
fail() { echo "FAIL: $1"; echo "FAIL: $1" >> "$RESULTS_FILE" || { echo "LEDGER WRITE FAILED: $1"; exit 1; }; }

pogo_sandbox_isolate

PROBE="$HERE/revision-probe.sh"
[ -x "$PROBE" ] || pogo_sandbox_fail "scripts/revision-probe.sh is not executable — the thing under test cannot be run"

# EVERY SECTION BELOW EXCEPT 14 IS ABOUT THE pogod AXIS, so the process axis is
# switched off for them by default (mg-e2e6). This is not a way of hiding the new
# behaviour from the old controls: the sections that count ledger LINES would
# otherwise be counting subjects, and an assertion whose number moves whenever
# somebody edits scripts/revision-subjects.conf is an assertion about the wrong
# thing. Section 14 turns it back on against its own fixtures, including the
# control that an ABSENT registry is a finding rather than a quiet narrowing.
export POGO_REVISION_PROBE_SUBJECTS=none

# ---------------------------------------------------------------------------
# Fixtures: a bare upstream, and two clones taken at DIFFERENT points
# ---------------------------------------------------------------------------
# FRESH holds every object and a current origin/main. STALE was cloned one
# commit earlier and has never fetched since — it is the deploy-src of a box
# whose deploy has not run, which is section 6's whole subject.

export GIT_AUTHOR_NAME=probe GIT_AUTHOR_EMAIL=probe@example.com
export GIT_COMMITTER_NAME=probe GIT_COMMITTER_EMAIL=probe@example.com

UPSTREAM="$SANDBOX/upstream.git"
SEED="$SANDBOX/seed"
git init --bare --quiet "$UPSTREAM" || pogo_sandbox_fail "could not create the bare upstream fixture"
git clone --quiet "$UPSTREAM" "$SEED" 2>/dev/null || pogo_sandbox_fail "could not clone the upstream fixture"
git -C "$SEED" symbolic-ref HEAD refs/heads/main

mkcommit() {
    echo "$1" > "$SEED/file"
    git -C "$SEED" add file
    git -C "$SEED" commit --quiet -m "$1"
}
mkcommit one; mkcommit two
git -C "$SEED" push --quiet origin main 2>/dev/null || pogo_sandbox_fail "could not push the fixture history"
C1="$(git -C "$SEED" rev-parse HEAD~1)"
C2="$(git -C "$SEED" rev-parse HEAD)"

STALE="$SANDBOX/checkout-stale"
git clone --quiet "$UPSTREAM" "$STALE" 2>/dev/null || pogo_sandbox_fail "could not clone the stale checkout fixture"

mkcommit three
git -C "$SEED" push --quiet origin main 2>/dev/null || pogo_sandbox_fail "could not push the fixture tip"
C3="$(git -C "$SEED" rev-parse HEAD)"

FRESH="$SANDBOX/checkout-fresh"
git clone --quiet "$UPSTREAM" "$FRESH" 2>/dev/null || pogo_sandbox_fail "could not clone the fresh checkout fixture"

[ "$(git -C "$STALE" rev-parse refs/remotes/origin/main)" = "$C2" ] \
    || pogo_sandbox_fail "the stale checkout's origin/main is not at C2 — section 6's premise does not hold"
[ "$(git -C "$FRESH" rev-parse refs/remotes/origin/main)" = "$C3" ] \
    || pogo_sandbox_fail "the fresh checkout's origin/main is not at C3"

# ---------------------------------------------------------------------------
# Fixture: the stub daemon
# ---------------------------------------------------------------------------
# Serves whatever is in $VERSION_FILE at request time, so a case changes the
# running revision by writing a file. It binds port 0 and reports the port it
# got: a hard-coded port is a control that fails on a busy box and blames the
# branch.

VERSION_FILE="$SANDBOX/version.json"
PORT_FILE="$SANDBOX/stub.port"

command -v python3 >/dev/null 2>&1 \
    || pogo_sandbox_fail "python3 is absent — the stub daemon cannot be stood up, and no assertion below would mean anything without one"

cat > "$SANDBOX/stub.py" <<'PY'
import http.server, socketserver, sys
path = sys.argv[1]
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != '/version':
            self.send_error(404); return
        try:
            body = open(path, 'rb').read()
        except OSError:
            self.send_error(503); return
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
srv = socketserver.TCPServer(('127.0.0.1', 0), H)
print(srv.server_address[1], flush=True)
srv.serve_forever()
PY

serve_revision() { printf '{"revision":"%s","go_version":"go1.25.0"}\n' "$1" > "$VERSION_FILE"; }
serve_revision "$C3"

python3 "$SANDBOX/stub.py" "$VERSION_FILE" > "$PORT_FILE" 2>/dev/null &
STUB_PID=$!
for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
    PORT="$(head -1 "$PORT_FILE" 2>/dev/null)"
    [ -z "$PORT" ] || break
    sleep 0.25
done
[ -n "${PORT:-}" ] || pogo_sandbox_fail "the stub daemon never reported a port"
URL="http://127.0.0.1:$PORT"

STAMP="$SANDBOX/probe.stamp"
# A fixed clock, so nothing below depends on how long the suite takes to run.
T0=1754000000                       # the "first diverged" instant every stamp uses
NOW_YOUNG=$(( T0 + 3600 ))          # 1h later  — inside a 24h threshold
NOW_OLD=$(( T0 + 2 * 86400 ))       # 2d later  — past it

run_probe() { bash "$PROBE" --url "$URL" --stamp "$STAMP" --tries 1 "$@" 2>&1; }

# --- 1. OK — the daemon is on the reference -----------------------------------
serve_revision "$C3"
rm -f "$STAMP"
printf '%s %s %s\n' "$T0" "$C3" "$C3" > "$STAMP"
out="$(run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 0 ]; then
    pass "probe exits 0 when the running revision IS the reference"
else
    fail "probe exited $rc on a current daemon, want 0 — output: $out"
fi
if [ -f "$STAMP" ]; then
    fail "the stamp survived a clean run — the next divergence would be timed from a divergence that has already closed"
else
    pass "a clean run clears the divergence stamp"
fi

# --- 2. ALERT — diverged for longer than N, and it names the commit gap -------
serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
out="$(run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 1 ]; then
    pass "probe exits 1 when the running revision has differed from the reference for longer than N"
else
    fail "probe exited $rc on a 2-day divergence with a 24h threshold, want 1 — output: $out"
fi
if printf '%s' "$out" | grep -q '2 commit(s) between the running revision and the reference'; then
    pass "the alert names the gap in commits"
else
    fail "the alert did not name the 2-commit gap — output: $out"
fi
if printf '%s' "$out" | grep -q "$C1" && printf '%s' "$out" | grep -q "$C3"; then
    pass "the alert names both revisions it compared"
else
    fail "the alert did not name both revisions — output: $out"
fi

# --- 3. QUIET — the same divergence, younger than N --------------------------
# Same fixture, same stamp, a different clock. A threshold that fires on any
# divergence at all would fire every night between the merge and the 03:00
# deploy, and an alarm that is always on is an alarm nobody reads.
out="$(run_probe --repo "$FRESH" --now "$NOW_YOUNG" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 0 ]; then
    pass "probe stays quiet while the divergence is younger than N"
else
    fail "probe exited $rc on a 1-hour divergence with a 24h threshold, want 0 — output: $out"
fi

# --- 4. The clock is keyed on the RUNNING revision ----------------------------
# Two directions, and they are the whole reason the stamp exists:
#
#   (a) a NEW running revision restarts it — a deploy happened, which is the
#       event this probe watches for. It may still be behind a main that moved
#       since, and that is not the failure being watched.
#   (b) main advancing does NOT restart it — main advances all day, and a clock
#       it could reset would leave the alarm permanently disarmed on a busy repo.
serve_revision "$C2"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"     # stamped against a DIFFERENT running rev
out="$(run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 0 ]; then
    pass "a changed running revision restarts the divergence clock — a deploy DID happen"
else
    fail "probe exited $rc after the running revision advanced, want 0 — output: $out"
fi

serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "0000000000000000000000000000000000000000" > "$STAMP"
out="$(run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 1 ]; then
    pass "a moved reference does NOT restart the clock — only the running revision does"
else
    fail "probe exited $rc when only the reference had moved, want 1 — output: $out"
fi

# --- 5. IT MUST NOT TOUCH ANYTHING THE DEPLOY INSTALLS ------------------------
# The load-bearing control. `go`, `pogo` and `pogod` are all installed by the
# redeploy, so a probe that reaches for any of them is armed only by a redeploy
# that worked — the exact defect this ticket exists to fix, reintroduced. `jq` is
# poisoned too: it is not deploy-installed, but it is not universal either, and a
# probe that exits 2 on a box without it is dark for a reason unrelated to the
# fault it watches.
#
# Both halves are asserted. The marker alone would miss a probe that shelled out
# and ignored the answer; the exit status alone passes against a fallback that
# happens to agree.
POISON="$SANDBOX/poison"
mkdir -p "$POISON"
for tool in go pogo pogod jq; do
    cat > "$POISON/$tool" <<EOF
#!/usr/bin/env bash
echo "$tool was invoked" > "$POISON/$tool.marker"
exit 66
EOF
    chmod +x "$POISON/$tool"
done
rm -f "$POISON"/*.marker

serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
out="$(PATH="$POISON:$PATH" bash "$PROBE" --url "$URL" --stamp "$STAMP" --tries 1 \
        --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h 2>&1)"; rc=$?
invoked=""
for tool in go pogo pogod jq; do
    [ -f "$POISON/$tool.marker" ] && invoked="$invoked $tool"
done
if [ -n "$invoked" ]; then
    fail "the probe invoked$invoked — a witness that reaches for what the deploy installs is armed only by a deploy that worked, which is mg-ce10 verbatim"
else
    pass "the probe invoked none of go/pogo/pogod/jq — it is armed by the MERGE, not by the deploy"
fi
if [ "$rc" -eq 66 ]; then
    fail "the probe returned a poisoned binary's exit status ($rc)"
elif [ "$rc" -eq 1 ]; then
    pass "the probe reached its own verdict with the deploy's artifacts poisoned on PATH"
else
    fail "the probe exited $rc with go/pogo/pogod/jq poisoned, want 1 — output: $out"
fi

# --- 6. The reference is read from the REMOTE, not from a fetched-at-deploy ref
# The second-order version of the same defect. STALE's origin/main still points
# at C2 because nothing has fetched it since — which is the state of deploy-src
# on a box whose deploy has not run. A daemon stuck on C2 then matches it
# exactly, and a probe keyed to the local ref reports health while two stale
# numbers agree with each other.
serve_revision "$C2"
printf '%s %s %s\n' "$T0" "$C2" "$C3" > "$STAMP"
local_out="$(run_probe --repo "$STALE" --ref-source local --now "$NOW_OLD" --stale-after 24h)"; local_rc=$?
if [ "$local_rc" -eq 0 ]; then
    pass "the local-ref reading reports OK against a stale checkout — the hole is real and is reproduced here"
else
    fail "the local-ref control did not reproduce the hole (exit $local_rc) — section 6 proves nothing if it cannot — output: $local_out"
fi

printf '%s %s %s\n' "$T0" "$C2" "$C3" > "$STAMP"
remote_out="$(run_probe --repo "$STALE" --now "$NOW_OLD" --stale-after 24h)"; remote_rc=$?
if [ "$remote_rc" -eq 1 ]; then
    pass "the DEFAULT reading catches it: ls-remote sees the real tip and the probe alerts"
else
    fail "the default reading exited $remote_rc against a stale checkout, want 1 — the probe would inherit the deploy's own staleness — output: $remote_out"
fi
if printf '%s' "$remote_out" | grep -q 'ls-remote'; then
    pass "the report names where the reference came from"
else
    fail "the report did not name the reference source — a reader cannot tell a network read from a stale local one — output: $remote_out"
fi

# --- 7. A silent daemon is a FINDING, never a clean bill of health ------------
# Port 1 refuses instantly. The failure mode being excluded is the one this whole
# lineage is about: absence of evidence read as evidence of health.
out="$(bash "$PROBE" --url http://127.0.0.1:1 --stamp "$STAMP" --tries 1 \
        --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h 2>&1)"; rc=$?
if [ "$rc" -eq 2 ]; then
    pass "an unreachable daemon exits 2 — reported, and reported as distinct from a stale revision"
else
    fail "probe exited $rc against a dead port, want 2 — output: $out"
fi
if [ "$rc" -eq 0 ]; then
    fail "a daemon that never answered was reported as healthy"
fi

# --- 8. Unreachable and unstamped are DIFFERENT states -----------------------
# One owes a restart, the other owes an investigation. Collapsing them into a
# single shrug is mg-de08 in miniature.
printf '{"go_version":"go1.25.0","start_time":"2026-08-07T00:00:00Z"}\n' > "$VERSION_FILE"
out="$(run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 2 ]; then
    pass "a daemon that answers without naming a revision exits 2"
else
    fail "probe exited $rc against a daemon reporting no revision, want 2 — output: $out"
fi
if printf '%s' "$out" | grep -q 'answered but named no revision'; then
    pass "the unstamped-daemon report is distinguishable from the unreachable one"
else
    fail "the unstamped daemon was reported with the unreachable wording — output: $out"
fi

# --- 9. It resolves its checkout from its own path, not from $PWD ------------
# A schedule fires from whatever directory it likes. A probe that resolved its
# repo against $PWD would work in every hand-run and be dark under the schedule
# that actually arms it.
serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
out="$(cd / && bash "$PROBE" --url "$URL" --stamp "$STAMP" --tries 1 \
        --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h 2>&1)"; rc=$?
if [ "$rc" -eq 1 ]; then
    pass "the probe works when invoked from an unrelated directory"
else
    fail "probe exited $rc when run from / — output: $out"
fi

# --- 10. A first divergence records its own start ----------------------------
# With no stamp at all the probe must NOT alert on the spot — it has not yet
# observed the condition for N — but it must write the stamp, or the clock
# restarts on every run and the alarm can never mature.
rm -f "$STAMP"
out="$(run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 0 ]; then
    pass "a first-seen divergence does not alert on the spot"
else
    fail "probe exited $rc on a divergence it had never seen before, want 0 — output: $out"
fi
if [ -f "$STAMP" ] && grep -q "$C1" "$STAMP"; then
    pass "a first-seen divergence is recorded, so the clock can mature"
else
    fail "no stamp was written — the divergence clock would restart every run and the alarm could never fire"
fi

# --- 11. IT REPORTS EITHER WAY — the ledger (mg-a03d) -------------------------
# The arming half of this lineage. A witness that writes only when it is unhappy
# cannot be told apart from a witness that is not running, and "no alert" then
# means both "healthy" and "dark". Every case below asserts a line was written
# AND that it names the verdict, because a ledger that records only that
# something happened is the same shrug one layer along.
#
# The GREEN arm is the one that is easy to skip and the one that matters: the
# red arm is exercised by every other section here, and a check that has only
# ever produced a red is a check of unknown polarity.

LEDGER="$SANDBOX/ledger.log"

ledger_lines() { [ -f "$LEDGER" ] && wc -l < "$LEDGER" | tr -d ' ' || echo 0; }

rm -f "$LEDGER"
serve_revision "$C3"
rm -f "$STAMP"
run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --log "$LEDGER" >/dev/null 2>&1
if [ "$(ledger_lines)" = "1" ] && grep -q ' OK ' "$LEDGER" && grep -q 'exit=0' "$LEDGER"; then
    pass "a GREEN run writes a ledger line — silence and health stop being the same observation"
else
    fail "no OK ledger line after a clean run — got: $(cat "$LEDGER" 2>&1)"
fi

serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --log "$LEDGER" >/dev/null 2>&1
if [ "$(ledger_lines)" = "2" ] && grep -q ' ALERT ' "$LEDGER" && grep -q 'exit=1' "$LEDGER"; then
    pass "a RED run appends its own ledger line, naming the ALERT verdict"
else
    fail "no ALERT ledger line after an alerting run — got: $(cat "$LEDGER" 2>&1)"
fi

printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
run_probe --repo "$FRESH" --now "$NOW_YOUNG" --stale-after 24h --log "$LEDGER" >/dev/null 2>&1
# C1 is an ancestor of C3, so the within-threshold word is BEHIND (mg-f85c0);
# section 15 covers the DIVERGED arm. Either way it must not be folded into OK.
if grep -q ' BEHIND ' "$LEDGER"; then
    pass "a within-threshold divergence is its own verdict (BEHIND) in the ledger, not folded into OK"
else
    fail "the within-threshold run did not record a distinct verdict — got: $(cat "$LEDGER" 2>&1)"
fi

# A probe that dies on its own setup must still leave a line saying it tried.
# This is the case the EXIT trap exists for: it is the rarest path and the one a
# per-branch log call gets added without.
before="$(ledger_lines)"
bash "$PROBE" --url http://127.0.0.1:1 --stamp "$STAMP" --tries 1 \
    --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --log "$LEDGER" >/dev/null 2>&1
if [ "$(ledger_lines)" -gt "$before" ] && grep -q 'UNREACHABLE' "$LEDGER"; then
    pass "a probe that could not reach the daemon records that it could not — an exit-2 run is not a missing run"
else
    fail "the unreachable-daemon path wrote no ledger line, so a probe that cannot reach the daemon is indistinguishable from one that never fired — got: $(cat "$LEDGER" 2>&1)"
fi

# The ledger keeps apart the two states the prose keeps apart. If it did not,
# the distinction this file argues for would live only in a narrative nobody
# reads at 08:00 and not in the record they do.
before="$(ledger_lines)"
printf '{"go_version":"go1.25.0"}\n' > "$VERSION_FILE"
run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --log "$LEDGER" >/dev/null 2>&1
if [ "$(ledger_lines)" -gt "$before" ] && grep -q 'NO-REVISION' "$LEDGER"; then
    pass "an unstamped daemon and an unreachable one are DIFFERENT verdicts in the ledger"
else
    fail "the unstamped-daemon run did not record its own verdict — one owes a restart and the other an investigation — got: $(cat "$LEDGER" 2>&1)"
fi

# A refused command line is the one path the trap cannot cover, because the
# ledger's own path arrives on that command line. Asserted so the gap is a
# recorded decision and not a surprise.
before="$(ledger_lines)"
bash "$PROBE" --log "$LEDGER" --no-such-flag >/dev/null 2>&1
if [ "$(ledger_lines)" -eq "$before" ]; then
    pass "an unparseable command line writes no ledger line — the one uncovered path, and it is uncovered on purpose"
else
    fail "an unparseable command line wrote a ledger line; harmless, but the header says it does not"
fi

if grep -q 'running=' "$LEDGER" && grep -q 'reference=' "$LEDGER" && grep -q 'threshold=' "$LEDGER"; then
    pass "the ledger names the two revisions it compared and the threshold it used"
else
    fail "the ledger lines carry no evidence, only a verdict — got: $(cat "$LEDGER" 2>&1)"
fi

# The ledger is a HEARTBEAT, so its timestamp must be the real instant the run
# happened. --now injects a synthetic clock for the age arithmetic; if it also
# moved the ledger timestamp, a back-dated run would look like a missed one.
today="$(date -u +%Y-%m-%d)"
if grep -q "^$today" "$LEDGER"; then
    pass "the ledger timestamps runs in real wall-clock time, not the injected --now"
else
    fail "the ledger timestamp followed --now — a heartbeat a flag can back-date is not a heartbeat — got: $(head -1 "$LEDGER" 2>&1)"
fi

# --- 12. The alert is THROTTLED, and a failed send is not a notification ------
# Hourly sampling is what makes a 24h threshold mean 24 hours (a daily probe
# first SEES a divergence a day late). The cost is 24 identical notifications a
# day for one unchanged fact, which is the "alarm nobody reads" the threshold
# itself exists to prevent. The throttle lives in the probe rather than the
# schedule because sample rate and notify rate answer different questions.
MAILBIN="$SANDBOX/mailbin"
mkdir -p "$MAILBIN"
cat > "$MAILBIN/mg" <<EOF
#!/usr/bin/env bash
# Self-identifies as macguffin, which the probe requires before trusting an mg.
case "\$1" in --help) echo "macguffin — the mg CLI"; exit 0 ;; esac
echo "\$*" >> "$SANDBOX/mail.sent"
exit 0
EOF
chmod +x "$MAILBIN/mg"

mails() { [ -f "$SANDBOX/mail.sent" ] && wc -l < "$SANDBOX/mail.sent" | tr -d ' ' || echo 0; }

rm -f "$SANDBOX/mail.sent"
serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
PATH="$MAILBIN:$PATH" run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --mail >/dev/null 2>&1
if [ "$(mails)" = "1" ]; then
    pass "the first alerting run mails"
else
    fail "the first alerting run sent $(mails) mail(s), want 1"
fi
if awk '{print $4}' "$STAMP" | grep -q "^$NOW_OLD$"; then
    pass "a delivered notification is recorded in the stamp, keyed to this running revision"
else
    fail "the stamp did not record the notification — the throttle has nothing to read — stamp: $(cat "$STAMP")"
fi

PATH="$MAILBIN:$PATH" run_probe --repo "$FRESH" --now $(( NOW_OLD + 3600 )) --stale-after 24h --mail >/dev/null 2>&1
if [ "$(mails)" = "1" ]; then
    pass "the same unresolved alert an hour later does NOT mail again"
else
    fail "the throttle did not hold: $(mails) mails after a second run one hour on"
fi

out="$(PATH="$MAILBIN:$PATH" run_probe --repo "$FRESH" --now $(( NOW_OLD + 3600 )) --stale-after 24h --mail)"; rc=$?
if [ "$rc" -eq 1 ]; then
    pass "a suppressed notification does not suppress the ALERT or its exit status"
else
    fail "a throttled run exited $rc, want 1 — the throttle changed the verdict, not just the delivery"
fi
if printf '%s' "$out" | grep -qi 'suppressed'; then
    pass "the run says out loud that it suppressed a notification"
else
    fail "the suppression is silent, so a reader cannot tell it from a probe that decided not to alert — output: $out"
fi

PATH="$MAILBIN:$PATH" run_probe --repo "$FRESH" --now $(( NOW_OLD + 13 * 3600 )) --stale-after 24h --mail >/dev/null 2>&1
if [ "$(mails)" = "2" ]; then
    pass "the alert is repeated once the re-notify interval has passed — throttled is not silenced"
else
    fail "$(mails) mails after 13h with a 12h re-notify, want 2 — a throttle that never re-fires is a mute button"
fi

# A CHANGED RUNNING REVISION IS A NEW SITUATION. The throttle is keyed on the
# running revision for the same reason the clock is: a deploy landed, so the
# next divergence deserves its own notification rather than inheriting the
# silence of the last one.
serve_revision "$C2"
printf '%s %s %s %s\n' "$T0" "$C1" "$C3" "$NOW_OLD" > "$STAMP"
# Two runs, because a new running revision restarts the clock by design: the
# first records C2's own divergence start, the second lets it mature. Anything
# that alerted on the first run would be alerting on a deploy that just landed.
PATH="$MAILBIN:$PATH" run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --mail >/dev/null 2>&1
if [ "$(mails)" = "2" ]; then
    pass "the run right after a new revision lands does not mail — the clock restarted, which is the point of restarting it"
else
    fail "$(mails) mails on the first run after a deploy landed, want 2 — the probe alerted on a deploy that worked"
fi
PATH="$MAILBIN:$PATH" run_probe --repo "$FRESH" --now $(( NOW_OLD + 25 * 3600 )) --stale-after 24h --mail >/dev/null 2>&1
if [ "$(mails)" = "3" ]; then
    pass "a new running revision resets the notification throttle — a deploy happened, so this is news"
else
    fail "$(mails) mails after the running revision changed, want 3 — the throttle outlived the situation it was throttling"
fi

# A SEND THAT FAILED IS NOT A NOTIFICATION. Recording the attempt would buy
# twelve hours of silence for an alert that reached nobody.
FAILBIN="$SANDBOX/failbin"
mkdir -p "$FAILBIN"
cat > "$FAILBIN/mg" <<'EOF'
#!/usr/bin/env bash
case "$1" in --help) echo "macguffin — the mg CLI"; exit 0 ;; esac
exit 4
EOF
chmod +x "$FAILBIN/mg"
serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
PATH="$FAILBIN:$PATH" run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --mail >/dev/null 2>&1
if awk '{print $4}' "$STAMP" | grep -q '^-$'; then
    pass "a FAILED send is not recorded as a notification — the next run tries again"
else
    fail "a failed send was stamped as delivered, buying silence for an alert nobody received — stamp: $(cat "$STAMP")"
fi

# --- 13. THE TOOL RESOLVERS MUST NOT DIE ON SIGPIPE (mg-7ce7) ----------------
# `set -uo pipefail` + `CMD --version | grep -q PATTERN`: grep exits on the FIRST
# match, the producer is still writing, takes SIGPIPE and exits 141, pipefail
# makes 141 the PIPELINE's status, `|| continue` fires, and A CAPABILITY PROBE
# REPORTS A WORKING TOOL AS ABSENT. That is what made this probe's `--mail` path
# undeliverable: 55 consecutive runs computed the alert correctly and refused to
# send it, three delivered alerts in and with NO code change between the last
# delivery (2026-08-17T23:20Z) and the silence.
#
# ALL THREE RESOLVERS ARE ASSERTED HERE, not just the one that was failing. mg
# lost 10/10 (2404 bytes out of a 7.7MB Go binary); git and curl won 0/10 (~25
# bytes each) — the IDENTICAL defect, passing on timing luck, one grown binary
# or one loaded box away from this probe announcing "no working git found" about
# the git that is sitting right there.
#
# AND THE FIXTURE IS CHECKED BEFORE THE PROBE IS. Section 12's stub mg echoes
# one short line, so it never loses the race the real binary lost every time,
# and the suite stayed green over the defect for months. A test for a race that
# does not FORCE THE LOSING SIDE certifies timing luck as correctness. So 13a
# asserts the old idiom really does get 141 against these stubs; without it 13b
# and 13c guard nothing.

RACEBIN="$SANDBOX/racebin"
mkdir -p "$RACEBIN"
REAL_GIT="$(command -v git 2>/dev/null)"
REAL_CURL="$(command -v curl 2>/dev/null)"
[ -n "$REAL_GIT" ] && [ -n "$REAL_CURL" ] \
    || pogo_sandbox_fail "no real git/curl to delegate to — section 13's stubs cannot be built and nothing below would mean anything"

# make_chatty BIN IDENTITY-FLAG IDENTITY-LINE DELEGATE USED-MARKER
# Prints the identity line the resolver matches on, then far more than any pipe
# buffer holds, so an early-exiting consumer really does kill it. Everything
# else is delegated to the real tool, so the probe under test still works —
# and every delegated call is recorded in USED-MARKER.
#
# THE MARKER IS THE LOAD-BEARING PART, and leaving it out is a trap this section
# fell into on the first draft. `resolve_git`'s candidate list is
# `"${GIT:-}" /opt/homebrew/bin/git /usr/local/bin/git /usr/bin/git ...`, so a
# rejected $GIT does not fail the probe — it falls through to the real git and
# the run succeeds ANYWAY. Asserting "the probe reached its verdict" therefore
# passes against the defect: measured, the pre-fix probe passes that assertion
# 100% of the time. What separates accepted from silently-skipped is whether the
# handed candidate is the one that does the WORK.
make_chatty() {
    local bin="$1" flag="$2" line="$3" delegate="$4" used="$5"
    cat > "$bin" <<EOF
#!/usr/bin/env bash
FLAG="$flag"
LINE="$line"
DELEGATE="$delegate"
USED="$used"
EOF
    cat >> "$bin" <<'INNER'
if [ "${1:-}" = "$FLAG" ]; then
    echo "$LINE"
    for i in $(seq 1 20000); do
        echo "filler line $i ------------------------------------------------"
    done
    exit 0
fi
echo "$*" >> "$USED"
exec "$DELEGATE" "$@"
INNER
    chmod +x "$bin"
}

GIT_USED="$SANDBOX/race.git.used"
CURL_USED="$SANDBOX/race.curl.used"
make_chatty "$RACEBIN/git"  --version "git version 2.99.0 (chatty stub)" "$REAL_GIT"  "$GIT_USED"
make_chatty "$RACEBIN/curl" --version "curl 8.99.0 (chatty stub)"        "$REAL_CURL" "$CURL_USED"

RACE_SENT="$SANDBOX/race.mail.sent"
cat > "$RACEBIN/mg" <<EOF
#!/usr/bin/env bash
case "\$1" in
    --help)
        echo "macguffin work-item tracker (chatty stub)"
        for i in \$(seq 1 20000); do
            echo "filler line \$i ------------------------------------------------"
        done
        exit 0
        ;;
esac
echo "\$*" >> "$RACE_SENT"
exit 0
EOF
chmod +x "$RACEBIN/mg"

# 13a. THE FIXTURE MUST REPRODUCE THE DEFECT, or 13b/13c guard nothing.
old_idiom_rc() {
    local rc=0
    ( set -uo pipefail; "$1" "$2" 2>/dev/null | grep -q "$3" ) || rc=$?
    echo "$rc"
}
for spec in "git|--version|git version" "curl|--version|^curl " "mg|--help|macguffin"; do
    tool="${spec%%|*}"; rest="${spec#*|}"; flag="${rest%%|*}"; pat="${rest#*|}"
    rc="$(old_idiom_rc "$RACEBIN/$tool" "$flag" "$pat")"
    if [ "$rc" -eq 141 ]; then
        pass "the $tool fixture reproduces mg-7ce7: the OLD idiom (pipefail + grep -q) rejects a working $tool with SIGPIPE 141"
    else
        fail "the chatty $tool stub did not SIGPIPE the old idiom (exit $rc, want 141) — section 13 would then be certifying timing luck as correctness, which is exactly how this suite stayed green over the defect"
    fi
done

# 13b. git AND curl must survive it. These two were never the reported failure —
# they were the same defect winning the race — so a fix that only touched the mg
# site would leave the probe one binary-growth away from reporting that the git
# it is holding does not exist.
serve_revision "$C3"
rm -f "$STAMP" "$GIT_USED" "$CURL_USED"
printf '%s %s %s\n' "$T0" "$C3" "$C3" > "$STAMP"
out="$(GIT="$RACEBIN/git" CURL="$RACEBIN/curl" run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h)"; rc=$?
if [ "$rc" -eq 0 ]; then
    pass "the probe reaches its verdict with a chatty git and curl in hand"
else
    fail "the probe exited $rc against chatty git/curl, want 0. If this says \"no working 'git' found\" or \"no working 'curl' found\", the pipefail+grep -q idiom is back at revision-probe.sh's resolve_git/resolve_curl — output: $out"
fi
if [ -s "$GIT_USED" ]; then
    pass "resolve_git ACCEPTED the git whose --version outruns grep -q — it did the run's git work"
else
    fail "the handed git was skipped and the probe fell through to another candidate — that is mg-7ce7 at resolve_git, and it is invisible from the exit status because the fallback works. Output: $out"
fi
if [ -s "$CURL_USED" ]; then
    pass "resolve_curl ACCEPTED the curl whose --version outruns grep -q — it read the daemon with it"
else
    fail "the handed curl was skipped and the probe fell through to another candidate — that is mg-7ce7 at resolve_curl. Output: $out"
fi
if printf '%s' "$out" | grep -q "no working"; then
    fail "the probe declared a WORKING tool absent — that is mg-7ce7 exactly, and it fails in the safe-looking direction: $out"
else
    pass "no tool was declared absent — the resolvers judged output, not a pipeline's exit status"
fi

# 13c. And the mail path, which is the one that actually went dark. The
# assertion is that a mail is SENT — not that the probe exited 1, which it did
# throughout the 55 refusals.
rm -f "$RACE_SENT"
serve_revision "$C1"
printf '%s %s %s\n' "$T0" "$C1" "$C3" > "$STAMP"
out="$(PATH="$RACEBIN:$PATH" GOBIN="$RACEBIN" run_probe --repo "$FRESH" --now "$NOW_OLD" --stale-after 24h --mail)"; rc=$?
sent=0; [ -f "$RACE_SENT" ] && sent="$(wc -l < "$RACE_SENT" | tr -d ' ')"
if [ "$sent" = "1" ]; then
    pass "the alert is DELIVERED through an mg whose --help outruns grep -q — the 55-run refusal cannot recur"
else
    fail "$sent mail(s) sent through the chatty mg, want 1 — the alert was computed and reached nobody, which is the whole defect: $out"
fi
if printf '%s' "$out" | grep -q "no macguffin"; then
    fail "the probe refused a self-identifying macguffin mg — mg-7ce7 has regressed at revision-probe.sh's MG resolver: $out"
else
    pass "the probe did not refuse the mg it was handed"
fi
if [ "$rc" -eq 1 ]; then
    pass "a delivered notification does not change the ALERT or its exit status"
else
    fail "a run that mailed exited $rc, want 1 — output: $out"
fi


# --- 14. THE PROCESS AXIS — the general subject (mg-e2e6) --------------------
#
# THE LOAD-BEARING CASE IS 14a. mg-a03d's witness is scoped to pogod, and
# architect's test on it — "what would this instrument report if the thing it
# names stopped entirely?" — answers GREEN for a bridget reader inert for two
# days, because it is not watching it. Every assertion here is about a subject
# with NO /version endpoint, where the only available reading is a `ps` start
# time against commit dates.
#
# The second thing this section guards is the HONESTY of that reading. It is
# one-sided: commits landing after a process started disprove that the process
# is running them; no commits since it started proves nothing at all. 14c
# asserts the verdict word for the second case is NOT-DISPROVEN and not OK,
# because a word that reads as health is the word a reader acts on.
#
# The process table is a stub, for the reason the daemon is: the subject is a
# start time the test must control, and a real process can only ever have the
# one start time it has.

PSBIN="$SANDBOX/psbin"
mkdir -p "$PSBIN"

# fake_ps writes a ps stub whose subject has a FIXED START INSTANT, $1 seconds
# before now, and computes its elapsed time from that instant on every call —
# which is what a real ps does.
#
# The first version of this froze the etime as a literal instead, and that is a
# fixture bug with teeth: `now - etime` then drifts by the whole gap between two
# probe runs, so a throttle keyed on the derived start looked broken under gate
# load and fine on a quiet box. It also found a real defect in the probe (see
# same_process in revision-probe.sh) — but only because the merge gate ran slow
# enough to separate two runs by more than a second, which is not a control, it
# is luck. 14l is the control.
fake_ps() {
    local ago="$1" cmd="$2" pid="${3:-4242}" start
    start=$(( $(date +%s) - ago ))
    cat > "$PSBIN/ps" <<EOF
#!/usr/bin/env bash
# A stub \`ps\`. It ignores its arguments the way the probe's single call site
# uses it: -Ao pid=,etime=,command=
now=\$(date +%s); el=\$(( now - $start ))
printf '%5d %02d-%02d:%02d:%02d %s\n' $pid \$(( el / 86400 )) \$(( (el % 86400) / 3600 )) \$(( (el % 3600) / 60 )) \$(( el % 60 )) '$cmd'
EOF
    chmod +x "$PSBIN/ps"
}

# fake_ps_skewed is fake_ps with the reported elapsed time deliberately off by
# $3 seconds, which is what truncation does to a real one: the probe subtracts
# whole-second etime from a whole-second clock, so two samples of the SAME
# unrestarted process can put its start a second apart.
fake_ps_skewed() {
    local ago="$1" cmd="$2" skew="$3" pid="${4:-4242}" start
    start=$(( $(date +%s) - ago ))
    cat > "$PSBIN/ps" <<EOF
#!/usr/bin/env bash
now=\$(date +%s); el=\$(( now - $start + ($skew) ))
printf '%5d %02d-%02d:%02d:%02d %s\n' $pid \$(( el / 86400 )) \$(( (el % 86400) / 3600 )) \$(( (el % 3600) / 60 )) \$(( el % 60 )) '$cmd'
EOF
    chmod +x "$PSBIN/ps"
}

# A checkout whose commits carry KNOWN dates, so "commits newer than the process
# start" is a fact the test states rather than a race it hopes for.
PROCREPO="$SANDBOX/procrepo"
git init --quiet "$PROCREPO"
git -C "$PROCREPO" symbolic-ref HEAD refs/heads/main
proc_commit() {   # message, committer date (epoch)
    echo "$1" > "$PROCREPO/file"
    git -C "$PROCREPO" add file
    GIT_AUTHOR_DATE="@$2 +0000" GIT_COMMITTER_DATE="@$2 +0000" \
        git -C "$PROCREPO" commit --quiet -m "$1"
}

# THESE DATES ARE ON THE REAL CLOCK, and the sections above are not — which is a
# difference worth stating rather than discovering. The pogod axis takes its
# whole clock from --now, but a process start instant is DERIVED (`date +%s`
# minus the elapsed time ps reports), and the probe deliberately does not let a
# flag back-date it: an age a flag can move is not an age. So the fixture
# commits are placed around the real now, and --now is then used only to choose
# where the threshold falls.
RNOW="$(date +%s)"
PROC_AGE=$(( 3 * 86400 ))
PROC_START=$(( RNOW - PROC_AGE ))
proc_commit "before the process started"       $(( PROC_START - 86400 ))
proc_commit "landed after the process started" $(( PROC_START + 86400 ))
proc_commit "and another"                      $(( PROC_START + 2 * 86400 ))
# The oldest commit the process missed is therefore 2 days old: past a 24h
# threshold at --now RNOW, inside it an hour after it landed.
PROC_MISSED_AT=$(( PROC_START + 86400 ))

SUBJ="$SANDBOX/subjects.conf"
SUBJ_STAMP="$SANDBOX/proc.stamp"
PATTERN="/fixture/bin/thereader"

run_proc_probe() {
    # The pogod axis is held at OK throughout so that any non-zero status below
    # can only have come from a process subject.
    serve_revision "$C3"
    rm -f "$STAMP"
    PATH="$PSBIN:$PATH" POGO_REVISION_PROBE_PS="$PSBIN/ps" \
        bash "$PROBE" --url "$URL" --stamp "$STAMP" --tries 1 \
        --repo "$FRESH" --stale-after 24h "$@" 2>&1
}

printf 'thereader %s main %s$\n' "$PROCREPO" "$PATTERN" > "$SUBJ"

# 14a. THE MEASURED INSTANCE. A process that started before two commits landed
# is reported, at exit 1, by name — which is the thing that did not happen on
# 2026-08-06, on 2026-08-14, or on any day between.
fake_ps $(( 3 * 86400 )) "/usr/bin/python3 $PATTERN"
out="$(run_proc_probe --subjects "$SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 1 ]; then
    pass "a process older than commits in its own checkout is an ALERT — the case mg-a03d's pogod-only witness reports green"
else
    fail "the stale process exited $rc, want 1 — output: $out"
fi
if printf '%s' "$out" | grep -q 'thereader'; then
    pass "the alert names the subject"
else
    fail "the alert does not name the subject — output: $out"
fi
if printf '%s' "$out" | grep -q 'DOES NOT'; then
    pass "the report states what the process axis does NOT prove — it dates the process, not the code it loaded"
else
    fail "the report presents the weak reading without its limit, which is the 'green that means less than it looks' this ticket rejects — output: $out"
fi

# 14b. ARCHITECT'S TEST, ON THE NEW INSTRUMENT ITSELF. A subject that stopped
# entirely must not read clean. A staleness check whose only verdicts are
# {current, stale} has no cell for {gone}, and the arithmetic then files a dead
# subject in whichever cell it happens to land in.
fake_ps $(( 3 * 86400 )) "/usr/bin/python3 /some/other/program"
out="$(run_proc_probe --subjects "$SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 2 ]; then
    pass "a subject with NO matching process exits 2 — ABSENT is its own verdict, not a pass"
else
    fail "a subject that is not running at all exited $rc, want 2 — output: $out"
fi
if printf '%s' "$out" | grep -q 'ABSENT'; then
    pass "the verdict word for a stopped subject is ABSENT"
else
    fail "a stopped subject was not reported as absent — output: $out"
fi

# 14c. THE WEAK READING IS REPORTED AS WEAK. No commit since the process started
# does not mean the process is current: the binary it exec'd may itself predate
# them, and a subject running a deployed COPY can differ from its repo with no
# commit at all. The verdict word carries that or nothing does.
fake_ps 60 "/usr/bin/python3 $PATTERN"
LEDGER14="$SANDBOX/ledger14.log"
rm -f "$LEDGER14"
out="$(run_proc_probe --subjects "$SUBJ" --now "$RNOW" --log "$LEDGER14")"; rc=$?
if [ "$rc" -eq 0 ]; then
    pass "a process newer than every commit exits 0"
else
    fail "a process younger than the newest commit exited $rc, want 0 — output: $out"
fi
if grep -q 'NOT-DISPROVEN' "$LEDGER14" && ! grep -q ' OK  *pid=' "$LEDGER14"; then
    pass "the clean process verdict is NOT-DISPROVEN, never OK — the ledger does not offer a reader a word that means more than was measured"
else
    fail "the process axis recorded a verdict that reads as proof of currency — ledger: $(cat "$LEDGER14")"
fi

# 14d. ONE LEDGER LINE PER SUBJECT, and pogod keeps its own. The heartbeat
# property only survives if every subject writes either way.
if [ "$(grep -c '^' "$LEDGER14")" = "2" ] \
    && grep -q 'subject=pogod' "$LEDGER14" && grep -q 'subject=thereader' "$LEDGER14"; then
    pass "each subject gets its own ledger line, pogod's included"
else
    fail "the ledger does not carry one line per subject — got: $(cat "$LEDGER14")"
fi

# 14e. AN ABSENT REGISTRY IS A FINDING. Reverting to pogod-only is the narrow
# state this ticket exists to end; it must not be reachable by a file quietly
# going missing. This is the assertion that keeps the general witness general.
out="$(run_proc_probe --subjects "$SANDBOX/no-such-registry.conf" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 2 ]; then
    pass "a missing subject registry exits 2 — a witness that silently narrows itself is the defect, not the fallback"
else
    fail "a missing registry exited $rc, want 2 — the probe narrowed to pogod and said nothing: $out"
fi
if printf '%s' "$out" | grep -q 'watched pogod ONLY'; then
    pass "the run says out loud which scope it actually ran at"
else
    fail "the narrowing was silent — output: $out"
fi

# And asking for the narrow scope ON PURPOSE is a different thing from falling
# into it, so it exits 0 and says so.
out="$(run_proc_probe --subjects none --now "$RNOW")"; rc=$?
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -qi 'DISABLED'; then
    pass "--subjects none is the deliberate narrow scope: exit 0, and it announces itself"
else
    fail "--subjects none exited $rc (want 0) or did not announce the scope — output: $out"
fi

# 14f. THE WORST STATUS WINS. A run that found pogod current and a subject
# missing has not found this box healthy, and a caller reading only the exit
# code must not be told that it has.
fake_ps $(( 3 * 86400 )) "/usr/bin/python3 /some/other/program"
out="$(run_proc_probe --subjects "$SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 2 ] && printf '%s' "$out" | grep -q 'OK — pogod is running'; then
    pass "a clean pogod does not soften an absent subject — the run exits with the WORST subject's status"
else
    fail "the aggregate status was $rc with pogod clean; a subject's exit 2 was averaged away — output: $out"
fi

# 14g. THE THRESHOLD AND THE THROTTLE APPLY TO THE NEW AXIS TOO. mg-a03d's
# reasoning about sampling rate versus notification rate does not become less
# true for a subject without a /version endpoint, and a second alarm with no
# throttle is the "alarm nobody reads" one component along.
fake_ps $(( 3 * 86400 )) "/usr/bin/python3 $PATTERN"
out="$(run_proc_probe --subjects "$SUBJ" --now $(( PROC_MISSED_AT + 3600 )))"; rc=$?
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -q 'BEHIND'; then
    pass "a young divergence on the process axis is BEHIND, within threshold — not an alert"
else
    fail "a divergence younger than the threshold alerted (exit $rc) — output: $out"
fi

PROCMAIL="$SANDBOX/procmail"
mkdir -p "$PROCMAIL"
PROC_SENT="$SANDBOX/proc.mail.sent"
cat > "$PROCMAIL/mg" <<EOF
#!/usr/bin/env bash
case "\$1" in --help) echo "macguffin — the mg CLI"; exit 0 ;; esac
echo "\$*" >> "$PROC_SENT"
exit 0
EOF
chmod +x "$PROCMAIL/mg"
proc_mails() { [ -f "$PROC_SENT" ] && wc -l < "$PROC_SENT" | tr -d ' ' || echo 0; }

rm -f "$PROC_SENT" "$SUBJ_STAMP" "${STAMP}.thereader"
PATH="$PROCMAIL:$PATH" GOBIN="$PROCMAIL" run_proc_probe --subjects "$SUBJ" \
    --now "$RNOW" --mail >/dev/null 2>&1
if [ "$(proc_mails)" = "1" ]; then
    pass "the first alerting run on a process subject mails"
else
    fail "the first process-subject alert sent $(proc_mails) mail(s), want 1"
fi
PATH="$PROCMAIL:$PATH" GOBIN="$PROCMAIL" run_proc_probe --subjects "$SUBJ" \
    --now $(( RNOW + 3600 )) --mail >/dev/null 2>&1
if [ "$(proc_mails)" = "1" ]; then
    pass "the same unresolved process alert an hour later does NOT mail again — the throttle covers the new axis"
else
    fail "$(proc_mails) mails after a second run one hour on; the process axis has no throttle"
fi
PATH="$PROCMAIL:$PATH" GOBIN="$PROCMAIL" run_proc_probe --subjects "$SUBJ" \
    --now $(( RNOW + 13 * 3600 )) --mail >/dev/null 2>&1
if [ "$(proc_mails)" = "2" ]; then
    pass "the process alert repeats once the re-notify interval has passed — throttled is not silenced"
else
    fail "$(proc_mails) mails after 13h with a 12h re-notify, want 2"
fi

# 14h. A RESTART IS A NEW SITUATION. The throttle is keyed on the process start
# instant for the reason the pogod one is keyed on the running revision: the
# subject changed, so the next finding is news rather than a continuation.
fake_ps $(( 2 * 86400 + 43200 )) "/usr/bin/python3 $PATTERN" 4243
PATH="$PROCMAIL:$PATH" GOBIN="$PROCMAIL" run_proc_probe --subjects "$SUBJ" \
    --now $(( RNOW + 13 * 3600 )) --mail >/dev/null 2>&1
if [ "$(proc_mails)" = "3" ]; then
    pass "a restarted subject resets the notification throttle — a different process is a different situation"
else
    fail "$(proc_mails) mails after the subject restarted, want 3 — the throttle outlived the situation it was throttling"
fi

# 14i. pgrep IS NOT THE INSTRUMENT, AND THE REASON IS NOT STYLE. pgrep excludes
# the caller AND EVERY ANCESTOR unless passed -a, so a probe run under a
# supervisor it watches would report that supervisor ABSENT — a verdict this
# file treats as a finding. The control is that a poisoned pgrep/pkill first on
# PATH changes nothing, which an implementation that reached for one could not
# survive.
PGPOISON="$SANDBOX/pgpoison"
mkdir -p "$PGPOISON"
for t in pgrep pkill; do
    printf '#!/usr/bin/env bash\necho "POISONED %s was invoked" >&2\nexit 1\n' "$t" > "$PGPOISON/$t"
    chmod +x "$PGPOISON/$t"
done
fake_ps $(( 3 * 86400 )) "/usr/bin/python3 $PATTERN"
serve_revision "$C3"
rm -f "$STAMP"
out="$(PATH="$PGPOISON:$PSBIN:$PATH" POGO_REVISION_PROBE_PS="$PSBIN/ps" \
    bash "$PROBE" --url "$URL" --stamp "$STAMP" --tries 1 --repo "$FRESH" \
    --stale-after 24h --subjects "$SUBJ" --now "$RNOW" 2>&1)"; rc=$?
if [ "$rc" -eq 1 ] && ! printf '%s' "$out" | grep -q 'POISONED'; then
    pass "the process axis reaches its verdict with pgrep and pkill poisoned first on PATH — it reads ps, whose output does not depend on who is asking"
else
    fail "the probe invoked pgrep/pkill or failed with them poisoned (exit $rc) — a matcher that hides ancestors cannot be the instrument here: $out"
fi

# 14k. PROCESSES AND COMMITS ARE TWO NUMBERS. They both want to be called
# "count", and while this was being written the report did exactly that — it
# said "2 process(es) matched" about a two-COMMIT gap over a single process. A
# supervised program is routinely several processes, so the two are usually
# different and the reader has no way to tell which one they are looking at.
MULTI_START=$(( $(date +%s) - 3 * 86400 ))
cat > "$PSBIN/ps" <<EOF
#!/usr/bin/env bash
now=\$(date +%s)
el=\$(( now - $MULTI_START ))
for pid in 5001 5002 5003; do
    printf '%5d %02d-%02d:%02d:%02d %s\n' \$pid \$(( el / 86400 )) \$(( (el % 86400) / 3600 )) \$(( (el % 3600) / 60 )) \$(( el % 60 )) '/usr/bin/python3 $PATTERN'
    el=\$(( el - 3600 ))
done
EOF
chmod +x "$PSBIN/ps"
out="$(run_proc_probe --subjects "$SUBJ" --now "$RNOW")"; rc=$?
if printf '%s' "$out" | grep -q '3 process(es) matched'; then
    pass "the report counts the PROCESSES it matched, separately from the commits"
else
    fail "the matched-process count is wrong or missing — output: $out"
fi
if printf '%s' "$out" | grep -q 'commits since it   2'; then
    pass "and it counts the COMMITS the oldest process missed, which is a different number"
else
    fail "the commit count was overwritten by the process count, or vice versa — output: $out"
fi
if printf '%s' "$out" | grep -q 'pid 5001'; then
    pass "the OLDEST of several matching processes is the subject — one restarted sibling cannot vouch for the rest"
else
    fail "the subject was not the oldest matching process — output: $out"
fi

# 14l. THE PROCESS IDENTITY IS A DERIVED, ROUNDED QUANTITY, and the throttle
# must not treat a rounding wobble as a restart. The probe computes the start
# instant as `date +%s` minus whole-second etime; two samples of the SAME
# unrestarted process can land a second apart as the truncations fall either side
# of a boundary. Under exact equality the throttle then resets on that second,
# and the alert is re-mailed every hourly fire — the alarm nobody reads, arriving
# through the mechanism built to prevent it. The merge gate caught this by being
# slow; this is the control that does not need it to be.
rm -f "$PROC_SENT" "${STAMP}.thereader"
fake_ps $(( 3 * 86400 )) "/usr/bin/python3 $PATTERN"
PATH="$PROCMAIL:$PATH" GOBIN="$PROCMAIL" run_proc_probe --subjects "$SUBJ" \
    --now "$RNOW" --mail >/dev/null 2>&1
fake_ps_skewed $(( 3 * 86400 )) "/usr/bin/python3 $PATTERN" 1
PATH="$PROCMAIL:$PATH" GOBIN="$PROCMAIL" run_proc_probe --subjects "$SUBJ" \
    --now $(( RNOW + 3600 )) --mail >/dev/null 2>&1
fake_ps_skewed $(( 3 * 86400 )) "/usr/bin/python3 $PATTERN" -1
PATH="$PROCMAIL:$PATH" GOBIN="$PROCMAIL" run_proc_probe --subjects "$SUBJ" \
    --now $(( RNOW + 7200 )) --mail >/dev/null 2>&1
if [ "$(proc_mails)" = "1" ]; then
    pass "a one-second wobble in the derived start does not reset the throttle — the identity is compared with slop, not by string equality"
else
    fail "$(proc_mails) mails across a +/-1s rounding wobble, want 1 — the throttle resets on a process that never restarted, and re-mails every hour"
fi

# 14j. A ZERO ELAPSED TIME MUST NOT READ AS HEALTH. An unparseable etime that
# fell through to 0 would put the process start at NOW, make every commit older
# than it, and report every subject clean — silence in the direction that costs
# nothing to ship and everything to trust.
cat > "$PSBIN/ps" <<EOF
#!/usr/bin/env bash
printf '%5d %s %s\n' 4242 'not-an-etime' '/usr/bin/python3 $PATTERN'
EOF
chmod +x "$PSBIN/ps"
out="$(run_proc_probe --subjects "$SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 2 ]; then
    pass "an unparseable elapsed time is a refusal (ABSENT, exit 2), never a zero that reads as a just-started process"
else
    fail "a garbage etime produced exit $rc — if that is 0, the subject was silently certified healthy: $out"
fi

# --- 14m. ONLY COMMITS TOUCHING THE SUBJECT'S CODE COUNT (mg-2983a) ----------
#
# On 2026-11-12 the probe alerted for bridget AND bridget-supervise on 3a5e811,
# a commit that added bridget-prune and touched neither subject's file. The
# fixture is that shape: the subject runs through a SYMLINK (as
# ~/.pogo/bin/bridget-supervise does) into a checkout where the only commit
# newer than the process touches a sibling program. That must not alert. The
# positive control — a commit touching the subject's own file — still must,
# or the negative says nothing about the instrument.
#
# The sections above use a pattern that names no real file, so they exercise the
# whole-repo FALLBACK; that is deliberate and is asserted explicitly in 14m-v.
SCOPEBIN="$SANDBOX/scopebin"
mkdir -p "$SCOPEBIN"
scope_repo() {   # $1 = dir; $2 = path the post-start commit touches
    local d="$1" touched="$2"
    rm -rf "$d"; mkdir -p "$d/lib"
    git init --quiet "$d"
    git -C "$d" symbolic-ref HEAD refs/heads/main
    echo reader > "$d/thereader"; echo sib > "$d/sibling"; echo mod > "$d/lib/mod"
    git -C "$d" add -A
    GIT_AUTHOR_DATE="@$(( PROC_START - 86400 )) +0000" GIT_COMMITTER_DATE="@$(( PROC_START - 86400 )) +0000" \
        git -C "$d" commit --quiet -m "before the process started"
    mkdir -p "$(dirname "$d/$touched")"
    echo changed >> "$d/$touched"
    git -C "$d" add -A
    GIT_AUTHOR_DATE="@$PROC_MISSED_AT +0000" GIT_COMMITTER_DATE="@$PROC_MISSED_AT +0000" \
        git -C "$d" commit --quiet -m "touches $touched after the process started"
    ln -sfn "$d/thereader" "$SCOPEBIN/thereader"
}
SCOPE_SUBJ="$SANDBOX/scope-subjects.conf"
SCOPE_REPO="$SANDBOX/scoperepo"
scope_conf() { printf 'thereader %s main /scopebin/thereader$ %s\n' "$SCOPE_REPO" "${1:-}" > "$SCOPE_SUBJ"; }
fake_ps $(( 3 * 86400 )) "bash $SCOPEBIN/thereader"

# 14m-i. THE MEASURED FALSE POSITIVE: the only new commit touches a sibling.
scope_repo "$SCOPE_REPO" sibling; scope_conf
out="$(run_proc_probe --subjects "$SCOPE_SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -q 'NOT-DISPROVEN'; then
    pass "a commit touching only a SIBLING file does not alert — the process is executing current code (mg-2983a, 3a5e811)"
else
    fail "a sibling-only commit produced exit $rc, want 0 NOT-DISPROVEN — output: $out"
fi
if printf '%s' "$out" | grep -q '1 commit(s) elsewhere in the repo since, none touching it'; then
    pass "the clean verdict shows the repo-wide commits the scope set aside, rather than hiding them"
else
    fail "the scoped verdict does not say what it excluded — output: $out"
fi

# 14m-ii. POSITIVE CONTROL: the subject's own file changed. Reached through the
# symlink, so this also proves the symlink is followed into the checkout.
scope_repo "$SCOPE_REPO" thereader; scope_conf
out="$(run_proc_probe --subjects "$SCOPE_SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 1 ] && printf '%s' "$out" | grep -q 'commits touching thereader'; then
    pass "a commit touching the subject's OWN file (resolved through its symlink) still alerts — the scope narrows, it does not blind"
else
    fail "a commit to the subject's own file exited $rc, want 1 naming the scope — output: $out"
fi
if printf '%s' "$out" | grep -q -- "--since=@[0-9]* main -- thereader"; then
    pass "the WHAT TO DO command carries the same pathspec the probe counted with"
else
    fail "the suggested git log does not match the scope it reported — output: $out"
fi

# 14m-iii. A DECLARED DEPENDENCY counts. bridget imports bridget_core; a commit
# there changes what the process would run, and omitting it would be silence.
scope_repo "$SCOPE_REPO" lib/mod; scope_conf
out="$(run_proc_probe --subjects "$SCOPE_SUBJ" --now "$RNOW")"; rc=$?
scope_conf lib
out2="$(run_proc_probe --subjects "$SCOPE_SUBJ" --now "$RNOW")"; rc2=$?
if [ "$rc" -eq 0 ] && [ "$rc2" -eq 1 ]; then
    pass "a commit to a module alerts once the registry declares it as a dependency (exit $rc undeclared, $rc2 declared)"
else
    fail "dependency field: undeclared exited $rc (want 0), declared exited $rc2 (want 1) — output: $out2"
fi

# 14m-iv. A DECLARED DEPENDENCY THAT DOES NOT EXIST must widen, not narrow: a
# typo would otherwise drop the dependency without a word.
scope_repo "$SCOPE_REPO" sibling; scope_conf no-such-dir
out="$(run_proc_probe --subjects "$SCOPE_SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 1 ] && printf '%s' "$out" | grep -q "whole repo (declared dependency 'no-such-dir' does not exist"; then
    pass "a declared dependency that does not exist falls back to the WHOLE repo and says so"
else
    fail "a missing declared dependency exited $rc (want 1, whole-repo, announced) — output: $out"
fi
scope_conf '*'
out="$(run_proc_probe --subjects "$SCOPE_SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 1 ] && printf '%s' "$out" | grep -q "whole repo (the registry asks for it"; then
    pass "'*' asks for the whole repo on purpose — the old behaviour, still reachable"
else
    fail "'*' exited $rc (want 1, whole repo) — output: $out"
fi

# 14m-v. AN UNRESOLVABLE EXECUTABLE keeps today's behaviour and says so: the
# command line names no file in the checkout (a deployed copy).
scope_conf
fake_ps $(( 3 * 86400 )) "bash /fixture/deployed/copy/thereader"
printf 'thereader %s main /copy/thereader$\n' "$SCOPE_REPO" > "$SCOPE_SUBJ"
out="$(run_proc_probe --subjects "$SCOPE_SUBJ" --now "$RNOW")"; rc=$?
if [ "$rc" -eq 1 ] && printf '%s' "$out" | grep -q 'whole repo (no path on the command line resolves into'; then
    pass "a subject whose executable does not resolve into the checkout counts every commit, and the report says why"
else
    fail "the unresolvable case exited $rc (want 1, whole repo, announced) — output: $out"
fi

# --- 15. BEHIND vs DIVERGED — the within-threshold word follows ancestry (mg-f85c0)
# Before mg-f85c0 pogod's within-threshold verdict was equal-or-not: a daemon one
# commit behind on the SAME history and one built from a foreign history both read
# DIVERGED, which disagreed with deploy-verify §4's ancestor rule and with this
# script's own process axis. Four arms, all reachable, one fixture each:
#   running == reference                   -> OK
#   running an ancestor of the reference   -> BEHIND, with the count
#   running present but NOT an ancestor    -> DIVERGED
#   running absent from the checkout       -> DIVERGED (ancestry unknown) — BEHIND
#                                             is never said without the evidence
# Plus: ALERT stays label-blind — an old BEHIND is still ALERT, exit 1.
FOREIGN="$(git -C "$FRESH" commit-tree "$(git -C "$FRESH" mktree </dev/null)" -m foreign </dev/null)" \
    || pogo_sandbox_fail "could not create the foreign-history commit fixture"
git -C "$FRESH" cat-file -e "$FOREIGN^{commit}" || pogo_sandbox_fail "the foreign commit is not an object in FRESH"
if git -C "$FRESH" merge-base --is-ancestor "$FOREIGN" "$C3"; then
    pogo_sandbox_fail "the foreign commit is an ancestor of C3 — section 15's premise does not hold"
fi
MISSING="9061f2220000000000000000000000000000beef"

wt_verdict() {   # $1 = served revision, $2 = clock; sets WT_RC, WT_V (ledger verdict), WT_OUT
    local l="$SANDBOX/ledger15.log"
    rm -f "$l" "$STAMP"
    serve_revision "$1"
    printf '%s %s %s\n' "$T0" "$1" "$C3" > "$STAMP"
    WT_OUT="$(run_probe --repo "$FRESH" --now "${2:-$NOW_YOUNG}" --stale-after 24h --log "$l")"; WT_RC=$?
    WT_V="$(awk 'NR==1{print $4}' "$l" 2>/dev/null)"
}
wt_got() { printf 'rc=%s verdict=%s output: %s' "$WT_RC" "$WT_V" "$WT_OUT"; }

wt_verdict "$C3"
if [ "$WT_RC" = 0 ] && [ "$WT_V" = OK ]; then
    pass "15a: running == reference reads OK"
else
    fail "15a: want rc 0 / OK — got $(wt_got)"
fi

wt_verdict "$C1"
if [ "$WT_RC" = 0 ] && [ "$WT_V" = BEHIND ] && printf '%s' "$WT_OUT" | grep -q 'BEHIND 2 commit(s), within threshold'; then
    pass "15b: running an ANCESTOR of the reference reads BEHIND with its count, not DIVERGED"
else
    fail "15b: want rc 0 / BEHIND 2 — got $(wt_got)"
fi

wt_verdict "$FOREIGN"
if [ "$WT_RC" = 0 ] && [ "$WT_V" = DIVERGED ] && printf '%s' "$WT_OUT" | grep -q 'NOT an ancestor'; then
    pass "15c: running a commit from ANOTHER history reads DIVERGED"
else
    fail "15c: want rc 0 / DIVERGED (not an ancestor) — got $(wt_got)"
fi

wt_verdict "$MISSING"
if [ "$WT_RC" = 0 ] && [ "$WT_V" = DIVERGED ] && printf '%s' "$WT_OUT" | grep -q 'ancestry unknown'; then
    pass "15d: a running commit absent from the checkout reads DIVERGED (ancestry unknown), never BEHIND"
else
    fail "15d: want rc 0 / DIVERGED (ancestry unknown) — got $(wt_got)"
fi

wt_verdict "$C1" "$NOW_OLD"
if [ "$WT_RC" = 1 ] && [ "$WT_V" = ALERT ]; then
    pass "15e: past the threshold a merely-BEHIND daemon is still ALERT — the alarm is label-blind"
else
    fail "15e: want rc 1 / ALERT — got $(wt_got)"
fi
rm -f "$STAMP"

# --- tally -------------------------------------------------------------------
echo
echo "=== scripts/revision-probe.sh controls ==="
cat "$RESULTS_FILE"
fails=$(grep -c '^FAIL:' "$RESULTS_FILE" || true)
passes=$(grep -c '^PASS:' "$RESULTS_FILE" || true)
echo "$passes passed, $fails failed"
[ "$fails" -eq 0 ] || exit 1
[ "$passes" -gt 0 ] || { echo "no assertions ran"; exit 1; }
