package agent

import (
	"context"
	"log"

	"github.com/drellem2/pogo/internal/events"
	"github.com/drellem2/pogo/internal/mailbox"
)

// Spawn-time mailbox registration (mg-7dc1).
//
// THE DEFECT. Until mg-d639, `mg mail send` filed mail for any name at all: a
// mailbox came into being on first delivery. Nothing ever had to provision a
// polecat's inbox, so nothing did — and because the first sender created it,
// the omission was invisible. mg-d639 made an unknown recipient a refusal
// (no_such_mailbox, exit 3). That is the right fix, and it exposed what had been
// leaning on the old behaviour: a freshly spawned polecat is not addressable by
// anybody.
//
// This was not a corner case. On 2026-08-07 pm-pogo checked every recent
// directory under ~/.pogo/polecats against the registered-mailbox list (1,261
// boxes, so the instrument was live): 10 of the 12 most recent polecats had NO
// mailbox under any name. The two that did were the two someone had already
// tripped over and repaired with --create that same evening — so the population
// was effectively 12 of 12. Both name forms were absent, the agent name AND the
// work-item id, which rules out a naming mismatch: the box did not exist until a
// sender happened to create one.
//
// Mail is the review-loop transport on the gh-issue track (mg-4f8c), so this is
// a dispatch-visible failure rather than a test-harness annoyance. Three
// instances surfaced within 20 minutes of mg-d639 landing only because three
// people happened to mail three polecats; the other nine were never written to
// and so never complained.
//
// WHY REGISTRATION AND NOT --create AT THE CALLSITES. `mg mail send --create`
// would make each of those sends succeed, and it is the wrong fix twice over.
// It puts --create on the very callsites whose typos mg-d639 exists to catch,
// restoring phantom mailboxes under a new name; and it still leaves every
// polecat unreachable to any caller a sweep missed. Registering at spawn keeps
// --create what mg-d639 intended — a rare, deliberate act for a genuinely new
// correspondent — so that a refusal means "you typed the name wrong" instead of
// "this recipient was never provisioned". Ruling: pm-pogo, 2026-08-07.
//
// WHICH BOXES. Both of them, and NOT by writing the list down twice. A polecat's
// mail can be in its agent name or its work-item id, because which one holds it
// is a property of the sender rather than of the polecat (mg-4f8c). The set
// comes from mailbox.PolecatBoxes (see polecatMailboxes), the same function the
// stranded-mail sweep reads, so a box is provisioned exactly when it is watched.
//
// NOT ONLY POLECATS (mg-d2342). A crew agent's box is registered on every start
// (registerCrewMailbox, from fireOnStart), and pogod registers the boxes its own
// notices go to at boot (RegisterNoticeMailboxes). Before that, a fresh install
// had no mailbox at all: mail to the coordinator was refused, and so were
// pogod's notices to it and to the escalation box.

// MailboxRegistrar provisions an agent's mg mailbox so mail can be addressed to
// it before anyone has mailed it.
//
// pogod backs this with `mg mail register` (client.RegisterMGMailbox). A nil
// registrar makes spawn skip provisioning — a bare registry in tests, or a
// daemon on a host with no macguffin — which is the pre-mg-7dc1 behaviour and
// leaves the polecat running but unaddressable until some sender passes
// --create.
//
// Teardown is deliberately NOT part of this interface, and the asymmetry is
// intentional rather than an omission. A mailbox outlives the process it was
// provisioned for: mail sent to a polecat that has since exited is not garbage,
// it is the record of what its correspondents asked for, and check-strandedmail
// exists to find exactly that. Deleting the box at reap would destroy it. An
// empty Maildir costs three directories.
type MailboxRegistrar interface {
	// RegisterMailbox creates the named mailbox if it does not exist. It MUST be
	// idempotent — spawn calls it unconditionally — and a name carrying an `mg-`
	// prefix must land in the same box as the bare form, because callers on
	// either side of this interface use both spellings.
	RegisterMailbox(name string) error
}

// SetMailboxRegistrar installs the adapter used to provision agents' mailboxes.
// Call once at startup, before any agent is started and before
// RegisterNoticeMailboxes. A nil registrar disables provisioning.
func (r *Registry) SetMailboxRegistrar(m MailboxRegistrar) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mailboxRegistrar = m
}

func (r *Registry) getMailboxRegistrar() MailboxRegistrar {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.mailboxRegistrar
}

// polecatMailboxes returns every mailbox that must exist for a polecat to be
// reachable. It is mailbox.PolecatBoxes, and deliberately not a second
// derivation: until mg-aa74 this set was read back out of the polecat's
// mail-check nudge so provisioning and polling agreed by construction. The
// nudge is gone (wakewatch points at mail on arrival instead), so the shared
// function is now what keeps provisioning, wakewatch's recipient resolution and
// the stranded-mail sweep naming the same boxes. Two components answering
// "where does this agent's mail live?" independently is how mg-aa96 and
// mg-4f8c happened.
func polecatMailboxes(agentName, workItemID string) []string {
	return mailbox.PolecatBoxes(agentName, workItemID)
}

// registerPolecatMailboxes provisions the mailboxes a freshly spawned polecat
// must be reachable at.
//
// NON-FATAL to the spawn: the polecat is
// already running, and killing a live worker over an unprovisioned inbox trades
// a reachability problem for a lost work item. But not silent either — an
// unaddressable polecat is the exact failure this ticket is about, and it
// presents as everything looking healthy from both ends (mg-4f8c's four vanished
// mails, both agents correctly reported fine). Every drop emits
// mailbox_register_failed so the condition is recoverable from events.log
// instead of from somebody happening to mail the polecat.
//
// Each box is registered independently rather than stopping at the first error:
// they are separate names and one failing tells us nothing about the other, so
// giving up early would leave a box unprovisioned that would have registered
// fine.
func (r *Registry) registerPolecatMailboxes(agentName, workItemID string) {
	r.registerMailboxes("polecat "+agentName, agentName, polecatMailboxes(agentName, workItemID))
}

// registerCrewMailbox provisions the one box a crew agent is mailed at: its
// name. fireOnStart calls it, so every path that starts a crew agent (autostart,
// `pogo agent start`, wake, a restart) goes through it, the coordinator's
// included. The name needs no check here: Spawn has already refused an invalid
// one. Non-fatal, like the polecat case: the agent is already running.
func (r *Registry) registerCrewMailbox(a *Agent) {
	r.registerMailboxes("crew agent "+a.Name, a.Name, []string{a.Name})
}

// RegisterNoticeMailboxes provisions the boxes pogod itself writes to: the
// configured coordinator and the escalation box. pogod calls it once at boot,
// before its first notice can go out, because a notice can precede the first
// crew start and nothing ever starts an agent for the escalation box.
//
// A name that is not a valid agent name is logged and skipped. It is a config
// mistake, and registering it would create a mailbox nobody reads and make mail
// to the mistake look delivered.
func (r *Registry) RegisterNoticeMailboxes(names ...string) {
	const owner = "pogod"
	var boxes []string
	for _, name := range names {
		if err := ValidateAgentName(name); err != nil {
			log.Printf("%s: mailbox %q not registered: %v", owner, name, err)
			r.reportMailboxRegisterFailed(owner, name, "invalid_name: "+err.Error())
			continue
		}
		boxes = append(boxes, name)
	}
	r.registerMailboxes(owner, owner, boxes)
}

// registerMailboxes registers each box and reports each failure. who is the
// log prefix; agentName is the event's agent.
func (r *Registry) registerMailboxes(who, agentName string, boxes []string) {
	reg := r.getMailboxRegistrar()
	if reg == nil {
		for _, box := range boxes {
			r.reportMailboxRegisterFailed(agentName, box, "nil_registrar")
		}
		return
	}
	for _, box := range boxes {
		if err := reg.RegisterMailbox(box); err != nil {
			log.Printf("%s: mailbox %q registration failed: %v", who, box, err)
			r.reportMailboxRegisterFailed(agentName, box, "register_error: "+err.Error())
		}
	}
}

// reportMailboxRegisterFailed records that a mailbox could not be
// provisioned. It emits straight to the event log rather than going through a
// settable reporter: there is nothing here that pogod wires late, so a reporter
// that survives a scheduler which never loaded (mg-6fe0's indirection, retired
// with the spawn-time mail-check in mg-aa74) would buy nothing.
func (r *Registry) reportMailboxRegisterFailed(agentName, box, reason string) {
	events.Emit(context.Background(), events.Event{
		EventType: "mailbox_register_failed",
		Agent:     agentName,
		Details: map[string]any{
			"mailbox": box,
			"reason":  reason,
		},
	})
}
