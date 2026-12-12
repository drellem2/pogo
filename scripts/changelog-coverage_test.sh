#!/bin/bash
# Tests for scripts/changelog-coverage.sh (mg-7904).
#
# The contract under test:
#   1. POSITIVE CONTROL FIRST: on a range containing a feat:/fix: commit whose
#      mg-id has no changelog entry, the check EXITS NON-ZERO and NAMES the id.
#      This is the whole point of the ticket. The guard it replaces
#      (assemble-changelog.sh's LOUD-EMPTY check) passes at 54% fragment
#      coverage, so "it passed" is worth nothing until "it can fail" is shown.
#   2. Adding the fragment for that same id flips the same range to exit 0.
#   3. A hand-written [Unreleased] entry counts as described (the assembler
#      preserves those, so they do ship) — but is reported in its OWN bucket,
#      not folded into the fragment count.
#   4. Population is feat:/fix: only — docs:/chore:/test: commits are not in it.
#   5. An id described in an earlier release section counts as described, so a
#      range spanning a release does not report false gaps.
#   6. --json emits the population, the buckets, and the undescribed ids.
#   7. The default range starts at the newest vX.Y.Z tag even when that tag is
#      not an ancestor of HEAD, and a combined type such as `fix,test(x):` is in
#      the population (mg-006ca).
#   8. bump-version.sh REFUSES to cut when ids are undescribed, and proceeds
#      only with --ack-changelog-gaps.
#
# Cases 1-7 run the real changelog-coverage.sh against synthetic git repos in
# temp dirs via CHANGELOG_COVERAGE_REPO / _FILE / _DIR, so the repo's own
# CHANGELOG.md and changelog.d/ are never read or written.
set -e

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
COVERAGE="${SCRIPT_DIR}/changelog-coverage.sh"
BUMP="${SCRIPT_DIR}/bump-version.sh"
PASS=0
FAIL=0

pass() { PASS=$((PASS + 1)); echo "  PASS: $1"; }
fail() { FAIL=$((FAIL + 1)); echo "  FAIL: $1" >&2; }

echo "=== changelog-coverage.sh tests ==="

# --- Test 1: syntax --------------------------------------------------------
echo ""
echo "Test 1: Script syntax check"
if bash -n "$COVERAGE" 2>/dev/null; then
    pass "changelog-coverage.sh has valid bash syntax"
else
    fail "changelog-coverage.sh has syntax errors"
fi

# Fixture builder: a git repo with commits, a CHANGELOG, and a fragment dir.
# Usage: make_repo <dir>; then commit_subject <dir> <subject>
make_repo() {
    local d=$1
    mkdir -p "$d/changelog.d"
    git -C "$d" init -q 2>/dev/null
    git -C "$d" config user.email "test@example.com"
    git -C "$d" config user.name "Test"
    git -C "$d" config commit.gpgsign false
    # The link-reference block is part of a real changelog, and since mg-cef7 it
    # is load-bearing: roll-changelog.sh derives the compare base and the
    # previous tag from `[Unreleased]:` and REFUSES a cut without it.
    cat > "$d/CHANGELOG.md" <<'EOF'
# Changelog

## [Unreleased]

## [0.5.0] - 2026-07-10

### Added

- prior release entry (mg-0000).

[Unreleased]: https://github.com/drellem2/pogo/compare/v0.5.0...HEAD
[0.5.0]: https://github.com/drellem2/pogo/releases/tag/v0.5.0
EOF
    echo seed > "$d/seed.txt"
    git -C "$d" add -A
    git -C "$d" commit -qm "chore: seed"
}

commit_subject() {
    local d=$1 subj=$2
    echo "$RANDOM$subj" >> "$d/work.txt"
    git -C "$d" add -A
    git -C "$d" commit -qm "$subj"
}

run_coverage() {
    local d=$1; shift
    CHANGELOG_COVERAGE_REPO="$d" \
    CHANGELOG_COVERAGE_FILE="$d/CHANGELOG.md" \
    CHANGELOG_COVERAGE_DIR="$d/changelog.d" \
    bash "$COVERAGE" "$@"
}

# --- Test 2: POSITIVE CONTROL — the check must FAIL on a known gap ---------
# Written and run BEFORE any passing case. A guard that has never been seen to
# fail is not evidence of anything.
echo ""
echo "Test 2: POSITIVE CONTROL — a feat: commit with no fragment FAILS the check"
T="$(mktemp -d)"
make_repo "$T"
commit_subject "$T" "feat(thing): a shipped change nobody described (mg-aaaa)"
set +e
out="$(run_coverage "$T" 2>&1)"
status=$?
set -e
if [ "$status" -eq 1 ]; then
    pass "exits 1 on a range with a known-missing fragment (the RED)"
else
    fail "expected exit 1 on a known gap, got $status"
    echo "$out" | sed 's/^/      /' >&2
fi
if echo "$out" | grep -q 'mg-aaaa'; then
    pass "names the undescribed id (mg-aaaa) in its output"
else
    fail "did not name mg-aaaa; output was:"
    echo "$out" | sed 's/^/      /' >&2
fi
if echo "$out" | grep -q 'population.*: 1'; then
    pass "reports the population beside the number, not a bare percentage"
else
    fail "did not report a named population of 1"
fi

# --- Test 3: adding the fragment flips the SAME range to green -------------
echo ""
echo "Test 3: adding the missing fragment flips the same range to exit 0"
printf -- '- described at last (mg-aaaa).\n' > "$T/changelog.d/mg-aaaa.fixed.md"
set +e
out="$(run_coverage "$T" 2>&1)"
status=$?
set -e
if [ "$status" -eq 0 ]; then
    pass "exits 0 once the fragment exists (the GREEN)"
else
    fail "expected exit 0 after adding the fragment, got $status"
    echo "$out" | sed 's/^/      /' >&2
fi
if echo "$out" | grep -q 'fragment: *1'; then
    pass "counts it in the fragment bucket"
else
    fail "fragment bucket did not report 1"
fi
rm -rf "$T"

# --- Test 4: hand-written [Unreleased] entry counts, in its own bucket ------
echo ""
echo "Test 4: a hand-written [Unreleased] entry counts as described, separately"
T="$(mktemp -d)"
make_repo "$T"
commit_subject "$T" "fix(x): described by hand, no fragment (mg-bbbb)"
# Hand-write it into [Unreleased], the transition-era path the assembler keeps.
awk '/^## \[Unreleased\]/{print; print ""; print "### Fixed"; print ""; print "- hand-written entry (mg-bbbb)."; next} {print}' \
    "$T/CHANGELOG.md" > "$T/c.tmp" && mv "$T/c.tmp" "$T/CHANGELOG.md"
set +e
out="$(run_coverage "$T" 2>&1)"
status=$?
set -e
if [ "$status" -eq 0 ]; then
    pass "hand-written [Unreleased] entry counts as described"
else
    fail "expected exit 0 for a hand-written entry, got $status"
    echo "$out" | sed 's/^/      /' >&2
fi
if echo "$out" | grep -q 'hand-written \[Unreleased\] entry: *1' \
   && echo "$out" | grep -q 'fragment: *0'; then
    pass "reported in the [Unreleased] bucket, NOT folded into the fragment count"
else
    fail "buckets wrong; output was:"
    echo "$out" | sed 's/^/      /' >&2
fi
rm -rf "$T"

# --- Test 5: population is feat:/fix: only ---------------------------------
echo ""
echo "Test 5: docs:/chore:/test: commits are not in the population"
T="$(mktemp -d)"
make_repo "$T"
commit_subject "$T" "docs: explain a thing (mg-cccc)"
commit_subject "$T" "chore: tidy up (mg-dddd)"
commit_subject "$T" "test(x): add coverage (mg-eeee)"
set +e
out="$(run_coverage "$T" 2>&1)"
status=$?
set -e
if [ "$status" -eq 0 ] && echo "$out" | grep -q 'population.*: 0'; then
    pass "non-feat/fix commits excluded; population 0, exit 0"
else
    fail "expected empty population and exit 0, got $status"
    echo "$out" | sed 's/^/      /' >&2
fi
# A feat: among them must still be caught.
commit_subject "$T" "feat(y): this one counts (mg-ffff)"
set +e
out="$(run_coverage "$T" 2>&1)"
status=$?
set -e
if [ "$status" -eq 1 ] && echo "$out" | grep -q 'mg-ffff' \
   && ! echo "$out" | grep -q 'mg-cccc'; then
    pass "the feat: id is caught while the docs:/chore: ids stay out"
else
    fail "population filter wrong; output was:"
    echo "$out" | sed 's/^/      /' >&2
fi
rm -rf "$T"

# --- Test 6: an id in an earlier release section is described --------------
echo ""
echo "Test 6: an id already in a released section does not report as a gap"
T="$(mktemp -d)"
make_repo "$T"
commit_subject "$T" "fix(z): shipped in 0.5.0 already (mg-0000)"
set +e
out="$(run_coverage "$T" 2>&1)"
status=$?
set -e
if [ "$status" -eq 0 ] && echo "$out" | grep -q 'earlier release section: *1'; then
    pass "counted in the earlier-release bucket, no false gap"
else
    fail "expected exit 0 with an earlier-release count, got $status"
    echo "$out" | sed 's/^/      /' >&2
fi
rm -rf "$T"

# --- Test 7: --json shape --------------------------------------------------
echo ""
echo "Test 7: --json reports population, buckets, and the undescribed ids"
T="$(mktemp -d)"
make_repo "$T"
commit_subject "$T" "feat(a): undescribed (mg-1234)"
printf -- '- described (mg-5678).\n' > "$T/changelog.d/mg-5678.added.md"
commit_subject "$T" "fix(b): described (mg-5678)"
set +e
js="$(run_coverage "$T" --json 2>&1)"
set -e
ok=true
echo "$js" | grep -q '"population": 2'            || ok=false
echo "$js" | grep -q '"described_by_fragment": 1' || ok=false
echo "$js" | grep -q '"undescribed": 1'           || ok=false
echo "$js" | grep -q '"mg-1234"'                  || ok=false
if [ "$ok" = true ]; then
    pass "json carries population, buckets, and undescribed ids"
else
    fail "json shape wrong; output was:"
    echo "$js" | sed 's/^/      /' >&2
fi
if command -v jq >/dev/null 2>&1; then
    if echo "$js" | jq -e . >/dev/null 2>&1; then
        pass "json output parses as valid JSON"
    else
        fail "json output is not valid JSON"
    fi
else
    echo "  SKIP: jq not available for JSON parse check"
fi
rm -rf "$T"

# --- Test 8: bump-version.sh gates the cut on coverage ---------------------
# The check only matters if it is WIRED IN. Drive the real bump-version.sh in a
# synthetic repo: it must refuse, then proceed under the explicit ack.
echo ""
echo "Test 8: bump-version.sh refuses to cut with gaps, proceeds with the ack"
T="$(mktemp -d)"
make_repo "$T"
mkdir -p "$T/internal/version" "$T/scripts/lib"
printf 'package version\n\nconst Version = "0.5.0"\n' > "$T/internal/version/version.go"
cp "$COVERAGE" "$BUMP" "$SCRIPT_DIR/assemble-changelog.sh" \
   "$SCRIPT_DIR/roll-changelog.sh" "$SCRIPT_DIR/changelog-links.sh" "$T/scripts/"
cp "$SCRIPT_DIR/lib/common.sh" "$SCRIPT_DIR/lib/version.sh" "$T/scripts/lib/"
# One described change so assembly has something to emit — otherwise the
# separate LOUD-EMPTY guard fires and we would not be testing THIS gate.
printf -- '- a described change (mg-8888).\n' > "$T/changelog.d/mg-8888.added.md"
git -C "$T" add -A && git -C "$T" commit -qm "chore: scaffold"
commit_subject "$T" "fix(p): described change (mg-8888)"
commit_subject "$T" "feat(q): undescribed change (mg-9999)"

set +e
out="$( cd "$T" && bash scripts/bump-version.sh 0.6.0 2>&1 )"
status=$?
set -e
if [ "$status" -ne 0 ] && echo "$out" | grep -q 'mg-9999'; then
    pass "bump-version.sh REFUSES the cut and names the undescribed id"
else
    fail "expected a refused cut naming mg-9999, got exit $status"
    echo "$out" | sed 's/^/      /' >&2
fi
if grep -q '0.5.0' "$T/internal/version/version.go"; then
    pass "version.go left untouched by the refused cut"
else
    fail "version.go was modified despite the refusal"
fi

set +e
out="$( cd "$T" && bash scripts/bump-version.sh 0.6.0 --ack-changelog-gaps 2>&1 )"
status=$?
set -e
if [ "$status" -eq 0 ]; then
    pass "proceeds under --ack-changelog-gaps"
else
    fail "expected the ack to allow the cut, got exit $status"
    echo "$out" | sed 's/^/      /' >&2
fi
if echo "$out" | grep -qi 'Proceeding with known changelog gaps'; then
    pass "the ack path still says the release ships with gaps"
else
    fail "the ack path did not warn about the gaps"
fi
rm -rf "$T"

# --- Test 8b: 5-hex ids are ids; longer hex runs and prefixes are not ------
# macguffin widened ids from 4 to 5 hex characters (drellem2/macguffin#33) and
# both widths coexist (mg-2f62). A 5-char id must be counted whole — not as its
# 4-char prefix, which is a different item — a 40-char sha after `mg-` must not
# be counted at all, and a 4-char id is not "described" by an entry that names
# the 5-char id it prefixes.
echo ""
echo "Test 8b: 4- and 5-hex ids both counted; a sha is not; a prefix is not a description"
T="$(mktemp -d)"
make_repo "$T"
commit_subject "$T" "feat(thing): five-char id (mg-bbbbb)"
commit_subject "$T" "fix(thing): four-char id (mg-cccc)"
commit_subject "$T" "fix(thing): not an id (mg-0123456789abcdef0123456789abcdef01234567)"
awk '{print} /^## \[Unreleased\]/{print ""; print "- only the five-char sibling is described (mg-ccccc)."}' \
    "$T/CHANGELOG.md" > "$T/CHANGELOG.tmp" && mv "$T/CHANGELOG.tmp" "$T/CHANGELOG.md"
set +e
out="$(run_coverage "$T" 2>&1)"
status=$?
set -e
if echo "$out" | grep -q 'population.*: 2'; then
    pass "population is 2 — the 5-char id counted, the 40-char sha not"
else
    fail "expected population 2; output was:"
    echo "$out" | sed 's/^/      /' >&2
fi
if echo "$out" | grep -qE '^  mg-bbbbb ' && ! echo "$out" | grep -qE '^  mg-bbbb '; then
    pass "names the 5-char id whole (mg-bbbbb), not its 4-char prefix"
else
    fail "did not name mg-bbbbb whole; output was:"
    echo "$out" | sed 's/^/      /' >&2
fi
if [ "$status" -eq 1 ] && echo "$out" | grep -qE '^  mg-cccc '; then
    pass "mg-cccc stays undescribed although [Unreleased] names mg-ccccc"
else
    fail "mg-cccc was treated as described by mg-ccccc (exit $status); output was:"
    echo "$out" | sed 's/^/      /' >&2
fi
rm -rf "$T"

# --- Test 8c: combined types with feat/fix in them are in the population ----
echo ""
echo "Test 8c: fix,test(x): is counted; test(x): and test,docs(x): are not (mg-006ca)"
T="$(mktemp -d)"
make_repo "$T"
commit_subject "$T" "fix,test(x): combined, fix first (mg-a001)"
commit_subject "$T" "test,feat: combined, feat last, no scope (mg-a002)"
commit_subject "$T" "test(x): plain test (mg-a003)"
commit_subject "$T" "test,docs(x): combined without feat or fix (mg-a004)"
commit_subject "$T" "prefix,test(x): a type that only ends in fix (mg-a005)"
set +e
js="$(run_coverage "$T" --json 2>&1)"
status=$?
set -e
if [ "$status" -eq 1 ] && echo "$js" | grep -q '"undescribed_ids": \["mg-a001", "mg-a002"\]'; then
    pass "exactly the two ids whose type includes feat or fix are undescribed"
else
    fail "expected exit 1 with mg-a001 and mg-a002 only, got exit $status; output was:"
    echo "$js" | sed 's/^/      /' >&2
fi
rm -rf "$T"

# --- Test 8d: the default range starts at the newest release ---------------
# History of a release cut while main moved during the soak
# (docs/release-process.md step 5). The bump lands on a release branch at the
# candidate and is tagged there; main gets the same bump REPLAYED under a new
# sha, so v0.6.0 is not an ancestor of main and `git describe` names v0.5.0.
# Args: <dir> <moved|still>. `still` is the control: main did not move, the
# back-port fast-forwards, and the tag IS an ancestor.
make_release_history() {
    local d=$1 mode=$2
    make_repo "$d"
    git -C "$d" branch -M main
    git -C "$d" tag -a v0.5.0 -m v0.5.0
    commit_subject "$d" "fix(old): shipped undescribed in 0.6.0 (mg-b001)"
    git -C "$d" checkout -q -b release/v0.6.0
    echo 0.6.0 > "$d/version.txt"
    git -C "$d" add -A
    git -C "$d" commit -qm "chore: bump version to 0.6.0"
    git -C "$d" tag -a v0.6.0 -m v0.6.0
    git -C "$d" checkout -q main
    if [ "$mode" = moved ]; then
        commit_subject "$d" "docs: main moves during the soak"
        git -C "$d" cherry-pick v0.6.0 >/dev/null
    else
        git -C "$d" merge -q --ff-only v0.6.0
    fi
    commit_subject "$d" "feat(new): landed after 0.6.0 (mg-b002)"
}

for mode in moved still; do
    echo ""
    echo "Test 8d ($mode): default range starts at v0.6.0 (mg-006ca)"
    T="$(mktemp -d)"
    make_release_history "$T" "$mode"
    # Prove the fixture has the shape it claims before trusting the result.
    if git -C "$T" merge-base --is-ancestor v0.6.0 HEAD; then anc=still; else anc=moved; fi
    if [ "$anc" = "$mode" ]; then
        pass "fixture: v0.6.0 ancestry is as intended"
    else
        fail "fixture: v0.6.0 ancestry is '$anc', wanted '$mode'"
    fi
    set +e
    js="$(run_coverage "$T" --json 2>&1)"
    status=$?
    set -e
    if echo "$js" | grep -q '"range": "v0.6.0..HEAD"'; then
        pass "range is v0.6.0..HEAD"
    else
        fail "wrong default range; output was:"
        echo "$js" | sed 's/^/      /' >&2
    fi
    if [ "$status" -eq 1 ] && echo "$js" | grep -q '"undescribed_ids": \["mg-b002"\]'; then
        pass "reports the new gap (mg-b002), not the one 0.6.0 shipped (mg-b001)"
    else
        fail "expected exit 1 naming mg-b002 only, got exit $status; output was:"
        echo "$js" | sed 's/^/      /' >&2
    fi
    rm -rf "$T"
done

# A numeric sort, and only vX.Y.Z tags: v0.10.0 is newer than v0.9.0, and
# neither a prerelease nor an unrelated tag is a release.
echo ""
echo "Test 8e: newest release is by version number; a later release is not a base"
T="$(mktemp -d)"
make_repo "$T"
git -C "$T" tag v0.9.0
commit_subject "$T" "docs: ten"
git -C "$T" tag v0.10.0
commit_subject "$T" "fix(x): after 0.10.0 (mg-c001)"
git -C "$T" tag v0.11.0-rc1
git -C "$T" tag vendor-sync
set +e
js="$(run_coverage "$T" --json 2>&1)"
set -e
if echo "$js" | grep -q '"range": "v0.10.0..HEAD"'; then
    pass "picks v0.10.0 over v0.9.0, v0.11.0-rc1 and vendor-sync"
else
    fail "wrong default range; output was:"
    echo "$js" | sed 's/^/      /' >&2
fi
# Check out a tree older than the newest release: v0.11.0 contains HEAD, so
# v0.11.0..HEAD is empty and would pass without looking at anything.
git -C "$T" checkout -q --detach
commit_subject "$T" "chore: bump version to 0.11.0"
git -C "$T" tag v0.11.0
git -C "$T" checkout -q HEAD^
set +e
js="$(run_coverage "$T" --json 2>&1)"
status=$?
set -e
if [ "$status" -eq 1 ] && echo "$js" | grep -q '"range": "v0.10.0..HEAD"'; then
    pass "a release that already contains HEAD is not used as the base"
else
    fail "expected v0.10.0..HEAD and exit 1, got exit $status; output was:"
    echo "$js" | sed 's/^/      /' >&2
fi
rm -rf "$T"

# --- Test 9: the real repo, reported not asserted --------------------------
# Requirement from the ticket: report the coverage number with the population
# named beside it. Deliberately NOT an assertion on the gap count — that number
# moves as fragments land, and this suite must not have to be edited each time.
echo ""
echo "Test 9: real-repo coverage (reported, not asserted)"
set +e
real="$(cd "$REPO_ROOT" && bash "$COVERAGE" --quiet 2>&1)"
status=$?
set -e
echo "$real" | sed 's/^/      /'
if [ "$status" -eq 0 ] || [ "$status" -eq 1 ]; then
    pass "runs cleanly against the real repo (exit $status)"
else
    fail "crashed on the real repo (exit $status)"
fi

# --- Summary ---------------------------------------------------------------
echo ""
echo "=== Results: $PASS passed, $FAIL failed ==="
[ "$FAIL" -eq 0 ] || exit 1
