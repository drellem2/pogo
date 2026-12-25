package agent

import (
	"context"
	"time"
)

// DefaultProviderID is the built-in fallback harness provider — the final tier
// of the per-spawn resolution chain (see Registry.resolveProvider). It is kept
// equal to config.DefaultProvider; the agent package cannot import config
// (config has no agent dependency and the value is a plain string), so the
// literal is repeated here as the resolution floor.
const DefaultProviderID = "claude"

// Provider describes a terminal-native agentic harness that pogo can (a) launch
// as a long-running interactive TUI, (b) inject a persona prompt into, (c) run
// fully unattended, and (d) nudge via stdin. It is mostly a data descriptor,
// with two behavior fields (PostSpawnHook, SessionHook) that match pogo's
// existing func(*Agent) hook style.
//
// A Provider is NOT a model endpoint — it is the harness process itself. Claude
// Code is the sole provider today (see internal/claude); the type exists so
// every Claude-specific spawn decision is forced behind one explicit seam
// instead of being scattered across config, agent, claude, and cmd/pogod. See
// docs/design/multi-provider-architecture-survey.md §2 for the full design.
//
// Provider lives in package agent (rather than a standalone internal/provider
// package) because its hooks take *agent.Agent: a separate package would create
// the import cycle agent → provider → agent.
type Provider struct {
	// ID is the config-key identity ("claude", "codex", "pi", "cursor").
	ID string

	// Binary is the executable name — used by `pogo doctor` and PATH checks.
	Binary string

	// CommandTemplate is the default Go-template spawn command. It is only the
	// default: an explicit [agents] command (config file or POGO_AGENT_COMMAND
	// env) still overrides it. Template vars are CommandTemplateVars fields.
	CommandTemplate string

	// ModelFlag is the harness flag that selects a MODEL, with the model name
	// passed as the following argv element (every harness pogo ships spells
	// this "--model"). It is the translation point the Provider boundary exists
	// for: pogo's model-selection request is provider-neutral, and turning it
	// into the right argv is the harness package's job, not the spawn path's.
	//
	// Empty means "this harness cannot express a model selection from argv" —
	// a positive statement, like nil MemoryIndexGlobs. A spawn that requests a
	// model from such a provider FAILS rather than silently dropping the
	// request: a worker running on a model nobody chose, while the dispatch
	// record says otherwise, is the outcome worth refusing a spawn to avoid.
	//
	// pogo pins no model of its own — see internal/agent/model.go for the
	// outage that rule comes from. This field says how to express a selection,
	// never which selection to make.
	ModelFlag string

	// PromptInjection describes how the persona prompt is delivered to the
	// harness.
	PromptInjection PromptInjection

	// NonInteractiveFlags are the flags a command template must carry for the
	// harness to run unattended (no permission or trust prompts).
	// ValidatePolecatCommand checks all of these are present.
	NonInteractiveFlags []string

	// NonInteractiveFlagAliases maps a required NonInteractiveFlag to alternative
	// spellings that satisfy the same requirement. ValidatePolecatCommand treats
	// a flag as present if the template carries it OR any of its listed aliases,
	// so an operator override that uses a documented alias (Cursor: --yolo for
	// --force) does not trip a spurious warning. nil for providers whose
	// non-interactive flags have no aliases.
	NonInteractiveFlagAliases map[string][]string

	// PermissionNotice is one sentence telling the operator what permission
	// posture pogo runs this harness in. `pogo install` prints it and
	// `pogo doctor --check` shows it as a row, so a posture pogo chose on the
	// operator's behalf — Claude's bypass-permissions warning is pre-accepted
	// through --settings — is announced rather than silent (drellem2/pogo#173).
	// Empty = nothing to announce.
	PermissionNotice string

	// AuthPreflight asks the harness binary (the resolved path from the spawn
	// command) whether it has a login. nil = this harness has no such probe,
	// and nothing is checked. Only a POSITIVE AuthNotLoggedIn reading refuses
	// anything; every failure to read — a non-zero exit for some other reason,
	// a missing subcommand on an older CLI, a timeout, unparseable output —
	// must come back AuthUnknown, which fails open. See authpreflight.go.
	AuthPreflight func(ctx context.Context, binary string) AuthReading

	// ProfileSeedHook prepares the harness's on-disk profile before the
	// process starts, so that a first-run screen nothing can answer is never
	// shown. env is the environment the harness will run with (exec.Cmd form,
	// last assignment wins), from which the hook locates the profile. nil = no
	// seeding. (Claude: merge hasCompletedOnboarding:true into .claude.json,
	// drellem2/pogo#286.)
	//
	// It runs only when the spawn command actually runs this provider's
	// Binary, the same rule AuthPreflight uses: an [agents] command of
	// `sleep 600` (sandboxes, tests) must not write to anyone's profile. An
	// error is logged and the spawn goes ahead: an agent that might stall on
	// a first-run screen is better than one that never starts.
	ProfileSeedHook func(env []string) error

	// InitialPromptViaArgv is true when the harness accepts its initial task
	// message as a trailing positional argv element (pi: `pi [messages...]`).
	// Spawn then appends SpawnRequest.InitialNudge to the spawn command as a
	// single argument and skips the PTY initial-nudge path entirely. This is
	// the reliable delivery for a differential-render TUI that redraws
	// near-continuously: such a TUI can hold the PTY busy indefinitely, the
	// idle window the typed initial nudge waits for never opens, and the agent
	// sits taskless forever while showing "running" (gh #26). Providers whose
	// harness has no argv message support leave this false and take the
	// NeedsInitialNudge nudge path.
	InitialPromptViaArgv bool

	// Nudge is the PTY-input dialect pogo uses to drive the harness.
	Nudge NudgeProfile

	// PostSpawnHook runs once, in a goroutine, after an agent is registered.
	// nil = no hook. (Claude: auto-dismiss the workspace trust dialog.)
	PostSpawnHook func(a *Agent)

	// PreComposerGate names the screen in output that the harness is stopped on
	// before its composer and that a blind Enter would answer, or returns "".
	// pogo asks it right before typing into an agent whose composer it has
	// never seen. nil = the harness has no such screen pogo knows of. See
	// precomposergate.go. (Claude: the workspace trust dialog and the
	// custom-API-key prompt.)
	PreComposerGate func(output []byte) string

	// ReadScreen says whether output leaves the harness showing its composer or
	// a dialog, at any point in the session. pogo asks it before every Enter it
	// presses by itself, and before typing a message. nil = pogo cannot tell,
	// which reads as ScreenUnknown. See screen.go.
	ReadScreen func(output []byte) Screen

	// SessionHook runs for the agent's whole lifetime. nil = no hook.
	// (Claude: the mid-session modal-dismissal watcher.)
	SessionHook SessionHookFunc

	// PTYSize overrides pogo's default PTY winsize. nil = pogo default
	// (defaultPTYCols × defaultPTYRows).
	PTYSize *PTYSize

	// MemoryIndexGlobs are this harness's auto-memory MEMORY.md index globs,
	// relative to the user's home directory (e.g. Claude Code's
	// ".claude/projects/*/memory/MEMORY.md"). `pogo doctor` joins them under
	// home and checks each match against the harness read cliff — see
	// internal/memcheck.
	//
	// This field exists so a shared package never names one harness's dotdir.
	// memcheck detects a size cliff that applies to ANY harness; before this
	// field the Claude path was a literal inside it, which made a neutral-
	// sounding check silently Claude-only. Each provider declares its own root
	// or declares none.
	//
	// nil means "this harness has no auto-memory index of its own" — a positive
	// statement, not an omission. Declaring one is additive: a harness that
	// ships auto-memory later gets covered by adding its glob here, with no
	// change to memcheck. Note this covers only HARNESS-owned memory; pogo's
	// own agent memory root is harness-independent and stays in memcheck.
	MemoryIndexGlobs []string

	// SessionTranscriptGlob returns a home-relative glob matching the session
	// transcript files this harness writes for an agent running in workdir
	// (e.g. Claude Code's ".claude/projects/<slug-of-workdir>/*.jsonl").
	// internal/synthfail reads those files to tell an agent that is WEDGED
	// (writes nothing) from one that is answering every nudge locally and
	// failing it (writes a new zero-token turn per nudge) — the class mg-18d0
	// identified after the 2026-07-22 fleet outage.
	//
	// It is a func rather than a static glob because the path is derived from
	// the agent's working directory, and the derivation (slug encoding) is a
	// harness detail that must stay inside that harness's package — the same
	// discipline MemoryIndexGlobs enforces for dotdirs.
	//
	// nil means "this harness exposes no readable session transcript" — a
	// positive statement, not an omission. Returning "" for a given workdir is
	// the same statement for that one agent. Either way synthfail reports
	// StateUnavailable and every consumer degrades to its pre-detector
	// behaviour; absence is never read as "no failures".
	SessionTranscriptGlob func(workdir string) string

	// AgentMemoryStoreIndex returns the home-relative path of the auto-memory
	// index this harness would use for an agent running in workdir (e.g. Claude
	// Code's ".claude/projects/<slug-of-workdir>/memory/MEMORY.md"), or "" when
	// workdir is unknown or the harness has no such store.
	//
	// It answers a DIFFERENT question from MemoryIndexGlobs, and the difference
	// is the whole reason it exists. MemoryIndexGlobs enumerates every store on
	// the machine, so it can say "this index is over the cap" but never "this
	// index belongs to nobody". This one goes the other way — from an agent's
	// working directory to the store that agent's sessions land in — which is
	// what makes it possible to ask whether a store still has a reader.
	//
	// Why that question is worth a field. The store is keyed on the session's
	// PROJECT, and for a directory inside a git repo the project is the repo,
	// not the directory. So making a parent directory a git repo silently
	// re-keys every agent underneath it onto one shared store, and the notes in
	// the old per-agent stores stop being anybody's. That happened here on
	// 2026-07-07 when ~/.pogo became a repo: 153 notes across five stores went
	// unreachable and it took five weeks and a duplicated investigation to
	// notice (mg-a9b3). Nothing was misconfigured and no write ever failed.
	//
	// nil means "this harness has no per-agent memory store", a positive
	// statement rather than an omission. The encoding is harness-internal and
	// pogo does not own it, so it is declared per-provider precisely so that
	// when the harness changes it the blast radius is one function — and the
	// failure mode is a constructed path that matches nothing. `pogo
	// check-memdirs` treats that case as "measured nothing" (exit 3) rather
	// than as a clean bill of health, because a check whose path model has
	// stopped matching must not report all-clear.
	AgentMemoryStoreIndex func(workdir string) string

	// SessionTempDir returns the ABSOLUTE path of the per-workdir scratch
	// directory this harness creates for sessions running in workdir (e.g.
	// Claude Code's /tmp/claude-<uid>/<slug-of-workdir>), or "" when workdir is
	// unknown or the harness keeps no such directory.
	//
	// internal/gitgc reclaims a dead polecat's session temp dir under the same
	// verdict that reclaims its worktree (gh #203): nothing else ever deletes
	// it, and on a host with no /tmp age-out the root grows without bound. It
	// is absolute rather than home-relative because the root is a temp root,
	// not a dotdir — and it is a provider field for the reason every field
	// above is: the root and the slug encoding are harness details, so gitgc
	// receives the path and never names a harness's directory itself.
	//
	// The path is CONSTRUCTED, never discovered, so a drift in the harness's
	// encoding or root makes gitgc miss directories rather than delete the
	// wrong ones. nil means "this harness has no per-workdir temp dir".
	SessionTempDir func(workdir string) string

	// SessionScratchDirs lists the scratch folders this harness keeps per
	// SESSION rather than per workdir (Claude Code's
	// /tmp/claude-<uid>/s/<digits>), as absolute path -> the working
	// directories of the sessions the folder was made for. Such a path cannot
	// be constructed from a workdir, so these are discovered, and the provider
	// must say only what the harness's own records establish: an empty value
	// means "owner unknown", which internal/gitgc keeps and reports.
	//
	// An error means the list cannot be trusted and nothing is swept. nil means
	// "this harness has no per-session scratch folders".
	SessionScratchDirs func() (map[string][]string, error)

	// SubmitReceiptHook installs this harness's prompt-submission hook into an
	// agent's working directory. dir is that directory; hookCommand is the
	// command line the harness should run on every submitted prompt (pogod
	// supplies it fully resolved, and passes the receipt file's location to the
	// agent's environment as POGO_SUBMIT_RECEIPT).
	//
	// nil means "this harness cannot report its own submissions", which is a
	// supported answer, not a gap: the confirm nudge mode degrades to wait-idle
	// for such an agent and behaves exactly as pogo did before receipts
	// existed. Returning an error says the same thing for one spawn — pogod
	// logs it and carries on unconfirmed rather than failing the spawn, because
	// a harness that starts without a receipt is strictly better than one that
	// does not start.
	SubmitReceiptHook func(dir, hookCommand string) error

	// SubmitReceiptArgs is the argv-carried form of SubmitReceiptHook, for a
	// harness that loads its hook from a command-line flag rather than from a
	// file in the agent's working directory (pi: `-e <extension.ts>`,
	// drellem2/pogo#294). binary is the command's first element (the harness
	// as the spawn will exec it), so the provider can check that this binary
	// accepts the hook before pogod relies on it. hookArgv is the resolved argv
	// the harness should run on every submitted prompt. The provider writes
	// whatever it needs into a
	// location pogo owns (never dir, which may be the user's repository) and
	// returns the argv elements that load it. pogod inserts them directly after
	// the harness binary, and only when the command runs Binary itself: a
	// wrapper command cannot carry the flag, and pogod logs that instead of
	// guessing where the flag would go.
	//
	// A receipt installed this way is UNVERIFIED until the harness proves the
	// hook loaded, by creating SubmitReceiptLoadedPath(name). Until that file
	// exists the agent has no receipt signal, so nudges degrade to wait-idle.
	// A harness that never loads the hook (too old, or its hook API changed)
	// therefore stays on wait-idle for good, which is what pogo did before.
	//
	// A provider must return an error, not argv, when it cannot show that the
	// harness will start with the hook loaded: unlike a settings-file hook, a
	// flag the harness rejects can stop the harness from starting at all (pi
	// exits when an -e extension fails to load). An error means "no receipt for
	// this spawn" and the command is left without the flag, exactly as for
	// SubmitReceiptHook. When both fields are set, SubmitReceiptHook wins.
	//
	// pogod calls it TWICE per spawn: once before taking the registry lock,
	// result discarded, and again under the lock for the argv it uses
	// (prewarmReceiptHook, mg-c8aa0). So it must be safe to call concurrently
	// and idempotent, and any slow check it makes should be cached by its
	// inputs, so the locked call is cheap.
	SubmitReceiptArgs func(binary string, hookArgv []string) ([]string, error)

	// MailRecipientHook installs this harness's post-tool hook for warning an
	// agent that a mail it just sent named a recipient nobody is home to read.
	// dir is the agent's working directory; hookCommand is the fully resolved
	// command line the harness should run after each tool call.
	//
	// nil means "this harness cannot show its agent what a tool call just did",
	// which is a supported answer and costs exactly the warning: sends keep
	// behaving as they did before mg-d924, succeeding identically whether or
	// not the recipient is running. Returning an error says the same thing for
	// one spawn — pogod logs it and starts the agent anyway, because an agent
	// that runs without the warning is strictly better than one that does not
	// run.
	MailRecipientHook func(dir, hookCommand string) error
}

// PromptInjectionKind enumerates the strategies for delivering a persona prompt
// to a harness.
type PromptInjectionKind int

const (
	// InjectAppendFlag passes the prompt file via a command-line flag
	// (Claude: --append-system-prompt-file).
	InjectAppendFlag PromptInjectionKind = iota

	// InjectContextFile writes the persona into a context file the harness
	// reads on startup (e.g. Codex's AGENTS.override.md).
	InjectContextFile

	// InjectEnvOnly relies solely on the POGO_AGENT_PROMPT env var that pogo
	// already injects at spawn.
	InjectEnvOnly
)

// PromptInjection describes how a provider receives its persona prompt.
type PromptInjection struct {
	Kind        PromptInjectionKind
	Flag        string // InjectAppendFlag: e.g. "--append-system-prompt-file"
	ContextFile string // InjectContextFile: e.g. "AGENTS.override.md"

	// ContextFileHeader is prepended verbatim to the persona when the context
	// file is written. It exists for harnesses whose context files are only
	// honored when they carry a machine-readable preamble: Cursor ignores a
	// .cursor/rules/*.mdc that has no YAML frontmatter, and only a rule
	// declaring `alwaysApply: true` is guaranteed to reach the system prompt
	// (measured — see docs/investigations/cursor-nudge-calibration.md). Empty
	// for Codex, whose AGENTS.override.md is plain markdown.
	//
	// ContextFile may name a nested path ("dir/file.md"); the parent
	// directories are created under the agent's working directory.
	ContextFileHeader string
}

// NudgeProfile is a provider's PTY-input dialect: the timings and terminator
// pogo uses to deliver nudges and detect idleness. The Claude-tuned values
// live in DefaultNudgeProfile.
type NudgeProfile struct {
	// NeedsInitialNudge is true when the harness starts at an interactive
	// prompt that must be bypassed with a post-spawn nudge; false when the
	// persona prompt is passed as a command-line arg and no nudge is needed.
	NeedsInitialNudge bool

	// InitialNudgeTimeout bounds the wait for the PTY to go idle before the
	// post-spawn nudge is delivered. Generous because harness startup can be
	// slow on a cold cache or with a large prompt file.
	InitialNudgeTimeout time.Duration

	// SubmitTerminator is written after a nudge body to submit it
	// (Claude: "\r").
	SubmitTerminator string

	// SubmitDelay is the gap between writing the nudge body and the submit
	// terminator, so the receiver reads them in separate read() calls — see
	// Agent.Nudge for the paste-detection rationale (Claude: 50ms).
	SubmitDelay time.Duration

	// InputChunkBytes, when positive, is the largest piece of a nudge body
	// written to the PTY at once. A longer body is written in pieces, each
	// only after the harness has read everything before it (see Agent.Nudge),
	// so no single read() the harness makes is larger than this. Zero writes
	// the body in one piece — the behaviour before mg-8a70.
	//
	// Claude: 512. Measured against Claude Code 2.1.283 (mg-8a70): a single
	// read of ~900 bytes or more is taken as a paste and wrapped in
	// <pasted_content>, and a body over 1022 bytes — the darwin tty input
	// queue — is split by the kernel into two reads, whose first becomes a
	// paste placeholder the harness drops at submit, delivering only the tail.
	InputChunkBytes int

	// IdleThreshold is how long PTY output must be quiet before the agent is
	// considered idle for wait-idle nudge delivery (Claude: 2s).
	IdleThreshold time.Duration

	// PromptReadySentinel, when non-empty, is a substring of the harness's
	// PTY output (after ANSI stripping) that proves the interactive input
	// loop has rendered and is ready to accept a submitted nudge. The initial
	// nudge waits for this marker to appear before delivering, rather than
	// relying on output quiescence alone — quiescence is ALSO true during
	// pre-TUI startup, so a quiescence-only gate can fire the nudge before
	// Ink's input loop exists. The bytes then pile in the kernel input buffer
	// and Ink reads the whole spawn-cluster as one paste-mode block that the
	// submit never re-tokenizes, wedging the agent (mg-ce61). An empty
	// sentinel falls back to pure wait-idle behavior.
	//
	// Every provider pogo ships now declares one. Codex was the last holdout,
	// and was cited here for a long time as the harness with no equivalent
	// stable marker. That was true of the obvious candidate — its composer
	// placeholder rotates between at least five strings — but not of its TUI:
	// the status box carries a stable "/model to change" hint, measured under
	// mg-86e7. Finding a marker is an empirical job against a live harness
	// rather than a reading of its source; see
	// docs/investigations/codex-nudge-calibration.md for the shape of that
	// measurement.
	PromptReadySentinel string

	// PromptReadyAlternates are additional accepted ready-markers: WaitForReady
	// opens its gate when the primary sentinel OR any alternate appears. It
	// exists because a single exact-string sentinel is brittle — when the
	// harness's TUI changes the exact hint text (as Claude Code did between the
	// "? for shortcuts" era and v2.1.x, which shows a "shift+tab to cycle" mode
	// bar and a rotating `Try "…"` placeholder instead), the lone sentinel stops
	// matching and EVERY spawn silently pays the full InitialNudgeTimeout as dead
	// time before the best-effort delivery. Listing several stable markers keeps
	// readiness detection working across harness versions instead of regressing
	// to a flat per-spawn timeout tax (mg-ce61 follow-up).
	PromptReadyAlternates []string
}

// PTYSize is an explicit PTY winsize a provider can request in place of pogo's
// default. A nil Provider.PTYSize means "use defaultPTYCols × defaultPTYRows".
type PTYSize struct {
	Cols uint16
	Rows uint16
}

// DefaultNudgeProfile is pogo's default PTY-input dialect. The values were
// tuned against Claude Code's Ink/React TUI — a 50ms paste-detection gap, a
// 60s cold-start budget, a 2s idle window, and a carriage-return submit — and
// serve as the fallback used when no provider is registered on a Registry.
// claude.Provider adopts this profile verbatim, so it doubles as the single
// source of truth for Claude's nudge timings.
var DefaultNudgeProfile = NudgeProfile{
	NeedsInitialNudge:   true,
	InitialNudgeTimeout: 60 * time.Second,
	SubmitTerminator:    "\r",
	SubmitDelay:         50 * time.Millisecond,
	InputChunkBytes:     512,
	IdleThreshold:       2 * time.Second,

	// Claude Code's empty Ink composer renders a "? for shortcuts" hint in its
	// input box once the interactive input loop is up and idle. The hint is
	// absent during the loading spinner and the workspace-trust dialog, so its
	// appearance is a precise "input loop ready" signal — exactly the gate the
	// initial nudge needs (mg-ce61). Verified stable across Claude Code
	// versions; if it ever changes, WaitForReady degrades to best-effort
	// wait-idle delivery rather than dropping the nudge.
	PromptReadySentinel: "? for shortcuts",

	// Alternates keep readiness detection working after Claude Code's composer
	// dropped the spaced "? for shortcuts" hint (v2.1.x). NOTE the missing
	// spaces below: v2.1.x renders the footer with per-word cursor-column moves
	// (ESC[<n>G), so after ANSI stripping the words concatenate — the live PTY
	// yields "bypasspermissionson (shift+tabtocycle)", "?forshortcuts", and
	// `❯ Try"…"`, not the spaced forms. Which marker is present depends on the
	// harness's permission mode, so the set is ordered structural-first with a
	// mode-invariant fallback (all three verified against real captured v2.1.206
	// PTY bytes, both bypass-permissions and manual modes):
	//   - "shift+tabtocycle": the mode-cycle hint in the accept-edits and
	//     bypass-permissions mode bars. Polecats spawn with
	//     --dangerously-skip-permissions (bypass mode), so this is the primary
	//     structural marker for a real spawn. It is NOT shown in manual mode.
	//   - "?forshortcuts": the manual-mode footer's shortcuts hint — the same
	//     "? for shortcuts" text the primary sentinel wants, but spaceless. It
	//     covers a claude run in manual permission mode (absent in bypass mode).
	//   - "Try\"": the empty composer's rotating placeholder prefix. It is the
	//     only marker present in every mode we captured, so it is kept last as a
	//     mode-invariant fallback — but it is preferred least because the
	//     placeholder text can be reworded across harness versions.
	// Without these, v2.1.x spawns never match the primary sentinel and burn the
	// full 60s InitialNudgeTimeout as dead time on every worker.
	PromptReadyAlternates: []string{"shift+tabtocycle", "?forshortcuts", "Try\""},
}
