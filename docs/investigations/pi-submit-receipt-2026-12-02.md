# pi submission receipts: build and live calibration (2026-12-02)

Refs drellem2/pogo#294. Work item mg-e0a54; approved triage mg-5c400 (the
2026-12-01 re-triage packet and Daniel's 2026-12-02 08:39Z GO).

## What was built

pi agents now report their own submissions, as Claude Code agents already did.
That lets confirm-mode nudges to a pi agent be confirmed by receipt instead of
degrading to wait-idle, which refused a nudge whenever pi's TUI was redrawing.
It also lets midsessionwedge judge pi agents: they no longer hit the
`no_receipt_signal` skip once the hook is live.

- **One TypeScript file, embedded in the binary.** `internal/pi/submitreceipt.ts`
  is compiled in with `go:embed`. At each pi spawn pogod writes it to
  `$POGO_HOME/agents/pi-extensions/pogo-submit-receipt.ts`, with the resolved
  `pogo hook prompt-submit` argv baked in, and inserts `-e <path>` directly
  after `pi` in the command. pi loads TypeScript through jiti, so there is no
  build step and nothing for the user to install. Nothing is written into the
  agent's working directory.
- **The hook.** On pi's `input` event the extension runs `pogo hook
  prompt-submit` with `{"prompt": <text>}` on stdin. That appends a receipt in
  the same format as the Claude hook, excerpt included. It skips
  `source === "extension"` (a message another extension injected was not typed
  by pogod), never transforms or handles input, and swallows every error.
- **Startup check.** On `session_start` the extension writes
  `<receipt>.loaded`. `Agent.hasReceiptSignal` is false until that file exists,
  then latches true. A pi that never loads the extension (too old, extension
  API changed) never writes it, so its nudges stay on wait-idle, as before. pogod
  logs the verdict either way, giving up after 60 seconds.
- **Config switch.** `[agents] pi_receipt_hook = false` turns it off. The
  provider then returns an error, the spawn proceeds without `-e`, and nudges use
  wait-idle.
- **`-e` cannot always carry it, and pogod says so.** The flag is inserted only
  when the command runs `pi` itself. An `[agents] command` override that starts
  with a wrapper gets no receipt, and pogod logs that the hook could not be
  passed. It does not guess where the flag would go.

### Design point: the SubmitReceiptHook contract

`Provider.SubmitReceiptHook(dir, hookCommand)` installs a hook *into the
agent's working directory*. pi must not do that: the working directory is the
user's repository, and pi loads project-local `.pi/extensions` only from a
trusted project. So the contract was **extended**, not bent. A new field,
`Provider.SubmitReceiptArgs(hookArgv) ([]string, error)`, writes into a
pogo-owned location and returns the argv that loads it. A receipt installed
this way is unverified until the harness creates the loaded marker. If a
provider sets both fields, `SubmitReceiptHook` wins. A restart re-execs the
command its spawn built, and `insertHookArgs` does not add the flag twice.

## Live calibration

`internal/pi/receipt_e2e_test.go` (`TestPiSubmitReceiptLive`, gated by
`POGO_PI_E2E=1`) drives a real pi 0.80.3 through `agent.Registry` with the
real `pi.Provider`. It uses this tree's `pogo` binary and a local
OpenAI-compatible mock model, so it needs no API key and spends no tokens. The
mock can stretch a reply over 12 seconds, which holds pi mid-turn while the
test submits. A mid-turn receipt is accepted as "at submit time" only if, when
it lands, the mock is still streaming the open turn and pi has not yet sent the
queued message to the model.

Run on 2026-12-02 on this host (pi 0.80.3, node v22.23.1):

```
CALIBRATION: extension loaded; marker present
CALIBRATION: argv initial prompt produced 1 receipt(s)
CALIBRATION: idle-time confirm nudge confirmed by receipt (1 -> 2)
CALIBRATION: mid-turn steer (Enter) fired `input` at submit time: receipt after 52ms, model still streaming the open turn, queued message not yet sent to the model
CALIBRATION: mid-turn followUp (Alt+Enter) fired `input` at submit time: receipt after 52ms, model still streaming the open turn, queued message not yet sent to the model
CALIBRATION: confirm-mode nudge into a working pi confirmed mid-turn (receipts 7 -> 8)
--- PASS: TestPiSubmitReceiptLive (50.15s)
```

**Result: yes.** On pi 0.80.3 a mid-turn submission fires `input` at submit
time, for both `streamingBehavior` values: steer (Enter) and followUp
(Alt+Enter). The receipt landed about 50ms after the submit keystroke, while
the turn was still open. pogod's confirm path therefore confirms a nudge to a
*working* pi agent at step 1, with no `ErrNudgeQueued`. This differs from Claude
Code, which emits no UserPromptSubmit for a mid-turn prompt (see
[confirmed-nudge-delivery-2026-07-29.md](confirmed-nudge-delivery-2026-07-29.md) §3).
The #294 reply does not need to narrow the promise to idle-time submits.

Also measured: the argv-delivered initial task passes through `input` too, so a
pi agent's receipt count starts at 1 after its first turn. Nothing compares
against an absolute count, so this is harmless.

## Known limits

- **Received, not accepted.** pi fires `input` when it receives input, before
  it accepts it (earendil-works/pi#12333). A receipt means pi's input loop got
  the text. A message that pi received and then dropped would still count. For
  mid-turn messages in particular, the receipt says the message was queued
  (steer or followUp), not that the model has seen it yet.
- **The loaded marker proves that the extension loaded and that pi dispatched
  `session_start` to it.** It does not prove that `input` will fire. If a
  future pi renamed `input` but kept `session_start`, the agent would have a
  signal with no receipts. Confirm mode would then escalate and refuse
  (`ErrNudgeUnconfirmed`) rather than lie. The live test is the guard against
  that drift: CI's pi-e2e job runs `TestPi*`.
- **It does not unstick a hung model request.** It removes the refused-pointer
  and unjudged-agent blind spots, not the stall itself (see the triage packet).
- **Single run, one pi version.** The calibration above is one run on 0.80.3.
  The test logs the same lines on every run, so a later pi version can be
  re-measured with the same command.
