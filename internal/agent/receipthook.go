package agent

// Installation of the harness-side half of the submission receipt.
//
// pogod cannot observe a prompt being submitted; only the harness can. So the
// harness is asked to say so — a hook it runs on every submitted prompt, whose
// whole job is to append one line to this agent's receipt file. The pogod side
// then reads a number instead of guessing from quiescence.
//
// Every step here is allowed to fail into "no receipt signal", which switches
// confirmed delivery back to the pre-existing wait-idle behaviour for that
// agent. That is deliberate: a half-installed hook must degrade to what pogo
// did yesterday, never to an escalation firing against an agent whose silence
// means nothing.

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// receiptInstall is what installReceiptHook hands back to a spawn.
type receiptInstall struct {
	// file is the receipt file the hook appends to, or "" when this agent has
	// no receipt signal at all.
	file string
	// loaded is non-empty for an argv-carried hook (Provider.SubmitReceiptArgs):
	// the marker the harness creates once the hook has loaded. The receipt
	// counts only once it exists. Empty means the receipt counts from spawn.
	loaded string
	// command is the command to exec: the input command, plus the hook's argv
	// when the provider carries its hook on the command line.
	command []string
	// args is exactly what was inserted into command (nil when nothing was).
	// The agent keeps it so a restart can take it back out before deciding
	// afresh: a restart re-execs the command its spawn built.
	args []string
}

// installReceiptHook asks the provider to install its prompt-submission hook
// and returns the receipt file the hook will write to, or "" when no signal is
// available (no provider, no hook for this provider, no resolvable pogo binary,
// or the install failed).
//
// A provider with SubmitReceiptHook installs into the agent's working
// directory. A provider with SubmitReceiptArgs installs into a pogo-owned
// location and returns argv, which is inserted after the harness binary in the
// returned command. command is never mutated.
//
// A returned path is also RESET: any receipt left by a previous agent of the
// same name is removed, so the count a nudge compares against belongs to the
// live process.
func installReceiptHook(p *Provider, name, dir string, command []string) receiptInstall {
	out := receiptInstall{command: command}
	if p == nil || name == "" || (p.SubmitReceiptHook == nil && p.SubmitReceiptArgs == nil) {
		return out
	}

	// An argv-carried hook rides on the harness's own command line. A command
	// that does not run the harness binary directly (a wrapper script, a test
	// stand-in) gives the flag nowhere to go. Say so rather than guess.
	viaArgs := p.SubmitReceiptHook == nil
	if viaArgs && (len(command) == 0 || filepath.Base(command[0]) != p.Binary) {
		log.Printf("agent %s: command does not run %s directly, so the %s submission-receipt "+
			"hook cannot be passed on its command line (nudges fall back to wait-idle delivery)",
			name, p.Binary, p.ID)
		return out
	}

	// No binary to run means the hook would be installed and never fire, and a
	// hook that never fires is indistinguishable on disk from a message that
	// was dropped. Refuse to install rather than manufacture a signal that
	// lies in exactly the direction that causes a duplicate resend.
	bin := pogoBinaryPath()
	if bin == "" {
		log.Printf("agent %s: no pogo binary on PATH; skipping submission-receipt hook "+
			"(nudges fall back to wait-idle delivery)", name)
		return out
	}

	receipt := SubmitReceiptPath(name)
	if err := ResetReceipt(receipt); err != nil {
		log.Printf("agent %s: could not reset submission receipt %s: %v "+
			"(nudges fall back to wait-idle delivery)", name, receipt, err)
		return out
	}

	if !viaArgs {
		if err := p.SubmitReceiptHook(dir, bin+" hook prompt-submit"); err != nil {
			log.Printf("agent %s: could not install submission-receipt hook: %v "+
				"(nudges fall back to wait-idle delivery)", name, err)
			return out
		}
		out.file = receipt
		return out
	}

	args, err := p.SubmitReceiptArgs(command[0], []string{bin, "hook", "prompt-submit"})
	if err != nil {
		log.Printf("agent %s: could not install submission-receipt hook: %v "+
			"(nudges fall back to wait-idle delivery)", name, err)
		return out
	}
	out.file = receipt
	out.loaded = SubmitReceiptLoadedPath(name)
	out.command = insertHookArgs(command, args)
	out.args = append([]string(nil), args...)
	return out
}

// prewarmReceiptHook runs the provider's argv-carried hook preparation once,
// for its side effect alone, so that the installReceiptHook a spawn makes
// under Registry.mu is fast (mg-c8aa0). For pi that preparation is the
// extension preflight, which runs pi itself and can take up to its bound;
// pi caches the verdict, so the locked call that follows reads it instead of
// running pi again. The result is discarded: the locked call decides, and
// logs, exactly as before.
//
// It does only what installReceiptHook's argv path would do before touching
// per-agent state, and nothing that is keyed by agent name: the receipt reset
// stays under the lock, where it cannot race a live agent of the same name.
func prewarmReceiptHook(p *Provider, command []string) {
	if p == nil || p.SubmitReceiptHook != nil || p.SubmitReceiptArgs == nil {
		return
	}
	if len(command) == 0 || filepath.Base(command[0]) != p.Binary {
		return
	}
	bin := pogoBinaryPath()
	if bin == "" {
		return
	}
	_, _ = p.SubmitReceiptArgs(command[0], []string{bin, "hook", "prompt-submit"})
}

// removeHookArgs returns command without args directly after the binary, the
// position insertHookArgs puts them. A command that does not carry them there
// is returned as a copy, unchanged.
//
// A restart calls it with the args its spawn inserted BEFORE asking the
// provider again. Without it a restart would re-exec a hook flag the provider
// now refuses — pi upgraded to a binary that fails the preflight, or the hook
// switched off — and for pi a flag it cannot load stops the harness starting,
// so a restart_on_crash agent would crash-loop on the very case the refusal
// exists to prevent.
func removeHookArgs(command, args []string) []string {
	if len(args) == 0 || len(command) < 1+len(args) {
		return append([]string(nil), command...)
	}
	for i, a := range args {
		if command[1+i] != a {
			return append([]string(nil), command...)
		}
	}
	out := make([]string, 0, len(command)-len(args))
	out = append(out, command[0])
	return append(out, command[1+len(args):]...)
}

// insertHookArgs returns command with args inserted directly after the binary.
// It is idempotent: a command that already carries args there (a restart
// re-execs the command its first spawn built) is returned as a copy, unchanged.
func insertHookArgs(command, args []string) []string {
	if len(args) == 0 || len(command) == 0 {
		return append([]string(nil), command...)
	}
	if len(command) >= 1+len(args) {
		same := true
		for i, a := range args {
			if command[1+i] != a {
				same = false
				break
			}
		}
		if same {
			return append([]string(nil), command...)
		}
	}
	out := make([]string, 0, len(command)+len(args))
	out = append(out, command[0])
	out = append(out, args...)
	return append(out, command[1:]...)
}

// receiptLoadTimeout bounds the startup check of an argv-carried receipt
// hook. pi renders in ~1.5s, but its first-ever run downloads helper binaries
// before the session starts, so the bound is generous. It only decides when
// the check gives up and says so in the log: a marker that appears later still
// turns the receipt signal on (hasReceiptSignal reads it directly).
var receiptLoadTimeout = 60 * time.Second

// startReceiptLoadCheck is the startup check for an argv-carried receipt hook
// (pi's -e extension, drellem2/pogo#294). It waits for the harness to create
// the loaded marker and logs the verdict either way, so "this pi agent's
// nudges are confirmed" and "this one fell back to wait-idle" are both written
// down. A no-op for an agent with no receipt or a settings-file hook.
func (a *Agent) startReceiptLoadCheck() {
	if a.receiptFile == "" || a.receiptLoaded == "" {
		return
	}
	a.GoSafe("agent.receiptLoadCheck", func() {
		deadline := time.Now().Add(receiptLoadTimeout)
		for {
			if a.hasReceiptSignal() {
				log.Printf("agent %s: submission-receipt hook loaded (%s); nudges are confirmed by receipt",
					a.Name, a.receiptLoaded)
				return
			}
			if !time.Now().Before(deadline) {
				log.Printf("agent %s: submission-receipt hook did not report loading within %s "+
					"(no %s): the harness may be too old or its extension API may have changed. "+
					"Nudges fall back to wait-idle delivery", a.Name, receiptLoadTimeout, a.receiptLoaded)
				return
			}
			select {
			case <-a.done:
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
	})
}

// pogoBinaryPath resolves the `pogo` CLI the harness hook will invoke.
//
// The sibling of the running executable is preferred over PATH: pogod and pogo
// ship and are installed together, so a daemon running from a build directory
// must hand its agents that build's pogo, not whatever an older install left on
// PATH. Returns "" when neither can be found.
func pogoBinaryPath() string {
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "pogo")
		if fi, err := os.Stat(sibling); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return sibling
		}
	}
	if path, err := exec.LookPath("pogo"); err == nil {
		return path
	}
	return ""
}

// installMailRecipientHook asks the provider to install the dead-recipient
// warning hook into the agent's working directory.
//
// It is separate from installReceiptHook, and fails independently, because the
// two hooks buy different things: a missing receipt downgrades nudge delivery
// to wait-idle, and a missing mail warning returns sends to the pre-mg-d924
// behaviour. Neither is a reason to fail a spawn, and neither is a reason to
// skip the other.
//
// IT IS SILENT ABOUT ITS OWN ABSENCE, and that is the one property worth
// stating out loud. An agent whose hook did not install sends mail exactly as
// it did before — successfully, with no warning — which is indistinguishable
// from an agent whose every recipient was running. That is the same shape as
// the defect this hook exists to fix, one level up. The log line below is the
// only place the difference is recorded, so it names the consequence rather
// than just the error.
func installMailRecipientHook(p *Provider, name, dir string) {
	if p == nil || p.MailRecipientHook == nil || name == "" || dir == "" {
		return
	}
	bin := pogoBinaryPath()
	if bin == "" {
		log.Printf("agent %s: no pogo binary on PATH; skipping mail-recipient hook "+
			"(mail to a stopped agent will report Delivered with no warning)", name)
		return
	}
	if err := p.MailRecipientHook(dir, bin+" hook mail-recipient"); err != nil {
		log.Printf("agent %s: could not install mail-recipient hook: %v "+
			"(mail to a stopped agent will report Delivered with no warning)", name, err)
	}
}

// seedHarnessProfile runs the provider's ProfileSeedHook for one spawn or
// restart. It runs only when command runs the provider's own binary, and a
// failure never fails the spawn (see Provider.ProfileSeedHook).
func seedHarnessProfile(p *Provider, name string, command, env []string) {
	if p == nil || p.ProfileSeedHook == nil || len(command) == 0 {
		return
	}
	if filepath.Base(command[0]) != p.Binary {
		return
	}
	if err := p.ProfileSeedHook(env); err != nil {
		log.Printf("agent %s: could not seed %s first-run state: %v "+
			"(the agent may stop on a first-run screen such as the theme picker)",
			name, p.ID, err)
	}
}
