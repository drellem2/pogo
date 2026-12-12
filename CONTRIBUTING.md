# Contributing to Pogo

Thanks for your interest in contributing to pogo! This guide covers the basics of building, testing, and submitting changes.

## Getting Started

1. Fork and clone the repository
2. Install Go (1.25+)
3. Run `./build.sh` to build and test

## Development Workflow

### Building

```bash
./build.sh              # Format, test, and build all binaries into ./bin
./build.sh --install    # ...and also `go install` them into GOBIN
./test.sh               # Run tests only
./fmt.sh                # Format code only
```

`./build.sh` runs all three steps (format, test, build) and is the recommended way to verify your changes before committing.

Binaries land in `./bin` (gitignored). `./build.sh` deliberately does *not* write
to GOBIN: it runs unattended in agent worktrees and as the refinery's quality
gate, where a `go install` would overwrite the machine's installed `pogod` with
an unreviewed branch build. Pass `--install` when you actually want the binaries
on your `PATH`, or set `POGO_BUILD_DIR` to redirect the output directory.

The three scripts use `go` from `PATH` when it is there. When it is not (the
refinery gate runs with pogod's `PATH`), they look in `$GOROOT/bin`,
`/usr/local/go/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, `/usr/lib/go/bin`
and the newest `~/sdk/go*/bin`. Set `POGO_GO=/path/to/go` to choose one
yourself; it is checked before `PATH`, and a `POGO_GO` that is not an executable
file is an error. Each run prints which go it chose. See
`scripts/lib/go-toolchain.sh`.

### Adding a suite to `test.sh`: wrap it in `gate_step` (`mg-eed9`)

Every suite `test.sh` runs is merge-gate cost, and the gate is what sets the
fleet's per-repo concurrency cap — so each step is timed and the run ends with a
ranked table (see [Where the build time goes](docs/development.md#where-the-build-time-goes)).
Add a suite the same way the ones above it are added:

```bash
gate_step "Testing the thing" bash scripts/thing_test.sh
```

not a bare `echo` + `bash`. `gate_step` prints the label exactly as the `echo`
did and returns the suite's status unchanged, so `set -e` still aborts the gate
on a failure — the only difference is that the step appears in the profile.

This is enforced, not suggested: `scripts/gate-profile_test.sh` fails if any
top-level `bash <suite>` in `test.sh` sits outside a `gate_step`. A suite added
without it joins the gate's cost silently and is invisible in the table that
exists to rank it — which is the state the profile was built to end.

### GitHub CI is a **subset** of the merge gate, not a second opinion on it (`mg-82a6`)

The merge gate is `./build.sh`, which runs `./test.sh` on darwin. GitHub CI
(`.github/workflows/ci.yml`) runs a **minority** of `test.sh`'s rows, on
ubuntu-latest — and one row the two share is not even the same command, because
the gate wraps it in the `$TMPDIR` leak guard and CI does not.

```bash
bash scripts/ci-coverage.sh            # the full breakdown, naming every row
bash scripts/ci-coverage.sh --quiet    # the one-line count
```

`test.sh` prints that count at the end of every run, and prints more of it when
the run **failed**. Read that block before concluding anything from a green CI:

> **"CI is green on this commit but the gate is red"** is not a contradiction
> and never was. The two answer different questions, about different rows, on
> different operating systems. A green CI run is **not** evidence that a gate
> failure is spurious, and a single failing gate run is **not** a reproduction.
> Re-run the gate on the same commit, and say in your report whether the failure
> reproduced.

That is written here because the inference cost a night: on 2026-08-14 one
unreproduced gate failure, set beside a green CI run on the same commit, was
escalated as MAIN IS RED four minutes before a nightly deploy — on a tree that
was green throughout (`mg-5fc8`).

**The converse is also true, and it is the more expensive direction.** A green
merge gate is not evidence that CI is green, because a Linux-only failure
cannot reach the gate at all: the gate runs on darwin, so a `linux-procfs` code
path, a procps `ps` format, or a `/proc` read simply does not execute there. On
2026-08-20 that gap ran for six and a half hours — 7 of the 15 runs then on
`main` failed, **all 7 of them `TestReadRealHost`** (re-derived from
`gh run list` + `--log-failed` on every failure), every merge correctly green
on the instrument the fleet watches and red on the instrument external
contributors see (`mg-d54a`). The
failures interleave with successes, so **a check that reads only the newest
completed run reports GREEN**; widen the window before concluding anything:

```bash
gh run list --repo drellem2/pogo --branch main --limit 15
gh api repos/drellem2/pogo/commits/main -q .sha   # the tip the rows must reach
```

Check that the top rows' `headSha` includes the tip. `--branch` is filtered on
GitHub's side and has returned a list three weeks and 97 commits stale
(2026-09-29: rows ended at `abf1749` on 09-08 while main was `2c13a25`), every
row well-formed and green. When the tip is missing, read the unfiltered listing
and filter it yourself — `gh run list --repo drellem2/pogo --limit 40 --json
headSha,headBranch,conclusion,createdAt -q '.[]|select(.headBranch=="main")'` —
and if the tip is missing there too, the tip's CI state is unknown, not green
(`mg-62522`).

If you touch a path whose behaviour differs by OS, say which OS you verified on
in your report. "The gate passed" answers a question about darwin.

Adding a suite to `test.sh` does **not** oblige you to add it to `ci.yml`.
Several gate rows are darwin-specific, several stand up live daemons, and one
drives the live fleet; closing the gap is not the goal, and `ci-coverage.sh`
does not treat it as one. Knowing the gap is the goal.

#### A test that names a path on the author's box is red on CI forever, and the gate cannot see it (`mg-d64b`)

There is a third case, and it is the one that runs longest before anybody looks.
A test whose verdict depends on a path that exists only on the dev host is
**green on the gate on every run, on every commit, forever**, because the gate
runs on the host where the path is. It is **red on CI on every run, on every
commit, forever**, for the same reason.

That is not a flake and it is not a red main. It is a constant, and a constant
is the one reading no amount of re-running can correct:

```
--- FAIL: TestNewStallCapacityReadsTheLiveRegistry (0.00s)
    known = false against a live registry: stallwatch.RepoCapacity{
      Repo:"/Users/daniel/dev/pogo", ...,
      Unresolved:"/Users/daniel/dev/pogo is not a directory on this host"}
```

The test passed `/Users/daniel/dev/pogo` to `Registry.RepoOccupancyFor`, which
**stats** it and correctly reports an absolute path that is not a directory as
unresolvable. Twenty consecutive CI runs failed on it across five days, one
package of eighty-five, `(0.00s)` — and the same cold `./build.sh` on the same
commit exited 0 locally, because the directory is there. Twenty commits merged
through a CI that was already red before any of them.

**Writing tests.** A path a test asserts *about* may be any string; a path a test
expects to **resolve** must be one the test creates (`t.TempDir()`), and the
unresolvable case deserves its own named test rather than being asserted by
accident on every host but one. If both directions are pinned, a reader can tell
a genuine UNKNOWN from a test written against somebody's home directory.

**Reading a red CI.** `gh run list` gives you a colour, not a cause. Before
concluding anything from a red run — including "main is broken" — open it and
read which test failed:

```bash
gh run view <run-id> --repo drellem2/pogo --log-failed | grep -E '^--- FAIL|--- FAIL:'
```

**And for the pre-deploy quiesce's step (0), which reads as a hard gate:** a red
CI does **not** by itself stop a deploy, and it never should have been able to,
because CI is a subset of the merge gate and answers a different question. Step
(1) — a cold `./build.sh` on the commit being deployed — is the authoritative
check on this box, and it is what decides. What step (0) is *for* is making you
**name the failing test and say whether it is about the commit being deployed**.
If it is, stop. If it is a standing environment failure like the one above, say
so in the report, file it if it is not already filed, and proceed to step (1) —
a gate nobody can pass is a gate everybody learns to step over, which costs more
than the red it was guarding.

### Where state lives: `HOME`, `POGO_HOME`, and what may derive a path (`mg-5082`)

This tree has two notions of "where my state lives". Five defects were filed
independently in one evening by four agents, all of them consequences of that
(`mg-1a23`, `mg-117e`, `mg-712e`, `mg-e121`, `mg-0af3`). Each has a correct local
fix; none of them can answer *which variable is the boundary*, so the next suite
that needs isolation picks whichever it thinks of first. This is that answer.

**1. The isolation boundary is the sandbox root — neither variable, and never
one of them alone.** A test isolates by calling `pogo_sandbox_isolate` or
`testsandbox.Main`, which pin `HOME`, `XDG_CONFIG_HOME`, `POGO_HOME` and
`MG_ROOT` *together* and read each one back. All four are load-bearing, and the
two sections below say why each is. Isolating `HOME` alone does not move the
state root — `mg-0af3`'s runner reads `POGO_HOME` and bypassed a `HOME` sandbox
entirely, twice per suite run, onto the counter that fires a fleet-wide bounce.
Isolating `POGO_HOME` alone leaves `XDG_CONFIG_HOME`, `MG_ROOT` and Go's caches
pointing at the developer.

**2. Inside the sandbox the two notions coincide, deliberately.** Both harnesses
place `POGO_HOME` at exactly `$HOME/.pogo` — `pogo_sandbox_isolate` in
`scripts/pogo-sandbox`, and `plan` in `internal/testsandbox/testsandbox.go`. That
is not an implementation detail to work around; it is what lets one envelope
cover code that reads *either* notion without the test author having to know
which one the code under test happens to use. A test that needs them to differ
is testing the normalisation itself and should say so.

**3. Outside a sandbox, exactly one thing may derive the state root, and
`${POGO_HOME:-$HOME/.pogo}` is not it.** That expression is not a weaker
normalisation — it is a *different answer* on precisely the environment the
normalisation exists for. Measured on the reporting host, 2026-08-19:

| environment | `${POGO_HOME:-$HOME/.pogo}` | `resolve_pogo_home` | `config.PogoHome()` |
|---|---|---|---|
| `POGO_HOME` unset | `/Users/daniel/.pogo` | `/Users/daniel/.pogo` | `/Users/daniel/.pogo` |
| **`POGO_HOME=$HOME`** (legacy) | **`/Users/daniel`** | `/Users/daniel/.pogo` | `/Users/daniel/.pogo` |
| `POGO_HOME=$HOME/.pogo` (sandbox) | `<sbx>/home/.pogo` | `<sbx>/home/.pogo` | `<sbx>/home/.pogo` |

One row in three disagrees, and that row is **live right now**: `~/.zshrc:37`
still exports `POGO_HOME=$(dir_resolve ~)`. Of ten running processes on that host
carrying `POGO_HOME`, nine had `/Users/daniel/.pogo` and one — an
interactively-descended `pogo status --live` — had `/Users/daniel`. Every
`launchd` pogo job carried the normalised value. So the split is not the daemon
and it is not a future hazard: it is the interactive shell, today, and which
branch of that expression a process takes depends on how it was started.

`config.PogoHome()` is what keeps that harmless. The raw shell form is what makes
it harmful, because the wrong path usually **exists and is stale** — so a grep of
it returns a well-formed wrong answer that an `ls -l` then confirms
(`drellem2/pogo#145`).

So:

- **Go** — call `config.PogoHome()`. Do not read `POGO_HOME`, and do not memoise
  the answer: `mg-abbf` is a `sync.Once` that let call order decide where 131 log
  lines landed. The only two direct reads left are `internal/config` itself and
  `internal/project`'s one-time legacy migration, which needs the raw value by
  definition.
- **A prompt, or any shell an agent will run** — ask the CLI. `pogo events list`,
  `pogo doctor`, `pogo agent env` resolve the path themselves, so there is no
  path to get wrong. Enforced by the `runnableLines` check in
  `internal/agent/prompt_test.go` (`mg-c18d`).
- **A tracked shell script that cannot call the binary** — normalise the way
  `config.PogoHome` does, and give it a parity test.
  `resolve_pogo_home` in `scripts/fleet-liveness-probe.sh` is the worked example
  and case 7 of `scripts/fleet-liveness-probe_test.sh` is its parity test.
  Calling the CLI is *not* available here: a tracked file goes live the instant a
  merge lands and the binaries go live only when self-deploy runs, and a script
  that couples those two clocks is broken for the window in between — see
  "Writing a hook: it must self-activate from source" below.

**4. Caches that derive from `$HOME` are the harness's job, not each suite's.**
Moving `HOME` also moves `GOMODCACHE`, `GOCACHE` and `GOPATH`, and a cold module
cache repopulates over the network — 37 module requests per gate run, all from
`internal/agent` (`mg-117e`), and three consecutive 60-minute gate timeouts on
the toolchain half before that (`mg-cdf1`, `mg-a9d8`). Both harnesses now pin
`GOMODCACHE` at the real cache with `GOPROXY=off` beside it. Do not re-derive
that in a suite; if you need a *cold* cache, say `GOMODCACHE=<empty dir>`
explicitly and assert you got one.

#### Enforcement, and what is still open

`TestNoShellFileReDerivesThePogoStateRoot` in `internal/config` walks the tree and
fails on the fallback form on a runnable line, against
`internal/config/pogohome-shell-ledger.txt`. Same ratchet rules as the adoption
ledger: converting a file is a one-line deletion, and the list may only shrink.
It is scoped to the fallback form on purpose — a bare `$POGO_HOME/...` after
something in the same script *set* `POGO_HOME` is correct, and no textual check
can tell that from a read of an inherited one.

The check found one occurrence no grep in the filing tickets had: **the shell
half of the isolation harness itself.** `scripts/pogo-sandbox` captures
`POGO_SANDBOX_REAL_POGO_HOME` with the raw form, while its Go twin (`captureLive`
in `internal/testsandbox`) applies the normalisation. Under the legacy value the
shell half therefore treats the *whole home* as "the developer's live pogo
state". That
fails **safe** — a wider `real_pogo` refuses more, never fewer, and the adjacent
`real_home` check already covers the same ground — so it is a legibility defect
rather than a leak, and it is ledgered rather than fixed here. It is the first
line the backlog (`mg-5551`) should take.

Two things this section deliberately does **not** decide, because they are fixes
and not rules: whether the ledgered occurrences are converted or deleted (that is
their own tickets' work), and `~/.zshrc:37`, which is outside this repository.

*Provenance.* The five-ticket cause-class is pm-pogo's reading, and the
correction that withdrew its `mg-e121`-orders-`mg-0af3` claim is mayor's and
r0af3's — nothing here sequences those two tickets against each other. The
"twice per suite run" figure is `mg-0af3`'s filer's; the 37 module requests are
`mg-48d4`'s polecat's, re-derived by `mg-117e`'s. The derivation table, the
process survey and the `launchd` survey were measured for this section.

### Writing a test that touches pogo state: use `scripts/pogo-sandbox`

A test must never read or write the developer's live `~/.pogo`, the live daemon,
or the live fleet. Four separate tickets were filed for that one defect
(`mg-6092`, `mg-e8e7`, `mg-5336`, `mg-3412`) because every suite re-derived its
isolation by hand, and the fourth gates every merge: under fleet load it drove
another run's daemon and reported **fourteen assertion failures**, including
verbatim fail-open findings, about a tree that was provably fine.

So do not hand-roll the overrides. Source the packaged harness:

```bash
source "$REPO_ROOT/scripts/pogo-sandbox"
pogo_sandbox_create mytest        # a private root; no env change yet
trap pogo_sandbox_down EXIT
# ...build anything that needs the real HOME for its own reasons...
pogo_sandbox_isolate              # HOME/XDG_CONFIG_HOME/POGO_HOME/MG_ROOT pinned AND checked
pogo_sandbox_daemon "$POGO_SANDBOX_DIR/pogod" /scheduler/schedules
pogo_sandbox_curl "register the mail-check" -- \
    -X POST "$POGO_SANDBOX_URL/scheduler/schedules" -H 'Content-Type: application/json' \
    -d "{\"id\":\"mail-check-$(pogo_sandbox_name pa)\",\"agent\":\"$(pogo_sandbox_name pa)\",...}"
```

For a suite that is not written in shell, the whole command can be wrapped:

```bash
scripts/pogo-sandbox run -- go test ./internal/agent/...
scripts/pogo-sandbox run --daemon ./bin/pogod -- ./my_test.sh
```

What it guarantees, and *checks* rather than assumes:

- **A private home that cannot be the developer's.** All four of `HOME`,
  `XDG_CONFIG_HOME`, `POGO_HOME` and `MG_ROOT` are pinned and then resolved
  through symlinks; any one landing on, above, or below the real `~/.pogo` is
  refused. All four are needed: this box exports `POGO_HOME=$HOME` from a stale
  profile, so setting `HOME` alone still writes the live tree.
- **A private port**, reserved atomically and proven to belong to the process
  this run started — never probed for.
- **Names no live fleet holds.** `pogo_sandbox_name` mints them, and
  `pogo_sandbox_curl` *refuses* a write whose schedule or agent identity does not
  carry the run's token — so re-introducing a write to `mail-check-pa` is a
  failure, not a habit lapse.
- **A setup failure that cannot be read as a regression.** Any of the above ends
  the run with a `SETUP FAILURE` banner and **exit 99**, distinct from the
  assertion tally's 1, before a single assertion runs.
- **A private home that does not cost the network.** Go resolves both of its
  caches off `$HOME`, so the move that makes the home private also empties them.
  `isolate` pins the toolchain (`mg-cdf1`) and the module cache (`mg-a9d8`) at
  the ones the real environment already resolves, sets `GOPROXY=off` with the
  latter so there is no write path back into the developer's cache, and PROVES
  both took under the private `HOME` before returning. Unpinned, this cost three
  consecutive 60-minute gate timeouts on one merge, and — five days later, on the
  module half — a DNS blip reported as `[setup failed]` in a package that passed
  in the same gate run.

Never weaken an assertion to make it fit the harness. If conversion appears to
need that, the assertion is telling you something — stop and ask.

Three things that only show up when a suite is converted (`mg-b4a5`):

- **"Build before `isolate`" does not cover a build in a CHILD.** The rule exists
  because Go resolves `GOMODCACHE`/`GOCACHE`/`GOPATH` off `$HOME`, so a build
  after the override used to re-download the whole module cache into the sandbox.
  A control that *spawns* something which builds cannot obey it by ordering. Read
  the three paths under the real `HOME` and export them before `pogo_sandbox_isolate`
  instead. They are build caches, not pogo state: none of the four pinned
  variables is reachable through them. `GOMODCACHE` is now pinned by `isolate`
  itself (`mg-a9d8`), so this reduces to `GOCACHE`/`GOPATH` — and pinning
  `GOMODCACHE` by hand is still correct, since `isolate` sets it to the same
  value. `GOCACHE` is deliberately NOT pinned by the harness: it is written by
  every compile, and it costs CPU rather than network.
- **Do not let `POGO_SANDBOX_ROOT` reach a child that makes its own sandbox.**
  `pogo_sandbox_create` honours it, so an exported one puts parent and child in
  one directory — where the child's `isolate` finds a non-empty `POGO_HOME` and
  its teardown `rm -rf`s the root the parent is still using. `unset` it once
  yours has been created.
- **Converting a control that breaks the harness on purpose: only the
  scaffolding goes inside the envelope.** The break itself must stay in its own
  subshell or process, because the refusal under test *is* `exit 99` and
  in-process it would end the file at that assertion. `scripts/pogo-self-deploy_live_setup_test.sh`
  is the worked example: its root, its fake binaries and its `HOME` are the
  harness's; its three deliberate breaks are not, and it never reserves a port or
  starts a daemon of its own, so nothing its own setup depends on is a thing it
  deliberately breaks.

### Writing a Go test that touches pogo state: use `internal/testsandbox`

`scripts/pogo-sandbox run --` is the cheap whole-command version and it works
today. `internal/testsandbox` is the per-test version, and it is what a Go suite
should be written against — the same four variables, the same symlink
resolution, the same refusal, raised through `t.Fatal` and `os.Exit(99)` instead
of a shell banner (`mg-0941`).

```go
func TestMain(m *testing.M) {
    sb, down := testsandbox.Main("mypkg")  // pinned AND proven, or exit 99
    code := m.Run()
    down()
    os.Exit(code)
}

func TestSomething(t *testing.T) {
    home := testsandbox.Isolate(t).Home    // a tree of this test's own
}
```

Do **not** hand-roll `t.Setenv("HOME", t.TempDir())`. It is correct Go and it is
still isolation-by-remembering — nothing checks that the override took, that the
other three variables were pinned alongside it, or that the value does not
resolve back onto the developer's tree. All three of `mg-6092`, `mg-e8e7` and
`mg-5336` were hand-rolled fixes that left the next instance available.

Three rules that fall out of it:

- **The module download path is CLOSED under the sandbox (`mg-117e`).**
  `Main`/`Isolate` pin `GOMODCACHE` at the cache the real environment already
  holds and set `GOPROXY=off` with it — the Go half of what
  `pogo_sandbox_isolate` does in shell (`mg-a9d8`), and for the same reason:
  moving `HOME` empties the module cache, so a test that shells out to `go`
  re-downloaded the graph on every run (37 requests per gate run, all from
  `internal/agent`, now 0). Two consequences for a test author:
  - **A `go` invocation from a sandboxed test cannot fetch.** If it needs a
    module that is in neither the extracted tree nor `cache/download`, it fails
    with `module lookup disabled by GOPROXY=off`. One `go mod download` under the
    real `$HOME` fixes it; the whole-tree `go test ./...` at `test.sh` step 2 is
    one.
  - **Overriding `HOME` inside a test no longer gives you a cold cache**, because
    `GOMODCACHE` is exported explicitly and survives the override. A test that
    wants one must say `GOMODCACHE=<empty dir>` too — and should assert it got
    one, since the failure mode is a control that quietly stops controlling.
  The pin **fails open**: no `go`, or no cache on the box, and behaviour is what
  it was. `Sandbox.ModulePinned()` says which happened, so a suite that cares can
  assert it rather than assume it.
- **`POGO_HOME` is always set under the sandbox.** `config.PogoHome()` reads it
  *first* and only falls back to `$HOME/.pogo`, so a test that repoints `HOME`
  alone no longer moves the state root with it. If a test needs a synthetic home
  (`internal/project`'s `TestIsEphemeralPath` does), pin `POGO_HOME` next to it.
- **Give each package a positive control.** One test that calls
  `testsandbox.Verify(t, sandbox)` and then asserts that the path the package
  actually writes through — `config.PogoHome()`, `resolvePluginPath()`,
  `ParkFilePath(...)` — satisfies `sandbox.Contains`. Without it the isolation is
  an unverified claim, and a later edit can drop it with every other test in the
  package still green. That is exactly how all three tickets shipped.

### The isolation is enforced, not suggested (`mg-457b`)

The two sections above used to be advice, and advice is opt-in. On 2026-07-29 the
tree held **56 test suites and 8 adopters**, and **nothing failed** for the other
48 — a suite written next month read the developer's live state unless its author
recalled a helper they may never have seen. All four measured instances of the
defect (`mg-6092`, `mg-e8e7`, `mg-5336`, `mg-3412`) are authors who did not set
out to read live state at all.

So `TestEveryTestSuiteRoutesThroughTheIsolation`, in
`internal/testsandbox/adoption_test.go`, walks the tree on every `go test ./...`
and fails when a suite neither adopts nor is named in
`internal/testsandbox/adoption-ledger.txt`. It is a **test** rather than a CI step
on purpose: it fails locally, before the merge queue, where the author of the new
suite can still act on it.

The unit of adoption is the **test binary** — a Go package is one entry however
many `_test.go` files it holds, and a shell suite is one file.

**The ledger is a ratchet, not an allowlist.** The same check fails when a
ledgered suite has since adopted (delete the line) or no longer exists — so
converting a suite is a one-line deletion, and the list can only get shorter.
There is no "this one needs live state" marker, because no suite in this
repository has been found to need one; if you believe yours is the exception,
say so on a work item where somebody can read the argument.

If the check names your new suite, adopt the isolation. **Do not add a line.**

### Writing a test that drives the real `mg`: declare the clause (`mg-216c`)

`mg` lives in another repository and is not pinned. A test that asserts how it
behaves is a **cross-repo coupling that nothing announces**, and `./build.sh`
runs `go test ./...` while the refinery gate runs `./build.sh` — so one such
test takes down every pogo merge. On 2026-08-07 two *correct* macguffin changes
did exactly that ninety minutes apart, killing five branches that had nothing to
do with either.

Two questions, in order.

**1. Does this test need the real binary at all?** Keep it live only when the
cross-binary behaviour *is* what is under test — `internal/strandedmail`'s
`TestAgainstRealMg` earns it, because a mock keyed on our own struct tags could
never notice `mg` renaming an NDJSON field, which is that bug's exact shape. If
`mg` is merely building a fixture, use a stub: `internal/ghintake` is the worked
example — a shell case statement for the cases, one live control for the wire
format.

**2. If it stays live, say what it depends on.**

```go
func TestRefusedDoneKeepsTheResultItWasGiven(t *testing.T) {
    mgcontract.Require(t, mgcontract.DoneRefusalPreservesTheResultSidecar)
    ...
}
```

`internal/mgcontract` holds the declared contract — one named clause per
behaviour, with a probe, the `mg` work item that created it, and the pogo tests
resting on it. When a clause breaks, the dependent tests **skip** (their premise
is gone, so what they assert next is not a finding about pogo) and
`TestTheDeclaredMgContractStillHolds` fails **by name**, saying which behaviour
moved and what else to re-read. The gate is still red — pogo holds a stale
expectation and somebody must rule on it — but the occurrence costs a glance
instead of a full-suite hunt.

**Never resolve a break by editing the probe to agree with what `mg` now does.**
Decide which side is wrong first. A clause rewritten to match the dependency has
stopped testing anything, and every pogo test behind it is then resting on a
behaviour nobody checked. See [docs/design/mg-contract.md](docs/design/mg-contract.md).

### `cmd | grep -q` under `set -o pipefail` is a race (`mg-7ce7`)

`grep -q` exits on the FIRST match. If the producer still has bytes to write it
takes SIGPIPE and exits 141, `pipefail` makes 141 the **pipeline's** status, and
a capability probe built on `|| continue` reports a WORKING TOOL AS ABSENT —
silently, and in the safe-looking direction.

This is not hypothetical and it is not rare. It made `scripts/revision-probe.sh
--mail` undeliverable for 55 consecutive runs, three delivered alerts in and with
**no code change** between the last delivery and the silence, while the alert
itself was computed correctly every time.

**The predicate for auditing a call site is:**

> an early-exiting consumer (`grep -q`, `head -1`, `read`)
> **AND** a producer with more to write than fits the pipe buffer (64KB here)
> **AND** the pipeline's exit status actually tested (`if`, `||`, `&&`, `set -e`)

All three clauses are load-bearing. Drop the third and you "fix" inert code:
`pid="$(lsof -ti "tcp:$1" | head -1)"` in `scripts/upgrade-smoke.sh` loses that
race every time and is harmless, because the assignment discards the status and
`$pid` still receives the value.

**The producer's class is NOT part of the predicate, and an earlier version of
this rule said it was.** mg-7ce7 originally triaged on external-vs-builtin — "a
shell builtin producer is safe at any size, do not rewrite those" — and
`changelog.d/mg-712e.fixed.md` repeated it. Measured on this box, bash 3.2 and
zsh alike, match at byte 0, 20 runs each:

```
printf (builtin)  8KB  | grep -q     0/20 fail
printf (builtin) 64KB  | grep -q    20/20 fail   exit 141
printf (builtin) 256KB | grep -q    20/20 fail   exit 141
git --version (~25B)   | grep -q     0/20 fail
mg --help (2404B)      | grep -q    10/10 fail   exit 141
```

A builtin is safe only while its output fits the pipe buffer, which is the same
rule as for anything else. Triage on the **payload**, not on what produced it.

**Write it without a pipeline.** Capture and match:

```sh
out="$("$cand" --version 2>/dev/null)"
case "$out" in *'git version'*) GIT="$cand"; return 0 ;; esac
```

There is no producer to die and no second binary to invoke. `case` also makes the
anchoring explicit: `^curl ` becomes `'curl '*` (start of output) or
`*$'\n''curl '*` (start of a line), and choosing between them is a decision
rather than an accident.

**A test for this must FORCE THE LOSING SIDE.** One passing run of a race is a
coin landing the right way. Use a deliberately chatty fixture and assert, FIRST,
that the old idiom really does return 141 against it — otherwise the case
certifies timing luck. That is how `revision-probe_test.sh` stayed green over the
defect for months: its stub `mg` echoed one short line and never lost the race the
real binary lost every time. Worked examples: section 13 of
`scripts/revision-probe_test.sh` (all three resolvers), section 8 of
`scripts/fleet-liveness-probe_test.sh`, and the padded-render controls in both
`install-*-probe_test.sh` suites.

**And assert SELECTION, not survival, when the caller has fallbacks.** A resolver
that walks a candidate list does not fail when it wrongly rejects one — it falls
through to the next and the run succeeds anyway. Asserting "the probe reached its
verdict" passes against the defect 100% of the time. Assert that the candidate you
handed it did the WORK.

### Code Style

- All Go code must be formatted with `gofmt`. The CI pipeline checks this.
- Run `./fmt.sh` or `gofmt -w .` to format your code.
- Follow standard Go conventions and idioms.

### Pre-commit Hook

Set up the pre-commit hook to catch formatting and build issues early:

```bash
git config core.hooksPath hooks
```

This runs `gofmt -l` and `go build ./...` on every commit.

The `commit-msg` hook additionally rejects commit messages whose closing
keywords would shut a GitHub issue — including across a line wrap, which is how
a narrative body once shut an external contributor's issue by accident. Cite
issues as `Refs owner/repo#N`, or add `Closing-ref-ack: <ref> — <why>` when the
closure is deliberate. The refinery runs the same check on every merge, so this
hook is an early warning rather than the guarantee.

The `pre-push` hook runs the box-local public-mirror word scan over the commits
being pushed and refuses the push on a hit. This repository is mirrored to
public GitHub and branches are pushed there before the refinery merges them, so
the refinery's own run of the same scan (an extra gate at merge) comes too late
to keep a branch private; GitHub keeps serving a pushed sha even after the
branch is deleted. The hook carries no word list and no matching of its own: it
invokes the scanner at `$POGO_HOME/bin/public-mirror-scan` (or
`~/.pogo/bin/public-mirror-scan`) through the refinery's extra-gate interface,
and is a silent no-op on any machine where that scanner is absent. Tests:
`internal/prepushhook`.

### Writing a hook: it must self-activate from source

**A tracked gate must not depend on the installed `pogo`/`pogod`.** Tracked
files — hooks, prompts, templates — go live the instant a merge lands. The
compiled binaries go live only when self-deploy runs. Those are two different
clocks, and a gate that couples them is broken for the whole window in between.

This is not hypothetical: a commit-msg hook that called a subcommand from an
undeployed binary once rejected **every** commit in the repo, benign and
hazardous bodies alike, and it looked correct to whoever merged it. Identical
failure on both arms is the signature of a gate broken by its own dependency
rather than one catching bad input.

Two things are required, and the second is the one people miss:

1. **Have a source route** — `go run ./cmd/pogo ...`. Costs about a second warm.
2. **Guard on capability, not presence.** `command -v pogo` and
   `[ -x bin/pogo ]` only answer "does something named pogo exist". A stale
   binary satisfies both, wins the route, and leaves your source fallback
   unreachable in exactly the window it was written for. Ask the candidate
   whether it actually *has* the behaviour — run `<candidate> <subcommand>
   --help` as a separate, side-effect-free probe — so a stale binary falls
   through instead of winning.

`hooks/commit-msg` is the worked example. `internal/hookselfactivate` enforces
both rules over every tracked file under `hooks/` as part of `go test ./...`,
so a violation fails the build rather than waiting to be noticed. The check is
a Go test rather than a script calling `pogo`, so it is not subject to the
problem it detects.

Scope is `hooks/` only. `scripts/` legitimately builds and exercises sandbox
binaries as part of the self-deploy suite; a check that fired there would get
switched off, which is worse than one that fires narrowly.

## Submitting Changes

1. Create a feature branch from `main`
2. Make your changes in focused, atomic commits
3. Run `./build.sh` and ensure it passes
4. Open a pull request against `main`

### Pull Request Guidelines

- Keep PRs focused on a single change
- Include a clear description of what the PR does and why
- Ensure CI passes (formatting, build, tests)
- Commit messages should follow the format: `type: description`
  - Types: `feat`, `fix`, `refactor`, `test`, `docs`, `chore`

## Project Structure

- `cmd/` - CLI entry points (`pogo`, `lsp`, `pogod`)
- `internal/` - Internal packages
- `vscode/` - Editor integration
- `shell/` - Shell integrations (zsh, bash, fish)
- `tmux/` - tmux integration

## Releases

Releases are cut by tag-trigger: pushing a `vX.Y.Z` tag to `origin` triggers
`.github/workflows/release.yml`, which runs `goreleaser` and publishes the
GitHub release with all three binaries (`pogo`, `pogod`, `lsp` for
linux/darwin × amd64/arm64). `install.sh`'s `releases/latest` resolver picks
up the new release within minutes. When Actions does not run or does not
publish, `scripts/release-local.sh vX.Y.Z` runs the same goreleaser config
from a checkout of the pushed tag and publishes through the API (mg-c0665).
Either way, a release counts as cut when `gh release view vX.Y.Z --json assets`
lists the archives, not when a workflow run is green. See
[`docs/release-process.md`](docs/release-process.md#4a-publishing-without-github-actions).

**Tag-creation policy.** Only the release-cut path pushes `v*` tags — either
`scripts/bump-version.sh` (which validates strict semver and tags
annotated/signed) or a maintainer directly. No other automation creates tags.
Versioning is semver: **patch** for CI / docs / chore-only changes, **minor**
otherwise; reserve major for breaking CLI changes. Prereleases use a
`vX.Y.Z-<suffix>` form and surface as GitHub prereleases automatically.

**Releases are soaked first, then cut from `release/vX.Y.Z` (mg-8382).** The
tag goes on the SHA that ran on this box for ~24h, not on main's tip. For the
policy and the exact commands, see [`docs/release-process.md`](docs/release-process.md):
the release branch is created at the candidate, the bump is merged into it with
`--post-merge-tag`, and the bump is then carried back to main. The two recipes
below predate the soak.

**Cutting a release from a clean `main`.** With the change you want to ship:

```bash
./scripts/bump-version.sh X.Y.Z --commit --tag --push
```

This assembles the `changelog.d/` fragments into `CHANGELOG.md`, bumps
`internal/version/version.go`, rolls `CHANGELOG.md` (heading **and** compare link
references), commits, tags, pushes, and confirms the tag reached `origin`. The
release workflow does the rest.

**Cutting a release from any other branch — do NOT pass `--tag` (mg-cef7).**
`--tag` tags the local commit the script just made. Off `main` that commit does
not survive: the branch goes through the refinery, which **re-commits what it
merges** (v0.7.0's merged commit `4112875` carries committer *"pogo refinery"*),
so the tagged SHA is not the SHA on `main` and the tag dangles off a commit no
branch contains. `bump-version.sh` **refuses** `--tag` off `main` rather than
warning, because a pushed release tag is externally visible and force-pushing
does not unpublish it. Instead:

```bash
./scripts/bump-version.sh X.Y.Z --commit    # bump + changelog only, no tag
git push origin "$BRANCH"
pogo refinery submit "$BRANCH" --repo=<repo> --target=main
# ...then, AFTER the merge lands, on the MERGED sha:
git fetch origin main
git tag -a vX.Y.Z -m 'Release vX.Y.Z' origin/main
git push origin vX.Y.Z
git ls-remote --tags origin | grep vX.Y.Z      # a LOCAL tag proves nothing
```

**The post-merge tag needs an owner that outlives the merge.** Moving the tag
after the merge is the correct fix for the dangling tag, and it creates a second
problem: the merging worker cannot perform it. pogod stops a polecat on merge
success — measured at ~3s for the v0.8.0 cut — so any post-merge step the worker
still intends loses a race it does not know about. Both v0.8.0 cut attempts
(`mg-3685`, `mg-e084`) were correctly instructed, both merged, both were reaped
before tagging, and both work items read `done` with **no tag in existence**;
each was recovered only because a coordinator happened to run
`git ls-remote --tags origin` afterwards. So the tagging step belongs to a
coordinator or a separately-dispatched follow-up, never to the worker whose merge
closes the ticket — and the verification must query the **remote**, since neither
recovery had a local tag either. Automating this (refinery-side tag-on-merge, or
a follow-up ticket filed at bump time) is not yet done.

**Verifying the changelog's link references.** A version heading with no
`[X.Y.Z]:` link reference does not error — Markdown renders `[0.8.0]` as literal
text in the published changelog:

```bash
./scripts/changelog-links.sh
```

`bump-version.sh` runs this after rolling, so a cut that produced an unlinked
heading aborts. It compares the heading **set** against the link-reference set
and names the unmatched version and direction; it never reports a difference of
counts. That distinction is load-bearing — see the header of
`scripts/changelog-links.sh` for the measured case where the count formulation
fired correctly and diagnosed the wrong object, and the obvious remedy would have
entrenched the corruption it was reporting.

**Adding a changelog entry (per change, not per release).** Do **not** append to
`CHANGELOG.md` — write a fragment file instead: `changelog.d/<slug>.<category>.md`
(named by work-item id, e.g. `changelog.d/mg-1234.fixed.md`). Every change
appending to the shared `## [Unreleased]` tail collided there under concurrency,
and that one file was the dominant recorded merge-conflict cause (mg-d917); one
file per change makes the collision structurally impossible. See
`changelog.d/README.md` for the format. `bump-version.sh` folds the fragments in
at release time via `scripts/assemble-changelog.sh`, which **refuses to cut an
empty changelog** (no fragments and an empty `[Unreleased]` → non-zero exit).

**Checking that the rule was actually followed (mg-7904).** The empty-changelog
refusal above checks a *weaker* property than this section states. The rule is a
fragment **per change**; the guard only fires at **zero** entries. When that gap
was measured, 95 mg-ids had shipped in `feat:`/`fix:` commits since v0.5.0 and 51
had fragments — and the guard passed, because 51 is not zero. A cut would have
proceeded and shipped a changelog describing part of the release, silently.

`scripts/changelog-coverage.sh` checks the rule instead:

```bash
./scripts/changelog-coverage.sh                      # since the newest vX.Y.Z tag
./scripts/changelog-coverage.sh --range v0.5.0..HEAD --json
```

It names its population — distinct mg-ids in `feat:`/`fix:` commit subjects in
the range, including combined types such as `fix,test(x):` — and reports, in separate buckets, how many are described by a
fragment, by a hand-written `[Unreleased]` entry, or not at all. It exits
non-zero when anything is undescribed, and `bump-version.sh` runs it before
assembling: an undescribed id **refuses the cut** unless you pass
`--ack-changelog-gaps`, which ships anyway and says so. The gap is reported to
whoever is *cutting* rather than whoever is *merging* — a per-commit gate at the
coverage this was written under would fail on work unrelated to the gap.

A passing guard is evidence about the property it checks, never about the rule it
was written to enforce. `scripts/changelog-coverage_test.sh` therefore leads with
a positive control: the check is shown to **fail** on a range with a known-missing
fragment before any passing case is trusted.

Two things the script does **not** do, which the releaser must:

- **Run the upgrade smoke first if the release changes a role-name default.**
  `./scripts/upgrade-smoke.sh` seeds a config from the previous release, upgrades
  to the working tree, and asserts that an existing install keeps its role names
  across both pin sites (`pogo install` and pogod boot) while a fresh install
  adopts the new ones. It is a **hard publish gate**: a red run means do not tag.
  The guard it protects is unrecoverable after the fact — an install whose role
  names were never pinned cannot have them recovered.
- **Maintain the link-reference block at the bottom of `CHANGELOG.md`.**
  `update_changelog()` only inserts the version heading; the `[X.Y.Z]:` compare
  links are hand-maintained. Each cut adds one line for the new version and
  repoints `[Unreleased]` at it:

  ```
  [Unreleased]: https://github.com/drellem2/pogo/compare/vX.Y.Z...HEAD
  [X.Y.Z]: https://github.com/drellem2/pogo/compare/vW.V.U...vX.Y.Z
  ```

  Miss it and the new heading renders as literal `[X.Y.Z]` text on GitHub, and
  `[Unreleased]` keeps claiming the commits you just released.

**Recovery from a failed publish.** If GitHub Actions is wedged or the
goreleaser step fails, the tag stays in place — re-trigger via
`workflow_dispatch` on the tagged ref once Actions recovers; goreleaser
handles idempotent re-uploads.

**Cadence.** `pm-pogo` files a `release-cut` `mg` ticket automatically once
origin/main drifts past either threshold (>= 50 commits ahead of the latest
release tag, OR >= 30 days since the latest published release). Thresholds
live in `internal/agent/prompts/pm/pm-template.md`.

## Reporting Issues

Use the GitHub issue templates for [bug reports](.github/ISSUE_TEMPLATE/bug_report.md) and [feature requests](.github/ISSUE_TEMPLATE/feature_request.md).

## License

By contributing, you agree that your contributions will be licensed under the [GPL-3.0 License](LICENSE).
