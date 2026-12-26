// Package agent manages agent processes with PTY allocation.
//
// pogod spawns each agent with its own PTY. The master file descriptor stays
// with pogod for interactive access (attach), input injection (nudge), and
// output monitoring. The slave end becomes the agent process's controlling
// terminal.
package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/drellem2/pogo/internal/config"
	"github.com/drellem2/pogo/internal/events"
)

// AgentType distinguishes long-running crew agents from ephemeral polecats.
type AgentType string

const (
	TypeCrew    AgentType = "crew"
	TypePolecat AgentType = "polecat"
)

// AgentStatus represents the current state of an agent.
type AgentStatus string

const (
	StatusRunning    AgentStatus = "running"
	StatusExited     AgentStatus = "exited"
	StatusRestarting AgentStatus = "restarting"
)

// Default PTY dimensions used when no attach client has reported its size yet.
// A real attach overwrites these via the resize frame on connect; the values
// just need to be non-zero so the agent's TUI doesn't render at 0×0 (which Ink
// falls back to 80×24).
const (
	defaultPTYCols uint16 = 200
	defaultPTYRows uint16 = 50
)

// Agent represents a running agent process with its PTY.
type Agent struct {
	Name      string      `json:"name"`
	PID       int         `json:"pid"`
	Type      AgentType   `json:"type"`
	StartTime time.Time   `json:"start_time"`
	Command   []string    `json:"command"`
	Status    AgentStatus `json:"status"`

	// ExitTime records when the process exited, for accurate uptime on exited agents.
	ExitTime time.Time `json:"exit_time,omitempty"`

	// ExitCode is set after the process exits (-1 if signaled).
	ExitCode int `json:"exit_code,omitempty"`

	// RestartCount tracks how many times a crew agent has been restarted.
	RestartCount int `json:"restart_count,omitempty"`

	// RestartOnCrash controls whether pogod respawns this agent when it
	// exits unexpectedly. Resolved at spawn time from prompt frontmatter
	// (see ResolveRestartOnCrash); defaults follow agent type — crew
	// agents restart, polecats do not.
	RestartOnCrash bool `json:"restart_on_crash"`

	// PromptFile is the path to the agent's prompt file (if any).
	PromptFile string `json:"prompt_file,omitempty"`

	// Dir is the working directory for the agent process.
	Dir string `json:"dir,omitempty"`

	// WorktreeDir is the git worktree path for polecat isolation (cleanup on exit).
	WorktreeDir string `json:"worktree_dir,omitempty"`
	// SourceRepo is the original repo path used to create/remove the worktree.
	SourceRepo string `json:"source_repo,omitempty"`

	// WorkItemID links a polecat (or future crew claim) to an mg work item
	// (e.g. "mg-3640"). Set at spawn from SpawnPolecatAPIRequest.Id; empty for
	// agents not tied to a specific item. Used by spend tracking to attribute
	// running-agent token cost to the right item without grepping events.
	WorkItemID string `json:"work_item_id,omitempty"`

	// TargetBranch is the branch this polecat's work is aimed at — the spawn's
	// resolved target (--branch, or the item's `branch:` field; see
	// resolveSpawnTarget) — and "" for the repo's default branch. The
	// stranded-work checks judge the polecat's branch against it (mg-faa29):
	// judged against the default instead, a release-cut polecat whose MR merged
	// into its release branch reads as stranded, with a remedy aimed at main.
	TargetBranch string `json:"target_branch,omitempty"`

	// Corr is the correlation id read off the work item's tags at spawn under
	// `[events] corr_tag_prefix` (drellem2/pogo#307), or "" when the mapping is
	// unset or the item carries no matching tag. It is written as
	// `details.corr` on this agent's agent_spawned, agent_stopped,
	// agent_crashed and agent_restarted events. Resolved once at spawn and
	// carried across respawns, like WorkItemID. Immutable after construction.
	Corr string `json:"corr,omitempty"`

	// Model is the model selection resolved for this agent at spawn (mg-e7f5),
	// or "" when none was requested and the harness's own configuration decides.
	// Recorded so "which model is this agent on?" is answerable without parsing
	// argv — and so the empty case is legible as a positive answer ("pogo pinned
	// nothing") rather than as missing data. Immutable after construction.
	Model string `json:"model,omitempty"`

	// ClaimedAtSpawn records that pogod took this agent's work-item claim before
	// the process started (mg-7254), which makes the claim useless as evidence
	// that the AGENT has done anything. start-verification reads this to avoid
	// mistaking pogod's own claim for the polecat's first protocol action; see
	// Registry.startedSignal.
	ClaimedAtSpawn bool `json:"claimed_at_spawn,omitempty"`

	// RateLimited is set by the modal watcher when the agent is suspected to
	// have hit a provider usage limit — the rate-limit-options modal is visible
	// and the agent's event log has been stale past the usage-limit threshold
	// (~5m). It is cleared when the agent resumes producing events. Guarded by
	// mu; mutated only through SetRateLimited. See internal/claude/modal_hook.go
	// and docs/operations.md (usage-limit recovery runbook).
	RateLimited bool `json:"rate_limited,omitempty"`
	// RateLimitedSince records when RateLimited was last set true (zero when the
	// agent is not currently rate-limited). Guarded by mu.
	RateLimitedSince time.Time `json:"rate_limited_since,omitempty"`

	// InitialNudge is the message sent after spawn to bypass the CLI interactive prompt.
	// Stored so Respawn can re-send it.
	InitialNudge string `json:"-"`

	// master is the PTY master file descriptor. Not exported (held by pogod).
	master *os.File
	// slave is the PTY slave, held open by pogod for as long as the child
	// runs. The child has its own slave fds (stdin/stdout/stderr); this is a
	// FOURTH one, and its only job is to keep the tty from being torn down at
	// the instant the child exits. See startPTY (mg-9aa1).
	slave *os.File
	cmd   *exec.Cmd

	// nudge is the provider's PTY-input dialect, captured at spawn from this
	// agent's resolved provider (or DefaultNudgeProfile when none is set).
	// Immutable after construction, so it is safe to read without a.mu.
	nudge NudgeProfile

	// provider is the harness descriptor resolved for this agent at spawn
	// time. It carries the PostSpawnHook / SessionHook, the prompt-injection
	// strategy, and (via nudge above) the PTY dialect. Stored on the agent so
	// a restart (Respawn, driven by the onExit hook) comes back with this
	// agent's OWN provider, not a registry-global default. May be nil for a
	// bare-registry spawn. Immutable after construction; safe to read without
	// a.mu.
	provider *Provider

	// receiptFile is where this agent's harness appends one record per prompt
	// it SUBMITS (see receipt.go). Set at spawn only when pogod installed a
	// submission-receipt hook it could resolve; empty means this agent cannot
	// prove delivery, and the confirm nudge mode degrades to wait-idle for it.
	// Immutable after construction; safe to read without a.mu.
	receiptFile string

	// receiptLoaded is the marker an argv-carried receipt hook creates once the
	// harness has loaded it (Provider.SubmitReceiptArgs). Empty means the
	// receipt counts from spawn (Claude's settings-file hook). Non-empty means
	// it counts only once the marker exists: until then hasReceiptSignal is
	// false and nudges use wait-idle. Immutable after construction.
	receiptLoaded string
	// receiptArgs is the argv an argv-carried receipt hook inserted into
	// Command after the binary (nil when none). Respawn strips it before
	// re-installing, so a hook the provider now refuses is not re-executed
	// from the old command. Immutable after construction.
	receiptArgs []string
	// receiptVerified latches the first time receiptLoaded is seen to exist,
	// so the confirm path stops stat-ing it.
	receiptVerified atomic.Bool

	// spawnEnv is the caller-supplied SpawnRequest.Env this agent was started
	// with, carried so Respawn re-applies it (drellem2/pogo#165). Without it a
	// restarted agent silently shed every per-spawn variable — including the
	// POGO_WORKER_CORES / POGO_HOST_CORES / POGO_ROLE that polecatSpawnEnv
	// puts there — and `pogo agent env` described an environment the process
	// no longer had.
	//
	// Unexported ON PURPOSE, not merely json:"-": an env can carry secrets, and
	// a field no encoder can reach cannot leak into AgentInfo, the event
	// stream, or the witness store. Anything that ever reports on it must print
	// NAMES, never values. Immutable after construction (a private copy, so the
	// caller's slice cannot alias it); safe to read without a.mu.
	spawnEnv []string

	// baseEnv is SpawnRequest.BaseEnv — for a crew agent, its prompt's `env`
	// frontmatter as read at spawn (drellem2/pogo#263). Applied BENEATH the
	// identity catalogue and re-applied on Respawn from this captured copy, not
	// re-read from the prompt: a crash restart runs the environment the agent
	// was started with. Unexported for spawnEnv's reason (values may be
	// secrets). Immutable after construction; safe to read without a.mu.
	baseEnv []string

	// promptSource and promptSynth are set only for an agent started by
	// startCrewAgent: the operator-editable prompt (crew/<name>.md, or the
	// coordinator's mayor.md) and the synthesized-prompt.md path it is merged
	// into. respawn re-synthesizes from promptSource before re-exec, so a
	// restart_on_crash restart (and so every crew-reset) launches on the
	// prompt as it is on disk NOW, not on the copy written at the original
	// start (drellem2/pogo#306). Empty for every other agent, which respawns
	// on its PromptFile unchanged. Immutable after construction.
	promptSource string
	promptSynth  string

	// queuedNudge records the last delivery pogod wrote to this agent's PTY and
	// could not prove was submitted, because the harness was mid-turn (see
	// queuednudge.go). nil means nothing is owed. Guarded by mu.
	queuedNudge *QueuedNudge

	// outputBuf holds recent output for monitoring.
	outputBuf *RingBuffer

	// promptReadySeen latches true the first time this agent's harness is
	// observed at a ready composer (the provider's prompt-ready sentinel or an
	// alternate). It latches rather than being re-derived because outputBuf is
	// bounded: a busy agent scrolls the marker out of the retained window, and
	// the start-verify fallback would then misread a working agent as stalled
	// (mg-c33e). See Agent.sawPromptReady.
	promptReadySeen atomic.Bool

	// preComposerGate names a screen the harness is parked on before its
	// composer that pogo deliberately does not answer (mg-2037). Set by a
	// provider hook through HoldAtPreComposerGate; see precomposergate.go.
	// Holds a string; the zero Value and "" mean no gate.
	preComposerGate atomic.Value

	// answeredGate is the gate the provider hook has answered, if any. Holds a
	// string. See ReleasePreComposerGate.
	answeredGate atomic.Value

	// gateReported latches once reportHeldGate has surfaced this process.
	gateReported atomic.Bool

	// socketPath is the unix domain socket for attach.
	socketPath string
	listener   net.Listener

	// socketInfo identifies the socket file the current listener is bound to.
	// The supervisor compares it (os.SameFile — device + inode) against whatever
	// now sits at socketPath, to notice a socket that was unlinked underneath us
	// (macOS reaps stale entries under $TMPDIR) or replaced by a foreign bind.
	// nil means "unknown, skip the check". Best-effort: a rebind of the same
	// path can reuse the inode number, so a replacement can go unnoticed. The
	// accept-loop and missing-file signals below are exact; this one is a guard.
	socketInfo os.FileInfo

	// listenerDead is closed by acceptLoop when it stops serving. The supervisor
	// waits on it so a listener that dies while the process lives gets rebound
	// rather than leaving a socket file nobody accepts on (mg-d216).
	listenerDead chan struct{}

	// attachStop is closed by Cleanup to retire the supervisor. attachStopped
	// records the same fact under mu so a rebind that is already in flight
	// aborts instead of recreating a socket for a torn-down agent.
	attachStop    chan struct{}
	attachStopped bool

	// supervisorInterval is this agent's copy of attachSupervisorInterval,
	// snapshotted on the spawning goroutine so a test that retunes the package
	// default cannot race a running supervisor. Zero means use the default.
	supervisorInterval time.Duration

	// attachConns tracks active attach/terminal connections for output fanout.
	// readOutput fans out PTY output to these in addition to the ring buffer.
	attachConns map[io.Writer]struct{}
	attachMu    sync.Mutex

	// done is closed when the agent process exits and output is drained.
	// Closed only through closeDone, which makes the close idempotent so the
	// panic guard in waitAndHandle can release waiters without racing the
	// normal path's close (see gosafe.go).
	done     chan struct{}
	doneOnce sync.Once
	// readerAttached is closed by readOutput immediately before its first
	// Read. waitAndHandle waits for it before releasing the parent's slave fd,
	// so the tty is never torn down while the reader is still unattached —
	// which is the exact window in which output is lost (mg-9aa1, startPTY).
	readerAttached chan struct{}

	// outputDone is closed when the readOutput goroutine finishes.
	outputDone chan struct{}
	// exitErr holds the process exit error (nil on clean exit).
	exitErr error

	// stopRequested is set by Stop before signaling so waitAndHandle can
	// classify a non-zero exit as agent_stopped (reason="requested") rather
	// than agent_crashed.
	stopRequested bool

	// stopCause names WHICH stop path set stopRequested — see the StopCause
	// constants. It rides onto agent_stopped as `stop_cause` (mg-a95f).
	stopCause string

	// lastWakeAt is when a WAKE nudge was last DELIVERED to this agent's PTY —
	// the per-agent state of the wake-cycle policy's rules (see wakepolicy.go).
	// Guarded by wakeMu rather than mu on purpose: the policy is evaluated on
	// the nudge path, which goes on to take mu to write the PTY, and the two
	// locks must not nest.
	//
	// suppressRunSince/suppressRunCount are the state of the policy's BOUND
	// (mg-3a8a): when the current unbroken run of suppressions began, and how
	// many wakes it has declined. Both reset when a wake is delivered. They are
	// deliberately separate from lastWakeAt, because a run can start without any
	// wake ever having been delivered — rule 2 suppresses from the first attempt.
	// wakeSuppressionBound overrides DefaultWakeSuppressionBound; zero means the
	// default.
	wakeMu               sync.Mutex
	lastWakeAt           time.Time
	suppressRunSince     time.Time
	suppressRunCount     int
	wakeSuppressionBound time.Duration

	mu sync.Mutex
}

// GetStatus returns the agent's current status, safe for concurrent use.
func (a *Agent) GetStatus() AgentStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Status
}

// SetRateLimited records (or clears) the usage-limit condition for this agent.
// It is idempotent: setting the same value twice is a no-op, so the modal
// watcher can call it on every gate evaluation without churning
// RateLimitedSince. Setting true stamps RateLimitedSince with the current time;
// clearing resets it to zero. Safe for concurrent use — the modal watcher
// goroutine calls this while status/diagnose readers hold the same lock.
func (a *Agent) SetRateLimited(v bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if v == a.RateLimited {
		return
	}
	a.RateLimited = v
	if v {
		a.RateLimitedSince = time.Now()
	} else {
		a.RateLimitedSince = time.Time{}
	}
}

// IsRateLimited reports whether the agent is currently flagged as rate-limited.
func (a *Agent) IsRateLimited() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.RateLimited
}

// pidAlive reports whether a process with the given pid is currently running,
// via kill(pid, 0): a nil error means the process exists and is signalable.
// A pid <= 0 is treated as dead.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// alive reports whether the agent's OS process is still running. A closed done
// channel (cmd.Wait has returned and reaped the process) or a pid that no
// longer answers signal 0 both mean not alive. Stop and Spawn use this to
// detect a stale registry entry whose process has died (gh #19) — a crew
// agent that exited cleanly without re-arming, a crash whose respawn failed,
// etc. — so stop can clear it and start can overwrite it.
func (a *Agent) alive() bool {
	select {
	case <-a.done:
		return false
	default:
	}
	return pidAlive(a.PID)
}

// StopRequested reports whether this agent's exit was asked for by a Stop and,
// if so, which stop path asked (one of the StopCause constants). It reads the
// same two fields waitAndHandle uses to choose agent_stopped over
// agent_crashed, so pogod's OnExit hook can tell a deliberate stop from a
// crash when it reports on the respawn that follows. Without it every A6
// restart_failed said CRASHED, including about an agent the operator had just
// stopped on purpose (drellem2/pogo#159).
func (a *Agent) StopRequested() (requested bool, cause string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stopRequested, a.stopCause
}

// Alive reports whether the agent's OS process is still running. Exported for
// the scheduler's stale-mail-check GC (gh drellem2/macguffin #15), which must
// distinguish a live agent from one whose process has died.
func (a *Agent) Alive() bool { return a.alive() }

// ProviderID returns the id of the harness provider resolved for this agent
// at spawn time ("claude", "codex", "pi", "cursor"), or "" for a bare-registry spawn.
// The field is immutable after construction, so no lock is needed. Exposed so
// integration tests can assert which provider the resolution chain actually
// picked (per-type config vs global default vs built-in fallback).
func (a *Agent) ProviderID() string {
	if a.provider == nil {
		return ""
	}
	return a.provider.ID
}

// eventAgent returns the agent identity string used in event log envelopes.
// Mirrors the identity convention from docs/event-log.md: crew-<name> or cat-<name>.
func (a *Agent) eventAgent() string {
	if a.Type == TypeCrew {
		return "crew-" + a.Name
	}
	return "cat-" + a.Name
}

// emitSpawned records an agent_spawned event for both fresh spawns and respawns.
func (a *Agent) emitSpawned() {
	details := map[string]any{
		"agent_type": string(a.Type),
		"pid":        a.PID,
	}
	if a.PromptFile != "" {
		details["prompt_file"] = a.PromptFile
	}
	if a.WorktreeDir != "" {
		details["worktree"] = a.WorktreeDir
	}
	addCorr(details, a.Corr)
	events.Emit(context.Background(), events.Event{
		EventType:  "agent_spawned",
		Agent:      a.eventAgent(),
		WorkItemID: a.WorkItemID,
		Repo:       a.SourceRepo,
		Details:    details,
	})
}

// AgentCommandConfig provides the explicitly-configured command template and
// harness provider for a given agent type. This interface decouples the agent
// package from the config package (config.AgentsConfig satisfies it).
//
// AgentCommand returns "" when no explicit command is configured — the
// Registry then falls back to the resolved provider's CommandTemplate.
// AgentProvider returns the configured provider id for the type (per-type
// override, else the global default); it feeds the per-spawn provider
// resolution chain in resolveProvider.
type AgentCommandConfig interface {
	AgentCommand(agentType string) string
	AgentProvider(agentType string) string
}

// Registry is the in-memory agent registry. Thread-safe.
type Registry struct {
	mu     sync.RWMutex
	agents map[string]*Agent

	// socketDir is where per-agent unix domain sockets live.
	socketDir string

	// serverPort is the spawning pogod's listening port, injected into every
	// agent as POGO_PORT (mg-0c1a5). Atomic because Spawn and Respawn read it
	// under r.mu and SetServerPort writes it without.
	serverPort atomic.Int64

	// cmdConfig provides agent command templates. May be nil (uses default).
	cmdConfig AgentCommandConfig

	// onExit is called when an agent process exits. Set by the registry owner
	// (pogod) to handle crew restarts and polecat cleanup.
	onExit func(a *Agent, err error)

	// onStart is called after an agent process has been SUCCESSFULLY started,
	// by any path: a fresh Spawn (boot auto-start, `pogo agent start`/`wake`,
	// polecat dispatch) or a Respawn. It runs after r.mu is released. Set by
	// pogod to retire conditions that assert the agent is not running
	// (mg-f474).
	onStart func(a *Agent)

	// onGateHeld is called when a kickoff was withheld because the harness is
	// parked on a pre-composer gate. See SetOnGateHeld.
	onGateHeld func(a *Agent, gate string)

	// providers is the pool of known harness descriptors, keyed by id
	// ("claude", "codex", "pi", "cursor"). pogod registers every provider at startup
	// (RegisterProvider); resolveProvider then picks one per spawn from the
	// precedence chain. Before mg-b31b the registry held a single global
	// provider plus a global hook pair — provider selection is now per-spawn,
	// so a mixed Claude/Codex fleet needs no pogod restart. An empty map is a
	// bare registry (unit tests): spawns fall back to pogo's built-in
	// nudge/PTY defaults and run no lifecycle hooks.
	//
	// Each spawn's resolved *Provider is stored on the Agent (Agent.provider),
	// so its PostSpawnHook / SessionHook / nudge dialect / PTY size travel with
	// that agent — including across a restart via the onExit hook.
	providers map[string]*Provider

	// defaultProviderID is the global-default provider id — the resolution
	// tier used when no --provider flag, prompt frontmatter, or per-agent-type
	// config selects one. pogod sets it from [agents] provider (which
	// POGO_AGENT_PROVIDER already folds in). Empty leaves the built-in
	// DefaultProviderID as the floor.
	defaultProviderID string

	// shutdown is set by StopAll to short-circuit any in-flight respawn
	// goroutines (scheduled by the OnExit hook for restart_on_crash agents)
	// so the registry can be torn down without an agent coming back. Resume
	// clears it when the daemon comes back to full mode.
	shutdown bool

	// generation is bumped every time the shutdown latch CHANGES — set by
	// StopAll, cleared by Resume. It is the drain barrier: a deferred respawn
	// goroutine captures the generation it was scheduled in and calls
	// RespawnFromGeneration, which refuses once the registry has moved on.
	//
	// Why a counter and not just the bool: the OnExit hook schedules a respawn
	// that sleeps 2s before firing (cmd/pogod/main.go), while StopAll returns
	// synchronously. A goroutine scheduled during teardown therefore fires
	// AFTER StopAll returned, and a stop->start round-trip inside that window
	// would clear the latch in time for the stale respawn to land alongside
	// the fresh auto-start sweep. Clearing the latch cannot close that window
	// — the window is on the wrong side of the clear. Bumping a generation on
	// both edges closes it by construction rather than by timing: every
	// goroutine scheduled at or before the clear holds a stale generation and
	// loses forever, however late it fires.
	//
	// It is not the only thing standing in that window — StopAll also drops
	// each stopped agent from the map, so a stale respawn of an agent present
	// at drain time already hits "not found". The generation is here because
	// that is emergent, spread across StopAll's cleanup loop and Respawn's
	// still-running check, and it protects an invariant that is easy to
	// re-break from either end. This makes it one local check at the point of
	// respawn.
	generation uint64

	// stallSchedules, when set, supplies the recurring cron schedules targeting
	// an agent so diagnose can suppress the stalled label during normal
	// between-cron idle (mg-5b23). pogod wires it to its scheduler; nil (the
	// default, and what unit tests use) disables cron-aware suppression.
	stallSchedules StallScheduleProvider

	// mailChecks, when set, reports whether an agent has a live mail-check
	// schedule so diagnose can turn RED on an EXPECTED agent that has no mail
	// delivery path (mg-de08). pogod wires it to its scheduler; nil (the
	// default, and what unit tests use) disables the check.
	mailChecks MailCheckProvider

	// eventContext, when set, reads the events.log context diagnose prints
	// beside its mail-loop verdict — last mail-check removal, last
	// wake_unconsumed (drellem2/pogo#232, #236). Context only; nil (the
	// default, and what unit tests use) omits it.
	eventContext DiagnoseEventContext

	// transcripts, when set, reads an agent's harness session transcript so
	// diagnose can report the synthetic-failure-turn class and ShouldRespawnAgent
	// can withhold a restart that cannot help (mg-8cdb / mg-18d0). pogod wires
	// it to internal/synthwatch; nil (the default, and what unit tests use)
	// leaves every behaviour exactly as it was before the detector existed.
	transcripts TranscriptScanner

	// schedulePauser, when set, lets Park/Wake pause and restore an agent's
	// pogod schedules (mg-41e1). pogod wires it to its scheduler; nil (bare
	// registry, scheduler disabled) makes park skip schedule handling.
	schedulePauser SchedulePauser

	// mailboxRegistrar, when set, provisions an agent's mg mailboxes at start
	// so it is addressable before anyone has mailed it (mg-7dc1). Since mg-d639
	// a send to an unregistered name is refused rather than filed, so without
	// this a freshly started agent is unreachable by mail from the moment it
	// starts. pogod wires it to `mg mail register`; nil (bare registry, no
	// macguffin) makes spawn skip provisioning.
	mailboxRegistrar MailboxRegistrar

	// startVerifier, when set, reports whether a freshly spawned polecat has
	// actually begun its work (claimed its mg work item) — the HARD
	// started-signal the post-spawn auto-renudge watcher gates on (mg-feb3).
	// pogod wires it to a macguffin-backed query; nil (bare registry, unit
	// tests) disables auto-renudge, so the initial nudge stands on its own.
	startVerifier StartVerifier
	// claimRestampVerifier, when set, reports whether a polecat has re-stamped
	// its work item's claim to its own pid — the HARD started-signal restored by
	// mg-7d6d for dispatches whose claim pogod took at spawn, where startVerifier
	// above proves nothing (mg-7254). nil means the re-stamp mechanism is
	// unavailable and those dispatches keep the weaker ready-composer fallback;
	// see claimrestamp.go on why installing it unconditionally would renudge
	// every healthy polecat.
	claimRestampVerifier ClaimRestampVerifier
	// startVerifyDelay / startVerifyMaxAttempts override the auto-renudge
	// timing. Zero means use the package defaults; only tests set these so they
	// don't have to wait the real 25s window. Immutable once agents spawn.
	startVerifyDelay       time.Duration
	startVerifyMaxAttempts int

	// claimReleaser returns a stopped polecat's mg work item to available/ so a
	// mid-flight stop does not strand the claim under a dead pid (mg-fb13). Nil
	// means the default MGClaimReleaser — the release happens without any
	// wiring, so a caller that never calls SetClaimReleaser still gets it.
	claimReleaser ClaimReleaser

	// dispatchGate refuses to dispatch a polecat onto a work item whose assignee
	// gates it away from automatic execution (mg-4798). Nil means the default
	// MGDispatchGate, which enforces config.DefaultNonDispatchableAssignees — so
	// the gate holds without any wiring, and a caller that never calls
	// SetDispatchGate still gets it. See dispatchgate.go.
	dispatchGate DispatchGate

	// dispatchPairingGate refuses to dispatch a polecat onto a work item whose
	// repository requires a paired work item that has not been filed (mg-0e24).
	// Nil means the default MGDispatchPairingGate, which names no repos and so
	// enforces nothing — unlike dispatchGate above, whose default enforces. The
	// difference is deliberate: this gate carries one deployment's policy, not a
	// platform rule. See dispatchpairing.go.
	dispatchPairingGate DispatchPairingGate

	// corrTagPrefix is `[events] corr_tag_prefix` (drellem2/pogo#307): the
	// work-item tag prefix whose value becomes `details.corr` on a polecat's
	// lifecycle events. "" — the zero value, and so every bare registry —
	// means no event carries corr. See corr.go.
	corrTagPrefix string
	// corrStoreRoot overrides the macguffin store the corr lookup reads; ""
	// resolves via macguffinStoreRoot. Tests only.
	corrStoreRoot string

	// strandedWorkGate refuses to dispatch a polecat onto a work item that
	// already has pushed, unmerged work on a polecat branch (mg-b468). Nil means
	// the default GitStrandedWorkGate, which scans — so the gate holds without any
	// wiring. Like dispatchGate it fails OPEN when it cannot answer, and unlike
	// every other gate here it consults nothing about liveness: a running polecat
	// is the precondition for stranded work, never a reason to stop looking. See
	// strandedgate.go.
	strandedWorkGate StrandedWorkGate

	// preservedWorktreeGate refuses to dispatch a polecat onto a work item whose
	// work is already sitting UNCOMMITTED in a retained worktree (mg-836c). Nil
	// means the default GitPreservedWorktreeGate, which scans — so the gate holds
	// without any wiring. It is the mid-flight twin of strandedWorkGate above:
	// that one is defined over commits and a polecat commits at the END, so the
	// state a crash or an outage actually leaves behind fell between them. Fails
	// OPEN when the polecats dir cannot be reached and CLOSED on a tree it found
	// but could not read. See preservedgate.go.
	preservedWorktreeGate PreservedWorktreeGate

	// mergedWorkGate refuses to dispatch a polecat onto a work item whose branch
	// has ALREADY MERGED (mg-9d4e) — the case that opens the moment
	// strandedWorkGate's stops applying. Nil DISARMS it, and that is the one
	// default here that is not a functional implementation: the answer lives in
	// the refinery's history, which this package may not import, so there is
	// nothing to fall back to. cmd/pogod installs it. See mergedgate.go.
	mergedWorkGate MergedWorkGate

	// loadGate refuses to dispatch a worker onto a host the fleet is already
	// using most of (mg-1b8c). Nil means the default HostLoadGate, which
	// measures — so the gate holds without any wiring. Unlike the two gates
	// above it fails OPEN on a failed or unattributable measurement, and its
	// refusal is retryable. See dispatchload.go.
	loadGate LoadGate

	// dispatchCap bounds how many workers may be live in ONE repository, and
	// holds part of that budget for the refinery (mg-3977). The zero value
	// disarms it; cmd/pogod installs cfg.DispatchCap, whose default is armed.
	//
	// It sits beside loadGate rather than inside it because it answers the
	// question loadGate cannot answer in time: seven `go test ./...` runs do
	// not show up in a CPU sample at the moment the seventh is dispatched, they
	// show up a minute later when all seven compile at once. See
	// dispatchrepocap.go.
	dispatchCap config.DispatchCapConfig

	// loadGateCfg is the load gate's mark, `[dispatch] load_gate_fleet_share`
	// (drellem2/pogo#202). Read through loadGatePolicy, which returns the
	// shipped default until loadGateCfgSet — so a Registry nobody configured
	// keeps the gate ARMED, unlike dispatchCap, whose zero value disarms. A
	// zero mark here disarms only when it was set on purpose.
	loadGateCfg    config.DispatchLoadGateConfig
	loadGateCfgSet bool

	// refineryActivity is how the cap above learns whether the refinery has a
	// merge request for a repo, so it can hold a slot back. Nil means the
	// reserve is unenforced — the cap still caps, it simply cannot tell an idle
	// refinery from one it failed to ask.
	refineryActivity RefineryActivity
	// mergeQueue is how the cap learns WHICH workers' branches are in the
	// refinery's queue, so up to MergeQueuedCredit of them stop counting
	// (mg-976f). Nil means nobody is excused — every live worker counts.
	mergeQueue MergeQueueReader
	// flowReader reads a work item's state carrier for the review-slot
	// reserve (mg-bf42). Nil means MGFlowReader{}.
	flowReader FlowReader
	// itemStatusReader reads a work item's status, so the per-repo cap can
	// leave out a worker whose item is already terminal and /agents can report
	// it (drellem2/pogo#128). Nil means MGItemStatusReader{}.
	itemStatusReader ItemStatusReader

	// repoResolver turns a work item's `repo` field into the path the cap
	// counts workers in, when that field is a bare NAME rather than a path.
	// Nil leaves such names unresolved, and RepoOccupancyFor then says so
	// instead of reporting an unresolvable name as an empty repository —
	// which is the whole of mg-cd4a. See reporesolve.go.
	repoResolver RepoResolver

	// workItemClaimer takes a dispatched polecat's work item out of available/
	// BEFORE its process starts, so ownership no longer depends on the polecat
	// reaching its own `mg claim` step — which requires a model-API turn, and so
	// never happened at all for a polecat wedged on 529s (mg-7254). Nil means the
	// default MGWorkItemClaimer; like the gate above, the claim holds without any
	// wiring. See spawnclaim.go.
	workItemClaimer WorkItemClaimer

	// spawnClaimsInFlight names the work items whose spawn-time claim pogod holds
	// right now for a dispatch that has not finished — the window between
	// claimForSpawn and the agent being registered, in which the claim is pogod's
	// and no agent yet answers for it. The stranded-claim check reads it to tell
	// "no agent YET" from "no agent EVER" (mg-790f); without it, a second dispatch
	// would adopt the claim of a first that is merely slow inside Spawn. Nil is
	// the empty ledger; beginSpawnClaim fills it in. See spawnclaimadopt.go.
	spawnClaimsInFlight map[string]inFlightSpawnClaim

	// spawnRequestsInFlight is the in-flight spawn REQUEST ledger: every
	// spawn-polecat / start handler that is mid-flight, keyed by "item:<id>" and
	// "name:<name>" (drellem2/pogo#265). Unlike spawnClaimsInFlight it opens at
	// the handler's ENTRY, so it covers the pre-claim window the live-owner gate
	// cannot see. Nil is the empty ledger. See spawnrequestledger.go.
	spawnRequestsInFlight map[string]spawnRequestInFlight

	// spawnRequestHeldHook, when non-nil, is called by handleSpawnPolecat and
	// handleStart right after their ledger entry opens. Tests only: it is how a
	// test holds a spawn mid-flight to fire a concurrent second one at it.
	spawnRequestHeldHook func(route, name, workItemID string)

	// remainderDeclarer reads whether a dispatched work item carries the
	// `declares-remainder` tag, so handleSpawnPolecat can PREPEND the warning
	// that `mg done` will refuse the item without a successor (mg-a367). Nil
	// means the default MGRemainderDeclarer — like the gate above, the warning
	// holds without any wiring, which is the entire point: the control it
	// replaces was a line in the coordinator's instructions and failed three
	// times by being forgotten. It refuses nothing. See remainderdeclaration.go.
	remainderDeclarer RemainderDeclarer

	// workItemTyper reads a work item's `type` marker so handleSpawnPolecat can
	// route it through the closed type→template map when no --template was
	// given (mg-9a04). Nil means the default MGWorkItemTyper — like the gate
	// above, the routing holds without any wiring. See templateroute.go.
	workItemTyper WorkItemTyper

	// workItemBrancher reads a work item's `branch:` field so handleSpawnPolecat
	// can default --branch from it (drellem2/pogo#176). Nil means the default
	// MGWorkItemBrancher. See spawntarget.go.
	workItemBrancher WorkItemBrancher

	// draining, when true, makes handleSpawnPolecat refuse to dispatch new
	// polecats — the drain half of the pogo self-deploy path (mg-cae1 /
	// mg-6afa). Only pogod knows its children and controls dispatch, so the
	// drain STATE lives here; the out-of-band bin/pogo-self-deploy driver flips
	// it on (POST /agents/drain), polls PolecatCount() down to zero, then
	// rebuilds+restarts pogod. Guarded by mu. Reset to false on every pogod
	// start (the zero value) — a fresh daemon always dispatches.
	draining bool
}

// SetStallScheduleProvider installs the cron-schedule lookup used by diagnose to
// distinguish by-design between-cron idle from a genuine wedge. Call once at
// startup before agents are diagnosed.
func (r *Registry) SetStallScheduleProvider(p StallScheduleProvider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stallSchedules = p
}

// SetMailCheckProvider installs the mail-check lookup used by diagnose to
// detect an EXPECTED agent with no mail delivery path (mg-de08). Call once at
// startup before agents are diagnosed.
func (r *Registry) SetMailCheckProvider(p MailCheckProvider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mailChecks = p
}

// SetDiagnoseEventContext installs the events.log reader diagnose uses for
// its mail-loop context lines. Call once at startup.
func (r *Registry) SetDiagnoseEventContext(c DiagnoseEventContext) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.eventContext = c
}

// SetTranscriptScanner installs the harness-transcript reader used by diagnose
// and by ShouldRespawnAgent to detect — and refuse to restart — an agent that is
// failing every turn locally (mg-8cdb). Call once at startup.
func (r *Registry) SetTranscriptScanner(s TranscriptScanner) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.transcripts = s
}

// SetOnExit sets the callback invoked when any agent exits.
func (r *Registry) SetOnExit(fn func(a *Agent, err error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onExit = fn
}

// SetOnStart sets the callback invoked after any agent has been successfully
// started — by Spawn or by Respawn alike, which is the point: a condition that
// says "this agent is gone" must be retired by the agent coming back, not only
// by the one path that raised it (mg-f474). It is never called for a start
// that failed, and it runs outside the registry lock.
func (r *Registry) SetOnStart(fn func(a *Agent)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onStart = fn
}

// fireOnStart registers a crew agent's mailbox (mg-d2342) and invokes the
// onStart callback, if one is set. No-op when a is nil. It is the one point both
// Spawn and respawn pass through. Callers MUST NOT hold r.mu.
func (r *Registry) fireOnStart(a *Agent) {
	if a == nil {
		return
	}
	if a.Type == TypeCrew {
		a.Safely("registry.registerCrewMailbox", func() { r.registerCrewMailbox(a) })
	}
	r.mu.RLock()
	cb := r.onStart
	r.mu.RUnlock()
	if cb != nil {
		a.Safely("registry.onStart", func() { cb(a) })
	}
}

// SetDraining toggles drain mode. While draining, handleSpawnPolecat refuses
// new polecat dispatch (503) so the fleet quiesces to a safe boundary before a
// pogod redeploy bounces it. Crew agents are unaffected — they re-read durable
// state on restart, so they are bounced, not drained (see mg-6afa mechanism 3).
// The driver flips this on, waits for PolecatCount() to reach zero, then
// rebuilds+restarts. Idempotent.
func (r *Registry) SetDraining(draining bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.draining = draining
}

// Draining reports whether drain mode is active.
func (r *Registry) Draining() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.draining
}

// PolecatInfo is a snapshot of one live polecat, enough for the self-deploy
// driver to report drain progress and — on a forced hard bounce — unclaim the
// orphaned work item and gc the orphaned worktree (mg-6afa MVP guard b).
type PolecatInfo struct {
	Name        string `json:"name"`
	PID         int    `json:"pid"`
	WorkItemID  string `json:"work_item_id,omitempty"`
	WorktreeDir string `json:"worktree_dir,omitempty"`
	SourceRepo  string `json:"source_repo,omitempty"`
}

// Polecats returns a snapshot of every live polecat (Type==TypePolecat whose
// process is still alive). The driver polls this during drain; a forced bounce
// reads WorkItemID/WorktreeDir/SourceRepo off it to clean up after itself.
func (r *Registry) Polecats() []PolecatInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []PolecatInfo
	for _, a := range r.agents {
		if a.Type == TypePolecat && a.alive() {
			out = append(out, PolecatInfo{
				Name:        a.Name,
				PID:         a.PID,
				WorkItemID:  a.WorkItemID,
				WorktreeDir: a.WorktreeDir,
				SourceRepo:  a.SourceRepo,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PolecatCount returns the number of live polecats — the readout the driver
// polls down to zero before a drained redeploy.
func (r *Registry) PolecatCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, a := range r.agents {
		if a.Type == TypePolecat && a.alive() {
			n++
		}
	}
	return n
}

// SetCommandConfig sets the agent command configuration.
func (r *Registry) SetCommandConfig(cfg AgentCommandConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cmdConfig = cfg
}

// SessionHookFunc is the signature of a lifetime-scoped agent hook. The ctx
// passed in is cancelled when the agent's PTY exits; the function is expected
// to block (goroutine-style) until then. Sibling to PostSpawnHook, which runs
// only for a bounded post-spawn window — see mg-4421 / mg-ef6b for the
// motivation (mid-session modal watchers need lifetime scope, not spawn scope).
//
// Both hooks live on the Provider descriptor (Provider.PostSpawnHook /
// Provider.SessionHook). They are applied per-spawn off the agent's resolved
// provider, not off a registry-global field — so a Codex polecat and a Claude
// crew agent in the same fleet each run their own provider's hooks.
type SessionHookFunc func(ctx context.Context, a *Agent)

// RegisterProvider adds a harness provider to the registry's per-spawn
// resolution pool, keyed by p.ID. pogod registers every known provider at
// startup (claude, codex, pi); resolveProvider then picks one per spawn from the
// precedence chain. Registering the same id twice replaces the earlier entry.
// A nil provider is ignored.
func (r *Registry) RegisterProvider(p *Provider) {
	if p == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.providers == nil {
		r.providers = make(map[string]*Provider)
	}
	r.providers[p.ID] = p
}

// SetDefaultProvider sets the global-default provider id — the resolution tier
// consulted when no --provider flag, prompt frontmatter, or per-agent-type
// config selects one. pogod sets this from [agents] provider (which
// POGO_AGENT_PROVIDER already folds in). Empty leaves the built-in
// DefaultProviderID as the resolution floor.
func (r *Registry) SetDefaultProvider(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.defaultProviderID = id
}

// resolveProvider walks the per-spawn provider precedence chain and returns the
// harness descriptor for one spawn. See resolveProviderLocked for the chain and
// error semantics. Takes the read lock; callers must NOT already hold r.mu.
func (r *Registry) resolveProvider(agentType AgentType, flagProvider, frontmatterProvider string) (*Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.resolveProviderLocked(agentType, flagProvider, frontmatterProvider)
}

// resolveProviderLocked is the lock-free core of resolveProvider. The caller
// must hold r.mu (read or write); Spawn calls it directly because it already
// holds the write lock.
//
// Precedence, highest wins:
//
//  1. flagProvider        — explicit --provider override (spawn-polecat)
//  2. frontmatterProvider — provider: key in the agent prompt's frontmatter
//  3. per-type / global config — [agents.<type>] provider, then [agents] provider
//  4. registry default    — SetDefaultProvider (pogod: [agents] provider / env)
//  5. built-in default    — DefaultProviderID ("claude")
//
// An unknown id from the flag tier is a hard error — the caller explicitly
// asked for that provider, so failing fast beats silently spawning the wrong
// harness. An unknown id from any lower tier (frontmatter, config, default)
// logs a warning and falls back to the built-in default, so a stale config or
// prompt degrades gracefully instead of wedging the spawn.
//
// Returns (nil, nil) for a bare registry with no providers registered — the
// degenerate unit-test case — which tells Spawn to fall back to pogo's
// built-in nudge/PTY defaults and run no lifecycle hooks.
func (r *Registry) resolveProviderLocked(agentType AgentType, flagProvider, frontmatterProvider string) (*Provider, error) {
	// Bare registry: nothing registered, nothing to resolve.
	if len(r.providers) == 0 {
		return nil, nil
	}

	id, tier := flagProvider, "--provider flag"
	if id == "" {
		id, tier = frontmatterProvider, "provider: frontmatter"
	}
	if id == "" && r.cmdConfig != nil {
		id, tier = r.cmdConfig.AgentProvider(string(agentType)), "config"
	}
	if id == "" {
		id, tier = r.defaultProviderID, "global default"
	}
	if id == "" {
		id, tier = DefaultProviderID, "built-in default"
	}

	if p := r.providers[id]; p != nil {
		return p, nil
	}

	// Unknown id. The flag is an explicit, just-typed request: fail fast so a
	// typo never silently spawns the wrong harness.
	if tier == "--provider flag" {
		return nil, fmt.Errorf("unknown agent provider %q (known: %s)", id, r.knownProviderIDsLocked())
	}
	// Lower tiers: warn and fall back to the built-in default rather than
	// wedging the spawn (never a silent wrong-provider spawn — the warning is
	// the trace).
	log.Printf("WARNING: unknown agent provider %q (from %s); falling back to %q",
		id, tier, DefaultProviderID)
	if p := r.providers[DefaultProviderID]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("unknown agent provider %q and built-in default %q is not registered",
		id, DefaultProviderID)
}

// knownProviderIDsLocked returns the registered provider ids, sorted and
// comma-joined, for use in error messages. Caller must hold r.mu.
func (r *Registry) knownProviderIDsLocked() string {
	ids := make([]string, 0, len(r.providers))
	for id := range r.providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return strings.Join(ids, ", ")
}

// spawnDefaults returns the nudge profile and PTY winsize for a freshly-spawned
// agent, sourced from its resolved per-spawn provider — or pogo's built-in
// defaults when the provider is nil (bare registry).
func spawnDefaults(p *Provider) (NudgeProfile, *pty.Winsize) {
	nudge := DefaultNudgeProfile
	winsize := &pty.Winsize{Cols: defaultPTYCols, Rows: defaultPTYRows}
	if p != nil {
		nudge = p.Nudge
		if p.PTYSize != nil {
			winsize = &pty.Winsize{Cols: p.PTYSize.Cols, Rows: p.PTYSize.Rows}
		}
	}
	return nudge, winsize
}

// invokeSessionHook spawns the agent's resolved-provider session hook (if any)
// on a fresh goroutine bound to ctx. The ctx is cancelled by a watcher
// goroutine when the agent's Done() channel closes, so the hook tears down
// without callers having to wire OnExit plumbing.
//
// The hook is read off a.provider — the agent's own per-spawn provider — so a
// restarted agent re-arms its own provider's watcher, never a registry-global
// one. Called from Spawn / Respawn while r.mu is already held exclusively.
func (r *Registry) invokeSessionHook(a *Agent) {
	if a.provider == nil || a.provider.SessionHook == nil {
		return
	}
	fn := a.provider.SessionHook
	ctx, cancel := context.WithCancel(context.Background())
	a.GoSafe("agent.sessionHookCancel", func() {
		// Deferred so the hook's ctx is cancelled even if this goroutine dies
		// on a panic — an uncancelled ctx would leak the hook for the life of
		// the daemon.
		defer cancel()
		<-a.done
	})
	a.GoSafe("provider.SessionHook", func() { fn(ctx, a) })
}

// commandTemplate returns the command template for the given agent type and
// resolved provider.
//
// Precedence: an explicit per-type or global [agents] command (config file or
// POGO_AGENT_COMMAND env) wins; otherwise the resolved provider's
// CommandTemplate supplies the default. Returns "" only in the degenerate case
// where neither a config command nor a provider is available — pogod always
// resolves a provider, so this happens only in bare-registry unit tests, where
// ExpandCommand then surfaces a clear "expanded to empty string" error.
func (r *Registry) commandTemplate(agentType AgentType, p *Provider) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.cmdConfig != nil {
		if cmd := r.cmdConfig.AgentCommand(string(agentType)); cmd != "" {
			return cmd
		}
	}
	if p != nil {
		return p.CommandTemplate
	}
	return ""
}

// NewRegistry creates an agent registry. socketDir is created if needed, and
// is refused outright if another user owns it — see secureSocketDir.
func NewRegistry(socketDir string) (*Registry, error) {
	if err := secureSocketDir(socketDir); err != nil {
		return nil, err
	}
	return &Registry{
		agents:    make(map[string]*Agent),
		providers: make(map[string]*Provider),
		socketDir: socketDir,
	}, nil
}

// SetServerPort records the port this pogod listens on, so every agent it
// spawns (and respawns) gets POGO_PORT set to it. pogod calls it once the
// listener is bound; until then — and in a bare test registry — POGO_PORT is
// left to whatever the inherited environment says (mg-0c1a5).
func (r *Registry) SetServerPort(port int) {
	r.serverPort.Store(int64(port))
}

// ServerPort reports the port recorded by SetServerPort, or 0.
func (r *Registry) ServerPort() int {
	return int(r.serverPort.Load())
}

// ProcessName returns an agent's DISPLAY label.
// Crew: pogo-crew-<name>, Polecat: pogo-cat-<name>
//
// This is NOT a process name and NOT discoverable with pgrep. Nothing sets it
// on any process: agents are spawned as their harness command (claude, codex,
// a test's fake-agent), and a harness that exec's — as fake-agent does with
// `exec sleep 86400` — replaces even that argv. `pgrep -f pogo-crew-mayor`
// against a live, healthy mayor matches nothing (measured, mg-710c).
//
// It is used for human-facing display (`pogo agent list`, `pogo agent info`),
// as the process_name field in the /agents JSON, and injected into the agent's
// environment as POGO_PROCESS_NAME. To find an agent's pid, ask pogod — the
// registry's recorded pid via /agents is the authoritative source. Never grep
// the process table for this string; it will always come back empty, and empty
// reads as "the agent is gone" (mg-de08).
func ProcessName(agentType AgentType, name string) string {
	if agentType == TypeCrew {
		return "pogo-crew-" + name
	}
	return "pogo-cat-" + name
}

// SpawnRequest contains everything needed to spawn an agent.
type SpawnRequest struct {
	Name           string
	Type           AgentType
	Command        []string // e.g. ["claude", "--append-system-prompt", "<prompt content>"]
	Env            []string // additional env vars; carried on the Agent and re-applied on Respawn (gh #165)
	BaseEnv        []string // env applied BENEATH the identity catalogue (crew `env` frontmatter, gh #263); carried and re-applied on Respawn
	PromptFile     string   // path to prompt file (optional)
	Dir            string   // working directory for the process (optional)
	WorktreeDir    string   // git worktree path for polecat isolation (optional)
	SourceRepo     string   // original repo path for worktree removal (optional)
	InitialNudge   string   // if set, pogod sends this nudge after spawn to bypass the CLI interactive prompt
	RestartOnCrash bool     // if true, pogod respawns this agent when it exits unexpectedly
	WorkItemID     string   // mg work item id this agent is assigned to (polecats); empty for crew/general agents
	TargetBranch   string   // branch the polecat's work is aimed at; "" = repo default (mg-faa29)
	Corr           string   // correlation id from the work item's tags (drellem2/pogo#307); "" = none, and no event carries corr
	ClaimedAtSpawn bool     // pogod claimed WorkItemID before this process started (mg-7254); retires the claim as a started-signal

	// Provider is the harness descriptor resolved for this one spawn. The
	// handlers that build the command from a provider's template
	// (handleSpawnPolecat, StartCrewAgent) resolve it up-front and pass it
	// here. When nil — the generic POST /agents path and bare-registry tests —
	// Spawn resolves it itself by agent type. It supplies the nudge dialect,
	// PTY size, prompt-injection strategy, and lifecycle hooks for the agent.
	Provider *Provider

	// Model is the MODEL this one spawn runs on, already resolved through
	// ResolveModel by the caller (--model flag > model: frontmatter). Spawn
	// translates it into argv via the provider's ModelFlag and appends it to
	// Command; a provider that cannot express a model selection fails the
	// spawn rather than dropping the request.
	//
	// Empty means "no selection" — pogo passes no model argument and the
	// harness uses the user's own configuration. That is the normal case and
	// the deliberate default; see internal/agent/model.go for the outage
	// behind it.
	Model string

	// PromptSource is the operator-editable prompt PromptFile was synthesized
	// from (crew only; set by startCrewAgent). When set, respawn regenerates
	// PromptFile from it before re-exec instead of reusing the copy written at
	// spawn. Empty means PromptFile is used as-is on every restart.
	PromptSource string
}

// layerEnv assembles the layers pogo puts on top of pogod's own environment
// for an agent process. Spawn and respawn both build it here, so a restarted
// agent gets the same environment as the one it replaces. The ORDER is the
// contract, because exec.Cmd keeps the last assignment of a duplicated key:
//
//  1. base: SpawnRequest.BaseEnv — a crew prompt's `env` frontmatter. Lowest,
//     so a prompt cannot rename an agent or point it at another mailbox.
//  2. identity: the catalogue variables (agentIdentityEnv).
//  3. spawn: SpawnRequest.Env — for a polecat the core budget, the
//     dispatcher's --env, then POGO_ROLE last (polecatSpawnEnv).
//
// It does not include os.Environ(): callers write
// `append(os.Environ(), layerEnv(...)...)` so the root stays visible to the
// gitceiling inheritance guard. Shape after processEnv in drellem2/pogo#268
// (Redjive2).
func layerEnv(base, identity, spawn []string) []string {
	env := make([]string, 0, len(base)+len(identity)+len(spawn))
	env = append(env, base...)
	env = append(env, identity...)
	return append(env, spawn...)
}

// ErrAgentAlreadyRunning is returned by Spawn when a live agent is already
// registered under the requested name.
//
// It is a sentinel rather than a bare formatted string because the crew
// auto-start sweep has to tell "someone else started it first" (benign, and
// the idempotent outcome the sweep wants) apart from a real spawn failure.
// `pogo server start` now runs that sweep against a daemon whose own boot
// sweep may still be in flight, so losing the race is an expected outcome on
// the common path, not an exceptional one — and reporting it as a failure
// would make the command exit non-zero on a fleet it correctly left alone.
var ErrAgentAlreadyRunning = errors.New("already running")

// Spawn starts a new agent process with a PTY.
func (r *Registry) Spawn(req SpawnRequest) (*Agent, error) {
	// Validate before taking the lock or touching the filesystem: a name pogod
	// cannot bind an attach socket for is rejected outright rather than spawned
	// with attach quietly unavailable (mg-ef80). This is the choke point every
	// spawn path funnels through — the generic POST /agents, StartCrewAgent,
	// and handleSpawnPolecat.
	if err := ValidateAgentName(req.Name); err != nil {
		return nil, err
	}

	// Registered BEFORE the lock's defer so it runs AFTER the unlock (defers
	// are LIFO): the onStart callback must not run under r.mu.
	var started *Agent
	defer func() { r.fireOnStart(started) }()

	// Resolve the provider and run any slow receipt-hook preparation (pi's
	// extension preflight) BEFORE taking the write lock, so it stalls only
	// this spawn and never registry readers or other spawns (mg-c8aa0). The
	// installReceiptHook call below, under the lock, then hits a warm cache.
	if req.Provider == nil {
		r.mu.RLock()
		p, perr := r.resolveProviderLocked(req.Type, "", "")
		r.mu.RUnlock()
		if perr != nil {
			return nil, fmt.Errorf("resolve provider: %w", perr)
		}
		req.Provider = p
	}
	prewarmReceiptHook(req.Provider, req.Command)

	r.mu.Lock()
	defer r.mu.Unlock()

	if existing, exists := r.agents[req.Name]; exists {
		if existing.alive() {
			// Wrapped, not replaced: the message still reads "agent %q already
			// running" for the string-matching callers that predate the
			// sentinel (api.go's spawn-error classifier).
			return nil, fmt.Errorf("agent %q %w", req.Name, ErrAgentAlreadyRunning)
		}
		// Dead-process registry semantics (gh #19): the existing registration's
		// process has died (clean exit without re-arm, crash whose respawn
		// failed, …). Treat it as a stale entry — tear it down and proceed with
		// the fresh spawn below, overwriting it — so `start` just works instead
		// of refusing against a dead pid.
		log.Printf("agent %s: overwriting stale registration (previous pid=%d is dead)", req.Name, existing.PID)
		existing.Cleanup()
		delete(r.agents, req.Name)
	}

	if len(req.Command) == 0 {
		return nil, fmt.Errorf("command is required")
	}

	// Resolve the harness provider for this one spawn. handleSpawnPolecat /
	// StartCrewAgent resolve it up-front (they build the command from the
	// provider's template) and pass it in req.Provider; the generic
	// POST /agents path and bare-registry tests leave it nil, so resolve it
	// here by agent type. A nil result is fine — pogo's built-in defaults
	// apply.
	provider := req.Provider
	if provider == nil {
		p, perr := r.resolveProviderLocked(req.Type, "", "")
		if perr != nil {
			return nil, fmt.Errorf("resolve provider: %w", perr)
		}
		provider = p
	}

	// Apply the resolved model selection, if any, by asking the provider to
	// translate it into argv. This is the single site where a model reaches a
	// command line, so every spawn path — spawn-polecat, StartCrewAgent, the
	// generic POST /agents — gets identical treatment, and a provider that
	// cannot express the request fails the spawn here rather than starting a
	// worker on a model nobody chose.
	//
	// It runs BEFORE the argv prompt-append below, so the model flag and its
	// value stay among the flags instead of landing after the harness's
	// trailing positional message.
	command, cmdErr := applyModel(req.Command, provider, req.Model)
	if cmdErr != nil {
		return nil, cmdErr
	}

	// Deliver the initial prompt as a trailing positional argv element when the
	// provider declares InitialPromptViaArgv (pi: `pi [messages...]`). Argv
	// delivery replaces the PTY initial-nudge path below: a differential-render
	// TUI can redraw near-continuously, the idle window the typed nudge waits
	// for never opens, and the nudge times out leaving the agent taskless
	// forever (gh #26). The harness reads argv before its TUI even starts, so
	// there is no idle-window race. The command is copied, not appended in
	// place, so the caller's slice is never mutated; the stored a.Command
	// carries the prompt so restart-on-crash re-delivers it via re-exec.
	promptViaArgv := provider != nil && provider.InitialPromptViaArgv && req.InitialNudge != ""
	if promptViaArgv {
		// Extend `command`, NOT req.Command: the model argv applied just above
		// lives only in `command`, and rebuilding from req.Command here would
		// drop it — silently, and only for the argv-prompt providers (pi,
		// cursor), which is the shape of bug that ships.
		command = append(append([]string(nil), command...), req.InitialNudge)
		log.Printf("agent %s: delivering initial prompt via argv (provider %q)", req.Name, provider.ID)
	}

	// Install the harness's prompt-submission hook and tell the hook process
	// where to append. "" means this agent cannot prove delivery, and nudges to
	// it fall back to wait-idle (see receipthook.go). A provider that carries
	// its hook on the command line (pi's `-e`) gets it added to command here,
	// so it runs before the command is built.
	receipt := installReceiptHook(provider, req.Name, req.Dir, command)
	command = receipt.command
	receiptFile := receipt.file

	cmd := exec.Command(command[0], command[1:]...)
	if req.Dir != "" {
		cmd.Dir = req.Dir
	}

	// And the harness's post-tool hook, which is what lets a send to an agent
	// nobody is running stop looking exactly like a send to a live one
	// (mg-d924). Best-effort for the same reason the receipt is.
	installMailRecipientHook(provider, req.Name, req.Dir)

	// Inject agent identity env vars, assembled THROUGH the catalogue in
	// workerenv.go rather than from literals here. The catalogue is what
	// `pogo agent env` reports, so a variable cannot be injected without
	// appearing in the report — which is the property mg-fbaf was filed about:
	// an environment that exists and is believed absent.
	procName := ProcessName(req.Type, req.Name)
	injectedEnv := envAssignments(agentIdentityEnv(req.Name, req.Type, procName, req.PromptFile, receiptFile, r.ServerPort()))

	cmd.Env = append(os.Environ(), layerEnv(req.BaseEnv, injectedEnv, req.Env)...)
	// And its own pid as $POGO_PID, which only the started process can know
	// (mg-4a941): without it every claim mg stamps from inside the agent is
	// under mg's own, instantly dead, pid.
	exportOwnPID(cmd)

	// Seed the harness's first-run state (Claude: hasCompletedOnboarding) into
	// the profile this environment points at, so a token-only fresh install
	// does not stop on the theme picker (drellem2/pogo#286).
	seedHarnessProfile(provider, req.Name, command, cmd.Env)

	// Deliver the persona prompt to a ContextFile-injection provider (Codex
	// reads AGENTS.override.md from its working directory). Must happen before
	// the process starts so the harness picks it up on launch. A no-op for
	// flag/env-injection providers like Claude.
	if err := writeContextFilePrompt(provider, req.PromptFile, req.Dir); err != nil {
		return nil, fmt.Errorf("context-file prompt injection: %w", err)
	}

	// Resolve the nudge dialect and PTY winsize from this spawn's provider.
	nudge, winsize := spawnDefaults(provider)

	// Start with PTY — master fd returned, slave becomes controlling terminal.
	// Set a sensible default winsize so the agent's TUI doesn't render at the
	// kernel default (0×0, which Ink falls back to 80×24). Real attach clients
	// overwrite this via the resize frame on connect; the goal here is just to
	// avoid a degenerate initial size.
	//
	// Isolation guarantee (gh #22): pty.StartWithSize forces SysProcAttr
	// Setsid+Setctty, so every agent runs in its own session and process
	// group with the PTY slave as its controlling terminal. A signal aimed
	// at one agent's group (or at pogod's) therefore never cascades to
	// pogod or sibling agents. TestSpawnProcessGroupIsolation guards this.
	master, slave, err := startPTY(cmd, winsize)
	if err != nil {
		return nil, fmt.Errorf("pty start: %w", err)
	}

	a := &Agent{
		Name:           req.Name,
		PID:            cmd.Process.Pid,
		Type:           req.Type,
		StartTime:      time.Now(),
		Command:        command,
		Status:         StatusRunning,
		PromptFile:     req.PromptFile,
		Dir:            req.Dir,
		WorktreeDir:    req.WorktreeDir,
		SourceRepo:     req.SourceRepo,
		RestartOnCrash: req.RestartOnCrash,
		WorkItemID:     req.WorkItemID,
		TargetBranch:   req.TargetBranch,
		Corr:           req.Corr,
		Model:          req.Model,
		ClaimedAtSpawn: req.ClaimedAtSpawn,
		master:         master,
		slave:          slave,
		cmd:            cmd,
		nudge:          nudge,
		provider:       provider,
		receiptFile:    receiptFile,
		receiptLoaded:  receipt.loaded,
		receiptArgs:    receipt.args,
		spawnEnv:       append([]string(nil), req.Env...),
		baseEnv:        append([]string(nil), req.BaseEnv...),
		promptSource:   req.PromptSource,
		promptSynth:    promptSynthFor(req.PromptSource, req.PromptFile),
		outputBuf:      NewRingBuffer(OutputRingBytes), // 64KB rolling buffer
		attachConns:    make(map[io.Writer]struct{}),
		socketPath:     filepath.Join(r.socketDir, req.Name+".sock"),
		done:           make(chan struct{}),
		outputDone:     make(chan struct{}),
		readerAttached: make(chan struct{}),
	}

	// Start the output reader FIRST — sole reader of master fd, fans out to
	// ring buffer + any active attach connections.
	//
	// Before the attach listener, deliberately (mg-9aa1): until this goroutine
	// runs, nothing is draining the PTY, and a child that writes and exits into
	// an undrained tty loses its output to revocation. startPTY makes that
	// survivable rather than fatal, but there is no reason to spend the socket
	// bind inside the window as well.
	a.GoSafe("agent.readOutput", a.readOutput)

	// Bind the attach socket before the agent enters the registry, so a
	// permanent bind failure can be undone with a kill instead of a partial
	// teardown.
	//
	// A permanent failure means this agent could never be attached to — the
	// socket path itself is unusable — and returning a live agent (and a 201)
	// for it would be a lie. Every other bind failure is transient from the
	// supervisor's point of view: it keeps retrying on its ticker, so an agent
	// spawned during fd exhaustion recovers attach once fds free up rather than
	// losing it for good (mg-d216). See mg-ef80.
	if err := a.startListener(); err != nil {
		if isFatalListenErr(err) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			a.Cleanup()
			return nil, fmt.Errorf("%w: agent %s at %s: %w", ErrAttachSocketUnusable, req.Name, a.socketPath, err)
		}
		log.Printf("agent %s: attach listener failed: %v — supervisor will retry", req.Name, err)
	}

	// Start process reaper — waits for exit, fires onExit callback
	a.GoSafe("agent.waitAndHandle", func() { r.waitAndHandle(a) })

	// Verify an argv-carried receipt hook actually loaded (pi's -e extension).
	a.startReceiptLoadCheck()

	r.agents[req.Name] = a
	log.Printf("agent %s: spawned pid=%d type=%s proc=%s", req.Name, a.PID, req.Type, procName)

	// Arm the coordinator-rename guard: a coordinator that is running may not
	// be renamed out from under itself, whatever config later says (mg-cf9e).
	noteCoordinatorStart(a)

	// Persist this agent's (pid, start_time) so a pogod that outlives this one
	// has EVIDENCE about the process instead of only the absence of one. The
	// registry is in-memory and does not survive a restart; without this the
	// mail-check GC classifies every survivor from two absences and concludes
	// death (mg-13a3). Crew are witnessed too: their prompt's auto_start is only
	// a second witness while it is TRUE, and an auto_start = false crew agent
	// otherwise has neither (mg-f9e8).
	noteWitnessStart(a)

	a.emitSpawned()

	// Run post-spawn hook (e.g. trust dialog dismissal) if this agent's
	// resolved provider declares one. Read off a.provider, not a registry
	// global, so each agent runs its own provider's hook.
	if a.provider != nil && a.provider.PostSpawnHook != nil {
		hook := a.provider.PostSpawnHook
		a.GoSafe("provider.PostSpawnHook", func() { hook(a) })
	}

	// Run lifetime session hook (e.g. modal-dismissal watcher per mg-4421).
	// Sibling lifecycle to postSpawnHook above; also sourced from a.provider.
	r.invokeSessionHook(a)

	// Send initial nudge to bypass the CLI interactive prompt.
	// Use wait-ready mode so the nudge fires only once the harness's
	// interactive input loop is genuinely ready (prompt-ready sentinel seen,
	// then output settled), not merely quiet — a harness is also quiet during
	// pre-TUI startup, and a nudge typed into that gap piles in the kernel
	// input buffer and gets absorbed into one un-re-tokenized paste block,
	// wedging the agent (mg-ce61). Providers without a sentinel fall back to
	// wait-idle. Gated on the provider's NeedsInitialNudge — a harness that
	// takes the persona prompt as a command-line arg needs no nudge — and
	// skipped when the prompt already went out via argv above (a.InitialNudge
	// then stays empty, so Respawn re-delivers via re-exec, not re-nudge).
	if req.InitialNudge != "" && a.nudge.NeedsInitialNudge && !promptViaArgv {
		a.InitialNudge = req.InitialNudge
		a.GoSafe("agent.initialNudge", func() {
			if err := a.NudgeWithMode(req.InitialNudge, NudgeWaitReady, a.nudge.InitialNudgeTimeout); err != nil {
				log.Printf("agent %s: initial nudge failed: %v", req.Name, err)
			}
			r.reportHeldGate(a)
			// Productize the mayor's manual nudge-1 into a daemon guarantee:
			// verify the agent actually claimed its work item and, if the kickoff
			// nudge never took (concurrent-spawn init-stall — mg-feb3), re-deliver
			// a bare submit terminator. No-op when no start verifier is wired
			// (bare registry) or the agent carries no work item id.
			r.verifyStartAndRenudge(a)
			// Again, for a gate drawn only after the kickoff went out.
			r.reportHeldGate(a)
		})
	}

	started = a
	return a, nil
}

// Get returns an agent by name, or nil if not found.
func (r *Registry) Get(name string) *Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.agents[name]
}

// GetByWorkItemOrName resolves an agent by matching id against either the
// agent's registry Name or its WorkItemID, returning nil if neither matches.
//
// This exists because a polecat registers under its bare id (agent Name, e.g.
// "d087") while a merge request it authors carries the full work-item id (e.g.
// "mg-d087"): a plain Get(mr.Author) misses. Matching WorkItemID == id is
// prefix-agnostic and robust — it works regardless of the mg-/ca- prefix in
// use — while the Name fallback preserves lookups keyed on the bare id. A fast
// direct Get is tried first; the WorkItemID scan runs only on a Name miss.
func (r *Registry) GetByWorkItemOrName(id string) *Agent {
	if id == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if a := r.agents[id]; a != nil {
		return a
	}
	for _, a := range r.agents {
		if a.WorkItemID == id {
			return a
		}
	}
	return nil
}

// List returns all running agents sorted by type (crew first) then name.
func (r *Registry) List() []*Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	agents := make([]*Agent, 0, len(r.agents))
	for _, a := range r.agents {
		agents = append(agents, a)
	}
	sort.Slice(agents, func(i, j int) bool {
		if agents[i].Type != agents[j].Type {
			return agents[i].Type == TypeCrew
		}
		return agents[i].Name < agents[j].Name
	})
	return agents
}

// Remove removes an agent from the registry, and with it the expanded prompt
// file that was written for this spawn. Does not stop it.
//
// The prompt removal is here, and not at the two callers, because this is where
// "the agent is gone from the fleet" is expressed exactly once. Stop's two
// teardown branches and pogod's exit callback all funnel through it, and
// respawn deliberately does not — RespawnFromGeneration re-launches the agent
// with old.PromptFile, so a removal on that path would hand the restart an
// empty prompt.
//
// RemoveExpandedPrompt is a no-op for any path that is not a file
// ExpandTemplateToFile wrote, which is what keeps this line from deleting a CREW
// agent's real persona at ~/.pogo/agents/crew/<name>.md — crew agents reach here
// too. See prompttmp.go (mg-5197).
func (r *Registry) Remove(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.agents[name]; a != nil {
		if removed, err := RemoveExpandedPrompt(a.PromptFile); err != nil {
			log.Printf("agent %s: could not remove expanded prompt %s: %v", name, a.PromptFile, err)
		} else if removed {
			log.Printf("agent %s: removed expanded prompt %s", name, a.PromptFile)
		}
	}
	delete(r.agents, name)
}

// Stop signals an agent to exit and waits up to timeout for it.
//
// For agents with RestartOnCrash=true, the registry entry is left intact
// after the process exits so the OnExit hook's Respawn() goroutine can
// find it and bring the agent back. This matches the "always-on" contract
// of restart_on_crash=true: the supervisor restarts the agent on any exit
// (clean or crash, including explicit Stop). To keep such an agent down
// permanently, park it — `pogo agent park <name>` (Registry.Park) persists
// a park flag that suppresses the respawn and survives pogod restarts.
// Registry teardown (StopAll) also bypasses respawn unconditionally.
//
// For agents with RestartOnCrash=false — and for parked agents, whose
// respawn the supervisor will refuse — Stop() owns teardown and removes
// the agent from the registry once the process is gone.
//
// On the teardown paths (and only those) a polecat's mg work item is unclaimed,
// so a polecat stopped MID-FLIGHT does not strand its claim under a dead pid
// (mg-fb13). The respawn path above deliberately keeps the claim: that agent is
// coming back on the same item. See releasePolecatClaim.
func (r *Registry) Stop(name string, timeout time.Duration) error {
	return r.StopWithCause(name, timeout, StopCauseRequest)
}

// StopWithCause is Stop with the calling path named, so the agent_stopped
// record says which of them ran. cause should be one of the StopCause
// constants; anything else is passed through verbatim.
func (r *Registry) StopWithCause(name string, timeout time.Duration, cause string) error {
	agent := r.Get(name)
	if agent == nil {
		return fmt.Errorf("agent %q not found", name)
	}

	// Dead-process registry semantics (gh #19): if the registered process is
	// already gone — a crew agent that exited cleanly without re-arming, a
	// crash whose respawn failed, etc. — the registry entry is stale. Clear it
	// unconditionally, even for RestartOnCrash agents that Stop otherwise
	// leaves intact for the supervisor, so a subsequent `start` is not blocked
	// by an "already running" error against a dead pid. Makes stop idempotent
	// and lets a single wedged agent be recovered without bouncing the daemon.
	if !agent.alive() {
		agent.Cleanup()
		r.Remove(name)
		// The reported mg-fb13 symptom was exactly this state — a work item
		// claimed by a pid that no longer existed — so clearing the stale
		// registration has to clear the stale claim with it.
		r.releasePolecatClaim(agent, "agent_stopped")
		log.Printf("agent %s: stopped (cleared stale registration; process already dead)", name)
		return nil
	}

	// Check if already exited before signaling to avoid
	// "os: process already finished" errors.
	select {
	case <-agent.done:
		// Already exited, skip signal/wait
	default:
		// Mark before signaling so waitAndHandle classifies the exit as
		// requested (agent_stopped) rather than a crash.
		agent.mu.Lock()
		agent.stopRequested = true
		agent.stopCause = cause
		agent.mu.Unlock()
		// Send SIGTERM via the process
		if err := agent.cmd.Process.Signal(os.Interrupt); err != nil {
			// Process may have exited between check and signal — that's OK
			<-agent.done
		} else {
			select {
			case <-agent.done:
				// Clean exit
			case <-time.After(timeout):
				// Force kill
				agent.cmd.Process.Kill()
				<-agent.done
			}
		}
	}

	if agent.RestartOnCrash && !IsParked(name) {
		// Lifecycle is owned by the OnExit hook — it scheduled (or will
		// schedule) a Respawn() that needs the registry entry to still
		// exist. Cleanup of the old PTY/socket happens inside Respawn().
		log.Printf("agent %s: stopped (restart_on_crash=true; supervisor will respawn)", name)
		return nil
	}

	agent.Cleanup()
	r.Remove(name)
	// Release the work-item claim last, once teardown is committed. A polecat
	// stopped mid-flight — before it reached `mg done` — would otherwise leave its
	// claim behind under a dead pid, invisible to dispatch and to stall-watch
	// (mg-fb13). Scoped to this agent's own WorkItemID: never a sweep.
	r.releasePolecatClaim(agent, "agent_stopped")
	log.Printf("agent %s: stopped", name)
	return nil
}

// Stop causes, recorded on agent_stopped as `stop_cause` (mg-a95f).
//
// WHY THE STOP PATH IS PART OF THE RECORD. `reason` has two values —
// "requested" and "task_complete" — and "requested" is every deliberate stop
// in the tree collapsed into one word. Six call sites reach Registry.Stop and
// only one of them is a person: the DELETE handler behind `pogo agent stop`.
// The rest are pogod's own machinery (three polecat reapers), a park, and the
// fleet-wide drain StopAll performs for a run-mode transition. From the event
// alone they are indistinguishable.
//
// That is not a hypothetical. On 2026-08-08T00:44:20Z five crew agents stopped
// 0.42s apart, all exit_code=0 reason=requested, and the fleet stayed dark for
// 33 hours. Answering "was that one command or five?" took reading
// ~/Library/Logs/pogo/pogod.log for a line ("server: transitioning to
// index-only mode") that internal/server/modeaudit.go documents as unreliable
// — pogod logs to inherited stderr, and four months of that file once held
// zero copies of that very line. events.log had the effect and no cause.
//
// mg-293c closed the half of this above the registry: a run-mode change now
// names the HTTP caller that asked for it. `stop_cause` closes the half below,
// so the five records themselves say stop_all and the two events join up
// without leaving the event log. A stop that carries no mode change is
// likewise no longer mistakable for a drain.
//
// TWO RESIDUES, STATED RATHER THAN LEFT TO BE FOUND. The first is inherited and
// is the whole reason mg-a95f exists: this is only in the log once the running
// pogod carries it, so an ABSENT stop_cause means the field did not exist, never
// that the stop was unattributed. docs/event-log.md says so where a reader of an
// old record will meet it.
//
// The second is that a SEVENTH stop path added later inherits StopCauseRequest
// by calling the bare Stop, and would then read as a person having asked. That is
// the least-bad default — every existing caller of Stop IS the explicit path —
// but it is a default, and nothing forces the new site to think about it. The
// doc-drift test in stopcause_test.go catches an undocumented new CONSTANT, not
// an unthinking reuse of this one.
const (
	// StopCauseRequest is a single explicit stop — DELETE /agents/{name},
	// i.e. `pogo agent stop`. It is the default for a bare Stop call.
	StopCauseRequest = "request"
	// StopCauseStopAll is the fleet-wide drain in StopAll, whose only live
	// caller is Server.transitionToIndexOnly.
	StopCauseStopAll = "stop_all"
	// StopCausePark is Registry.Park stopping the agent it just parked.
	StopCausePark = "park"
	// StopCauseMergeReap is pogod reaping a polecat whose branch merged.
	StopCauseMergeReap = "merge_reap"
	// StopCauseMergeBackstop is pogod's defer-done backstop reaping a polecat
	// that merged but lingered past its deadline.
	StopCauseMergeBackstop = "merge_backstop"
	// StopCauseDoneReap is pogod reaping a polecat whose work item is done and
	// which has been idle past the grace period.
	StopCauseDoneReap = "done_reap"
	// StopCauseGateReap is the same reaper stopping a polecat whose work item is
	// parked at `stage: gated` — a HUMAN DECISION gate the item is deliberately
	// held at, and which it never leaves through `done`. Distinct from
	// StopCauseDoneReap on purpose: the item is NOT closed, so a reader holding
	// this record must not conclude the work finished (mg-9af1).
	StopCauseGateReap = "gate_reap"
)

// StopAll stops all agents and prevents subsequent Respawn() calls, so that
// in-flight respawn goroutines scheduled by the OnExit hook do not bring
// agents back after StopAll returns.
//
// Its live caller is Server.transitionToIndexOnly (internal/server/server.go),
// which drops a full daemon to index-only mode; tests use it for cleanup.
//
// It is NOT pogod's shutdown path, despite how it reads — pogod has no signal
// handler and exits via SIGTERM's default disposition or log.Fatal, both of
// which skip defers. Agents die by PTY hangup instead; see the comment where
// the registry is built in cmd/pogod/main.go (mg-6b66).
//
// Note the cost: agents are stopped serially, each with the full timeout, so
// worst case is timeout × len(agents). Callers on a deadline must budget for
// that.
func (r *Registry) StopAll(timeout time.Duration) {
	r.mu.Lock()
	r.shutdown = true
	r.generation++
	names := make([]string, 0, len(r.agents))
	for name := range r.agents {
		names = append(names, name)
	}
	r.mu.Unlock()

	for _, name := range names {
		if err := r.StopWithCause(name, timeout, StopCauseStopAll); err != nil {
			log.Printf("agent %s: stop error: %v", name, err)
		}
		// During shutdown, Stop() leaves restart_on_crash agents in the
		// registry expecting Respawn(); but Respawn() now refuses with
		// shutdown=true, so the agent stays gone. Drop the registry
		// entry explicitly to release resources.
		if a := r.Get(name); a != nil {
			a.Cleanup()
			r.Remove(name)
		}
	}
}

// Resume clears the shutdown latch set by StopAll, so restart_on_crash agents
// are supervised again. Without it the latch is one-way: StopAll sets it and
// nothing in the tree ever cleared it, which made crash-respawn permanently
// inert for the life of the process after one stop-orchestration — silently,
// because Spawn never consulted the latch, so hand-starting an agent kept
// working and the fleet read healthy (gh #108).
//
// It also bumps the generation, which is the load-bearing half. See the
// generation field for why clearing the bool alone re-opens the window StopAll
// closed instead of closing it.
//
// Its live caller is Server.transitionToFull (internal/server/server.go),
// which calls it after transitionToIndexOnly's drain has returned and before
// the auto-start sweep — so an agent that crashes immediately after being
// re-spawned is already supervised. Idempotent in effect, but not free: each
// call invalidates every respawn scheduled before it, so call it once per
// transition, not defensively.
func (r *Registry) Resume() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shutdown = false
	r.generation++
}

// Generation returns the registry's current respawn generation. A caller that
// defers a Respawn (sleeping before it fires) reads this at SCHEDULING time and
// passes it to RespawnFromGeneration, so a stop that happens in between wins.
func (r *Registry) Generation() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.generation
}

// Respawn restarts a stopped agent in-place, preserving its name and config.
// Used by crew monitoring to restart crashed agents.
//
// Returns an error without spawning if the registry has been shut down via
// StopAll — this lets late-firing OnExit respawn goroutines lose cleanly to
// teardown instead of resurrecting agents the user just stopped.
//
// Deferred callers should prefer RespawnFromGeneration: the latch alone cannot
// stop a goroutine that fires after a stop->start round-trip has already
// cleared it.
func (r *Registry) Respawn(name string) (*Agent, error) {
	return r.respawn(name, 0, false)
}

// RespawnFromGeneration is Respawn for a caller whose respawn was SCHEDULED
// earlier and fires later — the 2s-backoff goroutine in pogod's OnExit hook.
// It respawns only if the registry is still in generation gen, which the caller
// captured with Generation() at scheduling time. A StopAll or a Resume in
// between bumps the generation and this call refuses, so a respawn belonging to
// the pre-stop fleet can never land in the post-restart one.
func (r *Registry) RespawnFromGeneration(name string, gen uint64) (*Agent, error) {
	return r.respawn(name, gen, true)
}

// The two refusals a deferred respawn gets when the fleet it belonged to is
// gone. Both are the guards WORKING — the respawn was correctly declined — and
// neither says anything went wrong with the agent, so a caller that alarms on
// "respawn returned an error" must be able to tell them from a genuine failure
// (a missing binary, a name no longer in the registry, a spawn that errored).
//
// They are sentinels rather than error strings because the caller doing that
// telling lives in another package: pogod's OnExit hook, which raised its A6
// `restart_failed` condition on any non-nil error and so mailed the coordinator
// one false alarm per auto_start crew member on every deliberate `pogo server
// stop` (mg-0208). The alarm channel's first five emissions in ~/.pogo/events.log
// were all of that kind.
var (
	// ErrRegistryShutDown is returned when the shutdown latch StopAll sets is
	// still up. Every exit produced by a fleet stop hits this, necessarily:
	// StopAll sets the latch under the lock BEFORE it stops the first agent,
	// so the 2s-deferred respawn always finds it set.
	ErrRegistryShutDown = errors.New("registry shut down")

	// ErrRespawnSuperseded is returned when the generation check refuses a
	// respawn scheduled in an earlier orchestration — the stop->start
	// round-trip that clears the latch out from under a late goroutine.
	ErrRespawnSuperseded = errors.New("respawn abandoned")

	// ErrRespawnAgentAlive is returned when the deferred respawn finds the agent
	// already running again — something else started it inside the 2s backoff
	// (`pogo agent start`, an external supervisor's stop+start cycle, a park
	// then wake). It is NOT one of the guard refusals above and
	// IsExpectedRespawnRefusal stays false for it: those say "the fleet this
	// respawn belonged to is gone", and this says the opposite — the agent is
	// here. It is a sentinel so that pogod's OnExit hook can read it as the
	// strongest possible evidence AGAINST its A6 "that agent is gone" row
	// rather than as a restart failure (drellem2/pogo#159, #217).
	ErrRespawnAgentAlive = errors.New("is still running")

	// ErrRespawnParked is the park backstop's refusal: the agent was parked
	// (`pogo agent park`) after this respawn was scheduled and before it fired.
	// Like the guard refusals it is a respawn declined BY DESIGN — the operator
	// has just asked for this agent to stay down — so it is not a restart
	// failure, and pogod's OnExit hook must not raise A6 "its restart FAILED"
	// over it, even when the exit that scheduled the respawn was a genuine
	// crash (mg-fcb49). It is kept out of IsExpectedRespawnRefusal because that
	// predicate means "the FLEET is gone"; this one is about one agent.
	ErrRespawnParked = errors.New("is parked")
)

// IsExpectedRespawnRefusal reports whether err is one of the guards above:
// a respawn declined BY DESIGN because the fleet it was scheduled in no longer
// exists. It is false for every other respawn error, including the parked
// backstop (ErrRespawnParked, which callers test for separately) and any
// genuine spawn failure.
//
// Callers should use it to suppress alarms, not respawns. The suppression that
// matters for correctness is already inside respawn(); this only separates
// "declined on purpose" from "tried and failed" for whoever reports the outcome.
func IsExpectedRespawnRefusal(err error) bool {
	return errors.Is(err, ErrRegistryShutDown) || errors.Is(err, ErrRespawnSuperseded)
}

func (r *Registry) respawn(name string, gen uint64, checkGen bool) (*Agent, error) {
	// See Spawn: registered before the lock so it fires after the unlock.
	var started *Agent
	defer func() { r.fireOnStart(started) }()

	// See Spawn: warm the receipt hook's slow preparation outside the write
	// lock. old.Command still carries the hook argv the last spawn inserted;
	// only its binary matters here.
	r.mu.RLock()
	if old := r.agents[name]; old != nil {
		provider, command := old.provider, old.Command
		r.mu.RUnlock()
		prewarmReceiptHook(provider, command)
	} else {
		r.mu.RUnlock()
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.shutdown {
		return nil, ErrRegistryShutDown
	}

	if checkGen && gen != r.generation {
		return nil, fmt.Errorf("%w: respawn of %q was scheduled in registry generation %d, now %d "+
			"(orchestration was stopped and restarted in between)", ErrRespawnSuperseded, name, gen, r.generation)
	}

	// Backstop for the park race: a respawn goroutine scheduled by a crash
	// that predates the park must lose to the on-disk flag (the primary check
	// is ShouldRespawn in the OnExit hook, before the goroutine is scheduled).
	if IsParked(name) {
		// Wrapped, so the message still reads `agent "x" is parked`.
		return nil, fmt.Errorf("agent %q %w", name, ErrRespawnParked)
	}

	old := r.agents[name]
	if old == nil {
		return nil, fmt.Errorf("agent %q not found", name)
	}

	old.mu.Lock()
	if old.Status == StatusRunning {
		old.mu.Unlock()
		// Wrapped, so the message still reads `agent "x" is still running`.
		return nil, fmt.Errorf("agent %q %w", name, ErrRespawnAgentAlive)
	}
	restartCount := old.RestartCount + 1
	old.mu.Unlock()

	// Re-synthesize the crew prompt from its CURRENT source before re-exec
	// (drellem2/pogo#306). old.Command names the prompt by path, so without
	// this a restart_on_crash restart — which is also how every crew-reset
	// comes back — re-reads the synthesized copy written at the original
	// start, and a source edit made since is invisible until the next fresh
	// start.
	command, promptFile, err := refreshRespawnPrompt(old.Name, old.promptSource, old.promptSynth, old.PromptFile, old.Command)
	if err != nil {
		return nil, err
	}

	old.Cleanup()

	// A restart is a new process with a new prompt history, so the receipt is
	// re-installed and reset: the counts the old process accumulated belong to
	// a harness that no longer exists, and comparing against them would make
	// the first nudge after a restart wait on a number that can never move.
	// old.Command carries whatever argv-carried hook flag the previous spawn
	// inserted. Take it out first and let the provider decide again: if it now
	// refuses (pi upgraded and fails the preflight, or the hook was switched
	// off), the restart must not re-exec the old flag.
	command = removeHookArgs(command, old.receiptArgs)
	receipt := installReceiptHook(old.provider, old.Name, old.Dir, command)
	command = receipt.command
	receiptFile := receipt.file

	cmd := exec.Command(command[0], command[1:]...)
	if old.Dir != "" {
		cmd.Dir = old.Dir
	}
	installMailRecipientHook(old.provider, old.Name, old.Dir)

	// Same catalogue as the spawn path — a restart that injected a different
	// set would be an environment nothing reports.
	procName := ProcessName(old.Type, old.Name)
	injectedEnv := envAssignments(agentIdentityEnv(old.Name, old.Type, procName, promptFile, receiptFile, r.ServerPort()))

	// The caller's spawn env is re-applied AFTER the injected catalogue, in the
	// same last-wins order as Spawn (drellem2/pogo#165). The order is load-
	// bearing, not incidental: polecatSpawnEnv appends POGO_ROLE last inside
	// req.Env, so it beats any dispatcher-supplied --env on spawn, and only the
	// same order keeps that true on a restart. The base env (crew frontmatter,
	// gh #263) goes back beneath the catalogue, as it went in on spawn.
	cmd.Env = append(os.Environ(), layerEnv(old.baseEnv, injectedEnv, old.spawnEnv)...)
	exportOwnPID(cmd)
	seedHarnessProfile(old.provider, old.Name, command, cmd.Env)

	// A restart re-resolves to the agent's OWN provider (carried on old.provider
	// from its original spawn), never the registry default — so a Codex agent
	// restarts as Codex even when the fleet default is Claude. See mg-b31b
	// acceptance bar 9.
	provider := old.provider

	// Re-deliver the ContextFile persona for the respawned process (no-op for
	// Claude). Idempotent — overwrites the same AGENTS.override.md.
	if err := writeContextFilePrompt(provider, promptFile, old.Dir); err != nil {
		return nil, fmt.Errorf("context-file prompt injection: %w", err)
	}

	nudge, winsize := spawnDefaults(provider)

	master, slave, err := startPTY(cmd, winsize)
	if err != nil {
		return nil, fmt.Errorf("pty start: %w", err)
	}

	a := &Agent{
		Name:           old.Name,
		PID:            cmd.Process.Pid,
		Type:           old.Type,
		StartTime:      time.Now(),
		Command:        command,
		Status:         StatusRunning,
		RestartCount:   restartCount,
		RestartOnCrash: old.RestartOnCrash,
		PromptFile:     promptFile,
		Dir:            old.Dir,
		WorktreeDir:    old.WorktreeDir,
		SourceRepo:     old.SourceRepo,
		InitialNudge:   old.InitialNudge,
		WorkItemID:     old.WorkItemID,
		TargetBranch:   old.TargetBranch,
		Corr:           old.Corr,
		// Carried, not re-resolved: old.Command already carries the model argv,
		// so a respawn must report the same model it re-execs with.
		Model:          old.Model,
		master:         master,
		slave:          slave,
		cmd:            cmd,
		nudge:          nudge,
		provider:       provider,
		receiptFile:    receiptFile,
		receiptLoaded:  receipt.loaded,
		receiptArgs:    receipt.args,
		spawnEnv:       old.spawnEnv,
		baseEnv:        old.baseEnv,
		promptSource:   old.promptSource,
		promptSynth:    old.promptSynth,
		outputBuf:      NewRingBuffer(OutputRingBytes),
		attachConns:    make(map[io.Writer]struct{}),
		socketPath:     filepath.Join(r.socketDir, old.Name+".sock"),
		done:           make(chan struct{}),
		outputDone:     make(chan struct{}),
		readerAttached: make(chan struct{}),
	}

	a.GoSafe("agent.readOutput", a.readOutput)
	a.GoSafe("agent.waitAndHandle", func() { r.waitAndHandle(a) })
	a.startReceiptLoadCheck()

	if err := a.startListener(); err != nil {
		log.Printf("agent %s: attach listener failed on respawn: %v", a.Name, err)
	}

	r.agents[name] = a
	log.Printf("agent %s: respawned pid=%d restart=%d", name, a.PID, restartCount)

	// Re-arm the rename guard on the new pid; the old one's exit cleared it.
	noteCoordinatorStart(a)

	// Re-witness on the new pid, for the same reason and from the same cleared
	// state: the old process's exit ran noteWitnessExit, so this agent has NO
	// record until we write one. Missing this would leave a respawned agent
	// classified from two absences again — and respawn is the COMMON path for
	// crew, whose RestartOnCrash defaults true, so the mg-f9e8 fix would cover
	// only agents that had never crashed.
	noteWitnessStart(a)

	// Re-arm the lifetime session hook (mg-4421) for the respawned PTY so the
	// modal-dismissal watcher covers the new process. (postSpawnHook is
	// intentionally not re-invoked here, matching pre-mg-4421 behavior: that
	// gap is tracked separately if it becomes a problem.)
	r.invokeSessionHook(a)

	a.emitSpawned()
	restartDetails := map[string]any{
		"previous_pid":  old.PID,
		"new_pid":       a.PID,
		"restart_count": restartCount,
	}
	addCorr(restartDetails, a.Corr)
	events.Emit(context.Background(), events.Event{
		EventType:  "agent_restarted",
		Agent:      a.eventAgent(),
		WorkItemID: a.WorkItemID,
		Repo:       a.SourceRepo,
		Details:    restartDetails,
	})

	// Re-send initial nudge on respawn to bypass the CLI interactive prompt.
	// a.InitialNudge is only non-empty when the provider needed it at spawn.
	// Wait-ready mode for the same reason as the spawn path (mg-ce61).
	if a.InitialNudge != "" {
		a.GoSafe("agent.initialNudge.respawn", func() {
			if err := a.NudgeWithMode(a.InitialNudge, NudgeWaitReady, a.nudge.InitialNudgeTimeout); err != nil {
				log.Printf("agent %s: initial nudge on respawn failed: %v", a.Name, err)
			}
			r.reportHeldGate(a)
		})
	}

	started = a
	return a, nil
}

// Nudge writes a message to an agent's PTY master fd. The agent sees this as
// typed input followed by a submit (Enter).
//
// The body and the trailing submit terminator are written as two separate
// WriteString calls with a.nudge.SubmitDelay between them. The two writes must
// arrive in separate stdin read() calls on the receiver: when Claude Code's
// React/Ink input box gets the body and the terminator as one chunk, it treats
// the chunk as a paste and the terminator becomes a literal newline inside the
// input field instead of a submit. The result is a nudge that lands in the
// input box but never gets sent — observed on long-running crew agents where
// the keyboard protocol is fully initialized. Polecats accidentally avoided the
// bug only because their first nudges fire while the TUI is still in startup,
// before paste detection is armed. The Claude profile's 50ms gap is generous
// enough to span Node.js's read loop and Ink's re-render cycle (~16ms) without
// noticeably slowing nudge throughput. Both the gap and the terminator come
// from the provider's NudgeProfile (see provider.go).
func (a *Agent) Nudge(message string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.master == nil {
		return fmt.Errorf("agent %q has no PTY", a.Name)
	}

	if message != "" {
		// Long bodies go in drain-gated pieces so the harness never reads
		// one as a paste (mg-8a70) — see writeNudgeBody.
		if err := a.writeNudgeBody(message); err != nil {
			return fmt.Errorf("write to PTY: %w", err)
		}
		time.Sleep(a.nudge.SubmitDelay)
	}

	if _, err := a.master.WriteString(a.nudge.SubmitTerminator); err != nil {
		return fmt.Errorf("write submit to PTY: %w", err)
	}
	return nil
}

// RecentOutput returns the most recent buffered output.
func (a *Agent) RecentOutput(n int) []byte {
	return a.outputBuf.Last(n)
}

// LastOutputAt reports when the PTY last produced a byte, or the zero time if
// it never has.
//
// This is the raw form of the `last-activity` field in `pogo agent list`, and
// it is exported for a detector that needs to treat it as EVIDENCE OF
// ANIMATION rather than evidence of health (mg-fc8d, internal/wedgewatch). A
// Claude Code session parked at a login prompt redraws its spinner forever, so
// this timestamp read "just now" for the entire thirteen hours of the
// 2026-08-04 wedge. Any caller reading it as liveness is reading the wrong
// thing; callers should say which of the two they mean.
func (a *Agent) LastOutputAt() time.Time {
	if a.outputBuf == nil {
		return time.Time{}
	}
	return a.outputBuf.LastWriteTime()
}

// Subscribe registers w to receive a copy of every PTY-output chunk written
// after Subscribe returns. The writer is invoked synchronously from the PTY
// reader goroutine (alongside the attach-conn fanout), so its Write must be
// fast and non-blocking — slow writers stall the agent's output stream for
// every other consumer. Used by lifetime watchers (e.g. the modal-dismissal
// watcher in mg-4421) that need to byte-scan output as it arrives.
//
// The returned func deregisters w; callers MUST invoke it when they're done.
// (When the agent's PTY exits, readOutput drains and returns, so a stuck
// subscription leaks only a map entry until the registry forgets the agent.)
func (a *Agent) Subscribe(w io.Writer) func() {
	a.attachMu.Lock()
	a.attachConns[w] = struct{}{}
	a.attachMu.Unlock()
	return func() {
		a.attachMu.Lock()
		delete(a.attachConns, w)
		a.attachMu.Unlock()
	}
}

// EventAgent returns the canonical agent-identity string used in event log
// envelopes ("crew-<name>" or "cat-<name>"). Exported for adapters that need
// to query per-agent state in the global event log (mg-4421's modal watcher).
func (a *Agent) EventAgent() string {
	return a.eventAgent()
}

// SendRaw writes raw bytes to the PTY master without appending \r.
// Used for sending individual keypresses like Enter.
func (a *Agent) SendRaw(s string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.master == nil {
		return fmt.Errorf("agent %q has no PTY", a.Name)
	}
	_, err := a.master.WriteString(s)
	return err
}

// Done returns a channel that closes when the agent process exits.
func (a *Agent) Done() <-chan struct{} {
	return a.done
}

// closeDone closes a.done at most once. waitAndHandle closes it on the normal
// path (last, after onExit) and again from a deferred call, so that a panic in
// the exit path cannot leave Done() waiters parked forever.
func (a *Agent) closeDone() {
	a.doneOnce.Do(func() { close(a.done) })
}

// ExitErr returns the process exit error, or nil if still running.
func (a *Agent) ExitErr() error {
	return a.exitErr
}

// readOutputStartHook, when non-nil, runs at the top of readOutput before the
// first Read. It exists so a test can put the reader deterministically on the
// LOSING side of the spawn/exit race that mg-9aa1 fixed — under load that is
// what actually happened, and without a seam the regression can only be
// reproduced by making the host busy and hoping. Nil in production.
var readOutputStartHook func()

// readOutputAttachedHook, when non-nil, runs in readOutput AFTER it has
// announced attachment and before its first Read. A test uses it to wedge a
// reader that waitAndHandle believes is draining, which is the state of
// mg-d7e17's CI hang. Nil in production.
var readOutputAttachedHook func()

// readOutput is the sole reader of the PTY master fd.
// It fans out output to the ring buffer AND any active attach connections.
func (a *Agent) readOutput() {
	defer close(a.outputDone)
	if readOutputStartHook != nil {
		readOutputStartHook()
	}
	// Announce attachment BEFORE the first Read: waitAndHandle holds the tty
	// open until it sees this.
	close(a.readerAttached)
	if readOutputAttachedHook != nil {
		readOutputAttachedHook()
	}
	buf := make([]byte, 4096)
	for {
		n, err := a.master.Read(buf)
		if n > 0 {
			data := buf[:n]
			a.outputBuf.Write(data)

			// Fan out to attached connections
			a.attachMu.Lock()
			for w := range a.attachConns {
				// Best-effort write — don't block output on slow clients
				w.Write(data)
			}
			a.attachMu.Unlock()
		}
		if err != nil {
			if err != io.EOF {
				log.Printf("agent %s: read error: %v", a.Name, err)
			}
			return
		}
	}
}

// startPTY starts cmd on a new PTY and returns the master AND a slave fd that
// the PARENT keeps open. It replaces pty.StartWithSize, which closes the slave
// in the parent as soon as the child is started.
//
// Why the parent must hold a slave fd (mg-9aa1). On macOS, when the last slave
// descriptor closes, the tty is torn down and any output still sitting in its
// buffer is DISCARDED — a reader that has not yet issued its first Read gets
// nothing at all, not a short read. Measured, not inferred: with the slave
// closed at start (the old shape), a reader that arrives after the child is
// reaped sees empty output in 20 of 20 trials at every delay from 0 to 500ms;
// a reader that arrives before the child exits sees the output in 20 of 20.
// So the old code was a race in which pogod normally won, and losing it cost
// the ENTIRE output rather than delaying it. That is exactly the reported
// failure — a process that exits cleanly having apparently written nothing.
//
// Holding a fourth slave fd in the parent keeps the tty alive across the
// child's exit; waitAndHandle closes it once the child is reaped, which is what
// finally gives readOutput its EOF. Costs one fd per running agent.
//
// What actually goes wrong without it is worth stating precisely, because the
// obvious reading is wrong. An exiting session leader with undrained tty output
// does not exit immediately EITHER WAY — it sits in `?Es` and cmd.Wait() blocks
// while the output is unread. That much is true of the old shape too. The
// difference is what happens next: with no other slave fd open, that wait ends
// after roughly 0.6s in a tty revocation that DISCARDS the pending output, and
// the reader that finally arrives sees a clean EOF with zero bytes. Measured
// here: output left undrained for 2s was lost in 5 of 5 trials on the old
// shape and survived 5 of 5 with the parent holding a slave. The reported
// failure was a 0.61s test — that number is the revocation stall, not a
// scheduling delay.
//
// So the window is not "the reader is a bit late", it is "nothing drained this
// tty for ~0.6s", which is exactly what a loaded host does to a goroutine that
// has not been scheduled yet. Holding the slave removes the revocation, so a
// late reader costs latency instead of the entire output.
//
// The cost is that a reader which wedges ENTIRELY now holds the child in `?Es`
// instead of letting it exit after 0.6s having lost its output. The old code
// had the same exposure one step later — waitAndHandle blocked on outputDone
// forever — so this deepens an existing hang rather than introducing a new
// one, and it trades silent data loss for a visible stall.
//
// The isolation guarantee of gh #22 is preserved explicitly here: Setsid gives
// every agent its own session and Setctty makes the slave its controlling
// terminal, so a signal aimed at one agent's process group never reaches pogod
// or a sibling. TestSpawnProcessGroupIsolation guards it.
func startPTY(cmd *exec.Cmd, winsize *pty.Winsize) (master, slave *os.File, err error) {
	master, slave, err = pty.Open()
	if err != nil {
		return nil, nil, err
	}
	if winsize != nil {
		if err := pty.Setsize(master, winsize); err != nil {
			master.Close()
			slave.Close()
			return nil, nil, err
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	if err := cmd.Start(); err != nil {
		master.Close()
		slave.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

// readerAttachTimeout bounds how long waitAndHandle will hold the PTY open
// waiting for readOutput to reach its first Read.
//
// This is a belt-and-braces guard, not the load-bearing part: because a child
// holding output cannot finish exiting until that output is drained (see
// startPTY), cmd.Wait() has almost always already returned BECAUSE the reader
// attached and drained. The wait matters only for a child that exits having
// written nothing, where there is nothing to drain and so nothing to lose
// either. The bound keeps a wedged reader from stalling the exit path.
const readerAttachTimeout = 5 * time.Second

// outputDrainTimeout bounds how long waitAndHandle waits for readOutput to
// finish once the child is reaped and the parent's slave released (mg-d7e17).
// A healthy drain at that point takes milliseconds: the child is gone, so
// only already-buffered output remains. The bound only matters when the reader
// can never finish, and then it is the difference between a slow stop and a
// stop that never returns. A var, not a const, so a test can shorten it.
var outputDrainTimeout = 10 * time.Second

// closeSlave releases the parent's slave fd. Idempotent; safe to call from
// Cleanup and from waitAndHandle in either order.
func (a *Agent) closeSlave() {
	a.mu.Lock()
	s := a.slave
	a.slave = nil
	a.mu.Unlock()
	if s != nil {
		s.Close()
	}
}

// waitAndHandle waits for the agent process to exit and fires the onExit callback.
//
// This is the one goroutine in the sweep that a top-of-function recover would
// get WRONG. It carries exit accounting, and its last act — closing a.done — is
// the postcondition every waiter in the daemon depends on: Stop, StopAll, the
// session-hook ctx watcher and the attach connections all park on Done(). A
// guard that merely recovered and returned would convert one panic into a
// permanent hang of shutdown, which is not an improvement on a crash. So the
// close is made idempotent (a.closeDone) and deferred as well as called in
// place: the normal path still closes done LAST, after the onExit callback, and
// a panic anywhere above still releases the waiters on the way out.
func (r *Registry) waitAndHandle(a *Agent) {
	defer a.closeDone()

	a.exitErr = a.cmd.Wait()

	// The child is reaped, so nothing more can be written to this tty. Release
	// the parent's slave fd: it was held so the child's exit could not discard
	// output the reader had not collected yet (see startPTY), and dropping it
	// now is what lets readOutput reach EOF and finish draining.
	//
	// Wait for the reader to be attached first. Releasing the slave IS the
	// teardown, and a teardown observed by a reader's first Read is precisely
	// what destroys the buffered output — so handing that instant to an
	// unattached reader would reintroduce the bug with pogod, rather than the
	// child, choosing the moment. The bound keeps a wedged reader from
	// stalling the exit path forever; blocking on Done() is not worth a
	// guarantee about output.
	select {
	case <-a.readerAttached:
	case <-time.After(readerAttachTimeout):
		log.Printf("agent %s: output reader never attached within %v; "+
			"releasing the PTY anyway — trailing output may be lost", a.Name, readerAttachTimeout)
	}
	// Named before the release so a drain timeout can say who else holds it.
	slavePath := ""
	a.mu.Lock()
	if a.slave != nil {
		slavePath = a.slave.Name()
	}
	a.mu.Unlock()
	a.closeSlave()

	// Wait for the output reader to drain all remaining PTY output before
	// signaling done, so callers of Done() see the complete output.
	//
	// Bounded (mg-d7e17). The reader finishes only when its Read on the master
	// returns EOF/EIO, and that happens only once EVERY slave descriptor is
	// closed, not merely ours. On CI a reader sat in that read for 19 minutes
	// after its child was reaped, and because done closes only after this, Stop
	// and StopAll hung behind it: a fleet shutdown that never ends. The child is
	// already reaped, so what is left to drain is what was buffered. Past the
	// bound, give up on completeness rather than on shutdown. The reader is
	// left parked: Cleanup's close of a blocking-mode master does not wait for
	// it, and if its Read ever returns it exits normally.
	select {
	case <-a.outputDone:
	case <-time.After(outputDrainTimeout):
		log.Printf("agent %s: output reader still not finished %v after the child was reaped "+
			"and the PTY slave released (its master Read has not returned EOF/EIO); "+
			"marking the agent exited anyway, trailing output may be lost (mg-d7e17)",
			a.Name, outputDrainTimeout)
		holders, uninspected := ptySlaveHolders(slavePath)
		log.Printf("agent %s: processes still holding PTY slave %s: %d %v "+
			"(%d processes could not be inspected; -1 = no scan on this OS) (mg-c7a0d)",
			a.Name, slavePath, len(holders), holders, uninspected)
	}

	a.mu.Lock()
	a.Status = StatusExited
	a.ExitTime = time.Now()
	if a.exitErr != nil {
		a.ExitCode = -1
		if exitErr, ok := a.exitErr.(*exec.ExitError); ok {
			a.ExitCode = exitErr.ExitCode()
		}
	}
	stopRequested := a.stopRequested
	stopCause := a.stopCause
	exitCode := a.ExitCode
	duration := a.ExitTime.Sub(a.StartTime).Seconds()
	a.mu.Unlock()

	log.Printf("agent %s: exited (err=%v)", a.Name, a.exitErr)

	// Disarm the rename guard: a stopped coordinator may be renamed (mg-cf9e).
	noteCoordinatorExit(a)

	// Drop a polecat's witness: we just watched this process die, so the
	// record is known false rather than merely stale. Leaving it would let a
	// recycled pid argue for a polecat we know is dead (mg-13a3).
	noteWitnessExit(a)

	a.emitExit(stopRequested, stopCause, exitCode, duration)
	a.emitEarlyExit()

	// Fire onExit callback BEFORE closing done, so that callers waiting on
	// Done() (e.g. Stop/StopAll during shutdown) block until cleanup
	// (including worktree removal) has completed. Previously, done was closed
	// first, allowing the server to exit before onExit could clean up.
	r.mu.RLock()
	cb := r.onExit
	r.mu.RUnlock()
	if cb != nil {
		// Guarded AT THE CALL, not at the top of the goroutine. onExit is
		// foreign code — in pogod it is the respawn/cleanup hook — and it is by
		// some distance the most likely thing here to panic. Recovering right
		// here means a blown-up callback costs that agent its cleanup and
		// nothing else: the close below still runs on the normal path, in its
		// documented order.
		a.Safely("registry.onExit", func() { cb(a, a.exitErr) })
	}

	a.closeDone()
}

// emitExit records either agent_stopped (clean / requested exit) or
// agent_crashed (unexpected exit). Best-effort: errors never propagate.
func (a *Agent) emitExit(stopRequested bool, stopCause string, exitCode int, durationSeconds float64) {
	if stopRequested || exitCode == 0 {
		reason := "task_complete"
		if stopRequested {
			reason = "requested"
		}
		details := map[string]any{
			"pid":              a.PID,
			"exit_code":        exitCode,
			"reason":           reason,
			"duration_seconds": durationSeconds,
		}
		// Only on the requested branch, and only when a path named itself: an
		// agent that finished its own work was not stopped by anybody, and an
		// empty stop_cause would read as an unattributed stop rather than as
		// no stop at all (mg-a95f).
		if stopRequested && stopCause != "" {
			details["stop_cause"] = stopCause
		}
		addCorr(details, a.Corr)
		events.Emit(context.Background(), events.Event{
			EventType:  "agent_stopped",
			Agent:      a.eventAgent(),
			WorkItemID: a.WorkItemID,
			Repo:       a.SourceRepo,
			Details:    details,
		})
		return
	}
	details := map[string]any{
		"pid":       a.PID,
		"exit_code": exitCode,
	}
	if last := a.outputBuf.Last(512); len(last) > 0 {
		details["last_output"] = string(last)
	}
	addCorr(details, a.Corr)
	events.Emit(context.Background(), events.Event{
		EventType:  "agent_crashed",
		Agent:      a.eventAgent(),
		WorkItemID: a.WorkItemID,
		Repo:       a.SourceRepo,
		Details:    details,
	})
}

// Cleanup closes PTY and socket. Exported for use by lifecycle callbacks.
func (a *Agent) Cleanup() {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.master != nil {
		a.master.Close()
		a.master = nil
	}
	// Teardown paths (a stale registration, a fatal listener bind) can run
	// without waitAndHandle ever reaching its close, so release the parent's
	// slave here too. Both sites are idempotent (mg-9aa1).
	if a.slave != nil {
		a.slave.Close()
		a.slave = nil
	}
	a.retireListenerLocked()
}

// retireListenerLocked stops the supervisor and tears the listener down. Once it
// returns, no rebind can resurrect the socket: a supervisor that was already
// waiting on a.mu sees attachStopped and gives up. Idempotent — Cleanup runs
// more than once on some paths (stop, then the exit callback).
func (a *Agent) retireListenerLocked() {
	if !a.attachStopped {
		a.attachStopped = true
		if a.attachStop != nil {
			close(a.attachStop)
		}
	}
	if a.listener != nil {
		a.listener.Close()
		a.listener = nil
	}
	os.Remove(a.socketPath)
	a.socketInfo = nil
}

// attachSupervisorInterval is how often the attach-listener supervisor re-checks
// the socket file for a vanished or replaced inode. Overridden by tests.
var attachSupervisorInterval = 30 * time.Second

// Accept-retry backoff bounds for transient errors.
const (
	attachAcceptMinBackoff = 5 * time.Millisecond
	attachAcceptMaxBackoff = time.Second
)

// Rebind backoff bounds. A listener that dies the instant it is rebound — a
// recurring permanent Accept error — would otherwise drive the supervisor as a
// hot loop: a pegged core and one agent_attach_rebound event per iteration. The
// backoff resets once a listener has survived attachRebindResetAfter, so
// unrelated faults hours apart each still get an immediate repair.
const (
	attachRebindMinBackoff = 50 * time.Millisecond
	attachRebindMaxBackoff = 30 * time.Second
	attachRebindResetAfter = 5 * time.Minute
)

// acceptRetryLogInterval rate-limits the per-retry log line during a sustained
// accept-error streak, so a wedged listener cannot flood the daemon log.
const acceptRetryLogInterval = 30 * time.Second

// isRetryableAcceptErr reports whether Accept failed for a reason that may clear
// on its own, so the loop should back off and keep serving rather than retire
// the listener.
//
// Errno.Temporary() covers only EINTR, EMFILE, ENFILE and the timeout errnos.
// accept(2) also fails with ENOMEM/ENOBUFS under memory pressure, and with
// ECONNABORTED/ECONNRESET when a peer goes away between connect and accept — all
// recoverable, none reported as temporary. Anything else (EPERM under a sandbox
// policy, EBADF, EINVAL) is genuinely permanent: the loop returns and the
// supervisor rebinds on its own bounded backoff.
func isRetryableAcceptErr(err error) bool {
	var tmp interface{ Temporary() bool }
	if errors.As(err, &tmp) && tmp.Temporary() {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ENOMEM, syscall.ENOBUFS, syscall.ECONNABORTED, syscall.ECONNRESET:
			return true
		}
	}
	return false
}

// ErrAttachSocketUnusable reports a spawn abandoned because the agent's attach
// socket could never be bound. It is a property of the environment (a POGO_HOME
// deep enough to push the socket path past sun_path), not of the request, so the
// API handlers answer 500 rather than the legacy catch-all 409.
var ErrAttachSocketUnusable = errors.New("attach socket cannot be bound")

// isFatalListenErr reports whether binding the attach socket failed for a
// reason no retry can clear, because the socket path itself is unusable.
//
// The class that matters is a path that overruns sockaddr_un's sun_path.
// syscall.SockaddrUnix.sockaddr rejects such a path with EINVAL on darwin and
// linux alike, before the bind syscall is ever made, so EINVAL is the errno to
// key on rather than the ENAMETOOLONG one might expect. ENAMETOOLONG is checked
// too, for the paths a kernel does reject itself (a component past NAME_MAX).
//
// Everything else — EMFILE/ENFILE under fd exhaustion, EADDRINUSE against a
// racing daemon, a socket dir that a sweep removed out from under us — may clear
// on its own, and the supervisor rebinds when it does. Spawn kills the agent for
// a fatal error, so this set stays deliberately narrow: a false positive costs
// an agent that would otherwise have recovered.
func isFatalListenErr(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENAMETOOLONG)
}

// startListener creates a unix domain socket for attach connections and starts
// the supervisor that keeps it usable for the life of the process. The
// supervisor starts even when the first bind fails, so an agent spawned during
// fd exhaustion recovers attach once fds free up instead of losing it for good.
// Spawn checks the returned error with isFatalListenErr: a bind that can never
// succeed fails the spawn rather than leaving a live agent nobody can attach to.
func (a *Agent) startListener() error {
	a.mu.Lock()
	if a.attachStop == nil {
		a.attachStop = make(chan struct{})
	}
	if a.supervisorInterval == 0 {
		a.supervisorInterval = attachSupervisorInterval
	}
	stop := a.attachStop
	interval := a.supervisorInterval
	err := a.bindListenerLocked()
	a.mu.Unlock()

	a.GoSafe("agent.superviseListener", func() { a.superviseListener(stop, interval) })
	return err
}

// bindListenerLocked binds socketPath and starts a fresh accept loop, replacing
// any previous listener. Called with a.mu held.
func (a *Agent) bindListenerLocked() error {
	// Drop the old listener without letting it unlink the path we are about to
	// bind — Go's UnixListener unlinks by path on Close, not by inode.
	if a.listener != nil {
		disarmUnlinkOnClose(a.listener)
		a.listener.Close()
		a.listener = nil
	}
	// Remove the stale socket file: a leftover makes bind fail with EADDRINUSE.
	os.Remove(a.socketPath)

	l, err := net.Listen("unix", a.socketPath)
	if err != nil {
		// A nil listenerDead parks the supervisor's select on that arm, so it
		// retries on the ticker rather than spinning on a closed channel.
		a.listenerDead = nil
		a.socketInfo = nil
		return fmt.Errorf("listen: %w", err)
	}
	a.listener = l
	a.socketInfo, _ = os.Stat(a.socketPath)

	// Pass listener and dead channel directly so acceptLoop doesn't access
	// a.listener, avoiding a nil-pointer race when Cleanup nils it concurrently.
	dead := make(chan struct{})
	a.listenerDead = dead
	// acceptLoop's `defer close(dead)` runs while the panic unwinds, before the
	// guard recovers it, so a panicking accept loop still tells the supervisor
	// the socket stopped being served and gets rebound.
	a.GoSafe("agent.acceptLoop", func() { a.acceptLoop(l, dead) })
	return nil
}

// acceptLoop handles incoming attach connections.
// Each connection gets bidirectional bridging to the PTY master.
// Takes the listener as a parameter to avoid racing with Cleanup, and closes
// dead on exit so the supervisor learns the socket stopped being served.
func (a *Agent) acceptLoop(l net.Listener, dead chan struct{}) {
	defer close(dead)

	var backoff time.Duration
	var lastLog time.Time
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return // listener closed by Cleanup or a rebind
			}
			// A recoverable accept error must not retire the listener. Under fd
			// exhaustion Accept returns EMFILE/ENFILE; returning here leaves the
			// socket file bound with nobody accepting, so the listen backlog
			// fills and every later attach gets ECONNREFUSED against a perfectly
			// healthy agent — the mg-d216 symptom.
			if isRetryableAcceptErr(err) {
				backoff = nextAcceptBackoff(backoff)
				if lastLog.IsZero() || time.Since(lastLog) >= acceptRetryLogInterval {
					log.Printf("agent %s: attach accept: %v — retrying in %s", a.Name, err, backoff)
					lastLog = time.Now()
				}
				time.Sleep(backoff)
				continue
			}
			log.Printf("agent %s: attach accept stopped: %v", a.Name, err)
			return // permanent — the supervisor rebinds while the process lives
		}
		backoff = 0
		lastLog = time.Time{}
		a.GoSafe("agent.handleAttach", func() { a.handleAttach(conn) })
	}
}

// nextAcceptBackoff doubles the accept-retry delay up to attachAcceptMaxBackoff.
func nextAcceptBackoff(cur time.Duration) time.Duration {
	return doubleBackoff(cur, attachAcceptMinBackoff, attachAcceptMaxBackoff)
}

// nextRebindBackoff doubles the rebind delay up to attachRebindMaxBackoff.
func nextRebindBackoff(cur time.Duration) time.Duration {
	return doubleBackoff(cur, attachRebindMinBackoff, attachRebindMaxBackoff)
}

// doubleBackoff returns min, then doubles toward max, saturating there.
func doubleBackoff(cur, min, max time.Duration) time.Duration {
	if cur <= 0 {
		return min
	}
	if next := cur * 2; next < max {
		return next
	}
	return max
}

// superviseListener ties the attach socket's lifetime to the process's. It
// repairs the two ways a live agent can end up unattachable (mg-d216):
//
//   - The accept loop stopped — a permanent Accept error, or a bind that failed
//     at spawn — while the process runs on. The socket file lingers, nothing
//     accepts, and once the backlog fills every attach gets ECONNREFUSED.
//   - The socket file was unlinked or replaced underneath a live listener (macOS
//     reaps stale entries under $TMPDIR), leaving the listener bound to an
//     orphaned inode and attach failing with ENOENT.
//
// It exits when the process exits or Cleanup retires the listener, and never
// recreates a socket for a torn-down agent.
func (a *Agent) superviseListener(stop chan struct{}, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Rebinding is repair, and repair that never succeeds must not become a hot
	// loop: an Accept error that recurs on every fresh listener would otherwise
	// spin the supervisor at syscall speed, one event written per iteration.
	var backoff time.Duration
	var lastRebind time.Time

	for {
		a.mu.Lock()
		dead := a.listenerDead
		a.mu.Unlock()

		select {
		case <-stop:
			return
		case <-a.done:
			return // process exited — Cleanup owns the socket now
		case <-dead:
			// accept loop stopped; deliberate closes land here too, and are
			// filtered out by the stop/alive checks below
		case <-ticker.C:
			// periodic check for a vanished or replaced socket file
		}

		if !a.alive() {
			return
		}
		select {
		case <-stop:
			return // Cleanup raced us to the dead channel
		default:
		}

		reason := a.attachUnhealthyReason()
		if reason == "" {
			continue
		}

		// A listener that has been healthy for a while makes this a fresh
		// incident, not a flap — repair it immediately.
		if !lastRebind.IsZero() && time.Since(lastRebind) >= attachRebindResetAfter {
			backoff = 0
		}

		rebound, err := a.rebindListener()
		switch {
		case err != nil:
			log.Printf("agent %s: attach listener rebind (%s) failed: %v", a.Name, reason, err)
		case !rebound:
			return // Cleanup retired the listener while we were deciding
		default:
			log.Printf("agent %s: attach listener rebound on %s (%s)", a.Name, a.socketPath, reason)
			a.emitAttachRebound(reason)
		}

		// Throttle the next repair — after both a failed bind and a rebind whose
		// listener may die again immediately. This bounds the loop's rate, and
		// with it the agent_attach_rebound event rate and the rebind-failure log.
		lastRebind = time.Now()
		backoff = nextRebindBackoff(backoff)
		if !a.sleepInterruptibly(backoff, stop) {
			return
		}
	}
}

// sleepInterruptibly waits for d, returning false if the agent was retired or
// its process exited first — so Cleanup never blocks behind a backoff.
func (a *Agent) sleepInterruptibly(d time.Duration, stop chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-stop:
		return false
	case <-a.done:
		return false
	}
}

// attachUnhealthyReason names the reason attach connections can no longer land,
// or "" when the listener is healthy: a live accept loop bound to the socket
// file that is actually at socketPath.
func (a *Agent) attachUnhealthyReason() string {
	a.mu.Lock()
	l, dead, want := a.listener, a.listenerDead, a.socketInfo
	a.mu.Unlock()

	if l == nil || dead == nil {
		return "no_listener"
	}
	select {
	case <-dead:
		return "accept_loop_stopped"
	default:
	}
	if want == nil {
		return "" // identity unknown — nothing to compare against
	}
	cur, err := os.Stat(a.socketPath)
	if err != nil {
		return "socket_file_missing"
	}
	if !os.SameFile(cur, want) {
		return "socket_file_replaced"
	}
	return ""
}

// rebindListener re-creates the attach socket for a still-live agent. It reports
// whether it rebound; once Cleanup has retired the listener it does nothing and
// returns false, so a retired agent never gets its socket resurrected.
func (a *Agent) rebindListener() (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.attachStopped {
		return false, nil
	}
	if err := a.bindListenerLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// emitAttachRebound records that the attach socket was repaired under a live
// agent — the operator-visible signal that this fault occurred.
func (a *Agent) emitAttachRebound(reason string) {
	events.Emit(context.Background(), events.Event{
		EventType: "agent_attach_rebound",
		Agent:     a.eventAgent(),
		Repo:      a.SourceRepo,
		Details: map[string]any{
			"pid":    a.PID,
			"socket": a.socketPath,
			"reason": reason,
		},
	})
}

// disarmUnlinkOnClose stops a unix listener from unlinking its socket path on
// Close. Go unlinks by path, so a listener closed after the path was rebound
// would otherwise delete the new socket.
func disarmUnlinkOnClose(l net.Listener) {
	if ul, ok := l.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
}

// handleAttach bridges a unix socket connection to the PTY master.
// Output (master → conn) is handled by readOutput via the attach fanout.
// This method handles input (conn → master) and lifecycle.
func (a *Agent) handleAttach(conn net.Conn) {
	defer conn.Close()

	a.mu.Lock()
	master := a.master
	a.mu.Unlock()

	if master == nil {
		return
	}

	// Send recent output so the client sees current state
	recent := a.outputBuf.Last(a.outputBuf.Len())
	if len(recent) > 0 {
		conn.Write(recent)
	}

	// Register for output fanout (after replay, so we don't double-send)
	a.attachMu.Lock()
	a.attachConns[conn] = struct{}{}
	a.attachMu.Unlock()

	// Deregister on exit
	defer func() {
		a.attachMu.Lock()
		delete(a.attachConns, conn)
		a.attachMu.Unlock()
	}()

	// Close the connection when the agent process goes away, so an attached
	// user is detached at the moment the agent dies rather than being left
	// staring at a frozen screen.
	//
	// Without this the socket stays open forever: Cleanup closes the PTY master
	// and retires the listener but never touches established attach conns, and
	// readAttachInput below is parked in a read that nothing wakes. The user
	// only discovers the agent is gone on their next keystroke, which fails the
	// master.Write below and drops the connection then — observed directly in
	// TestAttachConnClosesWhenAgentExits. That is the detach half of mg-9b5b:
	// come back after a long attach, touch a key (or merely refocus the window,
	// which with focus reporting armed *is* a keystroke: `\x1b[I`), and you are
	// detached with no explanation. Crew agents respawn and polecats are stopped
	// on merge, so the longer the attach the likelier the agent underneath it
	// has already been replaced.
	connDone := make(chan struct{})
	defer close(connDone)
	a.GoSafe("agent.attachCloseOnExit", func() {
		select {
		case <-a.done:
			conn.Close()
		case <-connDone:
		}
	})

	// Read input from conn and forward to PTY master.
	// New clients send a leading FrameTypeResize byte to enter framed mode;
	// legacy clients send raw bytes. See attach_proto.go for the wire format.
	a.readAttachInput(conn, master)
}

// readAttachInput dispatches a unix-socket attach connection to either
// framed-mode parsing or legacy raw-byte streaming based on the first byte.
// Blocks until conn closes (user detaches) or master closes (agent exits).
func (a *Agent) readAttachInput(conn net.Conn, master io.Writer) {
	br := bufio.NewReaderSize(conn, 4096)

	first, err := br.ReadByte()
	if err != nil {
		return
	}
	if first != FrameTypeResize {
		// Legacy raw mode — write the byte back to the PTY and stream rest.
		if _, werr := master.Write([]byte{first}); werr != nil {
			return
		}
		io.Copy(master, br)
		return
	}

	// Framed mode — handshake resize frame is the remaining 4 bytes.
	var hdr [4]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return
	}
	a.applyResize(binary.LittleEndian.Uint16(hdr[0:2]), binary.LittleEndian.Uint16(hdr[2:4]))

	// Continue reading framed messages.
	for {
		typ, err := br.ReadByte()
		if err != nil {
			return
		}
		switch typ {
		case FrameTypeResize:
			if _, err := io.ReadFull(br, hdr[:]); err != nil {
				return
			}
			a.applyResize(binary.LittleEndian.Uint16(hdr[0:2]), binary.LittleEndian.Uint16(hdr[2:4]))
		case FrameTypeData:
			var lenBuf [2]byte
			if _, err := io.ReadFull(br, lenBuf[:]); err != nil {
				return
			}
			n := int(binary.LittleEndian.Uint16(lenBuf[:]))
			if n == 0 {
				continue
			}
			data := make([]byte, n)
			if _, err := io.ReadFull(br, data); err != nil {
				return
			}
			if _, err := master.Write(data); err != nil {
				return
			}
		default:
			// Unknown frame type — protocol error, drop the connection so the
			// client can reconnect cleanly.
			return
		}
	}
}

// applyResize updates the PTY winsize, but only when it actually changes.
//
// cols/rows of 0 mean "size unknown — keep the current winsize" and are
// ignored: the attach handshake sends 0×0 when the client can't read its
// terminal size, and a SIGWINCH with a stale 0 dimension would otherwise
// collapse the agent's TUI.
//
// A resize to the size the PTY already has is also skipped. TIOCSWINSZ
// signals SIGWINCH to the agent's foreground process group *unconditionally*
// — even when the dimensions are unchanged — and a TUI like Claude Code's Ink
// renderer answers every SIGWINCH with a full redraw. Those redraw bytes flow
// back through readOutput into outputBuf, bumping LastWriteTime; if a nudge's
// WaitIdle poll coincides with the redraw the agent never looks idle and the
// nudge fails with "context deadline exceeded". Making the resize idempotent
// keeps a connect-time handshake at the agent's current size (the common case
// once Spawn sets a sane default) from poking a healthy target.
//
// The whole operation runs under a.mu. The ioctls (TIOCGWINSZ/TIOCSWINSZ)
// reach into the *os.File's fd, and Cleanup closes that fd under the same
// lock — holding a.mu across the read-and-set is what keeps a concurrent
// detach/Stop from closing the PTY mid-ioctl (a race the original mg-5564
// code had, where Setsize ran after the lock was already released).
func (a *Agent) applyResize(cols, rows uint16) {
	if cols == 0 || rows == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	master := a.master
	if master == nil {
		return
	}
	if cur, err := pty.GetsizeFull(master); err == nil && cur.Cols == cols && cur.Rows == rows {
		// Already at this size — skip the redundant SIGWINCH/redraw.
		return
	}
	pty.Setsize(master, &pty.Winsize{Cols: cols, Rows: rows})
}

// hasPTY reports whether the agent currently holds a PTY master, read under
// a.mu as applyResize does.
func (a *Agent) hasPTY() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.master != nil
}

// SocketPath returns the unix socket path for attach.
func (a *Agent) SocketPath() string {
	return a.socketPath
}
