package main

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/alerts"
	"github.com/drellem2/pogo/internal/claude"
)

// notifyEarlyExit tells the coordinator that a polecat died during its cold
// start (agent.EarlyExit). It is the reader-facing half of mg-c1e2 part 3; the
// agent_early_exit event is the durable half.
//
// Mail rather than an event alone because of who has to act. By the time the
// harness dies, the dispatcher has already been told the spawn succeeded, the
// work item reads claimed, and the worktree is being reaped — so from the
// coordinator's chair this polecat looks like one that is working. Nobody
// re-dispatches an item that looks owned, and nobody reads events.log to find
// out it is not. drellem2/pogo#177 lived exactly there.
//
// Best-effort: a failed send is logged and nothing else, because the exit
// handler it runs in must still clean up.
func notifyEarlyExit(name, workItemID, coordinator string, e agent.EarlyExit,
	mail func(to, from, subject, body string) error) {
	log.Printf("agent %s: EARLY EXIT %s after spawn (exit %d, composer seen: %v) — "+
		"the polecat died during its cold start", name, e.After.Round(100*time.Millisecond), e.ExitCode, e.ComposerSeen)
	if coordinator == "" || mail == nil {
		return
	}
	subject, body := earlyExitNotice(name, workItemID, e)
	if err := alerts.Mail(alerts.AgentEarlyExit, mail, coordinator, "pogod", subject, body); err != nil {
		log.Printf("agent %s: early-exit notice to %s failed: %v", name, coordinator, err)
	}
}

// earlyExitNotice renders the coordinator mail. Pure, so its wording can be
// tested without a mail transport.
func earlyExitNotice(name, workItemID string, e agent.EarlyExit) (subject, body string) {
	item := workItemID
	if item == "" {
		item = "(no work item)"
	}
	subject = fmt.Sprintf("Polecat %s died %s after spawn — %s has no worker",
		name, e.After.Round(100*time.Millisecond), item)

	var b strings.Builder
	fmt.Fprintf(&b, "Polecat %s exited %s after it was spawned (exit status %d), before it finished its cold start. Nobody asked it to stop.\n\n",
		name, e.After.Round(100*time.Millisecond), e.ExitCode)
	if workItemID != "" {
		fmt.Fprintf(&b, "Its spawn was reported OK and %s still reads claimed, but no agent is working it: the worktree has been cleaned up with the process. Treat the dispatch as failed.\n\n", workItemID)
	}
	if e.Gate != "" {
		fmt.Fprintf(&b, "It exited while stopped at Claude Code's %q screen, which was never answered Yes. Remedy: %s.\n\n", e.Gate, gateRemedy(e.Gate))
	} else if !e.ComposerSeen {
		b.WriteString("The harness never showed a ready composer, so it died before it could take a prompt. A trust dialog answered the wrong way looks like this (drellem2/pogo#177); a trust_dialog_refused event at the same time confirms it.\n\n")
	}
	if e.LastOutput != "" {
		fmt.Fprintf(&b, "Last output:\n%s\n", strings.TrimSpace(e.LastOutput))
	}
	return subject, b.String()
}

// gateRemedy is the operator's way past a pre-composer gate.
func gateRemedy(gate string) string {
	switch gate {
	case claude.TrustDialogGateName:
		return claude.TrustDialogRemedy
	case claude.HomeFolderGateName:
		return claude.HomeFolderRemedy
	case claude.APIKeyGateName:
		return claude.APIKeyApprovalRemedy
	}
	return "answer it with `pogo agent attach`"
}

// notifyGateHeld tells the coordinator that an agent is alive but stopped at a
// screen pogo will not answer (agent.SetOnGateHeld). Best-effort, like
// notifyEarlyExit, and mailed for the same reason: from everywhere else this
// agent looks like one that is working.
func notifyGateHeld(a *agent.Agent, gate, coordinator string, mail func(to, from, subject, body string) error) {
	log.Printf("agent %s: HELD at %q; no prompt was delivered. Remedy: %s", a.Name, gate, gateRemedy(gate))
	if coordinator == "" || mail == nil {
		return
	}
	dir := a.SourceRepo
	if dir == "" {
		dir = a.Dir
	}
	subject, body := gateHeldNotice(a.Name, a.WorkItemID, gate, dir, a.GateScreen())
	if err := alerts.Mail(alerts.AgentHeldAtGate, mail, coordinator, "pogod", subject, body); err != nil {
		log.Printf("agent %s: held-at-gate notice to %s failed: %v", a.Name, coordinator, err)
	}
}

// gateHeldNotice renders the coordinator mail. Pure, for the same reason as
// earlyExitNotice.
func gateHeldNotice(name, workItemID, gate, dir, screen string) (subject, body string) {
	subject = fmt.Sprintf("Agent %s is stuck at the %s — a human must answer it", name, gate)
	var b strings.Builder
	fmt.Fprintf(&b, "Agent %s is running but has done nothing: Claude Code is stopped at its %q screen, and pogo does not answer it. Its kickoff prompt was withheld, because typing there would have picked the highlighted row.\n\n", name, gate)
	if workItemID != "" {
		fmt.Fprintf(&b, "%s reads claimed, but nobody is working it. Treat the dispatch as failed.\n\n", workItemID)
	}
	fmt.Fprintf(&b, "Remedy: %s.\nDirectory: %s\nFree the slot with: pogo agent stop %s\n"+
		"Answering it through `pogo agent attach` works too, but the kickoff is not sent again by itself.\n", gateRemedy(gate), dir, name)
	if screen != "" {
		fmt.Fprintf(&b, "\nOn screen:\n%s\n", strings.TrimSpace(screen))
	}
	return subject, b.String()
}
