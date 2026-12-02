// pogo submission-receipt extension for pi (drellem2/pogo#294).
//
// pogod writes this file under $POGO_HOME and loads it with `pi -e <path>`. It
// is never written into an agent's working directory, and nobody installs it
// by hand. It does two things, and nothing else:
//
//  1. On session_start it writes "$POGO_SUBMIT_RECEIPT.loaded". That marker is
//     pogod's startup check. Until it exists, pogod treats this agent as having
//     no receipt signal and nudges it with wait-idle, as it did before the hook
//     existed. An old pi, or a pi whose extension API has drifted, never writes
//     the marker, so it stays on wait-idle.
//  2. On every `input` event it runs `pogo hook prompt-submit`, with the
//     submitted text as {"prompt": ...} on stdin. That appends one receipt
//     record exactly as the Claude Code UserPromptSubmit hook does.
//
// Known limit: pi fires `input` when it RECEIVES input, before it accepts it
// (earendil-works/pi#12333). A receipt here means "received", not "accepted".
//
// Nothing here may disturb the agent. Every failure is swallowed, the handler
// never transforms or handles input, and the hook process runs detached from
// the turn: the receipt is a side effect, never a gate.
//
// The placeholder assigned to HOOK_ARGV below is replaced by pogod with a JSON
// array of the resolved hook argv when it writes this file.

import { spawn } from "node:child_process";
import { writeFileSync } from "node:fs";

const HOOK_ARGV: string[] = __POGO_HOOK_ARGV__;

export default function (pi: any) {
	const receipt = process.env.POGO_SUBMIT_RECEIPT;
	if (!receipt || !Array.isArray(HOOK_ARGV) || HOOK_ARGV.length === 0) {
		// Not a pogod-spawned agent, or spawned without a receipt file: stay
		// inert, and write no marker, so pogod keeps this agent on wait-idle.
		return;
	}

	pi.on("session_start", async () => {
		try {
			writeFileSync(receipt + ".loaded", new Date().toISOString() + "\n");
		} catch {
			// No marker means no receipt signal: pogod falls back to wait-idle.
		}
	});

	pi.on("input", async (event: any) => {
		try {
			// A message an extension injected (pi.sendUserMessage) was not typed
			// by pogod, and counting it would confirm a nudge that never landed.
			if (event && event.source === "extension") return;
			const text = event && typeof event.text === "string" ? event.text : "";
			const child = spawn(HOOK_ARGV[0], HOOK_ARGV.slice(1), {
				stdio: ["pipe", "ignore", "ignore"],
				env: process.env,
			});
			child.on("error", () => {});
			child.stdin.on("error", () => {});
			child.stdin.end(JSON.stringify({ prompt: text }));
		} catch {
			// A receipt that cannot be written is a missed receipt, never a
			// blocked prompt.
		}
	});
}
