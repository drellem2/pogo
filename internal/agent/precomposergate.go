package agent

import (
	"context"
	"log"

	"github.com/drellem2/pogo/internal/events"
)

// A pre-composer gate is a screen a harness draws BEFORE its composer that pogo
// has recognised and deliberately will not answer, because the answer is the
// operator's to give. The first one is Claude Code's "Detected a custom API
// key" prompt (mg-2037, internal/claude/apikeygate.go): its rows are two
// billing choices, and "No (recommended)" is highlighted. The second is the
// workspace-trust dialog for as long as it is unanswered (mg-6afd8): the hook
// does answer that one, but only when it recognises the rows, and until then an
// Enter typed blind confirms "No, exit" and kills the harness.
//
// There are two ways in, and both are needed. The provider hook that recognises
// such a screen holds the gate here as soon as it sees it. And
// Provider.PreComposerGate is asked about the screen at the moment a keystroke
// is about to be typed, which covers what a poll loop cannot: a dialog drawn
// between the hook's last tick and the nudge's deadline (the two budgets are
// equal), one drawn after the hook gave up, and a respawn, which runs no
// PostSpawnHook at all.
//
// The agent package's own blind keystrokes stand down while a gate is held:
//
//   - the initial nudge's deadline path normally types the kickoff
//     "best-effort" into whatever is on screen. On the API-key prompt that CR
//     selects "No" and Claude Code records the key as REJECTED for good —
//     measured on 2.1.283 in a sandbox HOME (mg-2037) — so a pogo spawn would
//     answer the operator's billing question for them, lose the kickoff, and
//     leave the agent at "Not logged in";
//   - the start-verify renudge's bare CR would do the same;
//   - so would any later wait-idle or confirmed nudge, a mail pointer above all:
//     an agent that now survives at the dialog is one those can reach. Only an
//     explicit immediate-mode nudge still types, because that is how a human
//     deliberately answers a screen from outside;
//   - and neither the sentinel-drift detector nor its page should hear about a
//     composer that was held back by a known screen: the sentinel is fine.
//
// A held gate is sticky until the provider hook answers it
// (ReleasePreComposerGate) or the composer is seen. A human who answers it
// through `pogo agent attach` gets the composer, and the next nudge (or a
// respawn) delivers normally; the gate only suppresses the blind deliveries
// made while the composer was never seen.

// HoldAtPreComposerGate records that the harness is parked on the named gate.
// The first gate named wins; later calls are ignored while it is held.
func (a *Agent) HoldAtPreComposerGate(gate string) {
	if gate == "" {
		return
	}
	if !a.preComposerGate.CompareAndSwap(nil, gate) {
		a.preComposerGate.CompareAndSwap("", gate)
	}
}

// ReleasePreComposerGate records that the provider hook has answered the named
// gate, so ordinary delivery resumes. It is remembered, because the answered
// screen's text stays in the output ring and Provider.PreComposerGate would
// otherwise go on recognising it. A different gate being held is untouched.
func (a *Agent) ReleasePreComposerGate(gate string) {
	a.answeredGate.Store(gate)
	a.preComposerGate.CompareAndSwap(gate, "")
}

// PreComposerGate returns the gate this agent was held at, or "".
func (a *Agent) PreComposerGate() string {
	if g, ok := a.preComposerGate.Load().(string); ok {
		return g
	}
	return ""
}

// HeldGate returns the gate the harness is parked on right now, or "": a gate
// was held by the hook, or is recognised on the screen, and no composer has
// ever been seen.
func (a *Agent) HeldGate() string {
	if a.promptReadySeen.Load() {
		return ""
	}
	gate := a.PreComposerGate()
	if gate == "" && a.provider != nil && a.provider.PreComposerGate != nil {
		gate = a.provider.PreComposerGate(a.outputBuf.Last(a.outputBuf.Len()))
		if answered, _ := a.answeredGate.Load().(string); gate == answered {
			return ""
		}
	}
	if gate == "" || a.sawPromptReady() {
		return ""
	}
	return gate
}

// heldAtGate reports whether a blind delivery must stand down, and logs why, so
// a withheld keystroke is never silent.
func (a *Agent) heldAtGate(what string) bool {
	gate := a.BlockingScreen()
	if gate == "" {
		return false
	}
	log.Printf("agent %s: harness is parked on the %q screen, which pogo does not answer — %s withheld; "+
		"answer it via `pogo agent attach %s` (or fix the cause and respawn)", a.Name, gate, what, a.Name)
	return true
}

// SetOnGateHeld sets the callback invoked, at most once per process, when an
// agent's kickoff was withheld because its harness is parked on a pre-composer
// gate. pogod uses it to tell the coordinator.
func (r *Registry) SetOnGateHeld(fn func(a *Agent, gate string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onGateHeld = fn
}

// reportHeldGate surfaces an agent left parked on a gate: an agent_held_at_gate
// event and the onGateHeld callback. Without it the agent reads as a running
// worker that owns its item, and will do so forever — withholding the keystroke
// also removed the exit that used to end it (mg-6afd8). An agent that has
// already exited is agent_early_exit's to report.
func (r *Registry) reportHeldGate(a *Agent) {
	select {
	case <-a.done:
		return
	default:
	}
	gate := a.HeldGate()
	if gate == "" || !a.gateReported.CompareAndSwap(false, true) {
		return
	}
	events.Emit(context.Background(), events.Event{
		EventType:  "agent_held_at_gate",
		Agent:      a.eventAgent(),
		WorkItemID: a.WorkItemID,
		Repo:       a.SourceRepo,
		Details: map[string]any{
			"gate":        gate,
			"provider":    a.ProviderID(),
			"last_output": a.GateScreen(),
		},
	})
	r.mu.RLock()
	cb := r.onGateHeld
	r.mu.RUnlock()
	if cb != nil {
		a.Safely("registry.onGateHeld", func() { cb(a, gate) })
	}
}

// GateScreen is the ANSI-stripped tail of the PTY, enough to show a dialog's
// rows to whoever has to answer it.
func (a *Agent) GateScreen() string {
	return string(StripANSI(a.outputBuf.Last(512)))
}
