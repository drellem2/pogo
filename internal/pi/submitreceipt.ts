// pogo submission-receipt extension for pi (drellem2/pogo#294).
//
// pogod writes this file under $POGO_HOME and loads it with `pi -e <path>`. It
// is never written into an agent's working directory, and nobody installs it
// by hand. It does three things, and nothing else:
//
//  1. When pogod PREFLIGHTS it ($POGO_PI_RECEIPT_PROBE set, pi run with
//     --list-models), it writes that probe file once both handlers below are
//     registered. pi exits 0 whether or not an extension loads, so the probe
//     file is the only evidence the extension loads on this pi. pogod leaves
//     `-e` off every pi spawn whose preflight did not produce it.
//  2. On session_start it writes "$POGO_SUBMIT_RECEIPT.loaded". That marker is
//     pogod's per-agent check. Until it exists, pogod treats this agent as
//     having no receipt signal and nudges it with wait-idle, as it did before
//     the hook existed.
//  3. On every `input` event it runs `pogo hook prompt-submit`, with the
//     submitted text as {"prompt": ...} on stdin. That appends one receipt
//     record exactly as the Claude Code UserPromptSubmit hook does.
//
// Known limit: pi fires `input` when it RECEIVES input, before it accepts it
// (earendil-works/pi#12333). A receipt here means "received", not "accepted".
//
// Nothing here may disturb the agent, and in particular LOADING IT MUST NEVER
// THROW: pi exits at startup when an extension's factory throws, so an
// unguarded call into a drifted extension API would kill the agent instead of
// leaving it on wait-idle. Every step is guarded, the handler never transforms
// or handles input, and the hook runs as a detached process the turn never
// waits for: the receipt is a side effect, never a gate.
//
// The placeholder assigned to HOOK_ARGV below is replaced by pogod with a JSON
// array of the resolved hook argv when it writes this file.

import { spawn } from "node:child_process";
import { writeFileSync } from "node:fs";

const HOOK_ARGV: string[] = __POGO_HOOK_ARGV__;

export default function (pi: any) {
	try {
		if (!Array.isArray(HOOK_ARGV) || HOOK_ARGV.length === 0) return;
		// API drift guard: an extension API without on() gets no handlers, no
		// probe file and no marker, so pogod keeps the agent on wait-idle.
		if (!pi || typeof pi.on !== "function") return;

		pi.on("session_start", async () => {
			try {
				const receipt = process.env.POGO_SUBMIT_RECEIPT;
				if (!receipt) return;
				writeFileSync(receipt + ".loaded", new Date().toISOString() + "\n");
			} catch {
				// No marker means no receipt signal: pogod falls back to wait-idle.
			}
		});

		pi.on("input", async (event: any) => {
			try {
				// Not spawned with a receipt file: nothing to record.
				if (!process.env.POGO_SUBMIT_RECEIPT) return;
				// A message an extension injected (pi.sendUserMessage) was not
				// typed by pogod, and counting it would confirm a nudge that never
				// landed.
				if (event && event.source === "extension") return;
				const text = event && typeof event.text === "string" ? event.text : "";
				const child = spawn(HOOK_ARGV[0], HOOK_ARGV.slice(1), {
					stdio: ["pipe", "ignore", "ignore"],
					env: process.env,
					detached: true,
				});
				child.on("error", () => {});
				child.stdin.on("error", () => {});
				child.stdin.end(JSON.stringify({ prompt: text }));
				child.unref();
			} catch {
				// A receipt that cannot be written is a missed receipt, never a
				// blocked prompt.
			}
		});

		// Reached only once both handlers registered without throwing.
		const probe = process.env.POGO_PI_RECEIPT_PROBE;
		if (probe) writeFileSync(probe, "ok\n");
	} catch {
		// Swallowed on purpose: a throw here would make pi exit at startup.
	}
}
