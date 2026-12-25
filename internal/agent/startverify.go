package agent

import (
	"context"
	"log"
	"time"

	"github.com/drellem2/pogo/internal/events"
)

// Start-verification / auto-renudge defaults (mg-feb3).
//
// Under a concurrent spawn wave a CPU-starved node/Ink process can miss the
// kickoff nudge: WaitForReady's idle gate misreads starvation-silence as
// input-loop-ready (nudge.go: IsIdle is just "time since last PTY write"), so
// the nudge is delivered before Claude Code is listening, piles in the kernel
// input buffer, and Ink absorbs it as one paste block whose CR never
// re-tokenizes as a submit (mg-ce61). The agent is alive+running but never acts.
//
// The mayor's manual workaround was a post-spawn "unstarted polecat" check that
// nudged "1" if the item was still available ~30-60s later. This watcher
// productizes that into a pogod daemon guarantee: watch for a started-signal
// and, if it is still absent, re-deliver a bare submit terminator (CR) to flush
// the paste-buffered kickoff. It is failure-mode-agnostic — it recovers the
// wedge whether the cause is the false-idle gate, a stale prompt-ready sentinel
// (mg-ce4c), or the paste pileup — and never gates on output quiescence, because
// the whole bug is that an idle heuristic misreads starvation-silence, so a
// quiescence-based re-check would reproduce the same false-idle failure.
//
// WHICH SIGNAL, AND WHY IT CHANGED (mg-7254, then mg-7d6d). The original hard
// signal was the work item leaving available/ — the polecat's own `mg claim`,
// which proved the kickoff had been ACCEPTED rather than merely that a composer
// had rendered. pogod now claims at spawn, before the process exists, so that
// signal is true from the first instant of every --id dispatch and proves nothing
// about the agent.
//
// mg-7254 fell those dispatches back to the ready-composer signal and named the
// residue: the fallback catches a composer that never rendered, but not the
// mg-ce61 paste-buffer wedge this watcher exists for, where the composer DOES
// render. mg-7d6d restored a hard signal for them — the polecat re-stamps the
// claim to its own pid, so "started" means the claim pid is no longer pogod's.
// See Registry.startedSignal for the three-way choice and claimrestamp.go for the
// re-stamp and why it is capability-gated.
const (
	// DefaultStartVerifyDelay is how long to wait after a nudge before checking
	// whether the agent has started. Longer than the settle windows so a
	// slow-but-healthy start is not renudged needlessly.
	DefaultStartVerifyDelay = 25 * time.Second

	// DefaultStartVerifyMaxAttempts bounds the auto-renudge retries. Each attempt
	// waits DefaultStartVerifyDelay, checks the started-signal, and (only if the
	// agent is still provably unstarted) delivers one bare CR. Bounded so a dead
	// agent — or one whose work item was cancelled out from under it — does not
	// draw an unbounded stream of stray keystrokes.
	DefaultStartVerifyMaxAttempts = 3
)

// StartVerifier reports whether a freshly spawned polecat's mg work item has
// left the available/ queue. A non-nil error means the mg state could not be
// read; the watcher treats that as inconclusive and does NOT renudge (renudging
// blind risks injecting a stray char into a working agent). pogod backs this
// with a macguffin-backed query; unit tests substitute a closure. See
// internal/workitem and the mg-feb3 ticket.
//
// This is EVIDENCE OF A START only where the polecat is the thing that claims.
// Since mg-7254 pogod claims at spawn, so the watcher consults this verifier
// only for agents whose claim it did not take (Agent.ClaimedAtSpawn false) —
// see Registry.startedSignal. A nil verifier still disables auto-renudge
// entirely, which is how a bare registry and a daemon-wide fault are reported.
type StartVerifier func(workItemID string) (started bool, err error)

// SetStartVerifier installs the start-verification query used by the post-spawn
// auto-renudge watcher. Call once at startup before any polecat is spawned. A
// nil verifier disables auto-renudge — the initial nudge then stands on its own,
// exactly as before mg-feb3.
func (r *Registry) SetStartVerifier(v StartVerifier) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.startVerifier = v
}

func (r *Registry) getStartVerifier() StartVerifier {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.startVerifier
}

func (r *Registry) startVerifyDelayOrDefault() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.startVerifyDelay > 0 {
		return r.startVerifyDelay
	}
	return DefaultStartVerifyDelay
}

// SetStartVerifyTimingForTesting shortens the start-verify window, so a
// provider package can drive the real spawn path end to end in a test.
func (r *Registry) SetStartVerifyTimingForTesting(delay time.Duration, maxAttempts int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.startVerifyDelay, r.startVerifyMaxAttempts = delay, maxAttempts
}

func (r *Registry) startVerifyMaxAttemptsOrDefault() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.startVerifyMaxAttempts > 0 {
		return r.startVerifyMaxAttempts
	}
	return DefaultStartVerifyMaxAttempts
}

// verifyStartAndRenudge watches a freshly nudged agent for the HARD
// started-signal and, if it is still absent after the start-verify window,
// re-delivers a bare submit terminator to flush a paste-buffered kickoff. It
// runs on the initial-nudge goroutine after the kickoff nudge is delivered.
//
// It gates on the strongest signal the agent admits of: the work item leaving
// available/ where that is still the polecat's own act, otherwise the
// READY-COMPOSER signal (mg-c33e). See startedSignal below for the choice, and
// for the cases where it declines outright.
//
// The renudge is a bare CR (a.Nudge("") writes only the provider's
// SubmitTerminator), the payload least likely to corrupt a working agent's
// input, and it is delivered ONLY while the agent is provably unstarted —
// never on a quiescence heuristic (see the package doc) — and, under a provider
// that can read its screen, only into a composer (screen.go).
func (r *Registry) verifyStartAndRenudge(a *Agent) {
	started, reason, ok := r.startedSignal(a)
	if !ok {
		return
	}

	delay := r.startVerifyDelayOrDefault()
	maxAttempts := r.startVerifyMaxAttemptsOrDefault()

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		// Wait out the start window, but abandon at once if the agent exits —
		// there is no PTY to renudge and no work will ever be done.
		select {
		case <-a.done:
			return
		case <-time.After(delay):
		}

		hasStarted, err := started()
		if err != nil {
			// mg state unreadable: inconclusive. Do NOT renudge blind — a stray
			// CR into a working agent is worse than leaving recovery to the stall
			// watcher and the mayor's own unstarted-check. Stop here.
			log.Printf("agent %s: start-verify query for %s failed: %v — skipping auto-renudge",
				a.Name, a.WorkItemID, err)
			return
		}
		if hasStarted {
			return // started — healthy, nothing to do.
		}

		// HARD unstarted-signal. The kickoff nudge did not take. Re-deliver a
		// bare submit terminator (CR) to flush any paste-buffered kickoff
		// without injecting a stray character.
		//
		// Except onto a screen pogo will not answer: a CR there IS an answer
		// (mg-2037). The kickoff was withheld too, so there is nothing to flush.
		if a.heldAtGate("auto-renudge") {
			return
		}
		// And, where the screen can be read, only into a composer. A screen that
		// is still loading may show one by the next attempt.
		if a.enterWithheld("auto-renudge") {
			continue
		}
		switch reason {
		case reasonNoReadyComposer:
			log.Printf("agent %s: still shows no ready composer %s after nudge (attempt %d/%d) — re-delivering submit terminator",
				a.Name, delay, attempt, maxAttempts)
		case reasonClaimPIDNotRestamped:
			log.Printf("agent %s: work item %s claim is still stamped with pogod's own pid %s after "+
				"nudge (attempt %d/%d), so this agent has executed no turn — re-delivering submit terminator",
				a.Name, a.WorkItemID, delay, attempt, maxAttempts)
		default:
			log.Printf("agent %s: work item %s still unclaimed %s after nudge (attempt %d/%d) — re-delivering submit terminator",
				a.Name, a.WorkItemID, delay, attempt, maxAttempts)
		}
		if err := a.Nudge(""); err != nil {
			log.Printf("agent %s: auto-renudge failed: %v", a.Name, err)
			return
		}
		emitAutoRenudge(a, attempt, maxAttempts, reason)
	}
}

// startedSignal picks the started-signal this agent can be watched on and
// returns it with the auto_renudge reason that names it. ok is false when the
// agent cannot be watched at all; the decline has already been reported.
//
// Three signals, strongest first:
//
//   - work_item_unclaimed — the item leaving available/. The strongest signal
//     when it applies: it proves the kickoff nudge was ACCEPTED, not merely that
//     a composer rendered. Since mg-7254 it applies only where pogod did NOT
//     claim at spawn, because otherwise the item leaves available/ before the
//     process exists and the signal is about pogod rather than the polecat.
//   - claim_pid_not_restamped — the claim pid is still pogod's own. Equally hard,
//     and it applies where the arm above cannot: the polecat's step 1 re-stamps
//     the claim to its own pid, so a changed pid is a positive observation of the
//     agent's first protocol action rather than the absence of one. Restored by
//     mg-7d6d and gated on the mechanism existing — see claimrestamp.go, and
//     macguffin mg-bb43 for the `mg reclaim` command it needs.
//   - no_ready_composer — the provider's prompt-ready sentinel has never
//     appeared. Used when there is no work item — which mg-c33e exists to close
//     — and, since mg-7254, for every dispatch pogod claimed for:
//     `--no-worktree` dispatch commonly carries no `--id` (it is optional), and
//     mg-560d proved that gap is load-bearing. Such a spawn's cwd is a
//     brand-new ~/.pogo/agents/<name>/, untrusted, so Claude Code raises the
//     workspace-trust dialog every time; the dialog renders no composer, the
//     ready sentinel never matches, and the kickoff nudge is never delivered.
//     560d measured that a bare CR — precisely what this watcher sends —
//     dismissed that dialog (dialog → composer at t=0.7s, nudge accepted).
//     That has not been true since Claude Code 2.1.270, which highlights
//     "No, exit": the CR now kills the session. Under a provider that can read
//     its screen this arm therefore sends nothing until a composer shows; the
//     dialog is the provider hook's to answer, or a person's.
//
// The fallback is WEAKER than either hard signal, in a specific and nameable
// way: it catches a composer that never rendered, but not the mg-ce61
// paste-buffer wedge, where the composer DID render and WaitForReady latched
// promptReadySeen before this watcher ran. mg-7254 traded that gap for ownership;
// mg-7d6d closed it with the claim-pid arm above, and the fallback is now what a
// claimed-at-spawn dispatch gets only when the re-stamp mechanism is absent. Do
// not read the paragraphs below as a claim that the fallback covers everything a
// hard signal does — it does not, and that is why it is third.
//
// The fallback is a STRUCTURAL observation of the screen, not the
// output-quiescence heuristic the package doc rejects at length. Quiescence
// misreads a CPU-starved harness as ready — it is quiet BECAUSE it is starved.
// "Has a composer ever rendered" does not: a starved process, a loading
// spinner, and the trust dialog all show no composer and so all read correctly
// as unstarted. DefaultNudgeProfile's sentinel comment says as much directly.
// The sighting is latched (Agent.markPromptReady) so a bounded output buffer
// scrolling the marker away cannot flip a working agent back to unstarted.
//
// It still declines, loudly per mg-2437, in three cases — the fix must not
// start renudging what the old early return legitimately covered:
//
//   - no start verifier wired. pogod wires one at startup, so this is a bare
//     registry (unit tests) or a daemon-wide fault; either way nothing on it is
//     watched and renudging on a private signal would misrepresent that.
//   - crew agents. They never carry a work item by design, are long-lived, and
//     are respawned and nudged on their own cycle. This is the same
//     polecat-vs-crew seam reportUnwatched already draws.
//   - no prompt-ready marker declared by the provider. Nothing to observe.
//     Every provider pogo ships declares one today — Codex, long the example
//     here, was measured under mg-86e7 — but the field stays optional in the
//     Provider contract, so this arm still guards a new or out-of-tree provider.
func (r *Registry) startedSignal(a *Agent) (started func() (bool, error), reason string, ok bool) {
	verifier := r.getStartVerifier()
	if verifier == nil {
		reportUnwatched(a, reasonNoStartVerifier)
		return nil, "", false
	}

	// The claim signal is only evidence of a START when the POLECAT is what took
	// the claim. Since mg-7254 pogod claims the work item itself, before the
	// process exists, so for those dispatches "the item left available/" is true
	// from the first instant and says nothing whatever about the agent.
	//
	// This flag is load-bearing in the most dangerous direction: without it the
	// watcher reads pogod's own claim as "started" on every dispatch carrying an
	// --id, concludes there is nothing to recover, and the mg-feb3 auto-renudge
	// silently stops firing — a recovery net that rescued 73 of 75 real polecats,
	// gone with no log line and no event. That is strictly worse than the bug
	// mg-7254 fixed, so it is refused explicitly rather than left to be noticed.
	//
	// The claim signal is kept for dispatches where pogod did NOT take the claim
	// (a fail-open claim, or any caller spawning through Registry.Spawn directly):
	// there the polecat is still the only thing that can claim, so the signal
	// means what it always meant.
	if a.WorkItemID != "" && !a.ClaimedAtSpawn {
		return func() (bool, error) { return verifier(a.WorkItemID) }, reasonWorkItemUnclaimed, true
	}

	// pogod holds the claim, so the claim's EXISTENCE is not evidence — but its
	// PID is. The polecat's step 1 re-stamps the claim to its own pid, so "the
	// claim pid is no longer pogod's" is a hard, positive observation of the
	// agent's own first protocol action (mg-7d6d). This is the arm that catches
	// the mg-ce61 paste-buffer wedge the ready-composer fallback below cannot:
	// there the composer renders and promptReadySeen latches, but no turn runs, so
	// nothing re-stamps.
	//
	// nil verifier means macguffin cannot re-stamp a held claim (macguffin
	// mg-bb43), and therefore that no polecat can satisfy this signal. Falling
	// through is mandatory in that case, not a nicety: gating on a re-stamp no
	// agent can perform would report every healthy polecat unstarted and fire
	// three CRs per dispatch forever. The prompt step and this verifier are wired
	// off one capability probe so they can only ever be on together.
	if a.WorkItemID != "" && a.ClaimedAtSpawn {
		if restamped := r.getClaimRestampVerifier(); restamped != nil {
			return func() (bool, error) { return restamped(a.WorkItemID) }, reasonClaimPIDNotRestamped, true
		}
	}

	if a.Type != TypePolecat || !a.hasReadySignal() {
		reportUnwatched(a, reasonNoReadySignal)
		return nil, "", false
	}

	// Falling back to the ready-composer signal. Be exact about what that costs,
	// because the two ways of arriving here have different remedies and because
	// the fallback is WEAKER than either hard signal in a specific, nameable way:
	// it catches a harness whose composer never rendered, but not the
	// paste-buffered-CR wedge of mg-ce61 — there the composer DID render, so
	// WaitForReady latched promptReadySeen before this watcher ran and the signal
	// reports "started" for an agent that never acted.
	//
	// A claimed-at-spawn dispatch reaches this line ONLY when the claim-pid
	// re-stamp is unavailable, which today means an mg without `mg reclaim`
	// (macguffin mg-bb43). That is the one remaining shape of the mg-7254 gap, and
	// it is a deployment state with a named remedy — install a macguffin that can
	// re-stamp and restart pogod — rather than a design hole, which is what it was
	// before mg-7d6d. The log line below says so, at the dispatch that is losing
	// the signal, because the whole history of this seam is that the absence of a
	// recovery net is silent.
	if a.ClaimedAtSpawn {
		log.Printf("agent %s: pogod holds the claim on %s from spawn (mg-7254) AND this mg cannot "+
			"re-stamp a held claim's pid (mg-7d6d), so neither hard started-signal applies — "+
			"start-verification falls back to the WEAKER ready-composer signal: a composer that "+
			"never renders draws a recovery CR, but a paste-buffered kickoff (mg-ce61) will not, "+
			"because the composer rendered before the nudge was absorbed. Install a macguffin with "+
			"`mg %s` (macguffin mg-bb43) and restart pogod to restore the hard signal",
			a.Name, a.WorkItemID, MGReclaimSubcommand)
	} else {
		log.Printf("agent %s: no work item id — start-verification falls back to the ready-composer signal "+
			"(a screen that never renders a composer draws a recovery CR); re-dispatch with --id <work-item> for the stronger claim signal",
			a.Name)
	}
	return func() (bool, error) { return a.sawPromptReady(), nil }, reasonNoReadyComposer, true
}

// Decline reasons reported by reportUnwatched, recorded as the `reason` detail
// on the agent_unwatched event so an operator can tell a per-dispatch gap ("this
// spawn had no --id") from a daemon-wide one ("nothing is wired to recover any
// spawn").
const (
	// reasonNoReadySignal: nothing observable to gate on. Since mg-c33e a
	// missing work item alone is no longer a decline — the ready-composer
	// fallback covers it — so this fires only when the provider declares no
	// prompt-ready marker either (or the agent is crew, where the report is a
	// no-op by design).
	reasonNoReadySignal   = "no_ready_signal"
	reasonNoStartVerifier = "no_start_verifier"
)

// auto_renudge reasons, naming which started-signal reported the agent
// unstarted. See Registry.startedSignal.
const (
	reasonWorkItemUnclaimed = "work_item_unclaimed"
	// reasonClaimPIDNotRestamped: the work item's claim is still stamped with
	// pogod's own pid, so the polecat has not taken its first protocol action
	// (mg-7d6d). Distinct from work_item_unclaimed on purpose — that one means
	// "nobody owns this item", this one means "pogod owns it and the worker has
	// not touched it", which are different states with different remedies.
	reasonClaimPIDNotRestamped = "claim_pid_not_restamped"
	reasonNoReadyComposer      = "no_ready_composer"
)

// reportUnwatched announces that a freshly spawned POLECAT will get no
// start-verification at all — mg-2437, narrowed by mg-c33e.
//
// The gap mg-2437 made visible: `--no-worktree` in-place dispatch is exactly
// the shape documented as commonly carrying no work item, and `--id` is
// optional (cmd/pogo/main.go). Such a spawn got no started-verifier — not a
// degraded one, a structurally absent one — and nothing said so. mg-2437 made
// that audible but left the hole open, and mg-560d then proved the hole was
// load-bearing for the drellem2/macguffin#25 hang.
//
// mg-c33e CLOSED it: a no-work-item polecat is now watched on the
// ready-composer fallback (see startedSignal), so this report no longer fires
// for the mere absence of `--id`. What remains is the honest residue — a
// verifier-less daemon, or a provider that declares no prompt-ready marker at
// all. Those really do have nothing to gate on, and saying so is still the
// point. Same loud-decline shape as the prompt-sync decline in mg-f86c.
//
// It reports through BOTH a log line and an event on purpose: this package's own
// history is that a per-spawn log line alone stayed invisible for the entire #76
// sentinel episode (mg-ce4c), which is why the renudge emits an event too. A
// recovery net that is structurally absent warrants at least that much.
//
// Crew agents are deliberately exempt. They never carry a work item by design
// and are long-lived, respawned and nudged on their own cycle — alarming on
// every crew spawn would be noise that trains an operator to skip the line that
// matters.
func reportUnwatched(a *Agent, reason string) {
	if a.Type != TypePolecat {
		return
	}

	switch reason {
	case reasonNoStartVerifier:
		log.Printf("agent %s: UNWATCHED — no start verifier is wired, so no spawn on this daemon gets start-verification or auto-renudge; a failure to start will NOT be automatically recovered",
			a.Name)
	default:
		log.Printf("agent %s: UNWATCHED — no work item id AND this provider declares no prompt-ready marker, so neither the claim signal nor the ready-composer fallback can gate on anything; NO auto-renudge will recover a failed start; re-dispatch with --id <work-item> to get start-verification",
			a.Name)
	}

	events.Emit(context.Background(), events.Event{
		EventType: "agent_unwatched",
		Agent:     "pogod",
		Details: map[string]any{
			"to":     a.eventAgent(),
			"reason": reason,
		},
	})
}

// emitAutoRenudge records an auto_renudge event for one post-spawn recovery
// keystroke, so a spawn wave that needed re-nudging is visible in the event log
// (a per-spawn log line alone was invisible for the whole #76 sentinel episode —
// see mg-ce4c). Best-effort: events.Emit never propagates errors.
func emitAutoRenudge(a *Agent, attempt, maxAttempts int, reason string) {
	events.Emit(context.Background(), events.Event{
		EventType: "auto_renudge",
		Agent:     "pogod",
		Details: map[string]any{
			"to": a.eventAgent(),
			// Present but empty on the ready-composer path — the absence of a
			// work item is the whole reason that path exists (mg-c33e).
			"work_item_id": a.WorkItemID,
			"attempt":      attempt,
			"max_attempts": maxAttempts,
			"reason":       reason,
		},
	})
}
