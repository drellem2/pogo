package config

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultPort = 10000
	DefaultBind = "127.0.0.1"
)

// RunMode represents the operating mode of the pogo daemon.
type RunMode int

const (
	// ModeFull means everything is running: agents, refinery, indexing, HTTP.
	ModeFull RunMode = iota
	// ModeIndexOnly means only project indexing, search, and HTTP are running.
	// Agents and refinery are stopped.
	ModeIndexOnly
)

// String returns the human-readable name of the run mode.
func (m RunMode) String() string {
	switch m {
	case ModeFull:
		return "full"
	case ModeIndexOnly:
		return "index-only"
	default:
		return "unknown"
	}
}

// DefaultProvider is the agent harness provider used when none is configured.
// Keeping this "claude" means existing deployments work with no config change.
// The provider supplies the default agent command template; see
// internal/agent/provider.go and internal/claude/provider.go.
const DefaultProvider = "claude"

// DefaultCoordinator is the coordinator agent's name used when [agents]
// coordinator is not configured. The name is policy, not mechanism: it decides
// the coordinator's agent name (and therefore its mg mailbox and schedule ids)
// and what prompts call the role. Existing installs are unaffected by a change
// to this value: the default-migration guard (see migrate.go) pins their
// historical coordinator name into config.toml, so this flip only sets the
// default for fresh installs. See mg-71ea, mg-ce47.
//
// mg-ce47 flipped this to "ringmaster"; mg-2c17 flipped it back, on the
// instruction of the same person who authorized mg-ce47. It is a naming
// decision and nothing else: the coordinator's prompt filename is a frozen
// constant that does NOT follow this name, so "mayor", "ringmaster", and any
// configured name all resolve to agents/mayor.md (mg-04ce). Restoring "mayor"
// removes the cosmetic mismatch of a coordinator named "ringmaster" reading
// mayor.md. The worker default stays "pogocat" — mg-2c17 reverses the
// coordinator half of mg-ce47 only.
const DefaultCoordinator = "mayor"

// DefaultEscalationBox is the mailbox a watcher addresses when its finding has
// outlived the fleet's chance to clear it and a PERSON has to look. It is
// "human" — the same box the whole fleet already writes — so a fresh install
// behaves exactly as it did before this seam existed (mg-65d2).
//
// The seam exists because `human` stops being terminal the moment a deployment
// puts a RELAY in front of it. mg-b17b's representative role does exactly that:
// the fleet keeps writing `human`, a representative agent OWNS that box as its
// inbox, reads it, and writes a separate terminal box that the notifier polls.
// That inversion is deliberate — it moves two readers instead of twenty-one
// writers — but it turns every escalation into a loop, because deafwatch,
// ackwatch, ghintake and ghteardown all escalate to `human`, and the finding
// they most need to deliver is "the representative is deaf". Addressed to
// `human`, that notice is filed in the inbox of the agent it is reporting as
// unable to read its inbox.
//
// So the escalation target is named separately from the fleet's write target,
// and a deployment that installs a relay points this at the relay's OUTPUT box.
// The bypass is then structural rather than a timeout: it does not depend on
// the relay noticing anything, which is the one thing a wedged relay cannot do.
//
// This is one value and not four per-watcher keys on purpose. "Which box does a
// person actually read" is a fact about the deployment, not a preference of
// each watcher, and four knobs that must agree are four knobs that can disagree
// — see mg-b201, where three artifacts declaring one schedule drifted apart.
const DefaultEscalationBox = "human"

// DefaultWorker (the worker role's display-name default, "pogocat") is
// declared in migrate.go alongside the role-default migration table that
// consumes it. The worker seam here — AgentsConfig.Worker, WorkerName(), the
// "worker" config key, and Load() defaulting — references it. See mg-ccec
// (design mg-6a24 §1.4).

// DefaultIndexInterval is how often pogod scans the configured index_roots for
// newly created git repos to register. The scan reads one directory per root,
// so the interval only bounds how long a new repo takes to appear in `lsp`.
// It was the file-search re-index cadence until that indexer was deleted
// (mg-14647). See mg-5b0d.
const DefaultIndexInterval = 2 * time.Minute

// DefaultGitGCInterval is how often pogod runs the polecat git garbage
// collector (stale `polecat-*` branch + leaked worktree cleanup). Hourly is
// deliberately conservative: the GC is a backstop for the per-exit cleanup,
// not a hot path. See internal/gitgc and mg-30d5.
const DefaultGitGCInterval = time.Hour

// DefaultReaperInterval is how often the tier-1 heartbeat reaper sweeps its
// job list when [reaper] interval is unset.
const DefaultReaperInterval = 60 * time.Second

// DefaultReaperMaxKickstarts caps consecutive kickstarts of one job before the
// reaper gives up and escalates, when [reaper] max_kickstarts is unset.
const DefaultReaperMaxKickstarts = 3

// Stall-watch defaults. The stall watcher is the pogod-side third leg of the
// wedge-response triad (gh drellem2/macguffin #12): it rides pogod's heartbeat
// loop and nudges the mayor when work piles up behaviorally (process healthy
// but items unclaimed / mail unread). Because it runs in pogod's
// guaranteed-independent heartbeat — not in the mayor's own loop — it catches
// the one failure mode an Ocean-side watcher can't: the mayor's loop silently
// dropping its check-work / check-mail steps. See internal/stallwatch and
// docs/design/stall-watch-design.md.
const (
	// DefaultStallWatchAgent is the agent the watcher monitors. Only the
	// coordinator is in scope today (it is the sole behavioral-stall target),
	// but the name is configurable so a deployment can point it elsewhere.
	// When [stall_watch] agent is unset, Load() resolves it to the configured
	// [agents] coordinator, so a renamed coordinator is watched under its
	// configured name without extra config.
	DefaultStallWatchAgent = DefaultCoordinator
	// DefaultUnclaimedItemAgeThreshold is how long an available work item
	// assigned to (or pickup-expected by) the watched agent may sit before the
	// watcher nudges. Mirrors the gh #12 spec's 600s.
	DefaultUnclaimedItemAgeThreshold = 10 * time.Minute
	// DefaultUnreadMailAgeThreshold is how old a message in the watched agent's
	// new/ maildir may get before the watcher nudges. Mirrors gh #12's 600s.
	DefaultUnreadMailAgeThreshold = 10 * time.Minute
	// DefaultMaxUnreadMailCount is the unread-count ceiling above which the
	// watcher nudges regardless of message age. Mirrors gh #12's 5.
	DefaultMaxUnreadMailCount = 5
	// DefaultStallNudgeCooldown is the minimum gap between two nudges for the
	// same threshold category, so a persistent backlog produces one nudge per
	// cooldown rather than one per heartbeat tick. Mirrors gh #12's 300s.
	DefaultStallNudgeCooldown = 5 * time.Minute
	// DefaultHighPriorityWakeDelay is the minimum age a high-priority available
	// item must reach before the priority wake fires. Small enough to feel
	// immediate versus the old up-to-30-min idle-poll gap, large enough to let
	// a burst of enqueues settle so a batch produces one nudge rather than one
	// per item. See the priority-wake half of gh drellem2/pogo #61.
	DefaultHighPriorityWakeDelay = 30 * time.Second
	// DefaultHighPriorityWakeCooldown is the gap before the priority wake names
	// the SAME item again. The first notice about an item is never delayed by
	// it (see stallwatch.selectDue); it only spaces the repeats.
	//
	// It was 3m until mg-b12da, doubling per repeat out to
	// DefaultStallRepeatBackoffCap, which re-announced a held item about eight
	// times in its first four hours. Measured on this host over 2026-09-26..28
	// (55h of firing): 72.7 priority-wake fires/day, 229 of 355 item notices
	// repeats, and a named item was dispatched within 10 minutes after 18% of
	// repeat notices against 44% of first notices. drellem2/pogo#211 measured
	// the same shape from outside — 22 fires in 66 min, median gap 180s. At 4h,
	// equal to the backoff cap, the cadence is flat: one notice when an item
	// becomes ready, then at most one per 4h while it stays ready.
	DefaultHighPriorityWakeCooldown = 4 * time.Hour
	// DefaultUnclaimedItemCooldown is the unclaimed_items counterpart of
	// DefaultHighPriorityWakeCooldown: the gap before the standard 10-min stall
	// notice names the same item again (mg-b12da).
	//
	// Until mg-b12da that category used NudgeCooldown (5m) as the base of the
	// doubling backoff, shared with unread mail and the defect alarms. Measured
	// over the same window: 66.1 fires/day, 278 of 358 item notices repeats,
	// and 13 of those 278 (4.7%) followed by a dispatch of the named item within
	// 10 minutes. A dedicated knob lets this category go quiet without slowing
	// the worked-but-unclaimed / preserved / stranded alarms, which still use
	// NudgeCooldown.
	DefaultUnclaimedItemCooldown = 4 * time.Hour
	// DefaultDispatchNoticeInterval is the minimum gap between two notices of
	// the same DISPATCH category (priority_wake, unclaimed_items), whatever
	// items they name (mg-b12da).
	//
	// The per-item cooldowns above bound repeats; they cannot batch FIRST
	// notices, and first notices were most of what was left — 109 distinct
	// high-priority items reached available/ in the 55h measured, arriving at
	// different times, so a per-item-only fix still modelled ~19 wake fires/day.
	// This interval holds an item that comes due inside it until the next slot
	// and sends it then, together with anything else that came due. Nothing is
	// dropped: an item held here is not marked as notified, so it is named in
	// the next notice exactly as if it had just arrived. What it costs is
	// latency — the first item after a quiet hour still goes out on the next
	// tick; a second one within the hour waits up to the rest of it.
	//
	// This is NOT the per-category cooldown mg-1693 removed. That one recorded a
	// fire against the category and so treated the next new item as already
	// told; this records nothing about any item it holds back.
	DefaultDispatchNoticeInterval = time.Hour
	// DefaultStallRepeatBackoffCap is the ceiling on the per-item repeat backoff
	// (see stallwatch.repeatCooldown). The FIRST notice about an item is never
	// delayed — this bounds only how far apart REPEAT notices about an item the
	// coordinator has already been told about can grow.
	//
	// Sized against the defect it exists to stop: with the cooldown keyed per
	// category rather than per item, a deliberately-held item re-notified every
	// cooldown forever — mg-61f4 drew 22 notices in a 4h20m window and mg-0e24
	// drew 27 (mg-1693). At a 4h cap the same held item settles to ~1 notice per
	// 4h, which is quiet enough not to train the reader to discount the channel
	// and still loud enough that a genuinely forgotten item resurfaces the same
	// day.
	//
	// Setting this equal to (or below) the category's base cooldown disables
	// escalation and restores a flat per-item cooldown — still a fix for the
	// per-category keying, just without the backoff.
	DefaultStallRepeatBackoffCap = 4 * time.Hour
	// DefaultStallMailFallbackBacklogCap bounds how many consecutive stall-watch
	// mail fallbacks may go to one recipient without a successful PTY delivery
	// in between (mg-61ce). Past it, further fallbacks are withheld until that
	// recipient goes idle once.
	//
	// This is the damping term on a loop that had none. The mail fallback fires
	// precisely BECAUSE the recipient is too busy to go idle, and answers by
	// adding work to that recipient's inbox — so the remedy load rose with the
	// load it was responding to. The unread_mail category made the loop closed
	// rather than merely perverse: a notice reading "your inbox is too full",
	// delivered as one more message in that inbox, re-arms its own trigger.
	//
	// Sized against the measurement rather than by taste. Over the last 20000
	// events on this box, 1814 stall fires took the mail road and the
	// coordinator's maildir holds 766 stall-watch messages — 742 of them
	// fallbacks, the largest subject line in a 5978-message mailbox by 9x, with
	// 179 of them the self-referential unread_mail notice. Three is chosen to be
	// large enough that an ordinary busy patch still gets its notice through
	// more than once, and small enough that a coordinator saturated for hours
	// accumulates three of these rather than hundreds.
	//
	// A NEGATIVE value disables damping entirely (restoring pre-mg-61ce
	// behaviour). Zero means "unset" and resolves to this default, matching how
	// every other stall-watch knob treats zero.
	DefaultStallMailFallbackBacklogCap = 3
	// DefaultBlockedReminderCooldown is the BASE of the per-item backoff for the
	// blocked-reminder (mg-3844) — the gap before the SECOND notice to an agent
	// named by a `blocked:<agent>` assignee. The FIRST notice is never delayed,
	// which is the load-bearing half: the failure this fixes is a named agent who
	// never learned a decision was owed at all, and only a first notice fixes
	// that. A cadence merely accelerates it.
	//
	// Deliberately an hour rather than the 5-minute stall cooldown. The recipient
	// of a stall nudge is the coordinator, whose response is a dispatch it can
	// make in seconds; the recipient of a blocked-reminder is an agent being
	// asked to make a DECISION, which is not faster for being asked twice an hour.
	DefaultBlockedReminderCooldown = 1 * time.Hour
	// DefaultBlockedReminderMaxNotices bounds how many notices one blocked item
	// may draw before the reminder goes quiet about it for good.
	//
	// This is the stop condition mayor asked for in mg-3844, and it is a COUNT
	// rather than a longer backoff on purpose. RepeatBackoffCap bounds the RATE;
	// it does not terminate. A hold left in place for a week still draws a notice
	// every cap-interval forever, which is the mg-1693 shape re-created on a new
	// recipient — and worse here, because a blocked agent may be waiting on
	// purpose and has no way to say "I know" other than clearing a block it is
	// not ready to clear.
	//
	// Four notices under a doubling backoff span ~7h (0, +1h, +2h, +4h). That is
	// long past the point where "the agent never knew" is a live explanation, and
	// everything after it is nagging an agent who has already decided to wait.
	DefaultBlockedReminderMaxNotices = 4
	// DefaultBlockedReminderCountTTL is how long the blocked-reminder keeps an
	// (item, blocked-on agent) notice count after the block clears
	// (drellem2/pogo#300). A re-block on the same agent inside it resumes the
	// count instead of starting the max_notices cap over; a different agent
	// starts fresh. 24h was set by the product owner (pm-pogo, 2026-11-11).
	DefaultBlockedReminderCountTTL = 24 * time.Hour
	// DefaultIndefiniteHoldAgeThreshold is how long an assignee-gated work item
	// must have sat untouched before the indefinite-hold report names it
	// (mg-f398).
	//
	// A day, and deliberately far coarser than the 10-minute dispatch gate.
	// Nothing here is late — an indefinite hold has no release time to miss — so
	// the threshold is not a deadline, it is the point past which "held on
	// purpose, recently" stops being the likeliest explanation. The exhibit that
	// produced this check sat 2.5 days; a hold of a few hours is ordinary
	// coordination and reporting it would be noise on a channel whose value is
	// that it fires rarely.
	//
	// Measured against ModTime, which is the store's only age signal for a
	// held item and is a CONSERVATIVE one: an unrelated body edit moves it, so
	// the reported age can understate how long the hold has been in place. It
	// never overstates it.
	DefaultIndefiniteHoldAgeThreshold = 24 * time.Hour
	// DefaultIndefiniteHoldReportCooldown is the BASE of the per-item backoff for
	// the indefinite-hold report — the gap before the same held item is named
	// again. The FIRST notice about an item is never delayed once it crosses the
	// age threshold, which is the load-bearing half here exactly as it is for the
	// blocked-reminder: the failure being fixed is that nobody ever learned.
	//
	// Note the interaction with DefaultStallRepeatBackoffCap (4h), which is
	// SMALLER than this base: repeatCooldown's `capDur < base` branch then
	// returns a flat 24h rather than doubling. That is intended — this is a daily
	// digest, not an escalating nag.
	//
	// There is deliberately NO notice cap, which is the one place this check
	// diverges from the blocked-reminder. That cap exists because nagging an
	// agent who has already decided to wait is noise; here the whole finding is
	// that the SILENCE is the defect, and a cap would restore it after a few
	// notices. The cost is bounded differently instead: this is one digest naming
	// every held item, so a permanently-held item contributes one line per day
	// rather than a mail of its own.
	DefaultIndefiniteHoldReportCooldown = 24 * time.Hour
	// DefaultDriftCheckInterval is how often pogod's drift-check runner samples
	// the [reconcile] mirrors from the heartbeat OnTick loop (mg-345b). It is
	// deliberately COARSE — far larger than the ~30s heartbeat tick — because the
	// check shells out to `launchctl print` / `ps` per mirror and a genuine
	// deploy drift persists for minutes-to-hours, not seconds. This interval also
	// serves as the mail-rate limiter: a persistent drift re-mails `human` once
	// per interval, never once per tick. NOT a launchd timer — the nondemand-spawn
	// wedge (mg-50e0) means a launchd timer would silently never fire, the exact
	// "inert while appearing correct" failure the detector exists to catch.
	DefaultDriftCheckInterval = 15 * time.Minute

	// DefaultCredExpiryInterval is how often pogod samples the harness
	// credential's refresh-grant expiry (mg-7024). Deliberately COARSE: the
	// event being predicted is up to 30 days away and only ever moves when a
	// human runs `/login`, so sampling faster buys nothing. Being up to one
	// interval late at the tightest lead time is fine — the tiers are lead
	// times, not deadlines. Like drift-watch this rides the heartbeat and NOT a
	// launchd timer, because the nondemand-spawn wedge (mg-50e0) would leave a
	// launchd timer silently never firing.
	DefaultCredExpiryInterval = 15 * time.Minute
	// DefaultCredExpiryBlindRenotify throttles the "the credential exists but I
	// cannot read its expiry" mail. Once a day: often enough that a blind
	// warner is not quietly forgotten, rare enough that a permanently-moved
	// harness schema does not bury the inbox.
	DefaultCredExpiryBlindRenotify = 24 * time.Hour

	// DefaultGHTeardownInterval is how often pogod's gh-issue teardown detector
	// samples. Coarse: each sample costs one GitHub round-trip per done carrier,
	// and a teardown miss that has already lasted hours is not made worse by
	// being found an hour later.
	DefaultGHTeardownInterval = 1 * time.Hour
	// DefaultGHTeardownRenotify is how long an UNCHANGED set of teardown
	// findings stays quiet before being raised again.
	DefaultGHTeardownRenotify = 24 * time.Hour
	// DefaultGHTeardownNotifyTo is the mailbox teardown findings go to (mg-b586).
	// A FLEET mailbox, deliberately not `human`: a teardown miss is a workflow
	// failure the fleet chases, and mailing a human an operational task he can
	// only forward back to the fleet trains him to filter the sender.
	//
	// WHICH fleet mailbox is the coordinator's, not a named PM's (mg-f04b).
	// This default was a literal `pm-pogo` — one deployment's product PM — so a
	// fresh install mailed every teardown finding to an agent that does not
	// exist on that host, and mg's create-on-send maildir meant nothing
	// reported the miss. The coordinator is the one fleet mailbox pogo
	// guarantees, and it is what the three sibling watchers (ackwatch,
	// deafwatch, ghintake) already default to. A deployment with a PM who owns
	// the gh-issue workflow names it in [gh_teardown] notify_to.
	DefaultGHTeardownNotifyTo = DefaultCoordinator
	// DefaultGHTeardownEscalateAfter is how long ONE unresolved teardown finding
	// may persist before `human` is copied as well. A miss the fleet is not
	// clearing is a different fact from the miss itself, and that one IS a
	// human's to know.
	DefaultGHTeardownEscalateAfter = 72 * time.Hour

	// DefaultGHIntakeInterval is how often pogod's gh-issue INTAKE detector
	// reconciles open issues against `gh:` carriers (mg-039b). Much finer than
	// the teardown detector's hour, because the two race different clocks: a
	// teardown miss leaves a work item behind to be found, an intake miss leaves
	// nothing at all, and drellem2/pogo#99 spent ten hours in that state.
	DefaultGHIntakeInterval = 15 * time.Minute
	// DefaultGHIntakeGrace is how long an open issue may exist with no carrier
	// before it counts as a finding. Not zero: the poller mails within ~60s of an
	// issue being filed and the coordinator needs a turn to read it and file the
	// carrier, so alarming inside that window would fire on every new issue.
	DefaultGHIntakeGrace = 30 * time.Minute
	// DefaultGHIntakeRenotify is how long an UNCHANGED set of intake findings
	// stays quiet. A full day, because notification is on TRANSITION into the
	// uncarried state; this is only the backstop for a state nobody cleared, and
	// an issue uncarried for a week must not cost a mail per sample.
	DefaultGHIntakeRenotify = 24 * time.Hour
	// DefaultGHIntakeNotifyTo is the mailbox intake findings go to: the
	// COORDINATOR, not the PM and not `human`. Filing a carrier and dispatching
	// triage are things only the coordinator does, and the failure being detected
	// is a coordinator failure — a dropped `[gh]` mail — so this closes the loop
	// on the agent whose omission created the gap.
	DefaultGHIntakeNotifyTo = "mayor"
	// DefaultGHIntakeEscalateAfter is how long ONE uncarried issue may persist
	// before `human` is copied as well. Far shorter than the teardown detector's
	// 72h: an uncarried issue is a reporter waiting with no acknowledgement and
	// no record anywhere. This is also the answer to "what if the coordinator is
	// down" — the detector does not need it alive to be useful, only to be
	// sufficient.
	DefaultGHIntakeEscalateAfter = 4 * time.Hour

	// DefaultCarrierDriftInterval is how often pogod RE-READS every live gh-issue
	// carrier's issue (mg-5d9d). An hour, matching the teardown detector rather
	// than intake's fifteen minutes: the cost profile is one `gh issue view` per
	// live carrier on somebody else's tracker, and the drift it looks for is
	// measured in days.
	DefaultCarrierDriftInterval = 1 * time.Hour
	// DefaultCarrierDriftRenotify is how long an UNCHANGED set of drift findings
	// stays quiet before being raised again.
	DefaultCarrierDriftRenotify = 24 * time.Hour
	// DefaultCarrierDriftNotifyTo is the mailbox drift findings go to: the
	// COORDINATOR, the one agent that can act on all three kinds — resolve a
	// carrier against a closed issue, dispatch the triage that acknowledges a
	// reporter, move a stage.
	DefaultCarrierDriftNotifyTo = DefaultCoordinator
	// DefaultCarrierDriftEscalateAfter is how long ONE drift finding may persist,
	// unbroken, before the notice also goes to `human`. 72h rather than intake's
	// four: these findings are already measured in days by construction, so a
	// four-hour escalation would escalate every finding on its first mail, which
	// is escalation carrying no information.
	DefaultCarrierDriftEscalateAfter = 72 * time.Hour

	// DefaultReviewDeclInterval is how often pogod's review-declaration detector
	// sweeps the store for review tickets carrying no usable `reviews:` line
	// (mg-253e). Half an hour, and the number is set by the SHELF LIFE of the
	// finding rather than by its cost: the scan is a filesystem walk with no
	// network and no subprocess, while the round it can still affect runs for a
	// median of 8 minutes.
	DefaultReviewDeclInterval = 30 * time.Minute
	// DefaultReviewDeclRenotify is how long an UNCHANGED set of review-declaration
	// findings stays quiet. A full day: notification is on TRANSITION into the
	// undeclared state, and this is only the backstop for a finding nobody
	// cleared.
	DefaultReviewDeclRenotify = 24 * time.Hour
	// DefaultReviewDeclNotifyTo is the mailbox review-declaration findings go to:
	// the COORDINATOR, which is the agent that files review tickets (mayor.md
	// transition 3) and therefore the only one that can write the missing line.
	//
	// There is deliberately NO escalation to `human` at any interval. mg-253e
	// priced its own residual: a missed declaration costs one recoverable round,
	// not an indefinite slot. Copying `human` on a defence-in-depth gap spends a
	// scarce reader and teaches them to filter every sibling detector alongside
	// it.
	DefaultReviewDeclNotifyTo = DefaultCoordinator

	// DefaultPromptEditInterval is how often pogod's HAND-EDIT detector sweeps
	// the installed prompt corpus for files whose body no longer matches the
	// hash their own stamp records (mg-0c96). Coarse, and cost is not what sets
	// it: the sweep is a non-recursive read of a handful of directories. What
	// sets it is that a hand-edit is a STEADY STATE and not an event — the file
	// stays edited until somebody reconciles it — so sampling faster buys
	// nothing. Four samples a day is enough that a morning edit is reported the
	// same working day.
	DefaultPromptEditInterval = 6 * time.Hour
	// DefaultPromptEditRenotify is how long an UNCHANGED hand-edit stays quiet.
	// It matches DefaultPromptSyncRenotify's three days for the same reason:
	// reconciling a prompt is a judgement about which local edits are still
	// load-bearing, not a command to run, and a nag arriving faster than the
	// work can be scheduled trains the recipient to filter it — which is the
	// failure mode this detector exists to catch, one level up.
	DefaultPromptEditRenotify = 72 * time.Hour

	// DefaultPromptStaleInterval is how often pogod's prompt-corpus STALENESS
	// detector compares the installed prompt tree against the corpus a git ref
	// ships (mg-385f). Coarse for the reason its hand-edit sibling is, plus one
	// particular to this condition: staleness has exactly one clearing event —
	// the nightly redeploy — so sampling faster cannot report anything sooner
	// than the condition can change.
	DefaultPromptStaleInterval = 6 * time.Hour
	// DefaultPromptStaleRenotify is how long an UNCHANGED stale prompt stays
	// quiet. Deliberately SHORTER than DefaultPromptEditRenotify's three days: a
	// hand-edit is somebody's own local state and nagging trains them to filter,
	// whereas a stale prompt is an agent running superseded instructions right
	// now, is nobody's decision, and clears on the next successful nightly with
	// no work at all. A notice that outlives more than one nightly is reporting
	// a nightly that is not fixing it, which is news.
	DefaultPromptStaleRenotify = 24 * time.Hour
	// DefaultPromptStaleRef is the ref the installed corpus is judged against.
	// The reference REPO is not a config key: it is the deploy checkout, resolved
	// by staleness.DeployReferenceRepo, because a configurable path is a path
	// somebody points at a working tree they are mid-edit in.
	DefaultPromptStaleRef = "origin/main"
	// DefaultLineagePromptSubtree is where drellem2/pogo keeps its shipped
	// prompt corpus — the subtree the prompt comparisons read when no
	// [lineage] prompt_subtree is declared. Pinned equal to
	// staleness.DefaultPromptsSubtree by a test there.
	DefaultLineagePromptSubtree = "internal/agent/prompts"
	// DefaultLineageRunnerPath is where drellem2/pogo keeps the nightly deploy
	// runner that `pogo service install-deploy` copies to
	// ~/.pogo/bin/pogo-deploy.sh — the path the runner comparisons read when no
	// [lineage] runner_path is declared (drellem2/pogo#126). Equal to the
	// RUNNER_REPO_PATH the runner's own self-refresh reads.
	DefaultLineageRunnerPath = "scripts/launchd/pogo-deploy.sh"

	// DefaultAckWatchInterval is how often pogod's completion-deficit detector
	// samples the scheduler's ack counters (mg-1935). Coarse: the condition is a
	// RATE over hundreds of fires, so it moves by fractions of a point per tick
	// and cannot be missed by sampling half-hourly. Rides the heartbeat, not a
	// launchd timer, for the usual reason (mg-50e0).
	DefaultAckWatchInterval = 30 * time.Minute
	// DefaultAckWatchRenotify is how long an UNCHANGED set of completion
	// findings stays quiet before being raised again.
	DefaultAckWatchRenotify = 6 * time.Hour
	// DefaultAckWatchBlackoutRenotify is the renotify window that applies while
	// the FLEET BLACKOUT arm is firing — fires delivered fleet-wide and
	// (almost) nothing completing them — in place of DefaultAckWatchRenotify.
	//
	// 6 hours is right for "one schedule lags its peers" and wrong for "nothing
	// in the fleet has completed a fire". mg-e2a4 measured how wrong: a 4.5-hour
	// total outage began and ended inside ONE renotify shadow, so an arbitrarily
	// severe event produced a single notice, and a second identical outage 30
	// minutes later would have been suppressed entirely. Set to the sampling
	// interval, so a dead fleet re-announces every sample.
	DefaultAckWatchBlackoutRenotify = 30 * time.Minute
	// DefaultAckWatchNotifyTo is the mailbox completion findings go to. The
	// mayor: the remedy is `pogo nudge <agent> --immediate` or a doctor restart,
	// which is coordination work rather than a human-only decision.
	DefaultAckWatchNotifyTo = "mayor"
	// DefaultAckWatchEscalateAfter is how long ONE finding may persist before
	// `human` is copied as well. Shorter than the gh-teardown equivalent because
	// the coordinator is itself a crew agent and can have the exact defect being
	// reported (mg-d385) — an alert routed only to the patient reaches nobody.
	//
	// It does NOT gate a FLEET BLACKOUT, which escalates on its first sample by
	// construction. A 24-hour persistence bar is sensible for "one agent is
	// lagging its peers" and wrong for "nothing has completed a turn in hours";
	// those two do not share an escalation clock (mg-e2a4). A negative value
	// therefore disables the AGE-based escalation only.
	DefaultAckWatchEscalateAfter = 24 * time.Hour

	// Wake-watch defaults (mg-5496 / mg-e00c). These are the design's starting
	// values. internal/wakewatch holds the same numbers as its own zero-value
	// fallbacks, and a pogod test pins the two sets equal.
	DefaultWakeWatchCoalesce         = 60 * time.Second
	DefaultWakeWatchRecoveryInterval = 5 * time.Minute
	DefaultWakeWatchRenudgeAfter     = 15 * time.Minute
	DefaultWakeWatchRenudgeEvery     = 15 * time.Minute
	DefaultWakeWatchMaxRenudges      = 3
	DefaultWakeWatchLookback         = 24 * time.Hour

	// DefaultDeafWatchInterval is how often pogod's missing-mail-loop announcer
	// samples the registry (mg-032b). Finer than the ack-watch cadence because
	// the condition is a BOOLEAN state rather than a rate: there is no averaging
	// to wait for, and the hold-down — not the sampling interval — is what keeps
	// it quiet. Rides the heartbeat, not a launchd timer (mg-50e0).
	DefaultDeafWatchInterval = 5 * time.Minute
	// DefaultDeafWatchHoldDown is how long an agent must be observed with no
	// mail-check schedule, unbroken, before it is announced. Spawn and schedule
	// registration are not simultaneous, and a redeploy re-runs that gap for the
	// whole fleet; without a hold-down every restart would announce everyone.
	// Same mechanism, same reason, as mg-4904's hold-down on usage-limit hits.
	DefaultDeafWatchHoldDown = 15 * time.Minute
	// DefaultDeafWatchRenotify is how long an UNCHANGED roster of unreachable
	// agents stays quiet before being raised again.
	DefaultDeafWatchRenotify = 6 * time.Hour
	// DefaultDeafWatchNotifyTo is the mailbox announcements go to. The mayor:
	// re-registering a mail-check, and deciding whether the agent also needs a
	// restart, is coordination work.
	DefaultDeafWatchNotifyTo = "mayor"
	// DefaultDeafWatchEscalateAfter is how long a finding may persist before
	// `human` is copied as well. Note that this detector ALSO escalates
	// immediately — regardless of this value — when the roster names NotifyTo
	// itself: mailing an agent that has no mail loop about its own missing mail
	// loop is not a weaker alert, it is no alert at all.
	DefaultDeafWatchEscalateAfter = 24 * time.Hour

	// DefaultAbsentWatchInterval is how often pogod's absent-agent announcer
	// compares the CONFIGURED crew/mayor set against the registry (mg-7d20).
	// Matches the deaf-watch cadence for the same reason: the condition is a
	// BOOLEAN state, so the hold-down rather than the sampling interval is what
	// keeps it quiet. Rides the heartbeat, not a launchd timer (mg-50e0).
	DefaultAbsentWatchInterval = 5 * time.Minute
	// DefaultAbsentWatchHoldDown is how long a SUPERVISED (auto_start = true)
	// agent must be observed absent, unbroken, before it is announced. It must
	// comfortably clear the window in which pogod's boot-time auto-start sweep
	// is still working through the crew, and a restart_on_crash respawn's ~2s
	// registry gap.
	DefaultAbsentWatchHoldDown = 15 * time.Minute
	// DefaultAbsentWatchDormantAfter is the same threshold for an ON-DEMAND
	// (auto_start = false) agent, whose ordinary state is being off. A separate
	// knob rather than a multiple of the hold-down: the two answer different
	// questions — "the boot sweep should have finished" and "nobody has needed
	// this in a day" — and tying them would make tuning one silently retune the
	// other. A day is chosen against mg-7d20's own timeline: doctor went down at
	// 2026-08-10T17:14:23Z and was restored by hand 2d21h later, so 24h
	// announces it once, with two days still ahead of the fleet.
	DefaultAbsentWatchDormantAfter = 24 * time.Hour
	// DefaultAbsentWatchRenotify is how long an UNCHANGED roster of absences
	// stays quiet before being raised again. Longer than deaf-watch's 6h
	// because an absence is frequently a decision somebody made and is content
	// with, and a detector that repeats itself at an unwelcome rate is one that
	// gets filtered.
	DefaultAbsentWatchRenotify = 12 * time.Hour
	// DefaultAbsentWatchNotifyTo is the mailbox announcements go to. The mayor:
	// deciding whether an absent agent should be started, parked, or left alone
	// is coordination work.
	DefaultAbsentWatchNotifyTo = "mayor"
	// DefaultAbsentWatchEscalateAfter is how long a finding may persist before
	// `human` is copied as well. As with deaf-watch this detector ALSO escalates
	// immediately — regardless of this value — when the roster names NotifyTo
	// itself, and here the reason is stronger: the recipient is not merely
	// unwakeable, it is not running, so the mail has no reader at all.
	DefaultAbsentWatchEscalateAfter = 48 * time.Hour

	// DefaultHeartWatchInterval is how often pogod's crew-heartbeat reader
	// samples. The heartbeat it reads is refreshed every ten minutes, so a
	// five-minute tick never misses a transition by more than half a cadence.
	DefaultHeartWatchInterval = 5 * time.Minute
	// DefaultHeartWatchStallAfter is mayor.md §3a's T_stall, carried over
	// unchanged so the prompt and the daemon cannot disagree about when an
	// agent is late.
	DefaultHeartWatchStallAfter = 90 * time.Minute
	// DefaultHeartWatchRestartAfter is mayor.md §3a's T_restart. Nothing in
	// pogod restarts on it — the threshold is kept because it is the line at
	// which the coordinator's own rules call the reading actionable.
	DefaultHeartWatchRestartAfter = 120 * time.Minute
	// DefaultHeartWatchGrace is the post-start window in which an agent with no
	// heartbeat is not judged. The mail-check that writes one is registered at
	// spawn and fires on a ten-minute cron.
	DefaultHeartWatchGrace = 30 * time.Minute
	// DefaultHeartWatchHoldDown sits on top of the 90-minute staleness
	// threshold and absorbs a single missed mail-check at the wrong moment.
	DefaultHeartWatchHoldDown = 10 * time.Minute
	// DefaultHeartWatchRenotify is how long an unchanged roster stays quiet.
	DefaultHeartWatchRenotify = 6 * time.Hour
	// DefaultCrewResetAfter is the crew session uptime at which pogod asks the
	// agent to write a handoff note and restart itself (mg-5b58d). Four hours
	// is Daniel's number; mg-c2d5's audit estimated ~22% of crew tokens saved.
	DefaultCrewResetAfter = 4 * time.Hour
	// DefaultCrewResetRenoticeAfter is the gap before the one re-notice.
	DefaultCrewResetRenoticeAfter = time.Hour
	// DefaultCrewResetInterval is the sample cadence.
	DefaultCrewResetInterval = 5 * time.Minute

	// DefaultBlindWatchInterval is how often pogod's detector-blindness
	// consumer samples.
	DefaultBlindWatchInterval = 15 * time.Minute
	// DefaultBlindWatchHoldDown is how long a blindness must persist, unbroken,
	// before it is announced. Blindness flickers; the condition worth reporting
	// is the standing one, and mg-d616's ran 18 days.
	DefaultBlindWatchHoldDown = 2 * time.Hour
	// DefaultBlindWatchStaleAfter is how long the watched detector may go
	// without completing a sample before its SILENCE becomes the finding.
	DefaultBlindWatchStaleAfter = time.Hour
	// DefaultBlindWatchRenotify is how long an unchanged finding stays quiet.
	// 2609 notices is the failure mode on the other side.
	DefaultBlindWatchRenotify = 24 * time.Hour
	// DefaultProgressWatchInterval is how often pogod asks whether the fleet is
	// producing anything. Each sample costs one process-table pair plus a walk
	// per live worktree, so it is not free; five minutes matches the other
	// heartbeat detectors and leaves the hold-down, not the cadence, deciding
	// how fast a finding arrives.
	DefaultProgressWatchInterval = 5 * time.Minute
	// DefaultProgressWatchHoldDown is how long the conjunction must hold,
	// unbroken, before anybody is mailed. Two samples at the default interval:
	// the CPU member is an instantaneous reading and a whole fleet can be
	// between things for one of them.
	DefaultProgressWatchHoldDown = 10 * time.Minute
	// DefaultProgressWatchRenotify is how long an OPEN, unchanged episode stays
	// quiet. mg-70f3 counted 49 pages and 44 all-clears in one log for one
	// fault; two hours is what keeps this detector out of that shape.
	DefaultProgressWatchRenotify = 2 * time.Hour
	// DefaultProgressWatchNotifyTo is the mayor: deciding what to do about a
	// fleet that is waiting on a remote is coordination work.
	DefaultProgressWatchNotifyTo = "mayor"
	// DefaultProgressWatchEscalateAfter is how long the fleet may land nothing
	// before the notice ALSO reaches the human box.
	DefaultProgressWatchEscalateAfter = 2 * time.Hour

	// DefaultFirstTurnInterval is how often pogod's first-completed-turn floor
	// samples the crew (mg-3cbb). Well under the grace, so a finding is
	// announced within roughly one interval of becoming true rather than
	// waiting out a second grace period. Rides the heartbeat, not a launchd
	// timer (mg-50e0).
	DefaultFirstTurnInterval = 10 * time.Minute
	// DefaultFirstTurnGrace is how long after a spawn a crew agent may complete
	// nothing before it is a finding. 45 minutes, from a bimodal sweep of every
	// crew spawn on this box since completion tracking existed: the healthy
	// population tops out at 33.7 min and the outage population starts at 150.8
	// min, with no observation between them. See internal/firstturn.
	DefaultFirstTurnGrace = 45 * time.Minute
	// DefaultFirstTurnNotifyTo is the mailbox the SINGLE-agent case goes to.
	// The mayor: one crew agent that never came up is the coordinator's to
	// restart. The fleet-wide case does NOT go here — it escalates immediately
	// to `[agents] escalation_box`, because the mayor is inside every fleet
	// outage in this system's history (mg-e2a4).
	DefaultFirstTurnNotifyTo = "mayor"

	// DefaultWedgeWatchInterval is how often pogod's wedged-agent detector
	// samples every agent's PTY and uptime (mg-fc8d). Same cadence as
	// deaf-watch and for the same reason: the hold-downs, not the sampling
	// rate, are what keep it quiet. Rides the heartbeat, not a launchd timer
	// (mg-50e0) — which for a wedge detector would be a particularly complete
	// joke to get wrong.
	DefaultWedgeWatchInterval = 5 * time.Minute
	// DefaultWedgeWatchMarkerHoldDown is how long a KNOWN dead-end marker must
	// sit beside a stalled agent before it is reported. It is not zero because
	// an agent WRITING about the wedge — a ticket, a changelog, the detector
	// itself — puts every enumerated string into its own PTY. mg-4421 hit the
	// same wall with the rating dialog and solved it with an idle gate.
	DefaultWedgeWatchMarkerHoldDown = 10 * time.Minute
	// DefaultWedgeWatchFreezeHoldDown is how long the agent's own work counter
	// must hold ONE unchanged value before the un-enumerated case is reported.
	// Sized to span at least two mail-check fires at the fleet's 10-minute
	// cadence: a merely-idle agent still runs a turn on every fire, which moves
	// the counter, so surviving several fires unchanged means the fires are
	// being absorbed without running anything.
	DefaultWedgeWatchFreezeHoldDown = 30 * time.Minute
	// DefaultWedgeWatchMinUptime keeps young agents out of the report. Spawn is
	// the noisiest part of an agent's life.
	DefaultWedgeWatchMinUptime = time.Hour
	// DefaultWedgeWatchRatio is mg-fc8d's "orders of magnitude below" test as a
	// number: uptime must be at least this many times the frozen declared
	// counter. The two live signatures were 13h44m beside "3m 2s" (280x) and 7h
	// beside "2m 56s" (143x).
	DefaultWedgeWatchRatio = 20.0
	// DefaultWedgeWatchCoincidenceWindow is how long a connectivity failure
	// keeps a later 401 explained as ONE signature rather than two.
	//
	// The choice is deliberately asymmetric. Too SHORT and a refresh that
	// failed inside an outage is reported as a poisoned credential, which pages
	// a human for a re-login that fixes nothing — the exact error the doctor's
	// correction to mg-fc8d exists to prevent. Too LONG and a genuine
	// revocation is reported as an outage artifact, whose handling is "wait for
	// the network", which fails visibly and immediately. Prefer long.
	DefaultWedgeWatchCoincidenceWindow = 2 * time.Hour
	// DefaultWedgeWatchRenotify is how long an UNCHANGED roster of wedged
	// agents stays quiet before the finding is emitted again.
	DefaultWedgeWatchRenotify = 6 * time.Hour

	// Mid-session wedge detector (mg-5246). There is deliberately no quiescence
	// default here: that threshold is midsessionwedge.DefaultQuiescence, which
	// is where the measurement justifying it is recorded, and a mirrored copy in
	// this package would be a second number to keep in step with a first — the
	// drift shape this tree has been bitten by before.
	DefaultMidSessionWedgeInterval = 30 * time.Second
	DefaultMidSessionWedgeNotifyTo = "mayor"

	// DefaultDoneReapIdleGrace is how long a polecat whose work item has reached
	// a terminal state must be quiet on its PTY before pogod stops it (mg-56d1).
	// See cmd/pogod/donereap.go for why the condition is item-done AND idle
	// rather than item-done alone, and why the grace is measured from the last
	// PTY write rather than from the `done` transition.
	DefaultDoneReapIdleGrace = 2 * time.Minute

	// DefaultOrchestrationResumeGrace is how long orchestration may stay
	// stopped before pogod restores it itself and alarms (mg-5af1). The
	// argument for the value is at server.DefaultResumeGrace, which this
	// mirrors; the two are pinned equal by test so the config default cannot
	// drift away from the one the server applies when nothing configures it.
	DefaultOrchestrationResumeGrace = 15 * time.Minute

	// DefaultOrchestrationResumeRetry bounds how often the resumer will
	// re-attempt a restore that failed. It is NOT the detection interval —
	// detection rides the heartbeat — only a floor on repeated restore work
	// against a daemon that cannot come back.
	DefaultOrchestrationResumeRetry = time.Minute
)

// DefaultProgressWatchSkipDirs is what progress-watch's worktree walk prunes
// when [progress_watch] skip_dirs is unset: the two directory names a JS
// worktree's dependency store lives under (drellem2/pogo#156). Both, because
// pnpm's content store is a SIBLING of node_modules in some layouts, and
// skipping node_modules alone was measured to still walk 42.7% of such a tree.
//
// Deliberately NOT internal/search's indexer exclusions: that list skips
// build/dist/target because they hold no SOURCE, but the detector asks whether
// the agent WROTE anything, and a build's output is often the freshest write in
// the tree (mg-edc2 measured dist/ newer than src/).
var DefaultProgressWatchSkipDirs = []string{"node_modules", ".pnpm"}

// DefaultFastPriorities is the set of WorkItem.Priority values that trigger the
// priority wake. Just "high" today; extend it (e.g. add "critical") if the
// priority vocabulary grows. Kept as a var because a slice cannot be a const;
// treat it as read-only.
var DefaultFastPriorities = []string{"high"}

// DefaultBlockedReminderWaiverTags is the tag that tells the blocked-reminder
// "I know, and I am waiting on purpose" (drellem2/pogo#161). Named after the
// phrase the notice itself uses, so the reader of the notice can find it.
// Treat it as read-only.
var DefaultBlockedReminderWaiverTags = []string{"waiting-on-purpose"}

// DefaultNonDispatchableAssignees is the set of WorkItem.Assignee values that
// mean "the coordinator must NOT dispatch this" — an execution gate rather
// than a statement of ownership. Two gates, and they gate for DIFFERENT
// reasons:
//
//   - "human" — a person must do this by hand. internal/agent/prompts/mayor.md
//     files manual-QA items with `--assignee=human` precisely so they are never
//     handed to a worker, and events.ResolveAgent already reserves "human" as
//     the no-agent identity.
//   - "parked" — deliberately set aside; nobody is expected to act on it now.
//     No owner is asserted at all.
//
// "parked" exists because until mg-a3a2 "human" was the ONLY value that
// silenced the dispatch detectors, so it accumulated three incompatible senses
// in one queue: gated-on-Daniel, parked-do-not-chase, and filed-here-for-lack-
// of-an-alternative. That is not a discipline failure — two agents who both
// understood the problem misfiled items within one session, because a gate with
// one expressible value leaves no way to say anything else. Every consumer that
// reads `assignee` to decide what to escalate (stall-watch, PM digests, mayor,
// architect) then re-derived the conflation independently and could not see the
// error from the field: architect reported the queue to Daniel as "entirely
// gated on you" when most of it was parked fleet-internal work.
//
// A CONVENTION about how to use "human" could not have fixed that, because a
// convention cannot be read back out of the data. A distinct sentinel can:
// `mg list --assignee=parked` is now an answerable question, and "human" means
// only "Daniel must decide" again — the property that makes that queue worth
// reading.
//
// Note what "parked" does NOT do. It buys silence from the nudge channel, not
// disappearance from listings (the `gh-open:` precedent, mg-6e57): a parked item
// still appears in `mg list` with its assignee and age visible. And the
// suppression, like every gate here, is unconditional and permanent — a gated
// item never ages back into the alert channel whatever sentinel it carries.
// Aging the gated queue belongs to the PM sweep, which reads it anyway and can
// flag "gated N days" with no code change. Recorded so the gap has a home
// rather than being assumed closed.
//
// This is deliberately a DENYLIST of gates, not an allowlist of dispatchable
// agents. An allowlist would have to enumerate the agent roster (mayor, every
// pm-*, every future crew name) and would silently stop watching work the day a
// new agent is added — which is exactly the defect mg-4bd4 fixed. The gate
// vocabulary, by contrast, is closed: it only grows if someone invents a second
// meaning for "do not execute this automatically", and then it grows by a
// config line rather than a code change.
//
// Kept as a var because a slice cannot be a const; treat it as read-only.
//
// This list is not the whole gate: the gate is this list PLUS the `blocked:`
// shape — see BlockedAssigneePrefix below.
var DefaultNonDispatchableAssignees = []string{"human", "parked"}

// BlockedAssigneePrefix introduces the one SHAPE the gate recognises alongside
// the sentinel vocabulary above: `blocked:<agent>` gates dispatch AND names who
// the item is waiting on.
//
// Why a shape and not a third sentinel (mg-6fb0). The vocabulary above answers
// "do not execute this automatically" with two stated reasons. It could not
// express a third one that three agents reached for within days of mg-a3a2
// shipping — BLOCKED ON A NAMED AGENT. A filer with that intent had to choose:
//
//	assignee=<agent>   keeps WHO, loses the GATE   (mg-bb43, mg-779b, mg-bf5e)
//	assignee=parked    keeps the GATE, loses WHO
//
// That is the surviving case of the third sense the comment above named and
// removed only one instance of: filed-here-for-lack-of-an-alternative. It is not
// a prediction — someone already invented a channel to say what the field could
// not, and `blocked-on-daniel` / `blocked-on-daniel-confirm` tags exist in the
// store (mg-cf48, mg-e925, mg-a96c), with `mg archive` taught to respect them
// (mg-3c53). The intent was being expressed; the gate just could not hear it.
//
// This satisfies the growth condition the comment above states — "it only grows
// if someone invents a second meaning for 'do not execute this automatically'" —
// and *blocked on a named agent* is exactly such a meaning. Crucially it grows by
// ONE SHAPE, not by a roster: `blocked:mayor`, `blocked:pm-pogo` and
// `blocked:some-agent-hired-next-year` all gate with no config line and no code
// change, so mg-4bd4 (an allowlist that stops watching work the day an agent is
// added) cannot recur through this door.
//
// Two properties worth stating because they are choices, not consequences:
//
//   - The shape is INDEPENDENT of the configured vocabulary. Replacing
//     non_dispatchable_assignees does not turn it off, because it is a structural
//     rule about how the field is written rather than a value in a denylist. A
//     deployment that drops "parked" still gates `blocked:mayor`.
//   - `blocked:` with nothing after it still gates. The author wrote the word
//     "blocked"; refusing to gate on a typo'd or truncated agent name would fail
//     in the unsafe direction. BlockedOn reports it as a blocked shape with an
//     empty agent so a caller that wants to complain about it can.
//
// This is ADDITIVE and nothing was migrated (mg-6fb0's sequencing hazard,
// measured before the change: zero of the 8 then-`human` items carried a
// `blocked-on-*` tag, so anything that stopped reading "human" would have
// stranded all eight as dispatchable). "human" and "parked" read exactly as they
// did before.
const BlockedAssigneePrefix = "blocked:"

// BlockedOn reports whether assignee is written in the `blocked:<agent>` shape,
// and returns the agent it names. The prefix match is case-insensitive and
// whitespace-trimmed on both sides of the colon, mirroring IsDispatchGated, so a
// value hand-edited to `Blocked: mayor` reads the same as `blocked:mayor` — the
// frontmatter parser splits on the FIRST colon, so the whole of
// `assignee: blocked:mayor` arrives here as one value. The agent name
// is returned as written rather than lowercased, because its only consumers are
// messages and `mg list --assignee=` queries.
//
// A bare `blocked:` returns ("", true) — a blocked shape naming nobody. That is
// deliberate: see BlockedAssigneePrefix for why it still gates.
func BlockedOn(assignee string) (string, bool) {
	a := strings.TrimSpace(assignee)
	if len(a) < len(BlockedAssigneePrefix) ||
		!strings.EqualFold(a[:len(BlockedAssigneePrefix)], BlockedAssigneePrefix) {
		return "", false
	}
	return strings.TrimSpace(a[len(BlockedAssigneePrefix):]), true
}

// IsDispatchGated reports whether assignee names a non-dispatchable executor —
// whether an item carrying it is gated away from AUTOMATIC dispatch. gates is
// the configured vocabulary; empty falls back to
// DefaultNonDispatchableAssignees, so the zero value is the safe default rather
// than "nothing is gated".
//
// Matching is case-insensitive and whitespace-trimmed, so a "Human" or
// " human " frontmatter value still gates — mirroring the priority vocabulary.
// Unassigned ("") is NOT gated: an item nobody owns is the ordinary
// dispatchable case, and it is the one the fleet runs on.
//
// This lives here, beside the vocabulary it tests, because it has two callers
// that must never disagree:
//
//   - internal/stallwatch decides what to WATCH with it (watchedForDispatch).
//   - internal/agent decides what to DISPATCH with it (handleSpawnPolecat).
//
// Those two answering differently is precisely the defect mg-4798 named: one
// rule enforced in Go on the path that watches, and described only in prose on
// the path that dispatches. A rule belongs in the executable path, and a rule
// with two implementations has already begun to drift. One function, both
// callers, no second copy — so a change to the gate vocabulary cannot leave the
// dispatcher honouring the old one.
//
// Two rules, not one list (mg-6fb0). An assignee gates if it is a sentinel in
// the vocabulary OR is written in the `blocked:<agent>` shape. The shape is
// checked first and does not consult gates at all — see BlockedAssigneePrefix
// for why a shape rather than a third magic value, and why a replaced vocabulary
// does not switch it off.
func IsDispatchGated(assignee string, gates []string) bool {
	if _, ok := BlockedOn(assignee); ok {
		return true
	}
	a := strings.ToLower(strings.TrimSpace(assignee))
	if a == "" {
		return false
	}
	if len(gates) == 0 {
		gates = DefaultNonDispatchableAssignees
	}
	for _, g := range gates {
		if a == strings.ToLower(strings.TrimSpace(g)) {
			return true
		}
	}
	return false
}

// Config holds pogo daemon configuration.
type Config struct {
	Port int
	Bind string
	// IndexInterval is how often pogod scans IndexRoots for new git repos.
	// Zero falls back to DefaultIndexInterval.
	IndexInterval time.Duration
	// IndexRoots, when non-empty, restricts auto-registration to git repos
	// under one of these paths (opt-in strict mode). Empty means the default
	// zero-config behavior: any visited git repo may be auto-registered.
	IndexRoots []string
	Refinery   RefineryConfig
	Agents     AgentsConfig
	Heartbeat  HeartbeatConfig
	GitGC      GitGCConfig
	StallWatch StallWatchConfig
	Reaper     ReaperConfig
	Reconcile  ReconcileConfig
	DriftWatch DriftWatchConfig
	CredExpiry CredExpiryConfig
	GHTeardown GHTeardownConfig
	GHIntake   GHIntakeConfig
	// CarrierDrift is the gh-issue carrier RE-READ (mg-5d9d), the third member
	// of the triple whose other two are GHIntake (an open issue with no carrier)
	// and GHTeardown (a done carrier whose issue stayed open). This one covers
	// every step between: a LIVE carrier whose issue has moved on without it.
	CarrierDrift CarrierDriftConfig
	ReviewDecl   ReviewDeclConfig
	// PromptEdit is the installed-prompt HAND-EDIT detector (mg-0c96). It sits
	// beside ReviewDecl rather than inside DriftWatch because it asks a
	// different question of a different artifact: drift asks whether the
	// installed corpus matches what the repo ships, this asks whether a
	// deployed file has been changed since the installer wrote it. The two come
	// apart in both directions.
	PromptEdit PromptEditConfig
	// PromptStale is the prompt-corpus STALENESS detector (mg-385f), and it is
	// the third prompt alarm rather than a duplicate of either neighbour.
	// PromptEdit asks whether a deployed file changed since the installer wrote
	// it; this asks whether the installer ever wrote the CURRENT text. A prompt
	// installed cleanly in August and untouched since reads as clean to
	// PromptEdit and is 129 lines behind the repo.
	PromptStale PromptStaleConfig
	// Lineage declares where this host's configuration comes from when that is
	// not drellem2/pogo's shipped defaults (drellem2/pogo#125, #126). See
	// LineageConfig.
	Lineage   LineageConfig
	AckWatch  AckWatchConfig
	DeafWatch DeafWatchConfig
	// WakeWatch is the pointer-nudge waker (mg-e00c). See WakeWatchConfig.
	WakeWatch WakeWatchConfig
	// Events configures what pogod writes into the event spine — today the
	// work-item tag -> `corr` mapping (drellem2/pogo#307). See EventsConfig.
	Events EventsConfig
	// Conditions configures the mail sent by pogod's condition annunciator
	// (drellem2/pogo#238). See ConditionsConfig.
	Conditions ConditionsConfig
	// Alerts is the per-alert table, `[alerts."<family>.<kind>"]`
	// (drellem2/pogo#262), keyed by alert name. See AlertConfig.
	Alerts map[string]AlertConfig
	// HeartWatch is the pogod-resident reader of the crew heartbeat (mg-d616).
	// See HeartWatchConfig.
	HeartWatch HeartWatchConfig
	// CrewReset asks long-running crew agents to reset their context
	// (mg-5b58d). See CrewResetConfig.
	CrewReset CrewResetConfig
	// BlindWatch is the consumer for a detector that declines to answer
	// (mg-d616). See BlindWatchConfig.
	BlindWatch BlindWatchConfig
	// AbsentWatch is the configured-agent-is-missing announcer. It is the only
	// detector whose population is the CONFIGURED set rather than the registry;
	// see AbsentWatchConfig.
	AbsentWatch AbsentWatchConfig
	// ProgressWatch is the fleet-productivity detector (mg-516e): the only
	// standing instrument that asks whether the fleet is GETTING ANYTHING DONE
	// rather than whether it is dead or erroring. See ProgressWatchConfig.
	ProgressWatch ProgressWatchConfig
	FirstTurn     FirstTurnConfig
	// SynthWatch, RefusalWatch and TurnWatch are the on/off switches for three
	// detectors pogod used to arm unconditionally (drellem2/pogo#185). All three
	// default to on. See each type for what "off" does and does NOT turn off.
	SynthWatch      SynthWatchConfig
	RefusalWatch    RefusalWatchConfig
	TurnWatch       TurnWatchConfig
	WedgeWatch      WedgeWatchConfig
	MidSessionWedge MidSessionWedgeConfig
	DoneReap        DoneReapConfig
	// OrchestrationResume holds the deadline on a stopped fleet. See
	// OrchestrationResumeConfig and cmd/pogod/orchresume.go.
	OrchestrationResume OrchestrationResumeConfig
	// DispatchPairing declares repos whose items owe a paired work item before
	// dispatch. Zero value = no repos = inert. See dispatchpairing.go.
	DispatchPairing DispatchPairingConfig
	// DispatchCap bounds concurrent workers PER REPOSITORY and reserves part of
	// that budget for the refinery. Unlike DispatchPairing this ships ARMED —
	// see dispatchcap.go for why a per-repo bound is platform behaviour and a
	// per-fleet count is not.
	DispatchCap DispatchCapConfig
	// DispatchLoadGate is the host load gate's mark, `[dispatch]
	// load_gate_fleet_share` — 0 disarms it (drellem2/pogo#202). Ships ARMED at
	// hostload.FleetHeavyAt. Same section as DispatchCap, separate struct,
	// because DispatchCap's zero value is "cap disarmed" and this one's must not
	// silently be "load gate disarmed" too. See dispatchloadgate.go.
	DispatchLoadGate DispatchLoadGateConfig
	// AuditSuccessor declares repos whose merged audits must be answered by a
	// successor inside a window. Zero value = no repos = inert. This is a
	// DETECTOR and never refuses anything — see auditsuccessor.go.
	AuditSuccessor AuditSuccessorConfig
	// Service configures `pogo service install` itself — today only which
	// program the installed launchd plist / systemd unit execs (drellem2/pogo#105).
	Service ServiceConfig
	// Source is the path of the highest-precedence config file Load read, or
	// "" when no config file was found and everything is defaults + env. pogod
	// uses this to gate crew auto-start: a daemon with no config file is
	// treated as an unconfigured/isolated instance and must not spawn agents
	// (mg-3dc3). When two layers exist, the values in the Config come from
	// both — see Sources.
	Source string
	// Sources lists every config file Load actually read, lowest precedence
	// first (~/.config/pogo/config.toml, then $POGO_HOME/config.toml). Empty
	// when no config file was found. Source is the last entry.
	Sources []string
}

// StallWatchConfig configures pogod's passive stall watcher, which rides the
// heartbeat loop and nudges the watched agent (the mayor) when work piles up.
// See internal/stallwatch and docs/design/stall-watch-design.md.
//
// Note on shape: gh drellem2/macguffin #12 sketched this as a nested JSON
// stall_watch.agents.mayor.* block. pogo's config is flat single-line TOML
// (parsed by loadConfigFile), and the mayor is the only behavioral-stall
// target, so this is implemented as a single flat [stall_watch] section with a
// configurable `agent` key rather than a per-agent map. The thresholds carry
// the same meaning as the spec's *_seconds fields, expressed as Go durations.
type StallWatchConfig struct {
	// Enabled turns the watcher on. Defaults to true.
	Enabled bool
	// Agent is the macguffin agent name to watch. Empty falls back to
	// DefaultStallWatchAgent ("mayor").
	Agent string
	// UnclaimedItemAgeThreshold is how long an available work item assigned to
	// (or unassigned and pickup-expected by) Agent may sit before a nudge.
	// Zero falls back to DefaultUnclaimedItemAgeThreshold.
	UnclaimedItemAgeThreshold time.Duration
	// UnreadMailAgeThreshold is how old a message in Agent's new/ maildir may
	// get before a nudge. Zero falls back to DefaultUnreadMailAgeThreshold.
	UnreadMailAgeThreshold time.Duration
	// MaxUnreadMailCount is the unread-count ceiling above which a nudge fires
	// regardless of age. Zero falls back to DefaultMaxUnreadMailCount.
	MaxUnreadMailCount int
	// NudgeCooldown is the minimum gap between two nudges for the same
	// threshold category. Zero falls back to DefaultStallNudgeCooldown.
	//
	// For the per-item categories that use it (worked-but-unclaimed, preserved
	// worktree, stranded push) this is the BASE of a per-item backoff, not a
	// flat per-category gate: it is the gap before the SECOND notice about a
	// given item, and each further repeat about that same item doubles up to
	// RepeatBackoffCap. A different item is never gated by it. See
	// stallwatch.repeatCooldown. The two dispatch categories have their own
	// bases since mg-b12da — UnclaimedItemCooldown and HighPriorityWakeCooldown.
	NudgeCooldown time.Duration
	// RepeatBackoffCap bounds the per-item repeat backoff for both work-item
	// categories. Zero falls back to DefaultStallRepeatBackoffCap (4h). Setting
	// it at or below the category's base cooldown yields a flat per-item
	// cooldown with no escalation.
	RepeatBackoffCap time.Duration
	// MailFallbackBacklogCap bounds how many consecutive mail fallbacks may go
	// to one recipient without a successful PTY delivery in between (mg-61ce).
	// Zero falls back to DefaultStallMailFallbackBacklogCap; a NEGATIVE value
	// disables the damping entirely.
	//
	// Note this bounds the FALLBACK road only — the road taken when the
	// recipient is running but too busy to go idle. The offline road (recipient
	// not running) is undamped, because it has no reset signal: an offline agent
	// never produces the PTY success that clears the counter, so a cap there
	// would latch permanently the first time a coordinator went down.
	MailFallbackBacklogCap int

	// PriorityWakeEnabled turns on the priority-aware fast wake (gh
	// drellem2/pogo #61): a ready, watched, high-priority available item
	// bypasses UnclaimedItemAgeThreshold and is delivered promptly via the same
	// wait-idle nudge, so urgent work no longer waits out the idle-coordinator
	// polling gap. Because New() cannot distinguish an unset bool from an
	// explicit false, the production default (true) is applied by Load(), not
	// New(); a hand-built config must set this field to activate the wake.
	PriorityWakeEnabled bool
	// HighPriorityWakeDelay is the minimum age a high-priority available item
	// must reach before the priority wake fires (bypassing
	// UnclaimedItemAgeThreshold). Zero falls back to
	// DefaultHighPriorityWakeDelay.
	HighPriorityWakeDelay time.Duration
	// HighPriorityWakeCooldown is the gap before the priority wake names the
	// same item again — per item, so it never delays a different item's first
	// notice. Zero falls back to DefaultHighPriorityWakeCooldown (4h since
	// mg-b12da; 3m before).
	HighPriorityWakeCooldown time.Duration
	// UnclaimedItemCooldown is the gap before the standard unclaimed-items
	// notice names the same item again (mg-b12da). Load() defaults it to
	// DefaultUnclaimedItemCooldown. Zero in a hand-built config falls back to
	// NudgeCooldown, the base that category used before the knob existed.
	UnclaimedItemCooldown time.Duration
	// DispatchNoticeInterval is the minimum gap between two notices of the
	// same dispatch category (priority_wake, unclaimed_items); items that come
	// due inside it are held — not marked notified — and named in the next
	// notice (mg-b12da). Load() defaults it to DefaultDispatchNoticeInterval,
	// and an explicit `dispatch_notice_interval = "0s"` turns it off. Zero or
	// negative in a hand-built config means off, which is what New() sees for
	// every config that predates the knob.
	DispatchNoticeInterval time.Duration
	// FastPriorities lists the WorkItem.Priority values that trigger the
	// priority wake. Empty falls back to DefaultFastPriorities (["high"]).
	FastPriorities []string
	// NonDispatchableAssignees lists the WorkItem.Assignee values that mark an
	// item as gated to a non-dispatchable executor, so neither work-item
	// detector watches it. Every other assignee — unassigned, the coordinator,
	// or any owning agent such as pm-<name> — IS watched. Empty falls back to
	// DefaultNonDispatchableAssignees (["human", "parked"]).
	NonDispatchableAssignees []string

	// BlockedReminderEnabled turns on the blocked-reminder (mg-3844): an item
	// whose assignee is written `blocked:<agent>` reminds THAT AGENT that a
	// decision is owed. It is a different signal to a different recipient from
	// the two dispatch nudges above, and it is the only check here whose
	// population is the GATED items rather than the watched ones.
	//
	// It applies to `blocked:<agent>` and to nothing else. `parked` and `human`
	// stay silent, because their silence is the point — see
	// stallwatch.checkBlockedReminders.
	//
	// Because New() cannot distinguish an unset bool from an explicit false, the
	// production default (true) is applied by Load(), not New(); a hand-built
	// config must set this field to activate the reminder.
	BlockedReminderEnabled bool
	// BlockedReminderCooldown is the base of the blocked-reminder's per-item
	// backoff. Zero falls back to DefaultBlockedReminderCooldown.
	BlockedReminderCooldown time.Duration
	// BlockedReminderMaxNotices caps how many notices one blocked item may draw
	// before the reminder goes quiet about it permanently. Zero falls back to
	// DefaultBlockedReminderMaxNotices; a negative value means no cap.
	BlockedReminderMaxNotices int
	// BlockedReminderCountTTL is how long a blocked item's notice count is kept
	// after the block clears, so a re-block on the same agent resumes the cap
	// rather than restarting it (drellem2/pogo#300). Zero falls back to
	// DefaultBlockedReminderCountTTL.
	BlockedReminderCountTTL time.Duration
	// BlockedReminderWaiverTags are the visible "I am waiting on purpose"
	// acknowledgement (drellem2/pogo#161): a `blocked:<agent>` item carrying one
	// of these tags draws no blocked-reminder. Empty falls back to
	// DefaultBlockedReminderWaiverTags.
	//
	// It waives a NOTICE and nothing else. The item stays gated — dispatch is
	// refused at the spawn point by its assignee, never by a tag — and the tag
	// does not release it. It is a tag rather than a sentence in the body
	// because nothing on the reminder path reads a body, deliberately: the
	// notice used to say "say so in the item body", and complying changed
	// nothing (mg-1105).
	BlockedReminderWaiverTags []string

	// IndefiniteHoldReportEnabled turns on the indefinite-hold report (mg-f398):
	// a read-only digest telling the coordinator which items have been sitting on
	// a hold nothing scheduled will ever open, and for how long.
	//
	// Its population is the rest of the gated set — everything IsDispatchGated
	// holds by ASSIGNEE that is not the `blocked:<agent>` shape the
	// blocked-reminder already chases, which by default is `parked` and `human`.
	//
	// It is a READER and it must stay one. It releases nothing, writes no field
	// on any item, and reads no title or body text — it reports the fact and age
	// of a hold, never its meaning. That is what distinguishes it from the
	// park-sweeper mayor.md forbids; see stallwatch.checkIndefiniteHolds.
	//
	// Because New() cannot distinguish an unset bool from an explicit false, the
	// production default (true) is applied by Load(), not New(); a hand-built
	// config must set this field to activate the report.
	IndefiniteHoldReportEnabled bool
	// IndefiniteHoldAgeThreshold is how long a hold must have sat untouched
	// before it is reported. Zero falls back to
	// DefaultIndefiniteHoldAgeThreshold.
	IndefiniteHoldAgeThreshold time.Duration
	// IndefiniteHoldReportCooldown is the base of the report's per-item backoff.
	// Zero falls back to DefaultIndefiniteHoldReportCooldown. There is no
	// max-notices knob: see that constant for why a cap would re-create the
	// defect this report exists to close.
	IndefiniteHoldReportCooldown time.Duration
}

// GitGCConfig configures pogod's periodic polecat git garbage collector.
// It deletes stale `polecat-*` branches and reclaims leaked worktrees once
// their work items have concluded. See internal/gitgc.
type GitGCConfig struct {
	// Enabled turns on the startup sweep and the periodic ticker.
	// Defaults to true.
	Enabled bool
	// Interval between periodic sweeps. Zero falls back to
	// DefaultGitGCInterval.
	Interval time.Duration
	// Repos lists git repositories to sweep. pogod also sweeps the source
	// repo of every registered agent and the repository of every worktree
	// under $POGO_HOME/polecats (gitgc.PolecatTreeRepos, drellem2/pogo#162),
	// so this is only needed for a repo with no polecat tree on disk.
	Repos []string
}

// HeartbeatConfig configures pogod's clock-jump detector. Zero values fall
// back to internal/heartbeat defaults (30s tick, 60s jump threshold).
type HeartbeatConfig struct {
	Interval      time.Duration
	JumpThreshold time.Duration
}

// ReaperConfig configures pogod's tier-1 heartbeat reaper, which kickstarts
// declared launchd jobs whose heartbeat state file has gone stale. Liveness is
// heartbeat freshness, never process existence. See internal/reaper and
// docs/design/reaper-design.md.
type ReaperConfig struct {
	// Enabled turns the reaper loop on. Defaults to true; with no Jobs it is a
	// logged no-op.
	Enabled bool
	// Interval between sweeps. Zero falls back to DefaultReaperInterval.
	Interval time.Duration
	// MaxKickstarts caps consecutive kickstarts of one job before the reaper
	// gives up and escalates. Zero falls back to DefaultReaperMaxKickstarts.
	MaxKickstarts int
	// Jobs is the declared job list. Each entry is a single line of the form
	//   "<launchd-label>|<heartbeat-path>|<period>"
	// e.g. "com.pogo.watchdog|~/.pogo/health/watchdog.heartbeat|5m". A leading
	// ~ in the path is expanded to the user's home directory. period is a Go
	// duration. Malformed entries are dropped (and reported) at load.
	Jobs []ReaperJob
}

// ReaperJob is one parsed [reaper] jobs entry.
type ReaperJob struct {
	Label     string
	Heartbeat string
	Period    time.Duration
}

// ReconcileConfig declares the host-side artifacts that `pogo service
// reconcile` and `pogo service check-drift` manage (mg-be0c). Each mirror is a
// COPY of a generator/repo source — never a symlink into a checkout — so the
// repo/host boundary is preserved and drift is detectable. See
// internal/reconcile.
type ReconcileConfig struct {
	// Mirrors is the declared mirror list. Each entry is a single line of the
	// form
	//   "<name>|<source>|<target>[|<launchd-label>]"
	// e.g. "watchdog|~/dev/pogo-reminders/bin/watchdog.sh|~/.pogo/pogo-reminders/bin/watchdog.sh|com.pogo.watchdog".
	// A leading ~ in either path is expanded to the user's home directory. The
	// label is optional: omit it for a file that is not a running launchd job.
	// Malformed entries are dropped (and reported) at load.
	Mirrors []ReconcileMirror
}

// ReconcileMirror is one parsed [reconcile] mirrors entry.
type ReconcileMirror struct {
	Name   string
	Source string
	Target string
	Label  string
}

// DriftWatchConfig configures pogod's drift-check RUNNER (mg-345b): the
// heartbeat-driven backstop that periodically runs the check-drift detector
// (internal/reconcile.CheckDrift) over the [reconcile] mirrors and mails
// `human` when a host artifact has drifted from its repo source.
//
// It is the DETECTION half of mg-75f9's ruling — the backstop for the four
// paths the refinery `[deploy]` PREVENTION misses (a probeAlreadyMerged
// early-return that skips deploy, a silently-failed deploy_command, a service
// that dies after a good deploy, and any un-enrolled repo). It is REPORT-ONLY:
// it never reconciles. Auto-fixing drift from the detector is a reconcile loop
// fighting a genuinely-broken artifact — the unbounded-reaper failure shape the
// reconcile package's own doc warns against.
//
// The runner rides pogod's heartbeat OnTick, NOT a launchd timer: the
// nondemand-spawn wedge on this box (mg-50e0) means a launchd timer would
// silently never fire, the exact failure the detector exists to catch.
type DriftWatchConfig struct {
	// Enabled turns the runner on. Defaults to true; with no [reconcile]
	// mirrors declared it is a no-op (there is nothing to watch).
	Enabled bool
	// Interval is the COARSE gap between drift samples. Zero falls back to
	// DefaultDriftCheckInterval. It must be far larger than the heartbeat tick;
	// the throttle enforces that the runner does not sample every ~30s tick.
	Interval time.Duration
	// SelfStaleAfter is N for the revision-staleness check (mg-5bd2): how old
	// the RUNNING daemon's commit may be before it is reported stale. Zero falls
	// back to driftwatch.DefaultStaleAfter (7 days). See internal/driftwatch/
	// revision.go for why the check reads the running binary's own build stamp
	// instead of the nightly deploy job's exit code.
	SelfStaleAfter time.Duration
	// SelfRepo is an OPTIONAL local checkout used only to enrich the staleness
	// notice with `git rev-list --count <rev>..origin/main`. Leaving it unset
	// costs the notice one context number and nothing else — the staleness
	// verdict itself is computed from the binary's own vcs stamp and needs no
	// repo, no network and no config, because a detector that is inert until
	// somebody configures it is the failure mode this lineage keeps repeating.
	// A leading ~ is expanded.
	SelfRepo string
}

// CredExpiryConfig configures pogod's credential-expiry WARNER (mg-7024): the
// heartbeat-driven check that reads `refreshTokenExpiresAt` from the harness
// credential and mails `human` on an escalating schedule as the fleet-wide auth
// expiry approaches.
//
// It is the PREDICTION half of the pair mg-ed45 ruled. The OAuth refresh grant
// has a fixed 30-day life that use does not extend, so the next fleet-wide auth
// outage has a knowable date sitting on local disk. Both prior outages (2026-06
// and 2026-07) went unnoticed until the fleet had already been dead about a
// day; warning beforehand costs nothing and the remedy — a human running
// `/login` — takes seconds.
//
// It does NOT replace mg-8cdb's reactive detector and must not be read as
// doing so: prediction covers the scheduled lapse of ONE periodic fault. Early
// revocation, and the genuinely chronic rate/weekly/spend limits, are
// detectable only after the fact.
//
// REPORT-ONLY, and necessarily so: only a human can run `/login`, so this
// warner has no seam through which it could act even if it wanted to.
type CredExpiryConfig struct {
	// Enabled turns the warner on. Defaults to true. It self-disarms (loudly,
	// in the log) on any host with no readable credential, so leaving it on is
	// safe for sandboxes and non-macOS boxes.
	Enabled bool
	// Interval is the COARSE gap between credential samples. Zero falls back to
	// DefaultCredExpiryInterval.
	Interval time.Duration
	// BlindRenotify throttles the unreadable-credential mail. Zero falls back to
	// DefaultCredExpiryBlindRenotify.
	BlindRenotify time.Duration
}

// GHTeardownConfig configures pogod's gh-issue TEARDOWN detector (mg-6e57):
// the heartbeat-driven runner that checks whether the GitHub issue behind every
// `status=done` gh-issue carrier is actually closed.
//
// It exists because that last workflow step can silently not run. mg-07ba
// reached `done, stage: merge` with all its work genuinely finished, but nobody
// closed drellem2/pogo#89 and it sat open for four days. A carrier that
// completed its teardown and one that skipped it are the same three characters
// from the outside, so the miss emits nothing at all.
//
// REPORT-ONLY: it mails NotifyTo and never closes or comments. Closing an
// external issue is outward-facing and stays human-gated.
type GHTeardownConfig struct {
	// Enabled turns the runner on. Defaults to true; it is additionally armed
	// only when the `gh` CLI is available, since without it every lookup is
	// indeterminate and the runner would report an environment gap as findings.
	Enabled bool
	// Interval is the COARSE gap between samples. Zero falls back to
	// DefaultGHTeardownInterval.
	Interval time.Duration
	// RenotifyAfter is how long an unchanged set of findings stays quiet before
	// being mailed again. Zero falls back to DefaultGHTeardownRenotify.
	//
	// It is deliberately neither zero nor infinite: re-mailing every interval
	// trains a human to filter the sender, but going permanently quiet after one
	// notice is how #89 stayed open for four days.
	RenotifyAfter time.Duration
	// NotifyTo is the mailbox findings are reported to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1).
	//
	// The recipient obeys the same logic as the cadence above. A teardown miss
	// says "our gh-issue workflow's last step did not run" — a fleet workflow
	// failure, not a decision needing a human. Routing it to `human` would also
	// open a third, unbatched mail channel alongside the urgent-items and
	// daily-digest contract the digest exists to enforce.
	NotifyTo string
	// EscalateAfter is how long ONE finding may persist unbroken before the
	// notice also goes to `human`. Zero falls back to
	// DefaultGHTeardownEscalateAfter; a NEGATIVE value disables escalation.
	EscalateAfter time.Duration
}

// ReviewDeclConfig configures pogod's REVIEW-DECLARATION detector (mg-253e):
// the heartbeat-driven sweep that reports review tickets whose carrier block
// declares no usable `reviews:` line, so the done-reaper's exemption cannot
// fire for the builder they review.
//
// It exists because mg-aaf6's guard has exactly one instruction-following
// dependency left, and mg-aaf6's own author named it rather than claiming the
// guard was unconditional: the `reviews:` line is written by a coordinator
// following an instruction, and IF IT IS NOT WRITTEN NOTHING REPORTS THAT. The
// guard never fires, the builder is reaped mid-review exactly as before, and no
// artifact anywhere says a declaration was expected and missing.
//
// Severity is genuinely low and the configuration reflects it rather than
// inflating it: a missed write costs ONE recoverable round, so there is no
// escalation field here and no path to `human`. What it buys is that the
// omission stops being invisible.
//
// REPORT-ONLY, and here that is load-bearing rather than conventional: a
// detector that repaired the thing it measures could never again be trusted to
// measure it. There is no seam in internal/reviewdecl through which a work item
// could be written.
type ReviewDeclConfig struct {
	// Enabled turns the runner on. Defaults to true. Unlike its gh-issue
	// siblings it has no arming precondition — the scan is a local filesystem
	// walk, so there is no external tool whose absence would turn an environment
	// gap into a wall of findings.
	Enabled bool
	// Interval is the COARSE gap between sweeps. Zero falls back to
	// DefaultReviewDeclInterval.
	Interval time.Duration
	// RenotifyAfter is how long an unchanged set of findings stays quiet before
	// being mailed again. Zero falls back to DefaultReviewDeclRenotify.
	RenotifyAfter time.Duration
	// NotifyTo is the mailbox findings are reported to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1) — the only agent that files
	// review tickets and therefore the only one that can write the missing line.
	NotifyTo string
}

// PromptEditConfig configures pogod's HAND-EDIT detector (mg-0c96): the
// heartbeat-driven sweep that reports installed prompts whose body no longer
// matches the hash their own stamp records, and mails the agent that can act on
// each one.
//
// It exists because the instrument was armed and unscheduled. Every deployed
// prompt with an upstream already carries a self-describing stamp, and a
// mismatch between it and sha256(body) IS the hand-edit signature — verified by
// hand on 2026-08-20 (mg-0635). Nothing read it on a cadence: the one edit that
// was noticed that night surfaced only because a shipped update happened to
// collide with the edited region and pogod declined the sync. An edit sitting
// where no shipped change touches would have gone unreported indefinitely.
//
// There is NO notify_to. Unlike every sibling above, findings are addressed
// per-file to the agent that owns the prompt, because that agent is the only
// party who can judge whether a given edit is still load-bearing — the
// judgement this detector deliberately refuses to make. A single configurable
// destination would either misroute every finding or recreate the pile a
// fleet-wide inbox becomes.
//
// REPORT-ONLY, and here that is a hard constraint rather than a convention: a
// repair that carries a local line forward changes the body, which stales the
// stamp, and the stamp cannot be recomputed without the installer's exact
// canonicalisation. There is no repair seam in internal/promptedit.
type PromptEditConfig struct {
	// Enabled turns the runner on. Defaults to true. No arming precondition:
	// the sweep is a local filesystem read, so there is no external tool whose
	// absence would turn an environment gap into a wall of findings.
	Enabled bool
	// Interval is the COARSE gap between sweeps. Zero falls back to
	// DefaultPromptEditInterval.
	Interval time.Duration
	// RenotifyAfter is how long an unchanged finding stays quiet before being
	// mailed again. Zero falls back to DefaultPromptEditRenotify.
	RenotifyAfter time.Duration
}

// PromptStaleConfig configures pogod's prompt-corpus STALENESS detector
// (mg-385f): the heartbeat-driven sweep that compares the installed prompt tree
// against the corpus a git ref ships and mails the agent reading each superseded
// file.
//
// It exists because the detector was built and nothing ran it. internal/staleness
// has answered this question correctly since mg-dd49 and `pogo check-staleness`
// prints the answer — to whoever types it. On 2026-09-06 the coordinator found by
// hand that its own mayor.md was 15 days behind and that the missing section
// warned against an instrument it had used that morning; on 2026-09-08 the same
// three files were still stale. That is mg-10e3's shape (a correct detector at an
// unread surface) applied to mg-385f's own subject.
//
// There is deliberately NO notify_to. Findings are addressed per-file through
// agent.PromptAddressee — the same routing table promptsyncnotify and promptedit
// use — because the agent reading a superseded prompt is the party harmed and the
// only one that can weigh it against what it is doing. A single fleet-wide
// destination would recreate the ~800-unread pile that made mg-c3f0 necessary.
//
// REPORT-ONLY, with a reason particular to this condition: the fix is a redeploy,
// a redeploy restarts agents, and when a running coordinator is restarted is not
// a judgement a sweep gets to make on its own schedule. There is no repair seam
// in internal/promptstale, and it never fetches — the reference's own age and
// remote position are reported instead, so a verdict against a frozen mirror is
// not read as a verdict against what shipped.
type PromptStaleConfig struct {
	// Enabled turns the runner on. Defaults to true. It disarms ITSELF, loudly,
	// on a host with no deploy checkout to compare against — that is an arming
	// precondition and not a config decision, because an absent reference is a
	// host nothing looked at, never a clean one.
	Enabled bool
	// Interval is the COARSE gap between sweeps. Zero falls back to
	// DefaultPromptStaleInterval.
	Interval time.Duration
	// RenotifyAfter is how long an unchanged finding stays quiet before being
	// mailed again. Zero falls back to DefaultPromptStaleRenotify.
	RenotifyAfter time.Duration
	// Ref is the git ref holding the shipped corpus. Zero falls back to
	// DefaultPromptStaleRef.
	Ref string
	// SkipRemote disarms the read-only live-remote query that qualifies the
	// reference. The corpus verdict is unaffected; what is lost is the ability
	// to say whether the reference has itself seen what shipped. For a host that
	// must make no network calls at all.
	SkipRemote bool
}

// LineageConfig is the host's declaration of its configuration's UPSTREAM — the
// `[lineage]` block. Every diagnostic that compares something installed against
// "what ships" has to know what ships FOR THIS HOST, and on an org-templated
// host (a ~/.pogo tracking, say, payitgov/.pogo) that is not drellem2/pogo.
//
// Without a declaration the comparisons assume drellem2/pogo, and the
// assumption produced confident false positives: `pogo check-staleness` called
// an org's current prompts "superseded" because they differed from the generic
// defaults the org had customized (drellem2/pogo#125). The fix is not to stop
// comparing but to let the host name its upstream, and to hedge the verdict
// where it has not.
//
// Keys are prefixed by the artifact they describe (`prompt_*`, `runner_*`), so
// each managed artifact carries its own declaration without one artifact's keys
// shadowing another's. They are separate on purpose: an org template can take
// its prompts from its own repo and still run drellem2/pogo's deploy runner, and
// a shared repo/ref pair could not say so (drellem2/pogo#126).
//
//	[lineage]
//	prompt_repo    = "~/src/org-dotpogo"   # git repo holding the corpus upstream
//	prompt_ref     = "origin/main"         # ref within it
//	prompt_subtree = "agents"              # corpus root within the repo
//	runner_repo    = "~/src/org-dotpogo"   # git repo holding the deploy runner
//	runner_ref     = "origin/main"         # ref within it
//	runner_path    = "bin/pogo-deploy.sh"  # the runner's path within the repo
//
// The prompt keys are read by `pogo check-staleness` (flags override them) and
// by pogod's prompt staleness sweep (internal/promptstale). The runner keys are
// read by the payload audit and `pogo service install-deploy`
// (internal/service), and by pogo-deploy.sh's runner self-refresh through
// `pogo config get lineage.runner_foreign`.
type LineageConfig struct {
	// PromptRepo is the git repo the prompt corpus is judged against. Empty
	// means the deploy checkout (~/.pogo/deploy-src), resolved by the caller.
	// A leading ~ is expanded.
	PromptRepo string
	// PromptRef is the ref inside PromptRepo. After Load it is never empty: an
	// undeclared ref falls back to [prompt_stale] ref (kept for existing
	// configs), then to DefaultPromptStaleRef.
	PromptRef string
	// PromptSubtree is the corpus root inside PromptRepo. Defaults to
	// DefaultLineagePromptSubtree.
	PromptSubtree string
	// PromptDeclared reports whether ANY prompt_* key was set in a config
	// file. It is the difference between "the operator named this corpus's
	// upstream" and "these are defaults", and only the first licenses an
	// unhedged verdict when the installed tree carries files the reference
	// does not ship.
	PromptDeclared bool

	// RunnerRepo is the git repo the installed deploy runner
	// (~/.pogo/bin/pogo-deploy.sh) is judged against. Empty means the deploy
	// checkout (~/.pogo/deploy-src), resolved by the caller. A leading ~ is
	// expanded.
	RunnerRepo string
	// RunnerRef is the ref inside RunnerRepo. After Load it is never empty:
	// DefaultPromptStaleRef when undeclared. It does NOT inherit prompt_ref —
	// the two artifacts may come from different upstreams.
	RunnerRef string
	// RunnerPath is the runner's path inside RunnerRepo. Defaults to
	// DefaultLineageRunnerPath.
	RunnerPath string
	// RunnerDeclared reports whether ANY runner_* key was set in a config file.
	// Only a declaration licenses comparing the installed runner against
	// something other than this build's copy, and only a declaration of a
	// foreign upstream makes `pogo service install-deploy` refuse to overwrite
	// it.
	RunnerDeclared bool
}

// Declared reports whether the host declared an upstream for ANY managed
// artifact — the prompt corpus or the deploy runner. A diagnostic that needs
// one artifact's answer reads that artifact's flag (PromptDeclared,
// RunnerDeclared); this is the host-level question "has the operator said
// where this configuration comes from at all".
func (l LineageConfig) Declared() bool { return l.PromptDeclared || l.RunnerDeclared }

// GHIntakeConfig configures pogod's gh-issue INTAKE detector (mg-039b): the
// heartbeat-driven runner that reconciles the OPEN issues on the watched repos
// against the `gh:` carrier markers in the work-item store, and reports the
// issues nothing is tracking.
//
// It exists because a delivered `[gh]` mail can be dropped with nothing noticing.
// drellem2/pogo#99 was filed 2026-07-29 18:53:58Z; the poller mailed the
// coordinator 46 seconds later and again 20 minutes after that, both delivered,
// and no carrier existed for ~10 hours. Its paired issue #100 was processed
// normally, so a pair filed to be considered together was split and the untracked
// half was invisible to every board the fleet reads. It surfaced only because a PM
// ran an open-issue sweep by hand, early, on a hunch.
//
// The shipped coordinator prompt already prescribes the discipline that would have
// prevented it (act-then-mark, end-of-turn unread check). Prescribing it was
// evidently not sufficient — there was no detector, only an instruction. The set
// difference between open issues and carried refs is trivially computable and
// nothing computed it.
//
// Sibling of GHTeardownConfig at the opposite end of the same workflow: that one
// catches a carrier that finished while its issue stayed open, this one catches an
// issue that never got a carrier. The intake end is the more dangerous, because a
// teardown miss at least leaves a work item behind.
//
// REPORT-ONLY: it mails NotifyTo and never files a work item or comments on an
// issue. What an issue IS (triage, duplicate, out of scope) is a judgement and it
// stays with the coordinator.
type GHIntakeConfig struct {
	// Enabled turns the runner on. Defaults to true; it is additionally armed
	// only when the `gh` CLI is available, since without it every repo lookup
	// fails and the runner would report an environment gap as a wall of
	// unreadable repos.
	Enabled bool
	// Interval is the COARSE gap between samples. Zero falls back to
	// DefaultGHIntakeInterval.
	Interval time.Duration
	// Grace is how long an open issue may exist with no carrier before it counts.
	// Zero falls back to DefaultGHIntakeGrace; a NEGATIVE value disables the
	// window so every uncarried issue counts immediately.
	Grace time.Duration
	// RenotifyAfter is how long an unchanged set of findings stays quiet before
	// being mailed again. Zero falls back to DefaultGHIntakeRenotify.
	RenotifyAfter time.Duration
	// NotifyTo is the mailbox findings are reported to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1) — the agent that can actually file the
	// carrier. Routing this to `human` would land it in a maildir carrying ~990
	// unread messages, where it could only be forwarded back.
	NotifyTo string
	// EscalateAfter is how long ONE uncarried issue may persist unbroken before
	// the notice also goes to `human`. Zero falls back to
	// DefaultGHIntakeEscalateAfter; a NEGATIVE value disables escalation.
	EscalateAfter time.Duration
	// Repos is the explicit watch list, as `owner/name` strings. Empty means
	// "discover it", which reads the issue poller's own state directory
	// (`$POGO_HOME/gh-issues/seen-<owner>-<repo>.json`) so the two halves of the
	// reconciliation cannot drift: a repo added to the poller is covered on the
	// next sample with no second edit to forget. With neither, the watch list is
	// empty and the detector reports a BLIND WATCH LIST (drellem2/pogo#121). Read
	// by `pogo gh-watch` and `pogo check-intake` alike (check-intake's --repo
	// overrides it). See internal/ghintake.ResolveRepos.
	Repos []string
}

// CarrierDriftConfig configures pogod's gh-issue carrier RE-READ (mg-5d9d): the
// heartbeat-driven runner that asks GitHub what every LIVE carrier's issue looks
// like NOW, and reports the carriers whose record has drifted away from it.
//
// It exists because a carrier records that an issue was noticed ONCE, and
// nothing re-reads the issue afterwards — so the carrier's existence is evidence
// about the PAST that reads as evidence about the PRESENT. Three instances
// surfaced on 2026-09-07, each by an unrelated accident and none by an
// instrument: two issues carried for days with no acknowledgement on the thread
// (indistinguishable, from the reporter's side, from having no carrier at all),
// one carried and untriaged for 17 days, and one carried against an issue that
// had been closed the same day and then left dispatchable for a month.
//
// `pogo check-intake` read "44 carried, 0 uncarried" throughout and was right:
// it measures whether an issue has a CARRIER, and once one exists the issue
// leaves its population forever. The gap is the AXIS, not the accuracy.
//
// Sibling of GHIntakeConfig and GHTeardownConfig, covering the span between
// them. REPORT-ONLY: it mails NotifyTo and never comments on an issue, closes
// one, or edits a work item.
type CarrierDriftConfig struct {
	// Enabled turns the runner on. Defaults to true; it is additionally armed
	// only when the `gh` CLI is available AND a GitHub credential exists, since
	// without either EVERY re-read fails and the runner would report one
	// environment gap as a wall of un-re-read carriers.
	Enabled bool
	// Interval is the COARSE gap between passes. Zero falls back to
	// DefaultCarrierDriftInterval.
	Interval time.Duration
	// AckWindow is how long a reporter may wait for an acknowledgement, measured
	// from when THEY filed rather than from when the carrier was created — the
	// reporter cannot see our carrier. Zero falls back to
	// carrierdrift.DefaultAckWindow; NEGATIVE disables the check.
	AckWindow time.Duration
	// StageWindow is how long a carrier may sit at the stage it was FILED at.
	// Zero falls back to carrierdrift.DefaultStageWindow; NEGATIVE disables it.
	StageWindow time.Duration
	// ClosedGrace is how long a carrier may stay live after its issue closes.
	// Zero falls back to carrierdrift.DefaultClosedGrace; NEGATIVE reports a
	// closed issue immediately.
	ClosedGrace time.Duration
	// Stages overrides the set of stages the stuck-stage check covers. Empty
	// means carrierdrift.DefaultStuckStages — exactly the stages a carrier is
	// FILED at, which is the only set for which the age mg can report (the
	// carrier's own) IS the age the check needs. Widening it trades an exact
	// measurement for a lower bound.
	Stages []string
	// RenotifyAfter is how long an unchanged set of findings stays quiet before
	// being mailed again. Zero falls back to DefaultCarrierDriftRenotify.
	RenotifyAfter time.Duration
	// NotifyTo is the mailbox findings are reported to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1).
	NotifyTo string
	// EscalateAfter is how long ONE finding may persist unbroken before the
	// notice also goes to `human`. Zero falls back to
	// DefaultCarrierDriftEscalateAfter; a NEGATIVE value disables escalation.
	EscalateAfter time.Duration
	// IncludeShelved widens the scan to shelved carriers. Off by default: a
	// shelved carrier cannot cause a mis-dispatch, which is the sharpest of the
	// three harms, and shelving is itself a deliberate human act. It can still
	// leave a reporter waiting, which is why this is an opt-in rather than a wall.
	IncludeShelved bool
}

// AckWatchConfig configures pogod's scheduler-completion DEFICIT detector
// (mg-1935): the heartbeat-driven runner that reads the ack counters the
// scheduler has kept since mg-a754 and alerts when one schedule is completing
// far fewer of its fires than its directly comparable peers.
//
// It exists because that signal already existed and nothing consumed it. On
// 2026-07-29 a crew agent had been completing 36% of its mail-check fires for
// its entire run — 270/757 against ~751/757 for three peers on the identical
// cadence — and the only path to noticing was a human reading `pogo schedule
// list` and comparing rows. Every liveness instrument said healthy, because a
// spinning agent emits PTY output forever without accomplishing anything.
//
// The detector's tuning knobs live in internal/ackwatch (see its Params); this
// config carries only the runner's cadence and routing, matching how the other
// heartbeat detectors are configured.
//
// REPORT-ONLY: it mails NotifyTo and never nudges, restarts, or unregisters
// anything.
type AckWatchConfig struct {
	// Enabled turns the runner on. Defaults to true. It is inert on any daemon
	// with too few comparable schedules to form a cohort, so leaving it on is
	// safe for sandboxes and single-agent hosts.
	Enabled bool
	// Interval is the COARSE gap between samples. Zero falls back to
	// DefaultAckWatchInterval.
	Interval time.Duration
	// RenotifyAfter is how long an unchanged finding set stays quiet before
	// being mailed again. Zero falls back to DefaultAckWatchRenotify.
	RenotifyAfter time.Duration
	// BlackoutRenotify replaces RenotifyAfter while the FLEET BLACKOUT arm is
	// firing. Zero falls back to DefaultAckWatchBlackoutRenotify. Separate
	// because the two conditions have different half-lives — see there.
	BlackoutRenotify time.Duration
	// NotifyTo is the mailbox findings are reported to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1).
	NotifyTo string
	// EscalateAfter is how long ONE finding may persist unbroken before the
	// notice also goes to the escalation box. Zero falls back to
	// DefaultAckWatchEscalateAfter; a NEGATIVE value disables the AGE-based
	// escalation. It never gates a FLEET BLACKOUT, which escalates on its first
	// sample by construction (mg-e2a4).
	EscalateAfter time.Duration
}

// WakeWatchConfig configures pogod's WAKER (mg-5496 phase 1, mg-e00c): the
// component that tails ~/.macguffin/events.jsonl and types a pointer of at most
// 100 characters into an agent's terminal when mail or an assignment arrives
// for it, re-points work left unconsumed, reports it to the coordinator after
// MaxRenudges tries, and bounces mail addressed to an agent that is not running.
//
// ACTS: it types into terminals and sends mail. For a polecat the pointer is
// the only wake: pogod registers no mail-check timer for it (mg-aa74). A crew
// agent's mail-check timer, if any, is the agent's own registration, and
// `pogo check-wakewatch` measures whether every mail such a timer found had
// already been pointed at.
type WakeWatchConfig struct {
	// Enabled turns it on. Defaults to true.
	Enabled bool
	// Coalesce is the minimum gap between two pointers to one recipient; what
	// arrives inside it is sent as one pointer carrying a count.
	Coalesce time.Duration
	// RecoveryInterval is how often unconsumed work is looked for.
	RecoveryInterval time.Duration
	// RenudgeAfter is the age at which unconsumed work is re-pointed.
	RenudgeAfter time.Duration
	// RenudgeEvery is the minimum gap between re-nudges of one piece of work.
	RenudgeEvery time.Duration
	// MaxRenudges is how many re-nudges precede the unconsumed-work report.
	MaxRenudges int
	// Lookback bounds how far back the event log is modelled.
	Lookback time.Duration
}

// AlertConfig is one `[alerts."<name>"]` table (drellem2/pogo#262). The name
// is an alert's stable "<family>.<kind>" as `pogo alerts` lists it; the config
// package does not validate it (the registry lives in internal/alerts, which
// imports this package's dependents) — pogod does, at startup, and names an
// unknown one in a warning line.
//
// `mute` skips the send: the detector still runs and still emits its own
// event, and the seam records an `alert_muted` event in its place. `route`
// sends the alert's primary copy to another agent or box (a literal name, or
// the role tokens "$coordinator" / "$escalation_box"); an unknown box falls
// back to the default recipient at send time, so mail is never dropped.
//
// It takes precedence over the older per-section keys it absorbs
// ([conditions] mail/out_of_band/disable, [blind_watch] mail/out_of_band,
// [stall_watch] blocked_reminder_enabled for mute; every watcher's notify_to
// for route), which keep working as aliases.
type AlertConfig struct {
	// Mute skips the send. Meaningful only when MuteSet.
	Mute bool
	// MuteSet records that `mute` appeared, so `mute = false` can override an
	// alias key that muted the alert and a later config layer can unmute what
	// an earlier one muted.
	MuteSet bool
	// Route is the `route` value as written, unquoted. pogod validates it (a
	// single box name or role token) at startup. Meaningful only when RouteSet.
	Route string
	// RouteSet records that `route` appeared. `route = ""` clears a route an
	// earlier config layer set.
	RouteSet bool
}

// ConditionsConfig configures the mail sent by pogod's condition annunciator
// (cmd/pogod/conditionnotify.go, mg-342d): the notices for a scheduler that did
// not load, a crew agent that failed to start or restart, an unwritable
// heartbeat, and the rest of the conditions mg-c3f0 found with no reader.
//
// Every one of these can be switched off (drellem2/pogo#238: "it should be
// possible to disable any alert"). The cost is stated rather than hidden: for
// most conditions the coordinator's mail is the ONLY reader, so a disabled
// condition is recorded only in events.log. A disabled send is never recorded
// as delivered — it emits `pogod_condition` with notified=false and
// reason=mail_disabled, and pogod logs what is disabled at startup.
type ConditionsConfig struct {
	// Mail turns all condition mail on or off. Defaults to true. Off, every
	// condition is still raised, logged and recorded in events.log, and no mail
	// or wake is sent.
	Mail bool
	// OutOfBand copies the conditions whose trigger means pogod is unhealthy or
	// the coordinator is down to `[agents] escalation_box` (mg-875d). Defaults
	// to true. Off: no mail from this watcher to [agents] escalation_box; the
	// coordinator and events.log are unchanged.
	OutOfBand bool
	// Disable lists conditions whose mail is off, by condition id
	// ("scheduler_load_failed"). A per-subject condition can be named whole by
	// the part before its colon ("autostart_failed" disables every agent's), or
	// for one subject ("autostart_failed:doctor").
	Disable []string
}

// DeafWatchConfig configures pogod's missing-mail-loop ANNOUNCER (mg-032b): the
// heartbeat-driven runner that applies `pogo agent diagnose`'s own mail-loop
// judgement to the whole registry and mails when an agent has no way to be
// woken.
//
// It exists because that judgement already existed and only one thing consumed
// it. mg-de08 taught diagnose to report `health=no_mail_loop`; mg-738f widened
// it to the deaf survivor — an auto_start=false agent that is running with its
// mail loop dead underneath it — and said in its own closing section that the
// fault was thereby DETECTABLE but never ANNOUNCED, because the only reader was
// `pogo agent diagnose <name>`: a subcommand that takes as an argument the name
// the operator does not know to type. An agent with no mail loop is unreachable
// by every coordination path the fleet has, while looking perfectly healthy.
//
// The detector's mechanics live in internal/deafwatch; this config carries the
// runner's cadence, hold-down and routing, matching how the other heartbeat
// detectors are configured.
//
// REPORT-ONLY: it mails NotifyTo and never registers a schedule, nudges, or
// restarts. Re-registering the loop on the agent's behalf would hide WHY it
// vanished, which is the part worth knowing.
type DeafWatchConfig struct {
	// Enabled turns the runner on. Defaults to true. It is inert on a daemon
	// with no mail-check provider (scheduler disabled) — that case reports as
	// an error rather than as a clean fleet — so leaving it on is safe.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultDeafWatchInterval.
	Interval time.Duration
	// HoldDown is how long a missing mail loop must persist, unbroken, before
	// it is announced. Zero falls back to DefaultDeafWatchHoldDown. A NEGATIVE
	// value disables the hold-down entirely, which only tests should do:
	// without it, every restart announces the whole fleet in the gap between
	// spawn and schedule registration.
	HoldDown time.Duration
	// RenotifyAfter is how long an unchanged roster stays quiet before being
	// mailed again. Zero falls back to DefaultDeafWatchRenotify.
	RenotifyAfter time.Duration
	// NotifyTo is the mailbox announcements are sent to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1).
	NotifyTo string
	// EscalateAfter is how long a finding may persist unbroken before the
	// notice also goes to `human`. Zero falls back to
	// DefaultDeafWatchEscalateAfter; a NEGATIVE value disables the AGE-based
	// escalation. It does NOT disable the immediate escalation when the roster
	// names NotifyTo itself — that one is not a matter of patience.
	EscalateAfter time.Duration
}

// ProgressWatchConfig configures pogod's FLEET-PRODUCTIVITY detector (mg-516e):
// the heartbeat-driven runner that reports a fleet which is ALIVE, NOT FAILING,
// and getting nothing done.
//
// It exists because every other signal answers "is it dead?" or "is it
// erroring?". On 2026-08-14 seven polecats sat PTY-active and blocked on an
// unreachable API for ~30 minutes with no file written, 0.10 of 10 cores held
// and no merge landing — and no alarm fired, because the state is neither of
// the two the instruments have cells for. It was found by a human noticing that
// a routine liveness check came back CONFUSING rather than red.
//
// The detector's mechanics live in internal/progresswatch and its thresholds
// are that package's Defaults; this config carries only the runner's cadences
// and routing, matching how the other heartbeat detectors are configured.
//
// REPORT-ONLY: it mails NotifyTo and restarts nothing. A fleet waiting on a
// remote is not fixed by killing the agents that are waiting.
type ProgressWatchConfig struct {
	// Enabled turns the runner on. Defaults to true. It is inert on a daemon
	// with no agent registry, and every unmeasurable member of the conjunction
	// reports as an error rather than as a finding, so leaving it on is safe.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultProgressWatchInterval.
	Interval time.Duration
	// HoldDown is how long the conjunction must hold before it is mailed. Zero
	// falls back to DefaultProgressWatchHoldDown; a NEGATIVE value disables the
	// wait, which only a test should do.
	HoldDown time.Duration
	// RenotifyAfter is how long an open episode stays quiet. Zero falls back to
	// DefaultProgressWatchRenotify.
	RenotifyAfter time.Duration
	// NotifyTo is the mailbox findings go to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1).
	NotifyTo string
	// EscalateAfter is how long the condition may hold before the notice also
	// goes to `human`. Zero falls back to DefaultProgressWatchEscalateAfter; a
	// NEGATIVE value disables age-based escalation.
	EscalateAfter time.Duration
	// SkipDirs lists directory BASENAMES the worktree walk prunes at any
	// depth, in addition to .git. Unset falls back to
	// DefaultProgressWatchSkipDirs; an explicit empty list walks everything
	// but .git. It applies to this detector's walk ONLY — the gc age report
	// (`untouched N`) measures every entry but .git regardless (drellem2/pogo#156).
	SkipDirs []string
}

// HeartWatchConfig configures pogod's CREW HEARTBEAT reader (mg-d616): the
// heartbeat-driven runner that reads every crew agent's sweep.log mtime against
// pogod's registry and mails when one has gone late.
//
// It exists because that check already existed and had exactly one executor —
// a step in the coordinator's own coordination loop (mayor.md §3a). So it did
// not degrade when the coordinator stopped: it stopped. Two PMs then sat 14 days
// at ~168x T_restart with nothing nudging or restarting them, and both asked,
// independently, whether they had been misclassified as expected-quiet. They had
// not. The reader was down.
//
// The detector's mechanics live in internal/heartwatch. REPORT-ONLY: a stale
// heartbeat has two causes that look identical and take opposite responses, and
// pogod distinguishes them elsewhere.
type HeartWatchConfig struct {
	// Enabled turns the runner on. Defaults to true. It is inert on a daemon
	// with no agent registry.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultHeartWatchInterval.
	Interval time.Duration
	// StallAfter and RestartAfter are mayor.md §3a's T_stall and T_restart.
	// Zero falls back to the defaults. Raising them is explicitly NOT the fix
	// for mg-d616 — the fault there was a missing reader, not a low threshold.
	StallAfter   time.Duration
	RestartAfter time.Duration
	// Grace is the post-start window in which an agent with no heartbeat is
	// reported fresh. Zero falls back to DefaultHeartWatchGrace; NEGATIVE
	// disables it, which makes every spawn a finding.
	Grace time.Duration
	// HoldDown is how long a late reading must persist before it is announced.
	// Zero falls back to DefaultHeartWatchHoldDown; NEGATIVE disables it.
	HoldDown time.Duration
	// RenotifyAfter is how long an unchanged roster stays quiet. Zero falls
	// back to DefaultHeartWatchRenotify.
	RenotifyAfter time.Duration
}

// CrewResetConfig configures pogod's crew CONTEXT-RESET notice (mg-5b58d):
// when a crew agent's session passes After, pogod mails it once asking it to
// write a handoff note at its next safe point and run `pogo agent stop
// <itself>`, which restart_on_crash turns into a fresh session. One re-notice
// after RenoticeAfter if the same session is still up, then silence.
//
// It ASKS and never stops anything. Only running crew agents with
// restart_on_crash, auto_start and no park flag are asked — the ones for which a
// self-stop is a reset and not an outage. Polecats are out of scope.
//
// Enabled defaults to TRUE. The behaviour it changes is an agent's own choice
// (it may decline, and is asked at most twice a session), the only agents asked
// are ones whose respawn is already the supervisor's contract, and the saving
// (mg-c2d5: ~22% of crew tokens) accrues to every operator running crew. The
// changelog says so; `enabled = false` turns it off.
type CrewResetConfig struct {
	// Enabled turns the notice on. Defaults to true.
	Enabled bool
	// After is the session uptime that triggers the first notice. Zero falls
	// back to DefaultCrewResetAfter.
	After time.Duration
	// RenoticeAfter is the gap before the single re-notice. Zero falls back
	// to DefaultCrewResetRenoticeAfter.
	RenoticeAfter time.Duration
	// Interval is the sample cadence. Zero falls back to
	// DefaultCrewResetInterval.
	Interval time.Duration
	// Exclude lists agent names that are never asked.
	Exclude []string
}

// BlindWatchConfig configures pogod's DETECTOR-BLINDNESS consumer (mg-d616):
// the heartbeat-driven runner that watches internal/wedgewatch's own judgement
// state and reports when it has been declining to answer.
//
// It exists because `wedge_watch_error` had no reader. pm-riemann measured 2609
// of them over 18 days, each ending "The agent could NOT be judged, which is not
// the same as healthy" — an instrument saying so, out loud, into a channel with
// no consumer.
//
// It does NOT route wedge-watch's findings. Escalating a confirmed fleet-level
// wedge outside the wedged party is mg-fc8d item (3), an alerting-policy
// decision reserved to Daniel and deliberately not built. This reports on the
// instrument, not on the fleet.
type BlindWatchConfig struct {
	// Enabled turns the runner on. Defaults to true.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultBlindWatchInterval.
	Interval time.Duration
	// HoldDown is how long a blindness must persist before it is announced.
	// Zero falls back to DefaultBlindWatchHoldDown; NEGATIVE disables it.
	HoldDown time.Duration
	// StaleAfter is how long the watched detector may go without completing a
	// sample before its silence is the finding. Zero falls back to
	// DefaultBlindWatchStaleAfter; NEGATIVE disables that arm — which only a
	// test should do, since it is the arm that keeps "nothing blind" from
	// meaning "no detector".
	StaleAfter time.Duration
	// RenotifyAfter is how long an unchanged finding stays quiet. Zero falls
	// back to DefaultBlindWatchRenotify.
	RenotifyAfter time.Duration
	// Mail turns all blind-watch mail on or off (drellem2/pogo#244). Defaults
	// to true. Off, the runner still samples and every finding and clear is
	// recorded in events.log as notified=false, reason=mail_disabled; no mail
	// is sent. Same contract as `[conditions] mail`.
	Mail bool
	// OutOfBand mails findings about the detector, or naming the coordinator,
	// to `[agents] escalation_box`. Defaults to true. Off: no mail from this
	// watcher to [agents] escalation_box; the coordinator and events.log are
	// unchanged. A finding routed only to the escalation box becomes
	// event-only.
	OutOfBand bool
}

// AbsentWatchConfig configures pogod's ABSENT-AGENT announcer (mg-7d20): the
// heartbeat-driven runner that compares the CONFIGURED crew/mayor set against
// the registry and mails when a member has been missing for longer than its
// class earns.
//
// It exists because every other standing detector iterates the registry, so an
// agent that is not running is not a row with a bad value in it — it is no row
// at all. `crew-doctor` was stopped on 2026-08-10 during an auth-incident
// cleanup and stayed down 2 days 21 hours with `pogo agent list`, the stall
// watch, ackwatch and deaf-watch all reading green, because an absent member
// cannot appear in a set it has left. The one surface that WOULD have reported
// it, `pogo doctor --check`, is read on a cadence by doctor and nobody else.
//
// The detector's mechanics live in internal/absentwatch; this config carries the
// runner's cadences and routing, matching how the other heartbeat detectors are
// configured.
//
// REPORT-ONLY: it mails NotifyTo and never starts anything. Starting an absent
// agent would paper over WHY it left, which is the part worth knowing.
type AbsentWatchConfig struct {
	// Enabled turns the runner on. Defaults to true. It is inert on a daemon
	// with no agent registry, and an unreadable prompt tree reports as an error
	// rather than as a complete roster, so leaving it on is safe.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultAbsentWatchInterval.
	Interval time.Duration
	// HoldDown is how long a SUPERVISED absence must persist, unbroken, before
	// it is announced. Zero falls back to DefaultAbsentWatchHoldDown. A NEGATIVE
	// value disables the hold-down entirely, which only tests should do:
	// without it, every restart announces the whole crew in the gap between boot
	// and the auto-start sweep.
	HoldDown time.Duration
	// DormantAfter is the same threshold for an ON-DEMAND absence. Zero falls
	// back to DefaultAbsentWatchDormantAfter. Setting it very low is how a
	// deployment says "I want to hear about every on-demand agent that is off",
	// and is the fastest way to make this detector one nobody reads.
	DormantAfter time.Duration
	// RenotifyAfter is how long an unchanged roster stays quiet before being
	// mailed again. Zero falls back to DefaultAbsentWatchRenotify.
	RenotifyAfter time.Duration
	// NotifyTo is the mailbox announcements are sent to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1).
	NotifyTo string
	// EscalateAfter is how long a finding may persist unbroken before the notice
	// also goes to `human`. Zero falls back to DefaultAbsentWatchEscalateAfter;
	// a NEGATIVE value disables the AGE-based escalation. It does NOT disable
	// the immediate escalation when the roster names NotifyTo itself — that one
	// is not a matter of patience.
	EscalateAfter time.Duration
}

// FirstTurnConfig configures pogod's first-completed-turn FLOOR (mg-3cbb): the
// heartbeat-driven runner that alarms when a crew agent has been spawned and has
// never finished a single scheduled fire since.
//
// It exists because a spawn is not a success. Across ~78 hours of fleet outage
// in 20 days, with three DIFFERENT causes (an expired credential, a nightly
// deploy that hung 31h39m, a spend limit followed by five fresh spawns that were
// inert for 17h), every one was found by an agent reading its own logs AFTER it
// came back. `autostart: started X (pid=N)` and a registered mail-check schedule
// both preceded 17 hours of total inertness, and nothing anywhere observed that
// the FIRST completed turn never arrived.
//
// It does not replace internal/ackwatch's FLEET BLACKOUT arm, which fired 33
// consecutive times through that same outage and was correct every time. That
// arm judges a completion RATIO over a trailing window, so it cannot speak about
// an agent until the agent has been up for the whole window — 3h02m after the
// bounce on the outage of 2026-08-11. This one speaks at 45 minutes. The two
// partition the failure: was-alive-and-went-dark against was-never-alive.
//
// The detector's mechanics live in internal/firstturn. REPORT-ONLY: it mails and
// never restarts, nudges or respawns. No member of the synthetic-failure class
// is fixable by a restart (mg-18d0), and pogod may already be suppressing
// respawns for exactly that reason when this fires.
type FirstTurnConfig struct {
	// Enabled turns the runner on. Defaults to true. It is inert without an
	// agent registry or a readable scheduler event log — both of which report as
	// BLIND rather than as a clean fleet — so leaving it on is safe.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultFirstTurnInterval.
	Interval time.Duration
	// Grace is how long after a spawn an agent may complete nothing before it is
	// a finding. Zero falls back to DefaultFirstTurnGrace. Moving it is a
	// measurement question, not a taste question — see internal/firstturn for
	// the sweep, and rerun it before choosing a different number.
	Grace time.Duration
	// NotifyTo is the mailbox the SINGLE-agent case is sent to. Empty (unset) is
	// resolved by Load to [agents] coordinator (mg-152d1). It does not affect
	// the fleet-wide case, which always also goes to `[agents] escalation_box`.
	NotifyTo string
}

// SynthWatchConfig is the `[synth_watch]` section: the switch for pogod's
// synthetic-failure-turn detector (mg-8cdb, internal/synthwatch).
//
// `enabled = false` is PAGE-ONLY. It stops the periodic transcript scan that
// pages `human`, and nothing else: the respawn gate
// (agent.Registry.ShouldRespawnAgent) keeps its transcript scanner, so an agent
// failing every turn locally is still NOT restarted. Dropping the gate with the
// page would re-open mg-18d0's restart loop — ~66 restarts over 23.5h that
// recovered nothing and destroyed the transcript the diagnosis rested on. A
// switch that also removes the gate, if one is ever wanted, is a separate key.
type SynthWatchConfig struct {
	// Enabled arms the pager. Defaults to true.
	Enabled bool
}

// RefusalWatchConfig is the `[refusal_watch]` section: the switch for pogod's
// consecutive-refusal alarm (mg-6f3d, internal/refusalwatch). Defaults to on.
// Off means pogod neither builds nor ticks the watcher, so a run of failing
// turns reaches no sink; `pogo check-refusals` still answers on demand.
type RefusalWatchConfig struct {
	// Enabled arms the alarm. Defaults to true.
	Enabled bool
}

// TurnWatchConfig is the `[turn_watch]` section: the switch for pogod's
// turn-completion reader (mg-a270, internal/turnwatch) — the FLEET DOWN floor
// that lives in pogod precisely because a coordinator-owned check cannot report
// the coordinator being down. Defaults to on.
type TurnWatchConfig struct {
	// Enabled arms the reader. Defaults to true.
	Enabled bool
	// MaxAge is `max_age`: how long since an agent's last completed turn before
	// it reads stale. Zero means "not set" — pogod then uses
	// turnlog.DefaultMaxAge (3h). Only a positive duration is ever stored here.
	MaxAge time.Duration
	// HoldDown is `hold_down`: how long a red reading must persist, unbroken,
	// before it is announced. Zero means "not set" — pogod then uses
	// turnwatch.DefaultHoldDown (30m). Only a positive duration is stored.
	//
	// Shorter values for either key escalate a coordinator that stopped
	// completing turns sooner, and raise more false alarms on agents whose
	// turns are legitimately long (pogo#296).
	HoldDown time.Duration
	// MaxAgeInvalid / HoldDownInvalid hold the raw value of a key that was
	// present but rejected (not a duration, or not > 0). The key is then left
	// unset, so the default stays in force, and pogod names the rejection at
	// startup. A later valid layer clears it.
	MaxAgeInvalid   string
	HoldDownInvalid string
}

// WedgeWatchConfig configures pogod's wedged-agent DETECTOR (mg-fc8d): the
// heartbeat-driven runner that reads every agent's PTY for known dead-end
// states and cross-checks each agent's own declared work counter against its
// process uptime.
//
// It exists because on 2026-08-04 twelve polecats and the doctor crew agent sat
// at a login prompt for thirteen hours, and again for seven on 2026-08-05, with
// every liveness instrument pogo has reading healthy throughout. The agents were
// ANIMATING: Claude Code redraws a spinner while parked at a prompt, so
// `last-activity` — which tracks PTY writes — read "just now" for the whole
// window, the process was alive so status read running, and CPU was near zero,
// which is also what a legitimately blocked agent looks like.
//
// The mechanics live in internal/wedgewatch, including why the counter/uptime
// cross-check gates on the counter being FROZEN rather than on the raw ratio (a
// ratio-only rule fires on every healthy agent at the start of every turn), and
// why a 401 shortly after a connectivity failure is treated as ONE signature
// rather than as a revoked credential.
//
// REPORT-ONLY, and more strictly than its siblings: there is no NotifyTo and no
// EscalateTo here, because mg-fc8d's item (3) — escalating a fleet-level wedge
// OUTSIDE the wedged party — is an alerting-policy decision reserved to Daniel
// and unruled at the time of writing. The runner emits events and exposes its
// findings; it holds no seam through which it could pick a recipient, nudge,
// dismiss, stop or re-dispatch anything.
type WedgeWatchConfig struct {
	// Enabled turns the runner on. Defaults to true; it is inert on a daemon
	// with no agent registry, and reports that case as an error rather than as
	// a clean fleet, so leaving it on is safe.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultWedgeWatchInterval.
	Interval time.Duration
	// MarkerHoldDown is how long a known dead-end marker must sit beside a
	// stalled agent before it is reported. Zero falls back to
	// DefaultWedgeWatchMarkerHoldDown. A NEGATIVE value removes the hold-down,
	// which only tests should do: without it, any agent writing about the wedge
	// reports itself.
	MarkerHoldDown time.Duration
	// FreezeHoldDown is how long the declared work counter must hold one
	// unchanged value before the un-enumerated case is reported. Zero falls
	// back to DefaultWedgeWatchFreezeHoldDown; NEGATIVE removes it, which only
	// tests should do — without it every healthy agent reports at the start of
	// every turn.
	FreezeHoldDown time.Duration
	// MinUptime is the process-age floor below which no cross-check finding is
	// made. Zero falls back to DefaultWedgeWatchMinUptime; NEGATIVE removes it.
	MinUptime time.Duration
	// Ratio is how many times the frozen declared counter uptime must exceed.
	// Zero or negative falls back to DefaultWedgeWatchRatio.
	Ratio float64
	// CoincidenceWindow is how long a connectivity failure keeps a later 401
	// explained as the same event. Zero falls back to
	// DefaultWedgeWatchCoincidenceWindow. See that constant for why the
	// trade-off is deliberately asymmetric.
	CoincidenceWindow time.Duration
	// RenotifyAfter is how long an unchanged roster stays quiet before the
	// finding is emitted again. Zero falls back to DefaultWedgeWatchRenotify.
	RenotifyAfter time.Duration
}

// MidSessionWedgeConfig configures pogod's MID-SESSION wedge detector
// (mg-5246): the heartbeat-driven runner that finds the agent which wedged
// AFTER a healthy start, with its next action sitting unsubmitted in the
// composer, and releases it with a bare return.
//
// It is the mid-session counterpart to the per-spawn auto-renudge in
// internal/agent/startverify, and it exists because every started-signal that
// watcher gates on is satisfied long before this failure begins: the agent has
// produced output, has a fresh transcript, and is idle in a way that is
// indistinguishable from thinking.
//
// The mechanics — and in particular why quiescence ALONE cannot be the
// criterion, why a spinner may only ever exonerate, and where the quiescence
// threshold's number was measured — live in internal/midsessionwedge.
//
// ACTING, and narrowly. The one payload it will send is a BARE RETURN, which
// carries no content, so it submits whatever is loaded and cannot duplicate
// anything. Attempts are bounded per owed submit; when they are spent it mails
// and stops. It cannot restart, stop, re-dispatch or mark anything.
type MidSessionWedgeConfig struct {
	// Enabled turns the runner on. Defaults to true; it is inert on a daemon
	// with no agent registry and reports that case as an error rather than as a
	// clean fleet, so leaving it on is safe.
	Enabled bool
	// Interval is the gap between samples. Zero falls back to
	// DefaultMidSessionWedgeInterval. It must stay much finer than Quiescence:
	// the quiet run is measured from the last tick at which the ring was seen to
	// CHANGE, so the interval is the resolution of the threshold as well as its
	// sampling rate.
	Interval time.Duration
	// Quiescence is how long the PTY ring must be byte-identical, with a submit
	// owed, before the composer is judged stuck. Zero falls back to the measured
	// midsessionwedge.DefaultQuiescence; NEGATIVE removes it, which only tests
	// should do — a watcher with no quiescence requirement types a bare return
	// into every agent that owes a submit the instant it owes one, which is the
	// state every healthy mid-turn agent is in.
	Quiescence time.Duration
	// MaxAttempts bounds the bare returns sent for ONE owed submit. Zero falls
	// back to midsessionwedge.DefaultMaxAttempts.
	MaxAttempts int
	// ReportOnly withholds the bare return: the detector still samples, judges,
	// emits and mails, and says in the event that it did nothing. It is the
	// setting to reach for if this ever needs to be observed before it is
	// trusted, and it is NOT the default, because a detector nobody wired to an
	// action is what mg-daf4 declined to ship.
	ReportOnly bool
	// NotifyTo receives the notice when the bounded attempts are spent. Empty
	// (unset) is resolved by Load to [agents] coordinator (mg-152d1); "-"
	// disables the mail.
	NotifyTo string
	// RenotifyAfter floors how often ONE agent's exhausted-recovery notice is
	// mailed. Zero falls back to midsessionwedge.DefaultRenotifyAfter; NEGATIVE
	// removes the floor, which only tests should do. The floor exists because
	// the attempt budget is per owed submit and a new owed submit arrives with
	// every nudge — without it one wedged agent mails the coordinator six times
	// an hour, forever.
	RenotifyAfter time.Duration
}

// DoneReapConfig configures pogod's done-item polecat reaper (mg-56d1): the
// heartbeat-driven runner that stops a polecat whose work item has reached a
// terminal state and which has gone quiet, regardless of whether that
// completion came from a merge or from the polecat's own `mg done`.
//
// It exists because every automatic teardown in the daemon was keyed on MERGE,
// and triage / audit-only / investigation polecats produce no merge: they called
// `mg done` and then held a concurrency slot until a coordinator noticed. The
// mechanics live in cmd/pogod/donereap.go, which also documents why the
// condition is item-done AND idle rather than item-done alone.
//
// ACTING, not report-only. It stops a process whose work is provably
// concluded; it cannot mark an item, mail, nudge, or spawn. It is not the only
// acting section: the "What runs by default" table in docs/CONFIGURATION.md
// lists every section as observes or ACTS, and a test pins that table to this
// file (drellem2/pogo#199).
type DoneReapConfig struct {
	// Enabled turns the reaper on. Defaults to true.
	Enabled bool
	// IdleGrace is how long a done polecat must be quiet on its PTY before it is
	// stopped. Zero falls back to DefaultDoneReapIdleGrace. A NEGATIVE value
	// removes the grace entirely, which only a test should ask for: without it a
	// polecat is stopped the instant its item goes done, mid-mail if that is
	// where it happens to be.
	IdleGrace time.Duration
}

// OrchestrationResumeConfig configures the restart obligation on a stopped
// fleet (mg-5af1): if orchestration is stopped and nothing has resumed it
// within Grace, pogod resumes it and mails the coordinator.
//
// ACTING, not report-only (see the "What runs by default" table in
// docs/CONFIGURATION.md for every section that acts). Its action is bounded to
// one thing: putting the daemon back into the mode it boots into. It cannot
// stop anything, and it cannot act at all while the fleet is up.
//
// TURNING IT OFF is a real choice and it is spelled out rather than left to a
// zero value: `enabled = false` means the fleet coming back is once again
// contingent on whatever stopped it surviving long enough to restart it. That
// is the 2026-08-08 configuration.
type OrchestrationResumeConfig struct {
	// Enabled turns the resumer on. Defaults to true.
	Enabled bool
	// Grace is how long orchestration may stay stopped by a caller that
	// declared no hold of its own. Zero falls back to
	// DefaultOrchestrationResumeGrace. Negative disarms the deadline while
	// leaving the stop recorded, which only a test should ask for.
	Grace time.Duration
	// Retry bounds re-attempts of a restore that FAILED. Zero falls back to
	// DefaultOrchestrationResumeRetry.
	Retry time.Duration
}

// AgentsConfig holds agent command configuration.
type AgentsConfig struct {
	// Provider selects the agent harness ("claude", "codex", "pi", "cursor"). Resolved
	// by cmd/pogod to an agent.Provider. Empty is treated as DefaultProvider;
	// Load() fills it in.
	Provider string
	// Coordinator is the coordinator agent's name ([agents] coordinator).
	// Empty is treated as DefaultCoordinator ("mayor"); Load() fills it in.
	// Prefer CoordinatorName() over reading the field so zero-value configs
	// (tests, callers that skip Load) still resolve to the default.
	Coordinator string
	// EscalationBox is the mailbox watcher escalations go to when the fleet has
	// demonstrably failed to clear a finding ([agents] escalation_box). Empty
	// is treated as DefaultEscalationBox ("human"); Load() fills it in. Prefer
	// EscalationBoxName() over reading the field so zero-value configs still
	// resolve to the default.
	//
	// Point this at a TERMINAL box — one no agent reads as its inbox. A
	// deployment that relays `human` through a representative agent (mg-b17b)
	// sets this to the representative's OUTPUT box, so "the representative is
	// deaf" bypasses the representative by construction. See
	// DefaultEscalationBox for why that loop is the thing this exists to break.
	EscalationBox string
	// Worker is the worker role's display name ([agents] worker). Empty is
	// treated as DefaultWorker ("pogocat"); Load() fills it in. Prefer
	// WorkerName() over reading the field so zero-value configs still resolve
	// to the default. Display-only — it never renames an identifier.
	Worker string
	// SME is the mailbox of a product subject-matter expert the gh-issue
	// triage workflow consults before a recommendation is finalized ([agents]
	// sme). It is a MAIL TARGET, so it must name an agent that exists.
	//
	// EMPTY IS THE SHIPPED DEFAULT AND IT MEANS "no SME" — the consult step is
	// omitted from the triage prompt entirely rather than addressed to a
	// guessed name. That emptiness is the point (mg-f04b): the default was
	// once a literal `pm-pogo`, which exists on exactly one machine, and a
	// fresh install's triage worker would have mailed a mailbox that does not
	// exist and then held for two hours waiting for a reply that could never
	// come. mg mail creates an unread-by-nobody maildir for an unknown name
	// rather than failing, so nothing would have reported the miss.
	//
	// A deployment that has such a PM names it here and gets the consult back.
	SME string
	// AutoStart globally gates crew auto-start at pogod boot ([agents]
	// autostart). Defaults to true. Setting it false keeps a *configured*
	// daemon from spawning any crew agents, regardless of per-prompt
	// auto_start frontmatter — the switch for sandboxes and tests that need
	// a config file (e.g. for an [agents] command override) but no fleet
	// (mg-9a1c). Complements the mg-3dc3 gate, which only covers daemons
	// with no config file at all. POGO_AGENT_AUTOSTART overrides. Note: the
	// zero value is false — read this via a Load()ed Config, not a
	// hand-built AgentsConfig.
	AutoStart bool
	// Wake is the install-wide default wake mode ([agents] wake): "mail-check"
	// (a mail-check-<name> schedule wakes each agent; the built-in default) or
	// "pointer" (wakewatch's pointer nudges do, and agents are owed no
	// mail-check schedule). An agent's prompt frontmatter `wake` overrides it in
	// both directions. Empty means unset. Validated by agent.SetDefaultWakeMode,
	// which pogod calls at startup; see internal/agent/wakemode.go
	// (drellem2/pogo#232, #236).
	Wake string
	// Command is the default command template for all agent types. When empty,
	// the active provider's CommandTemplate is used instead.
	// Supports Go template variables: {{.PromptFile}}, {{.AgentName}}, {{.AgentType}}, {{.WorkDir}}
	Command string
	// ExtraPath lists directories to prepend to pogod's PATH — and therefore
	// to every spawned child's PATH — beyond the automatic repair in
	// internal/pathenv. Use it for harness runtimes in locations the daemon
	// cannot discover on its own (e.g. a nonstandard Node install for pi; see
	// gh #25). Set via [agents] extra_path or POGO_EXTRA_PATH
	// (list-separator-joined, i.e. colon-separated on unix).
	ExtraPath []string
	// PiReceiptHookOff turns off pi's submission-receipt hook ([agents]
	// pi_receipt_hook = false; on by default). When on, pogod writes a small
	// pogo-owned extension under POGO_HOME and starts pi agents with
	// `-e <path>`, so nudges to them are confirmed by receipt rather than sent
	// with wait-idle (drellem2/pogo#294). Off restores wait-idle for every pi
	// agent spawned afterwards. Stored inverted so the zero value is the default.
	PiReceiptHookOff bool
	// Crew overrides the command template for crew agents.
	Crew AgentTypeConfig
	// Polecat overrides the command template for polecat agents.
	Polecat AgentTypeConfig
}

// AgentTypeConfig holds per-agent-type spawn configuration.
type AgentTypeConfig struct {
	// Command overrides the command template for this agent type. Empty means
	// inherit the global [agents] command (or the provider default).
	Command string
	// Provider overrides the harness provider ("claude", "codex", "pi", "cursor") for
	// this agent type. Empty means inherit the global [agents] provider. This
	// is what lets a mixed fleet run — e.g. [agents.polecat] provider = "pi"
	// while crew agents stay on Claude. See mg-b31b.
	Provider string
}

// AgentCommand returns the explicitly-configured command template for a given
// agent type, or "" when none is set. An empty result is the signal for the
// caller (agent.Registry) to fall back to the active provider's default
// CommandTemplate. Precedence: per-type override > global [agents] command
// (which POGO_AGENT_COMMAND also feeds via Load).
func (c *AgentsConfig) AgentCommand(agentType string) string {
	switch agentType {
	case "crew":
		if c.Crew.Command != "" {
			return c.Crew.Command
		}
	case "polecat":
		if c.Polecat.Command != "" {
			return c.Polecat.Command
		}
	}
	return c.Command
}

// CoordinatorName returns the configured coordinator agent name, falling back
// to DefaultCoordinator ("mayor") when unset. Safe on a zero-value AgentsConfig.
func (c *AgentsConfig) CoordinatorName() string {
	if c != nil && c.Coordinator != "" {
		return c.Coordinator
	}
	return DefaultCoordinator
}

// EscalationBoxName returns the configured escalation mailbox, falling back to
// DefaultEscalationBox ("human") when unset. Safe on a zero-value AgentsConfig.
//
// Never returns "": a watcher escalation with a blank recipient is a shell
// command that fails at the point the fleet has already failed, and mg files
// mail for an unknown name rather than refusing (mg-f04b), so neither a blank
// nor a wrong name reports itself. Falling back to the box the fleet already
// writes is the only answer that is wrong in a visible direction.
func (c *AgentsConfig) EscalationBoxName() string {
	if c != nil && c.EscalationBox != "" {
		return c.EscalationBox
	}
	return DefaultEscalationBox
}

// WorkerName returns the configured worker display name, falling back to
// DefaultWorker ("pogocat") when unset. Safe on a zero-value AgentsConfig.
func (c *AgentsConfig) WorkerName() string {
	if c != nil && c.Worker != "" {
		return c.Worker
	}
	return DefaultWorker
}

// SMEName returns the configured product-SME mailbox, or "" when no SME is
// configured. Unlike CoordinatorName and WorkerName there is no fallback name:
// the empty string is a meaningful value that switches the consult off. Safe on
// a zero-value AgentsConfig.
func (c *AgentsConfig) SMEName() string {
	if c == nil {
		return ""
	}
	return c.SME
}

// AgentProvider returns the configured harness provider id for a given agent
// type. Precedence: per-type [agents.<type>] provider > global [agents]
// provider. The global value is non-empty after Load() (it defaults to
// DefaultProvider), so a "crew" or "polecat" argument always yields a usable
// id. Mirrors AgentCommand; see mg-b31b for the mixed-fleet rationale.
func (c *AgentsConfig) AgentProvider(agentType string) string {
	switch agentType {
	case "crew":
		if c.Crew.Provider != "" {
			return c.Crew.Provider
		}
	case "polecat":
		if c.Polecat.Provider != "" {
			return c.Polecat.Provider
		}
	}
	return c.Provider
}

// RefineryConfig holds merge queue configuration.
type RefineryConfig struct {
	Enabled      bool
	PollInterval time.Duration
	// MaxConcurrentMerges bounds how many merge requests the refinery runs at
	// once. Merges are partitioned by repo, so two merges for the SAME repo
	// are never concurrent whatever this is; this caps how many different
	// repos may merge at the same time. Zero means the refinery's own default.
	// One restores the historic single-slot behaviour.
	MaxConcurrentMerges int
	// ExtraGates holds host-local quality gates per repo, from
	// `[refinery.repos."<repo>"] extra_gates = ["<command>", ...]`. The key is
	// the repo's directory name (e.g. "pogo") or its absolute path. These run
	// after the repo's in-tree gates, in the same worktree; see
	// ExtraGatesFor and refinery.Config.ExtraGates.
	//
	// They exist for checks that must not live in the gated repo itself —
	// policy that is local to this host, or whose own text would be refused
	// by the check. Nil when no such section is configured.
	ExtraGates map[string][]string
}

// ExtraGatesFor returns the host-local extra gates configured for the repo at
// repoPath. An entry keyed by the repo's absolute path wins over one keyed by
// its directory name; no entry returns nil.
func (c RefineryConfig) ExtraGatesFor(repoPath string) []string {
	if len(c.ExtraGates) == 0 || repoPath == "" {
		return nil
	}
	clean := filepath.Clean(repoPath)
	if g, ok := c.ExtraGates[clean]; ok {
		return g
	}
	return c.ExtraGates[filepath.Base(clean)]
}

// parsedConfig is the intermediate result of reading the config layers.
// It tracks which fields were explicitly set so Load() can distinguish
// "unset" from "set to a zero value" (e.g. enabled = false).
//
// One parsedConfig is filled by every layer in turn (lowest precedence first),
// which is what makes the merge key-by-key: parseConfigFileInto only assigns a
// field when its key appears on a line, so a higher layer overrides exactly the
// keys it names and leaves the rest of the lower layer's values in place.
type parsedConfig struct {
	Config
	refineryEnabledSet     bool
	gitgcEnabledSet        bool
	stallWatchEnabledSet   bool
	priorityWakeEnabledSet bool
	// dispatchNoticeIntervalSet records that dispatch_notice_interval appeared,
	// because "0s" is its documented off switch: a `> 0` merge guard would
	// discard exactly that value and restore the 1h default.
	dispatchNoticeIntervalSet bool
	// blockedReminderEnabledSet mirrors priorityWakeEnabledSet: without it an
	// explicit `blocked_reminder_enabled = false` is indistinguishable from the
	// key being absent, and the layer merge would restore the default `true`.
	blockedReminderEnabledSet bool
	// indefiniteHoldEnabledSet is the same shape for the mg-f398 report: without
	// it an explicit `indefinite_hold_report_enabled = false` would be merged
	// away and the default `true` restored, leaving an operator who deliberately
	// silenced the digest still receiving it.
	indefiniteHoldEnabledSet bool
	agentsAutoStartSet       bool
	reaperEnabledSet         bool
	driftWatchEnabledSet     bool
	credExpiryEnabledSet     bool
	ghTeardownEnabledSet     bool
	ghIntakeEnabledSet       bool
	carrierDriftEnabledSet   bool
	reviewDeclEnabledSet     bool
	promptEditEnabledSet     bool
	promptStaleEnabledSet    bool
	// promptStaleSkipRemoteSet exists because FALSE is the shipped default here:
	// merging skip_remote on truthiness alone would make `skip_remote = false`
	// indistinguishable from an absent key, which is harmless today and would
	// stop being so the moment the default flips.
	promptStaleSkipRemoteSet bool
	ackWatchEnabledSet       bool
	deafWatchEnabledSet      bool
	wakeWatchEnabledSet      bool
	// corrTagPrefixSet exists because `corr_tag_prefix = ""` is the documented
	// way to turn the tag->corr mapping off: without it an explicit empty value
	// would be indistinguishable from an absent key and the merge would restore
	// the shipped "mail:" default (drellem2/pogo#307).
	corrTagPrefixSet bool
	// corrIsMsgIDSet tells "this layer said nothing about corr_is_msg_id"
	// apart from an explicit value, so a layer that names its own
	// corr_tag_prefix can drop the inherited claim (drellem2/pogo#310).
	corrIsMsgIDSet bool
	// conditionsMailSet / conditionsOutOfBandSet / conditionsDisableSet exist
	// because both switches default to TRUE and `disable = []` must be able to
	// clear an earlier layer's list.
	conditionsMailSet      bool
	conditionsOutOfBandSet bool
	conditionsDisableSet   bool
	absentWatchEnabledSet  bool
	heartWatchEnabledSet   bool
	crewResetEnabledSet    bool
	// crewResetExcludeSet lets a later layer's `exclude = []` clear an earlier
	// layer's list, which a length test cannot tell from an absent key.
	crewResetExcludeSet  bool
	blindWatchEnabledSet bool
	// blindWatchMailSet / blindWatchOutOfBandSet exist because both default
	// to TRUE (drellem2/pogo#244).
	blindWatchMailSet       bool
	blindWatchOutOfBandSet  bool
	progressWatchEnabledSet bool
	// progressWatchSkipDirsSet lets `skip_dirs = []` turn the skip off rather
	// than reading as unset.
	progressWatchSkipDirsSet bool
	firstTurnEnabledSet      bool
	// synthWatchEnabledSet, refusalWatchEnabledSet and turnWatchEnabledSet exist
	// because the shipped default is TRUE: without them a layered file that
	// omits the key would merge its zero value and silently disarm the detector.
	synthWatchEnabledSet         bool
	refusalWatchEnabledSet       bool
	turnWatchEnabledSet          bool
	wedgeWatchEnabledSet         bool
	midSessionWedgeEnabledSet    bool
	midSessionWedgeReportOnlySet bool
	doneReapEnabledSet           bool
	orchResumeEnabledSet         bool
	// dispatchCapMaxSet / dispatchCapReserveSet exist because ZERO is a
	// meaningful value for both keys and not merely an absent one:
	// max_polecats_per_repo = 0 disarms the cap, refinery_reserve = 0 drops the
	// reservation. Merging on `> 0` would silently restore the shipped defaults
	// and leave an operator who deliberately disarmed the gate looking at a
	// daemon that still refuses. Same shape as blockedReminderEnabledSet.
	dispatchCapMaxSet     bool
	dispatchCapReserveSet bool
	// dispatchCapCreditSet: merge_queued_credit = 0 turns the credit off, which
	// is a value, not an absence (mg-976f).
	dispatchCapCreditSet bool
	// dispatchLoadGateShareSet: load_gate_fleet_share = 0 disarms the host load
	// gate, which is a value, not an absence (drellem2/pogo#202).
	dispatchLoadGateShareSet bool
	// sources are the files that were read, lowest precedence first.
	sources []string
}

// Load reads configuration from (in priority order):
//  1. Environment variables (POGO_PORT, POGO_AGENT_COMMAND, …)
//  2. $POGO_HOME/config.toml, key by key
//  3. ~/.config/pogo/config.toml, key by key
//  4. Compiled-in defaults
//
// The two config files LAYER: a key set in $POGO_HOME/config.toml overrides the
// same key in ~/.config/pogo/config.toml, and every key it does not set keeps
// the ~/.config value. See loadConfigFiles for why whole-file precedence was a
// footgun (mg-cf9e).
func Load() *Config {
	cfg := &Config{
		Port:          DefaultPort,
		Bind:          DefaultBind,
		IndexInterval: DefaultIndexInterval,
		Agents: AgentsConfig{
			AutoStart: true,
		},
		Refinery: RefineryConfig{
			Enabled:      true,
			PollInterval: 30 * time.Second,
			// Left at zero so the refinery package owns the number; see
			// refinery.DefaultMaxConcurrentMerges for why it is what it is.
			MaxConcurrentMerges: 0,
		},
		GitGC: GitGCConfig{
			Enabled:  true,
			Interval: DefaultGitGCInterval,
		},
		// Ships ARMED (mg-3977). See dispatchcap.go for why a per-repo bound is
		// platform behaviour rather than one deployment's policy.
		DispatchCap: DefaultDispatchCapConfig(),
		// Ships ARMED at hostload.FleetHeavyAt (drellem2/pogo#202).
		DispatchLoadGate: DefaultDispatchLoadGateConfig(),
		Reaper: ReaperConfig{
			Enabled:       true,
			Interval:      DefaultReaperInterval,
			MaxKickstarts: DefaultReaperMaxKickstarts,
		},
		StallWatch: StallWatchConfig{
			Enabled: true,
			// Agent is resolved at the end of Load: explicit [stall_watch]
			// agent wins, otherwise it follows the [agents] coordinator.
			UnclaimedItemAgeThreshold: DefaultUnclaimedItemAgeThreshold,
			UnreadMailAgeThreshold:    DefaultUnreadMailAgeThreshold,
			MaxUnreadMailCount:        DefaultMaxUnreadMailCount,
			NudgeCooldown:             DefaultStallNudgeCooldown,
			RepeatBackoffCap:          DefaultStallRepeatBackoffCap,
			MailFallbackBacklogCap:    DefaultStallMailFallbackBacklogCap,
			// Priority wake is default-on for the watched coordinator (gh #61).
			PriorityWakeEnabled:      true,
			HighPriorityWakeDelay:    DefaultHighPriorityWakeDelay,
			HighPriorityWakeCooldown: DefaultHighPriorityWakeCooldown,
			UnclaimedItemCooldown:    DefaultUnclaimedItemCooldown,
			DispatchNoticeInterval:   DefaultDispatchNoticeInterval,

			BlockedReminderEnabled:    true,
			BlockedReminderCooldown:   DefaultBlockedReminderCooldown,
			BlockedReminderMaxNotices: DefaultBlockedReminderMaxNotices,
			BlockedReminderCountTTL:   DefaultBlockedReminderCountTTL,
			BlockedReminderWaiverTags: DefaultBlockedReminderWaiverTags,

			// Default-on (mg-f398). A reader that ships disarmed is the finding
			// it closes, re-created one level up: a hold nothing looks at, plus
			// a looker nothing turns on.
			IndefiniteHoldReportEnabled:  true,
			IndefiniteHoldAgeThreshold:   DefaultIndefiniteHoldAgeThreshold,
			IndefiniteHoldReportCooldown: DefaultIndefiniteHoldReportCooldown,

			FastPriorities:           DefaultFastPriorities,
			NonDispatchableAssignees: DefaultNonDispatchableAssignees,
		},
		DriftWatch: DriftWatchConfig{
			Enabled:  true,
			Interval: DefaultDriftCheckInterval,
		},
		CredExpiry: CredExpiryConfig{
			Enabled:       true,
			Interval:      DefaultCredExpiryInterval,
			BlindRenotify: DefaultCredExpiryBlindRenotify,
		},
		GHTeardown: GHTeardownConfig{
			Enabled:       true,
			Interval:      DefaultGHTeardownInterval,
			RenotifyAfter: DefaultGHTeardownRenotify,
			EscalateAfter: DefaultGHTeardownEscalateAfter,
		},
		GHIntake: GHIntakeConfig{
			Enabled:       true,
			Interval:      DefaultGHIntakeInterval,
			Grace:         DefaultGHIntakeGrace,
			RenotifyAfter: DefaultGHIntakeRenotify,
			EscalateAfter: DefaultGHIntakeEscalateAfter,
		},
		CarrierDrift: CarrierDriftConfig{
			Enabled:       true,
			Interval:      DefaultCarrierDriftInterval,
			RenotifyAfter: DefaultCarrierDriftRenotify,
			EscalateAfter: DefaultCarrierDriftEscalateAfter,
		},
		ReviewDecl: ReviewDeclConfig{
			Enabled:       true,
			Interval:      DefaultReviewDeclInterval,
			RenotifyAfter: DefaultReviewDeclRenotify,
		},
		PromptEdit: PromptEditConfig{
			Enabled:       true,
			Interval:      DefaultPromptEditInterval,
			RenotifyAfter: DefaultPromptEditRenotify,
		},
		PromptStale: PromptStaleConfig{
			Enabled:       true,
			Interval:      DefaultPromptStaleInterval,
			RenotifyAfter: DefaultPromptStaleRenotify,
			Ref:           DefaultPromptStaleRef,
		},
		// PromptRef is left empty here and resolved after the file overlay,
		// so an explicit [prompt_stale] ref still reaches it.
		Lineage: LineageConfig{
			PromptSubtree: DefaultLineagePromptSubtree,
			RunnerRef:     DefaultPromptStaleRef,
			RunnerPath:    DefaultLineageRunnerPath,
		},
		AckWatch: AckWatchConfig{
			Enabled:          true,
			Interval:         DefaultAckWatchInterval,
			RenotifyAfter:    DefaultAckWatchRenotify,
			BlackoutRenotify: DefaultAckWatchBlackoutRenotify,
			EscalateAfter:    DefaultAckWatchEscalateAfter,
		},
		Conditions: ConditionsConfig{
			Mail:      true,
			OutOfBand: true,
		},
		// The vanilla convention (drellem2/pogo#307): configuration, not code.
		Events: EventsConfig{
			CorrTagPrefix: DefaultCorrTagPrefix,
			CorrIsMsgID:   true,
		},
		WakeWatch: WakeWatchConfig{
			Enabled:          true,
			Coalesce:         DefaultWakeWatchCoalesce,
			RecoveryInterval: DefaultWakeWatchRecoveryInterval,
			RenudgeAfter:     DefaultWakeWatchRenudgeAfter,
			RenudgeEvery:     DefaultWakeWatchRenudgeEvery,
			MaxRenudges:      DefaultWakeWatchMaxRenudges,
			Lookback:         DefaultWakeWatchLookback,
		},
		DeafWatch: DeafWatchConfig{
			Enabled:       true,
			Interval:      DefaultDeafWatchInterval,
			HoldDown:      DefaultDeafWatchHoldDown,
			RenotifyAfter: DefaultDeafWatchRenotify,
			EscalateAfter: DefaultDeafWatchEscalateAfter,
		},
		HeartWatch: HeartWatchConfig{
			Enabled:       true,
			Interval:      DefaultHeartWatchInterval,
			StallAfter:    DefaultHeartWatchStallAfter,
			RestartAfter:  DefaultHeartWatchRestartAfter,
			Grace:         DefaultHeartWatchGrace,
			HoldDown:      DefaultHeartWatchHoldDown,
			RenotifyAfter: DefaultHeartWatchRenotify,
		},
		CrewReset: CrewResetConfig{
			Enabled:       true,
			After:         DefaultCrewResetAfter,
			RenoticeAfter: DefaultCrewResetRenoticeAfter,
			Interval:      DefaultCrewResetInterval,
		},
		BlindWatch: BlindWatchConfig{
			Enabled:       true,
			Interval:      DefaultBlindWatchInterval,
			HoldDown:      DefaultBlindWatchHoldDown,
			StaleAfter:    DefaultBlindWatchStaleAfter,
			RenotifyAfter: DefaultBlindWatchRenotify,
			Mail:          true,
			OutOfBand:     true,
		},
		AbsentWatch: AbsentWatchConfig{
			Enabled:       true,
			Interval:      DefaultAbsentWatchInterval,
			HoldDown:      DefaultAbsentWatchHoldDown,
			DormantAfter:  DefaultAbsentWatchDormantAfter,
			RenotifyAfter: DefaultAbsentWatchRenotify,
			EscalateAfter: DefaultAbsentWatchEscalateAfter,
		},
		ProgressWatch: ProgressWatchConfig{
			Enabled:       true,
			Interval:      DefaultProgressWatchInterval,
			HoldDown:      DefaultProgressWatchHoldDown,
			RenotifyAfter: DefaultProgressWatchRenotify,
			EscalateAfter: DefaultProgressWatchEscalateAfter,
			SkipDirs:      append([]string(nil), DefaultProgressWatchSkipDirs...),
		},
		FirstTurn: FirstTurnConfig{
			Enabled:  true,
			Interval: DefaultFirstTurnInterval,
			Grace:    DefaultFirstTurnGrace,
		},
		SynthWatch:   SynthWatchConfig{Enabled: true},
		RefusalWatch: RefusalWatchConfig{Enabled: true},
		TurnWatch:    TurnWatchConfig{Enabled: true},
		WedgeWatch: WedgeWatchConfig{
			Enabled:           true,
			Interval:          DefaultWedgeWatchInterval,
			MarkerHoldDown:    DefaultWedgeWatchMarkerHoldDown,
			FreezeHoldDown:    DefaultWedgeWatchFreezeHoldDown,
			MinUptime:         DefaultWedgeWatchMinUptime,
			Ratio:             DefaultWedgeWatchRatio,
			CoincidenceWindow: DefaultWedgeWatchCoincidenceWindow,
			RenotifyAfter:     DefaultWedgeWatchRenotify,
		},
		MidSessionWedge: MidSessionWedgeConfig{
			Enabled:  true,
			Interval: DefaultMidSessionWedgeInterval,
		},
		DoneReap: DoneReapConfig{
			Enabled:   true,
			IdleGrace: DefaultDoneReapIdleGrace,
		},
		OrchestrationResume: OrchestrationResumeConfig{
			Enabled: true,
			Grace:   DefaultOrchestrationResumeGrace,
			Retry:   DefaultOrchestrationResumeRetry,
		},
	}

	// Try config files first (lowest priority, overridden by env)
	if fileCfg, err := loadConfigFiles(); err == nil {
		cfg.Sources = fileCfg.sources
		cfg.Source = fileCfg.sources[len(fileCfg.sources)-1]
		if fileCfg.Port != 0 {
			cfg.Port = fileCfg.Port
		}
		if fileCfg.Bind != "" {
			cfg.Bind = fileCfg.Bind
		}
		if fileCfg.IndexInterval > 0 {
			cfg.IndexInterval = fileCfg.IndexInterval
		}
		if len(fileCfg.IndexRoots) > 0 {
			cfg.IndexRoots = fileCfg.IndexRoots
		}
		cfg.Agents = fileCfg.Agents
		if !fileCfg.agentsAutoStartSet {
			// The wholesale Agents copy above clobbers the default; restore
			// it unless the file set [agents] autostart explicitly.
			cfg.Agents.AutoStart = true
		}
		if fileCfg.refineryEnabledSet {
			cfg.Refinery.Enabled = fileCfg.Refinery.Enabled
		}
		if fileCfg.Refinery.PollInterval > 0 {
			cfg.Refinery.PollInterval = fileCfg.Refinery.PollInterval
		}
		if fileCfg.Refinery.MaxConcurrentMerges > 0 {
			cfg.Refinery.MaxConcurrentMerges = fileCfg.Refinery.MaxConcurrentMerges
		}
		// Accumulated across layers per repo key: a higher layer's section for
		// a repo replaces that repo's list and leaves the others in place.
		cfg.Refinery.ExtraGates = fileCfg.Refinery.ExtraGates
		if fileCfg.Heartbeat.Interval > 0 {
			cfg.Heartbeat.Interval = fileCfg.Heartbeat.Interval
		}
		if fileCfg.Heartbeat.JumpThreshold > 0 {
			cfg.Heartbeat.JumpThreshold = fileCfg.Heartbeat.JumpThreshold
		}
		if fileCfg.gitgcEnabledSet {
			cfg.GitGC.Enabled = fileCfg.GitGC.Enabled
		}
		if fileCfg.GitGC.Interval > 0 {
			cfg.GitGC.Interval = fileCfg.GitGC.Interval
		}
		if len(fileCfg.GitGC.Repos) > 0 {
			cfg.GitGC.Repos = fileCfg.GitGC.Repos
		}
		if fileCfg.reaperEnabledSet {
			cfg.Reaper.Enabled = fileCfg.Reaper.Enabled
		}
		if fileCfg.Reaper.Interval > 0 {
			cfg.Reaper.Interval = fileCfg.Reaper.Interval
		}
		if fileCfg.Reaper.MaxKickstarts > 0 {
			cfg.Reaper.MaxKickstarts = fileCfg.Reaper.MaxKickstarts
		}
		if len(fileCfg.Reaper.Jobs) > 0 {
			cfg.Reaper.Jobs = fileCfg.Reaper.Jobs
		}
		if len(fileCfg.Reconcile.Mirrors) > 0 {
			cfg.Reconcile.Mirrors = fileCfg.Reconcile.Mirrors
		}
		if fileCfg.driftWatchEnabledSet {
			cfg.DriftWatch.Enabled = fileCfg.DriftWatch.Enabled
		}
		if fileCfg.DriftWatch.Interval > 0 {
			cfg.DriftWatch.Interval = fileCfg.DriftWatch.Interval
		}
		if fileCfg.DriftWatch.SelfStaleAfter > 0 {
			cfg.DriftWatch.SelfStaleAfter = fileCfg.DriftWatch.SelfStaleAfter
		}
		if fileCfg.DriftWatch.SelfRepo != "" {
			cfg.DriftWatch.SelfRepo = fileCfg.DriftWatch.SelfRepo
		}
		if fileCfg.credExpiryEnabledSet {
			cfg.CredExpiry.Enabled = fileCfg.CredExpiry.Enabled
		}
		if fileCfg.CredExpiry.Interval > 0 {
			cfg.CredExpiry.Interval = fileCfg.CredExpiry.Interval
		}
		if fileCfg.CredExpiry.BlindRenotify > 0 {
			cfg.CredExpiry.BlindRenotify = fileCfg.CredExpiry.BlindRenotify
		}
		if fileCfg.ghTeardownEnabledSet {
			cfg.GHTeardown.Enabled = fileCfg.GHTeardown.Enabled
		}
		if fileCfg.GHTeardown.Interval > 0 {
			cfg.GHTeardown.Interval = fileCfg.GHTeardown.Interval
		}
		if fileCfg.GHTeardown.RenotifyAfter > 0 {
			cfg.GHTeardown.RenotifyAfter = fileCfg.GHTeardown.RenotifyAfter
		}
		if fileCfg.GHTeardown.NotifyTo != "" {
			cfg.GHTeardown.NotifyTo = fileCfg.GHTeardown.NotifyTo
		}
		// Non-zero, not >0: a negative value is the documented way to turn
		// escalation off, so it must survive the merge like any other override.
		if fileCfg.GHTeardown.EscalateAfter != 0 {
			cfg.GHTeardown.EscalateAfter = fileCfg.GHTeardown.EscalateAfter
		}
		if fileCfg.reviewDeclEnabledSet {
			cfg.ReviewDecl.Enabled = fileCfg.ReviewDecl.Enabled
		}
		if fileCfg.carrierDriftEnabledSet {
			cfg.CarrierDrift.Enabled = fileCfg.CarrierDrift.Enabled
		}
		if fileCfg.CarrierDrift.Interval > 0 {
			cfg.CarrierDrift.Interval = fileCfg.CarrierDrift.Interval
		}
		// Non-zero, not >0, for all three windows: a NEGATIVE value is the
		// documented way to turn an individual check off (or, for closed_grace,
		// to report immediately), so it must survive the merge like any other
		// override. Merging only positives would silently restore the default and
		// leave an operator who deliberately disabled a check still receiving it.
		if fileCfg.CarrierDrift.AckWindow != 0 {
			cfg.CarrierDrift.AckWindow = fileCfg.CarrierDrift.AckWindow
		}
		if fileCfg.CarrierDrift.StageWindow != 0 {
			cfg.CarrierDrift.StageWindow = fileCfg.CarrierDrift.StageWindow
		}
		if fileCfg.CarrierDrift.ClosedGrace != 0 {
			cfg.CarrierDrift.ClosedGrace = fileCfg.CarrierDrift.ClosedGrace
		}
		if len(fileCfg.CarrierDrift.Stages) > 0 {
			cfg.CarrierDrift.Stages = fileCfg.CarrierDrift.Stages
		}
		if fileCfg.CarrierDrift.RenotifyAfter > 0 {
			cfg.CarrierDrift.RenotifyAfter = fileCfg.CarrierDrift.RenotifyAfter
		}
		if fileCfg.CarrierDrift.NotifyTo != "" {
			cfg.CarrierDrift.NotifyTo = fileCfg.CarrierDrift.NotifyTo
		}
		if fileCfg.CarrierDrift.EscalateAfter != 0 {
			cfg.CarrierDrift.EscalateAfter = fileCfg.CarrierDrift.EscalateAfter
		}
		if fileCfg.CarrierDrift.IncludeShelved {
			cfg.CarrierDrift.IncludeShelved = true
		}
		if fileCfg.ReviewDecl.Interval > 0 {
			cfg.ReviewDecl.Interval = fileCfg.ReviewDecl.Interval
		}
		if fileCfg.ReviewDecl.RenotifyAfter > 0 {
			cfg.ReviewDecl.RenotifyAfter = fileCfg.ReviewDecl.RenotifyAfter
		}
		if fileCfg.ReviewDecl.NotifyTo != "" {
			cfg.ReviewDecl.NotifyTo = fileCfg.ReviewDecl.NotifyTo
		}
		if fileCfg.promptEditEnabledSet {
			cfg.PromptEdit.Enabled = fileCfg.PromptEdit.Enabled
		}
		if fileCfg.PromptEdit.Interval > 0 {
			cfg.PromptEdit.Interval = fileCfg.PromptEdit.Interval
		}
		if fileCfg.PromptEdit.RenotifyAfter > 0 {
			cfg.PromptEdit.RenotifyAfter = fileCfg.PromptEdit.RenotifyAfter
		}
		if fileCfg.promptStaleEnabledSet {
			cfg.PromptStale.Enabled = fileCfg.PromptStale.Enabled
		}
		if fileCfg.PromptStale.Interval > 0 {
			cfg.PromptStale.Interval = fileCfg.PromptStale.Interval
		}
		if fileCfg.PromptStale.RenotifyAfter > 0 {
			cfg.PromptStale.RenotifyAfter = fileCfg.PromptStale.RenotifyAfter
		}
		if fileCfg.PromptStale.Ref != "" {
			cfg.PromptStale.Ref = fileCfg.PromptStale.Ref
		}
		if fileCfg.promptStaleSkipRemoteSet {
			cfg.PromptStale.SkipRemote = fileCfg.PromptStale.SkipRemote
		}
		if fileCfg.Lineage.PromptRepo != "" {
			cfg.Lineage.PromptRepo = fileCfg.Lineage.PromptRepo
		}
		if fileCfg.Lineage.PromptRef != "" {
			cfg.Lineage.PromptRef = fileCfg.Lineage.PromptRef
		}
		if fileCfg.Lineage.PromptSubtree != "" {
			cfg.Lineage.PromptSubtree = fileCfg.Lineage.PromptSubtree
		}
		if fileCfg.Lineage.PromptDeclared {
			cfg.Lineage.PromptDeclared = true
		}
		if fileCfg.Lineage.RunnerRepo != "" {
			cfg.Lineage.RunnerRepo = fileCfg.Lineage.RunnerRepo
		}
		if fileCfg.Lineage.RunnerRef != "" {
			cfg.Lineage.RunnerRef = fileCfg.Lineage.RunnerRef
		}
		if fileCfg.Lineage.RunnerPath != "" {
			cfg.Lineage.RunnerPath = fileCfg.Lineage.RunnerPath
		}
		if fileCfg.Lineage.RunnerDeclared {
			cfg.Lineage.RunnerDeclared = true
		}
		if fileCfg.ghIntakeEnabledSet {
			cfg.GHIntake.Enabled = fileCfg.GHIntake.Enabled
		}
		if fileCfg.GHIntake.Interval > 0 {
			cfg.GHIntake.Interval = fileCfg.GHIntake.Interval
		}
		// Non-zero, not >0: a negative grace is the documented way to alarm on
		// every uncarried issue immediately, so it must survive the merge.
		if fileCfg.GHIntake.Grace != 0 {
			cfg.GHIntake.Grace = fileCfg.GHIntake.Grace
		}
		if fileCfg.GHIntake.RenotifyAfter > 0 {
			cfg.GHIntake.RenotifyAfter = fileCfg.GHIntake.RenotifyAfter
		}
		if fileCfg.GHIntake.NotifyTo != "" {
			cfg.GHIntake.NotifyTo = fileCfg.GHIntake.NotifyTo
		}
		// Non-zero, not >0: a negative value is the documented way to turn
		// escalation off.
		if fileCfg.GHIntake.EscalateAfter != 0 {
			cfg.GHIntake.EscalateAfter = fileCfg.GHIntake.EscalateAfter
		}
		if len(fileCfg.GHIntake.Repos) > 0 {
			cfg.GHIntake.Repos = fileCfg.GHIntake.Repos
		}
		if fileCfg.ackWatchEnabledSet {
			cfg.AckWatch.Enabled = fileCfg.AckWatch.Enabled
		}
		if fileCfg.AckWatch.Interval > 0 {
			cfg.AckWatch.Interval = fileCfg.AckWatch.Interval
		}
		if fileCfg.AckWatch.RenotifyAfter > 0 {
			cfg.AckWatch.RenotifyAfter = fileCfg.AckWatch.RenotifyAfter
		}
		if fileCfg.AckWatch.BlackoutRenotify > 0 {
			cfg.AckWatch.BlackoutRenotify = fileCfg.AckWatch.BlackoutRenotify
		}
		if fileCfg.AckWatch.NotifyTo != "" {
			cfg.AckWatch.NotifyTo = fileCfg.AckWatch.NotifyTo
		}
		// Non-zero, not >0: a negative value is the documented way to turn
		// escalation off, so it must survive the merge like any other override.
		if fileCfg.AckWatch.EscalateAfter != 0 {
			cfg.AckWatch.EscalateAfter = fileCfg.AckWatch.EscalateAfter
		}
		if fileCfg.wakeWatchEnabledSet {
			cfg.WakeWatch.Enabled = fileCfg.WakeWatch.Enabled
		}
		if fileCfg.corrTagPrefixSet {
			cfg.Events.CorrTagPrefix = fileCfg.Events.CorrTagPrefix
		}
		// corr_is_msg_id is a claim about what the tag values under
		// corr_tag_prefix MEAN, so it is only as good as the prefix it was
		// made about. A layer that names its own prefix names its own
		// convention; unless the same layer also states corr_is_msg_id, the
		// inherited claim is dropped rather than carried onto tags it was
		// never made about (drellem2/pogo#310). This compares no prefix
		// value: writing even the default prefix explicitly drops it.
		switch {
		case fileCfg.corrIsMsgIDSet:
			cfg.Events.CorrIsMsgID = fileCfg.Events.CorrIsMsgID
		case fileCfg.corrTagPrefixSet:
			cfg.Events.CorrIsMsgID = false
		}
		if fileCfg.conditionsMailSet {
			cfg.Conditions.Mail = fileCfg.Conditions.Mail
		}
		if fileCfg.conditionsOutOfBandSet {
			cfg.Conditions.OutOfBand = fileCfg.Conditions.OutOfBand
		}
		if fileCfg.conditionsDisableSet {
			cfg.Conditions.Disable = fileCfg.Conditions.Disable
		}
		// Per alert name: a later layer replaces only the names it states.
		// mute and route layer independently: a layer that only routes an
		// alert keeps the mute an earlier layer gave it, and vice versa.
		for name, a := range fileCfg.Alerts {
			if !a.MuteSet && !a.RouteSet {
				continue
			}
			if cfg.Alerts == nil {
				cfg.Alerts = map[string]AlertConfig{}
			}
			cur := cfg.Alerts[name]
			if a.MuteSet {
				cur.Mute, cur.MuteSet = a.Mute, true
			}
			if a.RouteSet {
				cur.Route, cur.RouteSet = a.Route, true
			}
			cfg.Alerts[name] = cur
		}
		if fileCfg.WakeWatch.Coalesce > 0 {
			cfg.WakeWatch.Coalesce = fileCfg.WakeWatch.Coalesce
		}
		if fileCfg.WakeWatch.RecoveryInterval > 0 {
			cfg.WakeWatch.RecoveryInterval = fileCfg.WakeWatch.RecoveryInterval
		}
		if fileCfg.WakeWatch.RenudgeAfter > 0 {
			cfg.WakeWatch.RenudgeAfter = fileCfg.WakeWatch.RenudgeAfter
		}
		if fileCfg.WakeWatch.RenudgeEvery > 0 {
			cfg.WakeWatch.RenudgeEvery = fileCfg.WakeWatch.RenudgeEvery
		}
		if fileCfg.WakeWatch.MaxRenudges > 0 {
			cfg.WakeWatch.MaxRenudges = fileCfg.WakeWatch.MaxRenudges
		}
		if fileCfg.WakeWatch.Lookback > 0 {
			cfg.WakeWatch.Lookback = fileCfg.WakeWatch.Lookback
		}
		if fileCfg.deafWatchEnabledSet {
			cfg.DeafWatch.Enabled = fileCfg.DeafWatch.Enabled
		}
		if fileCfg.DeafWatch.Interval > 0 {
			cfg.DeafWatch.Interval = fileCfg.DeafWatch.Interval
		}
		// Non-zero, not >0: a negative hold_down is the documented way to turn
		// the hold-down off, so it must survive the merge like any other
		// override.
		if fileCfg.DeafWatch.HoldDown != 0 {
			cfg.DeafWatch.HoldDown = fileCfg.DeafWatch.HoldDown
		}
		if fileCfg.DeafWatch.RenotifyAfter > 0 {
			cfg.DeafWatch.RenotifyAfter = fileCfg.DeafWatch.RenotifyAfter
		}
		if fileCfg.DeafWatch.NotifyTo != "" {
			cfg.DeafWatch.NotifyTo = fileCfg.DeafWatch.NotifyTo
		}
		// Non-zero, not >0: a negative value is the documented way to turn
		// age-based escalation off, so it must survive the merge like any other
		// override.
		if fileCfg.DeafWatch.EscalateAfter != 0 {
			cfg.DeafWatch.EscalateAfter = fileCfg.DeafWatch.EscalateAfter
		}
		if fileCfg.heartWatchEnabledSet {
			cfg.HeartWatch.Enabled = fileCfg.HeartWatch.Enabled
		}
		if fileCfg.HeartWatch.Interval > 0 {
			cfg.HeartWatch.Interval = fileCfg.HeartWatch.Interval
		}
		if fileCfg.HeartWatch.StallAfter > 0 {
			cfg.HeartWatch.StallAfter = fileCfg.HeartWatch.StallAfter
		}
		if fileCfg.HeartWatch.RestartAfter > 0 {
			cfg.HeartWatch.RestartAfter = fileCfg.HeartWatch.RestartAfter
		}
		// Zero and negative differ for the two windows a deployment may want
		// OFF: a file that simply omits the key must keep the default, so only
		// a non-zero value — including a negative one — overrides.
		if fileCfg.HeartWatch.Grace != 0 {
			cfg.HeartWatch.Grace = fileCfg.HeartWatch.Grace
		}
		if fileCfg.HeartWatch.HoldDown != 0 {
			cfg.HeartWatch.HoldDown = fileCfg.HeartWatch.HoldDown
		}
		if fileCfg.HeartWatch.RenotifyAfter > 0 {
			cfg.HeartWatch.RenotifyAfter = fileCfg.HeartWatch.RenotifyAfter
		}
		if fileCfg.crewResetEnabledSet {
			cfg.CrewReset.Enabled = fileCfg.CrewReset.Enabled
		}
		if fileCfg.CrewReset.After > 0 {
			cfg.CrewReset.After = fileCfg.CrewReset.After
		}
		if fileCfg.CrewReset.RenoticeAfter > 0 {
			cfg.CrewReset.RenoticeAfter = fileCfg.CrewReset.RenoticeAfter
		}
		if fileCfg.CrewReset.Interval > 0 {
			cfg.CrewReset.Interval = fileCfg.CrewReset.Interval
		}
		if fileCfg.crewResetExcludeSet {
			cfg.CrewReset.Exclude = fileCfg.CrewReset.Exclude
		}
		if fileCfg.blindWatchEnabledSet {
			cfg.BlindWatch.Enabled = fileCfg.BlindWatch.Enabled
		}
		if fileCfg.BlindWatch.Interval > 0 {
			cfg.BlindWatch.Interval = fileCfg.BlindWatch.Interval
		}
		if fileCfg.BlindWatch.HoldDown != 0 {
			cfg.BlindWatch.HoldDown = fileCfg.BlindWatch.HoldDown
		}
		if fileCfg.BlindWatch.StaleAfter != 0 {
			cfg.BlindWatch.StaleAfter = fileCfg.BlindWatch.StaleAfter
		}
		if fileCfg.BlindWatch.RenotifyAfter > 0 {
			cfg.BlindWatch.RenotifyAfter = fileCfg.BlindWatch.RenotifyAfter
		}
		if fileCfg.blindWatchMailSet {
			cfg.BlindWatch.Mail = fileCfg.BlindWatch.Mail
		}
		if fileCfg.blindWatchOutOfBandSet {
			cfg.BlindWatch.OutOfBand = fileCfg.BlindWatch.OutOfBand
		}
		if fileCfg.absentWatchEnabledSet {
			cfg.AbsentWatch.Enabled = fileCfg.AbsentWatch.Enabled
		}
		if fileCfg.AbsentWatch.Interval > 0 {
			cfg.AbsentWatch.Interval = fileCfg.AbsentWatch.Interval
		}
		// Non-zero, not >0, for the two hold-downs: a negative value is the
		// documented way to turn the wait off, so it must survive the merge like
		// any other override.
		if fileCfg.AbsentWatch.HoldDown != 0 {
			cfg.AbsentWatch.HoldDown = fileCfg.AbsentWatch.HoldDown
		}
		if fileCfg.AbsentWatch.DormantAfter != 0 {
			cfg.AbsentWatch.DormantAfter = fileCfg.AbsentWatch.DormantAfter
		}
		if fileCfg.AbsentWatch.RenotifyAfter > 0 {
			cfg.AbsentWatch.RenotifyAfter = fileCfg.AbsentWatch.RenotifyAfter
		}
		if fileCfg.AbsentWatch.NotifyTo != "" {
			cfg.AbsentWatch.NotifyTo = fileCfg.AbsentWatch.NotifyTo
		}
		// Non-zero, not >0: a negative value is the documented way to turn
		// age-based escalation off.
		if fileCfg.AbsentWatch.EscalateAfter != 0 {
			cfg.AbsentWatch.EscalateAfter = fileCfg.AbsentWatch.EscalateAfter
		}
		if fileCfg.progressWatchEnabledSet {
			cfg.ProgressWatch.Enabled = fileCfg.ProgressWatch.Enabled
		}
		if fileCfg.ProgressWatch.Interval > 0 {
			cfg.ProgressWatch.Interval = fileCfg.ProgressWatch.Interval
		}
		// Non-zero, not >0: a negative hold-down is the documented way to turn
		// the wait off, so it must survive the merge like any other override.
		if fileCfg.ProgressWatch.HoldDown != 0 {
			cfg.ProgressWatch.HoldDown = fileCfg.ProgressWatch.HoldDown
		}
		if fileCfg.ProgressWatch.RenotifyAfter > 0 {
			cfg.ProgressWatch.RenotifyAfter = fileCfg.ProgressWatch.RenotifyAfter
		}
		if fileCfg.ProgressWatch.NotifyTo != "" {
			cfg.ProgressWatch.NotifyTo = fileCfg.ProgressWatch.NotifyTo
		}
		// Non-zero, not >0: a negative value is the documented way to turn
		// age-based escalation off.
		if fileCfg.ProgressWatch.EscalateAfter != 0 {
			cfg.ProgressWatch.EscalateAfter = fileCfg.ProgressWatch.EscalateAfter
		}
		if fileCfg.progressWatchSkipDirsSet {
			cfg.ProgressWatch.SkipDirs = fileCfg.ProgressWatch.SkipDirs
		}
		if fileCfg.firstTurnEnabledSet {
			cfg.FirstTurn.Enabled = fileCfg.FirstTurn.Enabled
		}
		if fileCfg.FirstTurn.Interval > 0 {
			cfg.FirstTurn.Interval = fileCfg.FirstTurn.Interval
		}
		if fileCfg.FirstTurn.Grace > 0 {
			cfg.FirstTurn.Grace = fileCfg.FirstTurn.Grace
		}
		if fileCfg.FirstTurn.NotifyTo != "" {
			cfg.FirstTurn.NotifyTo = fileCfg.FirstTurn.NotifyTo
		}
		if fileCfg.synthWatchEnabledSet {
			cfg.SynthWatch.Enabled = fileCfg.SynthWatch.Enabled
		}
		if fileCfg.refusalWatchEnabledSet {
			cfg.RefusalWatch.Enabled = fileCfg.RefusalWatch.Enabled
		}
		if fileCfg.turnWatchEnabledSet {
			cfg.TurnWatch.Enabled = fileCfg.TurnWatch.Enabled
		}
		cfg.TurnWatch.MaxAge = fileCfg.TurnWatch.MaxAge
		cfg.TurnWatch.HoldDown = fileCfg.TurnWatch.HoldDown
		cfg.TurnWatch.MaxAgeInvalid = fileCfg.TurnWatch.MaxAgeInvalid
		cfg.TurnWatch.HoldDownInvalid = fileCfg.TurnWatch.HoldDownInvalid
		if fileCfg.midSessionWedgeEnabledSet {
			cfg.MidSessionWedge.Enabled = fileCfg.MidSessionWedge.Enabled
		}
		if fileCfg.midSessionWedgeReportOnlySet {
			cfg.MidSessionWedge.ReportOnly = fileCfg.MidSessionWedge.ReportOnly
		}
		if fileCfg.MidSessionWedge.Interval > 0 {
			cfg.MidSessionWedge.Interval = fileCfg.MidSessionWedge.Interval
		}
		// Non-zero, not >0: a negative quiescence is the documented way to turn
		// the requirement off, so it must survive the merge like any other
		// override. Only tests should do it.
		if fileCfg.MidSessionWedge.Quiescence != 0 {
			cfg.MidSessionWedge.Quiescence = fileCfg.MidSessionWedge.Quiescence
		}
		if fileCfg.MidSessionWedge.MaxAttempts > 0 {
			cfg.MidSessionWedge.MaxAttempts = fileCfg.MidSessionWedge.MaxAttempts
		}
		if fileCfg.MidSessionWedge.NotifyTo != "" {
			cfg.MidSessionWedge.NotifyTo = fileCfg.MidSessionWedge.NotifyTo
		}
		// Non-zero, not >0: a negative floor is the documented way to remove it.
		if fileCfg.MidSessionWedge.RenotifyAfter != 0 {
			cfg.MidSessionWedge.RenotifyAfter = fileCfg.MidSessionWedge.RenotifyAfter
		}
		if fileCfg.wedgeWatchEnabledSet {
			cfg.WedgeWatch.Enabled = fileCfg.WedgeWatch.Enabled
		}
		if fileCfg.WedgeWatch.Interval > 0 {
			cfg.WedgeWatch.Interval = fileCfg.WedgeWatch.Interval
		}
		// Non-zero, not >0: a negative hold-down is the documented way to turn
		// that hold-down off, so it must survive the merge like any other
		// override. Only tests should do it — without the hold-downs an agent
		// merely writing about the wedge reports itself.
		if fileCfg.WedgeWatch.MarkerHoldDown != 0 {
			cfg.WedgeWatch.MarkerHoldDown = fileCfg.WedgeWatch.MarkerHoldDown
		}
		if fileCfg.WedgeWatch.FreezeHoldDown != 0 {
			cfg.WedgeWatch.FreezeHoldDown = fileCfg.WedgeWatch.FreezeHoldDown
		}
		if fileCfg.WedgeWatch.MinUptime != 0 {
			cfg.WedgeWatch.MinUptime = fileCfg.WedgeWatch.MinUptime
		}
		if fileCfg.WedgeWatch.Ratio > 0 {
			cfg.WedgeWatch.Ratio = fileCfg.WedgeWatch.Ratio
		}
		if fileCfg.WedgeWatch.CoincidenceWindow > 0 {
			cfg.WedgeWatch.CoincidenceWindow = fileCfg.WedgeWatch.CoincidenceWindow
		}
		if fileCfg.WedgeWatch.RenotifyAfter > 0 {
			cfg.WedgeWatch.RenotifyAfter = fileCfg.WedgeWatch.RenotifyAfter
		}
		if fileCfg.doneReapEnabledSet {
			cfg.DoneReap.Enabled = fileCfg.DoneReap.Enabled
		}
		if fileCfg.orchResumeEnabledSet {
			cfg.OrchestrationResume.Enabled = fileCfg.OrchestrationResume.Enabled
		}
		// Non-zero, not >0: a negative grace is the documented way to disarm the
		// deadline while keeping the stop recorded, so it must survive the merge.
		if fileCfg.OrchestrationResume.Grace != 0 {
			cfg.OrchestrationResume.Grace = fileCfg.OrchestrationResume.Grace
		}
		if fileCfg.OrchestrationResume.Retry > 0 {
			cfg.OrchestrationResume.Retry = fileCfg.OrchestrationResume.Retry
		}
		// Non-zero, not >0: a negative idle_grace is the documented way to remove
		// the grace window, so it must survive the merge like any other override.
		if fileCfg.DoneReap.IdleGrace != 0 {
			cfg.DoneReap.IdleGrace = fileCfg.DoneReap.IdleGrace
		}
		if fileCfg.stallWatchEnabledSet {
			cfg.StallWatch.Enabled = fileCfg.StallWatch.Enabled
		}
		if fileCfg.StallWatch.Agent != "" {
			cfg.StallWatch.Agent = fileCfg.StallWatch.Agent
		}
		if fileCfg.StallWatch.UnclaimedItemAgeThreshold > 0 {
			cfg.StallWatch.UnclaimedItemAgeThreshold = fileCfg.StallWatch.UnclaimedItemAgeThreshold
		}
		if fileCfg.StallWatch.UnreadMailAgeThreshold > 0 {
			cfg.StallWatch.UnreadMailAgeThreshold = fileCfg.StallWatch.UnreadMailAgeThreshold
		}
		if fileCfg.StallWatch.MaxUnreadMailCount > 0 {
			cfg.StallWatch.MaxUnreadMailCount = fileCfg.StallWatch.MaxUnreadMailCount
		}
		if fileCfg.StallWatch.NudgeCooldown > 0 {
			cfg.StallWatch.NudgeCooldown = fileCfg.StallWatch.NudgeCooldown
		}
		if fileCfg.StallWatch.RepeatBackoffCap > 0 {
			cfg.StallWatch.RepeatBackoffCap = fileCfg.StallWatch.RepeatBackoffCap
		}
		// `!= 0`, not `> 0`, unlike every other knob here: a NEGATIVE
		// mail_fallback_backlog_cap is the documented way to disable the damping
		// (mg-61ce), so a `> 0` guard would silently discard exactly the value
		// an operator sets deliberately. Zero remains "unset".
		if fileCfg.StallWatch.MailFallbackBacklogCap != 0 {
			cfg.StallWatch.MailFallbackBacklogCap = fileCfg.StallWatch.MailFallbackBacklogCap
		}
		if fileCfg.priorityWakeEnabledSet {
			cfg.StallWatch.PriorityWakeEnabled = fileCfg.StallWatch.PriorityWakeEnabled
		}
		if fileCfg.StallWatch.HighPriorityWakeDelay > 0 {
			cfg.StallWatch.HighPriorityWakeDelay = fileCfg.StallWatch.HighPriorityWakeDelay
		}
		if fileCfg.StallWatch.HighPriorityWakeCooldown > 0 {
			cfg.StallWatch.HighPriorityWakeCooldown = fileCfg.StallWatch.HighPriorityWakeCooldown
		}
		if fileCfg.StallWatch.UnclaimedItemCooldown > 0 {
			cfg.StallWatch.UnclaimedItemCooldown = fileCfg.StallWatch.UnclaimedItemCooldown
		}
		if fileCfg.dispatchNoticeIntervalSet {
			cfg.StallWatch.DispatchNoticeInterval = fileCfg.StallWatch.DispatchNoticeInterval
		}
		if len(fileCfg.StallWatch.FastPriorities) > 0 {
			cfg.StallWatch.FastPriorities = fileCfg.StallWatch.FastPriorities
		}
		if len(fileCfg.StallWatch.NonDispatchableAssignees) > 0 {
			cfg.StallWatch.NonDispatchableAssignees = fileCfg.StallWatch.NonDispatchableAssignees
		}
		if fileCfg.blockedReminderEnabledSet {
			cfg.StallWatch.BlockedReminderEnabled = fileCfg.StallWatch.BlockedReminderEnabled
		}
		if fileCfg.StallWatch.BlockedReminderCooldown > 0 {
			cfg.StallWatch.BlockedReminderCooldown = fileCfg.StallWatch.BlockedReminderCooldown
		}
		// Not `> 0`: a negative value is the documented way to say "no cap", and a
		// `> 0` test would silently discard it in favour of the default — turning
		// an explicit request for unlimited notices into four. Zero still falls
		// through to the default, which is what "unset" looks like in flat TOML.
		if fileCfg.StallWatch.BlockedReminderMaxNotices != 0 {
			cfg.StallWatch.BlockedReminderMaxNotices = fileCfg.StallWatch.BlockedReminderMaxNotices
		}
		if len(fileCfg.StallWatch.BlockedReminderWaiverTags) > 0 {
			cfg.StallWatch.BlockedReminderWaiverTags = fileCfg.StallWatch.BlockedReminderWaiverTags
		}
		if fileCfg.StallWatch.BlockedReminderCountTTL > 0 {
			cfg.StallWatch.BlockedReminderCountTTL = fileCfg.StallWatch.BlockedReminderCountTTL
		}
		if fileCfg.indefiniteHoldEnabledSet {
			cfg.StallWatch.IndefiniteHoldReportEnabled = fileCfg.StallWatch.IndefiniteHoldReportEnabled
		}
		if fileCfg.StallWatch.IndefiniteHoldAgeThreshold > 0 {
			cfg.StallWatch.IndefiniteHoldAgeThreshold = fileCfg.StallWatch.IndefiniteHoldAgeThreshold
		}
		if fileCfg.StallWatch.IndefiniteHoldReportCooldown > 0 {
			cfg.StallWatch.IndefiniteHoldReportCooldown = fileCfg.StallWatch.IndefiniteHoldReportCooldown
		}

		// [dispatch_pairing] has no code-side defaults to preserve — the zero
		// value is "no repos, gate inert" — so every field is copied whenever the
		// file names it. An explicitly empty `repos = []` therefore turns the gate
		// off, which is the only way an operator can say that.
		if len(fileCfg.DispatchPairing.Repos) > 0 {
			cfg.DispatchPairing.Repos = fileCfg.DispatchPairing.Repos
		}
		if len(fileCfg.DispatchPairing.RequireTags) > 0 {
			cfg.DispatchPairing.RequireTags = fileCfg.DispatchPairing.RequireTags
		}
		if len(fileCfg.DispatchPairing.PairTags) > 0 {
			cfg.DispatchPairing.PairTags = fileCfg.DispatchPairing.PairTags
		}
		if len(fileCfg.DispatchPairing.WaiverTags) > 0 {
			cfg.DispatchPairing.WaiverTags = fileCfg.DispatchPairing.WaiverTags
		}

		// [dispatch] DOES have code-side defaults to preserve, and zero is a
		// value rather than an absence for both keys — 0 disarms the cap, 0
		// drops the refinery reservation. So the merge is gated on the
		// "key appeared" flags, never on `> 0` (mg-3977).
		if fileCfg.dispatchCapMaxSet {
			cfg.DispatchCap.MaxPolecatsPerRepo = fileCfg.DispatchCap.MaxPolecatsPerRepo
		}
		if fileCfg.dispatchCapReserveSet {
			cfg.DispatchCap.RefineryReserve = fileCfg.DispatchCap.RefineryReserve
		}
		if fileCfg.dispatchCapCreditSet {
			cfg.DispatchCap.MergeQueuedCredit = fileCfg.DispatchCap.MergeQueuedCredit
		}
		if fileCfg.dispatchLoadGateShareSet {
			cfg.DispatchLoadGate.FleetShare = fileCfg.DispatchLoadGate.FleetShare
		}

		// [audit_successor] has no code-side defaults to preserve either — the
		// zero value is "no repos, detector inert". Window is the one exception:
		// zero means unset and AuditWindow() supplies the calibrated default, so
		// only a positive value is copied.
		if len(fileCfg.AuditSuccessor.Repos) > 0 {
			cfg.AuditSuccessor.Repos = fileCfg.AuditSuccessor.Repos
		}
		if len(fileCfg.AuditSuccessor.AuditTags) > 0 {
			cfg.AuditSuccessor.AuditTags = fileCfg.AuditSuccessor.AuditTags
		}
		if len(fileCfg.AuditSuccessor.CleanVerdictTags) > 0 {
			cfg.AuditSuccessor.CleanVerdictTags = fileCfg.AuditSuccessor.CleanVerdictTags
		}
		if fileCfg.AuditSuccessor.Window > 0 {
			cfg.AuditSuccessor.Window = fileCfg.AuditSuccessor.Window
		}
		if fileCfg.Service.Launcher != "" {
			cfg.Service.Launcher = fileCfg.Service.Launcher
		}
	}

	// Environment variables override config file
	if portStr := os.Getenv("POGO_PORT"); portStr != "" {
		if port, err := strconv.Atoi(portStr); err == nil && port > 0 && port <= 65535 {
			cfg.Port = port
		}
	}
	if bind := os.Getenv("POGO_BIND"); bind != "" {
		cfg.Bind = bind
	}

	// POGO_AGENT_COMMAND overrides the default agent command from config file
	if agentCmd := os.Getenv("POGO_AGENT_COMMAND"); agentCmd != "" {
		cfg.Agents.Command = agentCmd
	}

	// POGO_AGENT_PROVIDER overrides the [agents] provider from the config file.
	if provider := os.Getenv("POGO_AGENT_PROVIDER"); provider != "" {
		cfg.Agents.Provider = provider
	}

	// POGO_EXTRA_PATH overrides [agents] extra_path from the config file.
	if extra := os.Getenv("POGO_EXTRA_PATH"); extra != "" {
		cfg.Agents.ExtraPath = filepath.SplitList(extra)
	}

	// POGO_AGENT_AUTOSTART overrides [agents] autostart from the config file.
	if v := os.Getenv("POGO_AGENT_AUTOSTART"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Agents.AutoStart = b
		}
	}
	// Default the provider so existing deployments work with no config change.
	if cfg.Agents.Provider == "" {
		cfg.Agents.Provider = DefaultProvider
	}

	// Default the coordinator name so existing deployments work with no
	// config change, then let the stall watcher follow it unless an explicit
	// [stall_watch] agent was configured.
	if cfg.Agents.Coordinator == "" {
		cfg.Agents.Coordinator = DefaultCoordinator
	}
	// Default the escalation mailbox to the box the whole fleet already writes,
	// so an install that has not heard of relays keeps today's behaviour.
	if cfg.Agents.EscalationBox == "" {
		cfg.Agents.EscalationBox = DefaultEscalationBox
	}
	// Default the worker display name so existing deployments work with no
	// config change. Display-only; touches no identifier.
	if cfg.Agents.Worker == "" {
		cfg.Agents.Worker = DefaultWorker
	}
	if cfg.StallWatch.Agent == "" {
		cfg.StallWatch.Agent = cfg.Agents.Coordinator
	}
	// Every watcher whose notify_to defaults to the coordinator follows the
	// CONFIGURED coordinator, not the literal Default*NotifyTo ("mayor"), so a
	// host that renames [agents] coordinator does not mail a box nobody reads
	// (mg-152d1). Resolved here, after the file overlay, so an explicit
	// notify_to always wins. An unrenamed install still resolves to "mayor",
	// the value of every Default*NotifyTo.
	for _, to := range cfg.coordinatorNotifyTos() {
		if *to == "" {
			*to = cfg.Agents.Coordinator
		}
	}
	// One prompt reference, read by both of its consumers. [lineage]
	// prompt_ref wins; an older config's [prompt_stale] ref is honoured when
	// no lineage ref is declared; and the sweep then reads the resolved value,
	// so `pogo check-staleness` and pogod cannot judge against different refs.
	if cfg.Lineage.PromptRef == "" {
		cfg.Lineage.PromptRef = cfg.PromptStale.Ref
	}
	if cfg.Lineage.PromptRef == "" {
		cfg.Lineage.PromptRef = DefaultPromptStaleRef
	}
	cfg.PromptStale.Ref = cfg.Lineage.PromptRef

	return cfg
}

// coordinatorNotifyTos returns every watcher notify_to whose default is the
// coordinator (mg-152d1). Load fills the empty ones from [agents] coordinator,
// and GuardRunningCoordinator re-points the ones that followed it, so the two
// cannot disagree about which fields track the coordinator name.
func (c *Config) coordinatorNotifyTos() []*string {
	return []*string{
		&c.GHTeardown.NotifyTo,
		&c.GHIntake.NotifyTo,
		&c.CarrierDrift.NotifyTo,
		&c.ReviewDecl.NotifyTo,
		&c.AckWatch.NotifyTo,
		&c.DeafWatch.NotifyTo,
		&c.AbsentWatch.NotifyTo,
		&c.ProgressWatch.NotifyTo,
		&c.FirstTurn.NotifyTo,
		&c.MidSessionWedge.NotifyTo,
	}
}

// ServerURL returns the base URL for connecting to the pogo daemon.
//
// It targets 127.0.0.1 and NOT "localhost", for the same reason DialAddr does
// (drellem2/pogo#110). pogod binds 127.0.0.1 (DefaultBind), while on a stock
// macOS /etc/hosts the name resolves ::1 first — an address pogod never holds
// and any other process may claim. Whatever claims it becomes pogod for every
// caller of this function. Go's dual-stack fallback does not save us: it
// retries the other family on connection REFUSED, and an interloper that
// accepts and answers wrongly never refuses. A `kubectl port-forward` that
// landed on ::1:10000 after its IPv4 bind was refused took the pogo control
// plane down for ~20 minutes on 2026-07-31 while pogod stayed healthy
// throughout.
//
// Both callers want the address rather than the name: internal/client funnels
// every CLI command through it, and internal/selfdrift's RunningRev reports on
// the daemon's build identity — under shadowing it read the interloper and
// reported a healthy daemon as unreachable.
//
// The cost is a daemon deliberately configured with a v6-loopback `bind`,
// which this stops reaching over the name. That configuration is already
// half-broken: DialAddr — what the spawn-race guard probes — has never found
// it, so a rival pogod could be started against it. `pogo doctor --check`'s
// loopback-resolution row reports that case in plain language.
func (c *Config) ServerURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", c.Port)
}

// ListenAddr returns the address string for the server to listen on.
func (c *Config) ListenAddr() string {
	return fmt.Sprintf("%s:%d", c.Bind, c.Port)
}

// ConfigDir returns the pogo configuration directory path.
func ConfigDir() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "pogo")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "pogo")
}

// ConfigFilePath returns the path pogo WRITES config to, and the path whose
// existence answers "is this an install with a config file?".
//
// When POGO_HOME is set and $POGO_HOME/config.toml exists, that file wins so
// an isolated daemon (tests, CI) writes its own config instead of the real
// user's (mg-3dc3). Otherwise the XDG path from ConfigDir applies. The
// POGO_HOME probe is existence-gated rather than unconditional so
// deployments that set POGO_HOME but keep config.toml in ~/.config/pogo
// (the historical layout) are unaffected.
//
// It is NOT the whole read path: Load reads every layer ConfigFilePaths
// returns and merges them key by key. Callers that want "where did this value
// come from" should read Config.Sources.
func ConfigFilePath() string {
	if os.Getenv("POGO_HOME") != "" {
		p := filepath.Join(PogoHome(), "config.toml")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	dir := ConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "config.toml")
}

// ConfigFilePaths returns the config file layers Load reads, LOWEST precedence
// first: the XDG file (~/.config/pogo/config.toml), then — when POGO_HOME is
// set — $POGO_HOME/config.toml. Paths are returned whether or not they exist;
// Load skips the missing ones.
//
// The POGO_HOME layer is gated on the env var, not on PogoHome(), so an install
// that never sets POGO_HOME keeps reading exactly one file (~/.pogo/config.toml
// has never been consulted in that case, and starting now would be a surprise).
// A POGO_HOME that resolves onto the XDG directory yields one layer, not two.
func ConfigFilePaths() []string {
	var paths []string
	if dir := ConfigDir(); dir != "" {
		paths = append(paths, filepath.Join(dir, "config.toml"))
	}
	if os.Getenv("POGO_HOME") != "" {
		p := filepath.Join(PogoHome(), "config.toml")
		if len(paths) == 0 || filepath.Clean(paths[0]) != filepath.Clean(p) {
			paths = append(paths, p)
		}
	}
	return paths
}

// PogoHome returns the pogo state directory: $POGO_HOME, or ~/.pogo when
// unset. It deliberately never falls back to os.TempDir(): $TMPDIR differs
// between the launchd domain and an interactive shell/agent, so a
// TempDir-based path is not shared across domains. The singleton daemon
// lockfile (see LockfilePath) must resolve to the SAME path from launchd,
// shells, and agents, otherwise a second pogod acquires its own lock and
// displaces the running daemon (the :10000 race in #22).
//
// Every pogo state path (refinery-state.json, schedules.json, agents/,
// polecats/, events.log, recovery/, projects.json, plugin/) derives from this
// function, so overriding POGO_HOME (or HOME, via the default) fully isolates
// a daemon's state (mg-3dc3).
//
// Legacy normalization: an old shell integration exported POGO_HOME=$HOME
// ("where the dotfiles live"), and that value survives in existing zshrc
// copies and launchd plists. Honoring it literally would scatter agents/,
// refinery-state.json, etc. across the home directory root, so a POGO_HOME
// equal to the user's home dir is normalized to $HOME/.pogo — the documented
// default, and where all of that state already lives on such machines.
//
// THIS FUNCTION IS THE ONLY SANCTIONED DERIVATION (mg-5082). `${POGO_HOME:-$HOME/.pogo}`
// is NOT an equivalent written in shell: it cannot apply the normalization
// above, so on a machine carrying the legacy value it names a DIFFERENT
// directory — one that usually exists and is stale, which is the worst shape a
// wrong path can take. Shell that can reach the CLI should ask it (`pogo events
// list` and friends resolve the path themselves); shell that cannot must
// normalize the same way and assert the parity, as scripts/fleet-liveness-probe.sh
// does. pogohomefallback_test.go is the ratchet; CONTRIBUTING.md, "Where state
// lives", is the rule.
func PogoHome() string {
	if h := os.Getenv("POGO_HOME"); h != "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" &&
			filepath.Clean(h) == filepath.Clean(home) {
			return filepath.Join(h, ".pogo")
		}
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".pogo")
}

// LockfilePath returns the deterministic path of the pogod singleton lockfile
// (pogo.pid) under PogoHome. Because PogoHome is domain-independent, the lock
// is shared across the launchd-managed pogod, shells, and agents, so a second
// pogod's TryLock fails instead of racing the live daemon for :10000 (#22).
func LockfilePath() string {
	return filepath.Join(PogoHome(), "pogo.pid")
}

// PogodLogDir is ~/Library/Logs/pogo — the directory the launchd plist points
// pogod's stdout and stderr at. It lives here, rather than only in the service
// package, because the CLI's own spawn path (internal/client.StartServer) must
// name the same file and cannot import service (service imports client).
func PogodLogDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "pogo")
}

// PogodLogPath is the file every non-launchd spawn of pogod must send stdio to
// (mg-a7a1). A pogod whose stdout/stderr is a PIPE lives only as long as the
// pipe's reader: once the reader exits, pogod's next log write takes SIGPIPE
// and the daemon dies, taking the agents whose PTYs it owns with it. A
// regular file has no reader to lose.
func PogodLogPath() string {
	return filepath.Join(PogodLogDir(), "pogod.log")
}

// maxUnixSocketPathLen is the longest bindable AF_UNIX path. sockaddr_un's
// sun_path field is 104 bytes on darwin and 108 on linux, both counting the NUL
// terminator. We budget against the smaller (darwin) figure on every platform so
// that one POGO_HOME resolves to the same socket dir regardless of GOOS.
const maxUnixSocketPathLen = 103

// MaxAgentNameLen is the longest agent name whose attach socket is guaranteed to
// bind under AgentSocketDir. Real names are far shorter — "pm-dealdesk" (11) is
// the longest crew name, and a polecat is named for its work item ("8532") — so
// 24 bytes leaves better than 2x headroom.
//
// The reservation is a fixed constant rather than a function of the agent being
// bound: every agent under one POGO_HOME must agree on one socket dir, so the
// dir cannot depend on which agent binds first.
//
// agent.ValidateAgentName enforces this at spawn, so it is a promise and not
// merely a ceiling: a longer name is refused (HTTP 400) under every POGO_HOME,
// shallow or deep, rather than spawning an agent that runs fine but can never be
// attached to. Enforcing it unconditionally is the point — a name's fate must
// not depend on how deep the operator's root happens to be.
//
// The promise holds only because AgentSocketDir never returns a directory with
// less than agentSocketLeafBudget bytes of headroom, on any root and any TMPDIR;
// TestAgentSocketDirAlwaysFits pins that. Should this arithmetic ever drift from
// the real sun_path limit anyway, agent.Spawn treats a permanent bind failure as
// fatal, so the failure is loud rather than silent either way (mg-ef80).
const MaxAgentNameLen = 24

// agentSocketLeafBudget reserves room for the "/<agent name>.sock" leaf that
// callers append to AgentSocketDir.
const agentSocketLeafBudget = len("/") + MaxAgentNameLen + len(".sock")

// AgentSocketDir returns the directory holding the per-agent unix domain sockets
// that back `pogo agent attach`, and whether that directory lives inside
// PogoHome. Callers that want to report the fallback should use the returned
// bool rather than re-deriving it by inspecting the path: a POGO_HOME of "/"
// makes any prefix test lie.
//
// The directory derives from PogoHome() so two daemons on distinct POGO_HOME
// roots never share a socket path. Deriving it from os.TempDir() instead — as
// pogod did before mg-8532 — gave identically-named agents under different roots
// a single shared socket file, because $TMPDIR is per-user, not per-POGO_HOME.
// The singleton lockfile bars two pogods on the *same* root, but nothing stopped
// two on *different* roots from colliding here. The old symptom was quiet:
// whichever daemon bound last owned the path and the other silently lost attach.
// Once the mg-d216 attach supervisor shipped, it turned loud — each daemon
// observes the other's bind as its own socket being replaced, unlinks that live
// socket and rebinds, forever, on a 30s ticker.
//
// The sun_path limit forces one wrinkle. A sufficiently deep POGO_HOME (a
// t.TempDir() under /var/folders on darwin, say) leaves no room for the socket
// leaf, and bind would fail with EINVAL. Such a root falls back to a short
// directory named for a hash of the root — so the per-root distinctness this
// function exists to guarantee survives the fallback. The hash is taken over the
// cleaned root so that "/a/b" and "/a/b/" — which the lockfile already treats as
// one daemon — agree on one socket dir too.
//
// The returned directory always leaves room for the reserved MaxAgentNameLen
// leaf; every caller, and MaxAgentNameLen's promise to agent.ValidateAgentName,
// depends on that. The fallback therefore prefers os.TempDir() — per-user on
// darwin, and where these sockets already live — but only when it fits, because
// TMPDIR is itself unbounded: a TMPDIR over ~52 bytes leaves a directory in which
// no legal agent name could bind, which agent.Spawn treats as a fatal error
// rather than the silent attach loss it used to be. "/tmp" is the last resort;
// at 4 bytes it fits under any budget these constants could grow to. If it is
// not writable, NewRegistry's MkdirAll fails and pogod exits loudly at startup,
// which is the honest outcome (mg-ef80).
//
// The fallback leaf is NESTED under agentSocketFallbackRoot rather than named
// with a prefix, which is why $TMPDIR gains one entry for every root that ever
// falls back instead of one per root — see that function for the arithmetic
// (mg-a997).
func AgentSocketDir() (dir string, insidePogoHome bool) {
	if dir := filepath.Join(PogoHome(), "agents", "sockets"); agentSocketDirFits(dir) {
		return dir, true
	}
	sum := sha256.Sum256([]byte(filepath.Clean(PogoHome())))
	return filepath.Join(agentSocketFallbackRoot(), hex.EncodeToString(sum[:agentSocketHashBytes])), false
}

// agentSocketNestName is the single directory every hashed fallback socket dir
// lives inside.
//
// It is a PARENT and not a name prefix, and that distinction is the whole of
// mg-a997. The old leaf was "pogo-agents-<hash>" directly in $TMPDIR, so every
// distinct POGO_HOME that ever fell back added a top-level entry that nothing
// removed: 3,883 of one $TMPDIR's 37,083 entries, measured 2026-08-12, three
// more per full `go test ./...`.
//
// mg-de3c priced nesting and rejected it, on the reading that a nest parent
// would have to be ADDED to a path already 69 bytes into the 73 that sun_path
// leaves. That reading was wrong by exactly one character: the hyphen the
// prefix already spends becomes the separator the nest needs, so
// "pogo-agents/<hash>" is the same 20 bytes as "pogo-agents-<hash>" and the
// budget is untouched. TestAgentSocketFallbackNestIsFree pins that.
const agentSocketNestName = "pogo-agents"

// agentSocketHashBytes is how many bytes of the POGO_HOME digest name a
// fallback leaf. Hex-encoded, so the leaf is twice this many characters — a
// fixed width, which is what lets AgentSocketFallbackRoot check the budget for
// a leaf it has not computed yet.
const agentSocketHashBytes = 4

// agentSocketFallbackRoot returns the one directory that holds every hashed
// fallback socket dir on this host.
//
// The same preference AgentSocketDir applies to the leaf applies here, and for
// the same reason: os.TempDir() while a leaf under it still leaves room for the
// reserved agent-name budget, "/tmp" once it does not.
//
// It stays unexported deliberately. agent.PrepareFallbackSocketDir needs this
// directory and takes it as filepath.Dir of the leaf it was handed, rather than
// deriving it a second time from the environment — two derivations of one path
// that can disagree is the shape of mg-8532, and there is no reason to build a
// second one here.
func agentSocketFallbackRoot() string {
	// A leaf of the exact width AgentSocketDir will produce. The digits are
	// arbitrary; only the length is load-bearing.
	probe := strings.Repeat("0", hex.EncodedLen(agentSocketHashBytes))
	if root := filepath.Join(os.TempDir(), agentSocketNestName); agentSocketDirFits(filepath.Join(root, probe)) {
		return root
	}
	return filepath.Join("/tmp", agentSocketNestName)
}

// agentSocketDirFits reports whether dir leaves room to bind an agent socket
// beneath it without exceeding sun_path.
func agentSocketDirFits(dir string) bool {
	return len(dir)+agentSocketLeafBudget <= maxUnixSocketPathLen
}

// DialAddr returns a loopback TCP address (127.0.0.1:<port>) for probing
// whether a pogod is already bound to the daemon port. It targets 127.0.0.1
// explicitly rather than the raw Bind so a wildcard bind (0.0.0.0/::) is still
// probed on a concrete loopback address, and so the probe never races
// IPv6-vs-IPv4 resolution of "localhost". Callers use this to avoid spawning a
// rival pogod when the port is already held (#22).
func (c *Config) DialAddr() string {
	return fmt.Sprintf("127.0.0.1:%d", c.Port)
}

// loadConfigFiles reads every config layer in ConfigFilePaths and merges them
// KEY BY KEY into one parsedConfig, lowest precedence first. It returns an
// error when no layer exists at all, which is Load's signal to stay on
// defaults + env.
//
// Key-by-key is the whole point. $POGO_HOME/config.toml used to shadow
// ~/.config/pogo/config.toml wholesale: whichever file ConfigFilePath picked
// was the only file read. That made the file a trapdoor — anything that
// created a partial $POGO_HOME/config.toml (a sandbox script, a test fixture,
// an operator pinning a port) silently dropped every key the real config
// carried, including the [agents] coordinator/worker pin the default-migration
// guard writes there. Dropping the pin re-arms the role-default flip (mg-ce47)
// against a deployment that was explicitly protected from it. Layering keeps
// the unnamed keys and overrides only what the higher file actually says
// (mg-cf9e).
func loadConfigFiles() (*parsedConfig, error) {
	paths := ConfigFilePaths()
	if len(paths) == 0 {
		return nil, fmt.Errorf("no config path")
	}

	cfg := &parsedConfig{}
	var firstErr error
	for _, path := range paths {
		switch err := parseConfigFileInto(cfg, path); {
		case err == nil:
			cfg.sources = append(cfg.sources, path)
		case os.IsNotExist(err):
			// A missing layer is the normal case, not an error.
		case firstErr == nil:
			firstErr = err
		}
	}
	if len(cfg.sources) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, os.ErrNotExist
	}
	return cfg, nil
}

// parseConfigFileInto parses one TOML config file into cfg, overwriting only
// the fields whose keys the file names. Only the minimal subset pogo needs is
// understood; unknown sections and keys are ignored.
// positiveDuration parses s as a Go duration and accepts it only when it is
// greater than zero. Used by keys where zero or a negative value is nonsense
// rather than a meaningful "off" ([turn_watch] max_age / hold_down).
func positiveDuration(s string) (time.Duration, bool) {
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

func parseConfigFileInto(cfg *parsedConfig, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	currentSection := ""
	scanner := bufio.NewScanner(f)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Section headers
		if strings.HasPrefix(line, "[") {
			currentSection = strings.TrimSpace(strings.Trim(line, "[]"))
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])

		// Strip surrounding quotes from values
		unquotedVal := unquote(val)

		// [alerts."<family>.<kind>"] (drellem2/pogo#262). The name is quoted
		// because it contains a dot; an unquoted header is accepted as written.
		if rest, ok := strings.CutPrefix(currentSection, "alerts."); ok {
			name := unquote(strings.TrimSpace(rest))
			if name == "" {
				continue
			}
			switch key {
			case "mute":
				if cfg.Alerts == nil {
					cfg.Alerts = map[string]AlertConfig{}
				}
				a := cfg.Alerts[name]
				a.Mute = val == "true"
				a.MuteSet = true
				cfg.Alerts[name] = a
			case "route":
				if cfg.Alerts == nil {
					cfg.Alerts = map[string]AlertConfig{}
				}
				a := cfg.Alerts[name]
				a.Route = strings.TrimSpace(unquotedVal)
				a.RouteSet = true
				cfg.Alerts[name] = a
			}
			continue
		}

		// [refinery.repos."<repo>"] — host-local extra gates for one repo.
		// The name is quoted because a repo key may be an absolute path; an
		// unquoted header is accepted as written.
		if rest, ok := strings.CutPrefix(currentSection, "refinery.repos."); ok {
			name := unquote(strings.TrimSpace(rest))
			if name == "" {
				continue
			}
			// A bare directory name is matched against the repo path's base;
			// a path key is normalised so it compares equal to a repo path.
			if name == "~" || strings.HasPrefix(name, "~/") || filepath.IsAbs(name) {
				name = filepath.Clean(expandTildePath(name))
			}
			switch key {
			case "extra_gates":
				if cfg.Refinery.ExtraGates == nil {
					cfg.Refinery.ExtraGates = map[string][]string{}
				}
				var gates []string
				for _, g := range parseStringArray(val) {
					gates = append(gates, expandTildePath(g))
				}
				cfg.Refinery.ExtraGates[name] = gates
			}
			continue
		}

		switch currentSection {
		case "server":
			switch key {
			case "port":
				if port, err := strconv.Atoi(val); err == nil && port > 0 && port <= 65535 {
					cfg.Port = port
				}
			case "bind":
				cfg.Bind = unquotedVal
			}
		case "refinery":
			switch key {
			case "enabled":
				cfg.Refinery.Enabled = val == "true"
				cfg.refineryEnabledSet = true
			case "poll_interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.Refinery.PollInterval = d
				}
			case "max_concurrent_merges":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					cfg.Refinery.MaxConcurrentMerges = n
				}
			}
		case "search":
			// The section name predates mg-14647, which deleted file search;
			// `enabled` and `max_files_per_tree` were its keys and are now
			// ignored like any unknown key. Only the project-index keys remain.
			switch key {
			case "index_interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.IndexInterval = d
				}
			case "index_roots":
				cfg.IndexRoots = parseStringArray(val)
			}
		case "heartbeat":
			switch key {
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.Heartbeat.Interval = d
				}
			case "jump_threshold":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.Heartbeat.JumpThreshold = d
				}
			}
		case "gitgc":
			switch key {
			case "enabled":
				cfg.GitGC.Enabled = val == "true"
				cfg.gitgcEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GitGC.Interval = d
				}
			case "repos":
				cfg.GitGC.Repos = parseStringArray(val)
			}
		case "stall_watch":
			switch key {
			case "enabled":
				cfg.StallWatch.Enabled = val == "true"
				cfg.stallWatchEnabledSet = true
			case "agent":
				cfg.StallWatch.Agent = unquotedVal
			case "unclaimed_item_age_threshold":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.UnclaimedItemAgeThreshold = d
				}
			case "unread_mail_age_threshold":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.UnreadMailAgeThreshold = d
				}
			case "max_unread_mail_count":
				if n, err := strconv.Atoi(unquotedVal); err == nil && n > 0 {
					cfg.StallWatch.MaxUnreadMailCount = n
				}
			case "nudge_cooldown":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.NudgeCooldown = d
				}
			case "repeat_backoff_cap":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.RepeatBackoffCap = d
				}
			case "mail_fallback_backlog_cap":
				// No `n > 0` guard: a negative value is the documented
				// damping-off switch (mg-61ce), not a typo to discard.
				if n, err := strconv.Atoi(unquotedVal); err == nil {
					cfg.StallWatch.MailFallbackBacklogCap = n
				}
			case "priority_wake_enabled":
				cfg.StallWatch.PriorityWakeEnabled = val == "true"
				cfg.priorityWakeEnabledSet = true
			case "high_priority_wake_delay":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.HighPriorityWakeDelay = d
				}
			case "high_priority_wake_cooldown":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.HighPriorityWakeCooldown = d
				}
			case "unclaimed_item_cooldown":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.UnclaimedItemCooldown = d
				}
			case "dispatch_notice_interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.DispatchNoticeInterval = d
					cfg.dispatchNoticeIntervalSet = true
				}
			case "fast_priorities":
				cfg.StallWatch.FastPriorities = parseStringArray(val)
			case "non_dispatchable_assignees":
				cfg.StallWatch.NonDispatchableAssignees = parseStringArray(val)
			case "blocked_reminder_enabled":
				cfg.StallWatch.BlockedReminderEnabled = val == "true"
				cfg.blockedReminderEnabledSet = true
			case "blocked_reminder_cooldown":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.BlockedReminderCooldown = d
				}
			case "blocked_reminder_max_notices":
				// Negative is accepted — it is the "no cap" spelling. Only an
				// unparseable value is ignored.
				if n, err := strconv.Atoi(unquotedVal); err == nil {
					cfg.StallWatch.BlockedReminderMaxNotices = n
				}
			case "blocked_reminder_waiver_tags":
				cfg.StallWatch.BlockedReminderWaiverTags = parseStringArray(val)
			case "blocked_reminder_count_ttl":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.BlockedReminderCountTTL = d
				}
			case "indefinite_hold_report_enabled":
				cfg.StallWatch.IndefiniteHoldReportEnabled = val == "true"
				cfg.indefiniteHoldEnabledSet = true
			case "indefinite_hold_age_threshold":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.IndefiniteHoldAgeThreshold = d
				}
			case "indefinite_hold_report_cooldown":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.StallWatch.IndefiniteHoldReportCooldown = d
				}
			}
		case "dispatch":
			switch key {
			case "max_polecats_per_repo":
				// A negative value is clamped to 0 (unlimited) rather than
				// rejected: the two readings of `-1` are "no limit" and "refuse
				// everything", and only one of those is recoverable without a
				// second config edit.
				if n, err := strconv.Atoi(unquotedVal); err == nil {
					if n < 0 {
						n = 0
					}
					cfg.DispatchCap.MaxPolecatsPerRepo = n
					cfg.dispatchCapMaxSet = true
				}
			case "refinery_reserve":
				if n, err := strconv.Atoi(unquotedVal); err == nil {
					if n < 0 {
						n = 0
					}
					cfg.DispatchCap.RefineryReserve = n
					cfg.dispatchCapReserveSet = true
				}
			case "merge_queued_credit":
				if n, err := strconv.Atoi(unquotedVal); err == nil {
					if n < 0 {
						n = 0
					}
					cfg.DispatchCap.MergeQueuedCredit = n
					cfg.dispatchCapCreditSet = true
				}
			case "load_gate_fleet_share":
				// The host load gate's mark (drellem2/pogo#202). 0 disarms it.
				// Negative clamps to 0 for the reason max_polecats_per_repo's
				// does; above 1 clamps to 1, because a fleet share cannot exceed
				// 1 and a larger mark would disarm the gate without the boot log
				// or `pogo host load` saying so. Unparseable (or NaN) is ignored
				// and the default stands.
				if f, err := strconv.ParseFloat(unquotedVal, 64); err == nil && f == f {
					if f < 0 {
						f = 0
					}
					if f > 1 {
						f = 1
					}
					cfg.DispatchLoadGate.FleetShare = f
					cfg.dispatchLoadGateShareSet = true
				}
			}
		case "dispatch_pairing":
			switch key {
			case "repos":
				cfg.DispatchPairing.Repos = parseStringArray(val)
			case "require_tags":
				cfg.DispatchPairing.RequireTags = parseStringArray(val)
			case "pair_tags":
				cfg.DispatchPairing.PairTags = parseStringArray(val)
			case "waiver_tags":
				cfg.DispatchPairing.WaiverTags = parseStringArray(val)
			}
		case "audit_successor":
			switch key {
			case "repos":
				cfg.AuditSuccessor.Repos = parseStringArray(val)
			case "audit_tags":
				cfg.AuditSuccessor.AuditTags = parseStringArray(val)
			case "clean_verdict_tags":
				cfg.AuditSuccessor.CleanVerdictTags = parseStringArray(val)
			case "window":
				// An unparseable or non-positive window falls through to
				// DefaultAuditSuccessorWindow rather than to zero. Zero would mean
				// "report every merged audit the instant it lands", which is the
				// loudest possible reading of a typo.
				if d, err := time.ParseDuration(unquotedVal); err == nil && d > 0 {
					cfg.AuditSuccessor.Window = d
				}
			}
		case "service":
			switch key {
			case "launcher":
				cfg.Service.Launcher = unquotedVal
			}
		case "reaper":
			switch key {
			case "enabled":
				cfg.Reaper.Enabled = val == "true"
				cfg.reaperEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.Reaper.Interval = d
				}
			case "max_kickstarts":
				if n, err := strconv.Atoi(unquotedVal); err == nil && n > 0 {
					cfg.Reaper.MaxKickstarts = n
				}
			case "jobs":
				cfg.Reaper.Jobs = parseReaperJobs(parseStringArray(val))
			}
		case "reconcile":
			switch key {
			case "mirrors":
				cfg.Reconcile.Mirrors = parseReconcileMirrors(parseStringArray(val))
			}
		case "drift_watch":
			switch key {
			case "enabled":
				cfg.DriftWatch.Enabled = val == "true"
				cfg.driftWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.DriftWatch.Interval = d
				}
			case "self_stale_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.DriftWatch.SelfStaleAfter = d
				}
			case "self_repo":
				cfg.DriftWatch.SelfRepo = unquotedVal
			}
		case "cred_expiry":
			switch key {
			case "enabled":
				cfg.CredExpiry.Enabled = val == "true"
				cfg.credExpiryEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CredExpiry.Interval = d
				}
			case "blind_renotify":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CredExpiry.BlindRenotify = d
				}
			}
		case "ack_watch":
			switch key {
			case "enabled":
				cfg.AckWatch.Enabled = val == "true"
				cfg.ackWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AckWatch.Interval = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AckWatch.RenotifyAfter = d
				}
			case "blackout_renotify":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AckWatch.BlackoutRenotify = d
				}
			case "notify_to":
				cfg.AckWatch.NotifyTo = unquotedVal
			case "escalate_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AckWatch.EscalateAfter = d
				}
			}
		case "conditions":
			switch key {
			case "mail":
				cfg.Conditions.Mail = val == "true"
				cfg.conditionsMailSet = true
			case "out_of_band":
				cfg.Conditions.OutOfBand = val == "true"
				cfg.conditionsOutOfBandSet = true
			case "disable":
				cfg.Conditions.Disable = parseStringArray(val)
				cfg.conditionsDisableSet = true
			}
		case "events":
			switch key {
			case "corr_tag_prefix":
				cfg.Events.CorrTagPrefix = unquotedVal
				cfg.corrTagPrefixSet = true
			case "corr_is_msg_id":
				cfg.Events.CorrIsMsgID = val == "true"
				cfg.corrIsMsgIDSet = true
			}
		case "wake_watch":
			switch key {
			case "enabled":
				cfg.WakeWatch.Enabled = val == "true"
				cfg.wakeWatchEnabledSet = true
			case "coalesce":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WakeWatch.Coalesce = d
				}
			case "recovery_interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WakeWatch.RecoveryInterval = d
				}
			case "renudge_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WakeWatch.RenudgeAfter = d
				}
			case "renudge_every":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WakeWatch.RenudgeEvery = d
				}
			case "max_renudges":
				if n, err := strconv.Atoi(unquotedVal); err == nil {
					cfg.WakeWatch.MaxRenudges = n
				}
			case "lookback":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WakeWatch.Lookback = d
				}
			}
		case "deaf_watch":
			switch key {
			case "enabled":
				cfg.DeafWatch.Enabled = val == "true"
				cfg.deafWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.DeafWatch.Interval = d
				}
			case "hold_down":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.DeafWatch.HoldDown = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.DeafWatch.RenotifyAfter = d
				}
			case "notify_to":
				cfg.DeafWatch.NotifyTo = unquotedVal
			case "escalate_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.DeafWatch.EscalateAfter = d
				}
			}
		case "heart_watch":
			switch key {
			case "enabled":
				cfg.HeartWatch.Enabled = val == "true"
				cfg.heartWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.HeartWatch.Interval = d
				}
			case "stall_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.HeartWatch.StallAfter = d
				}
			case "restart_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.HeartWatch.RestartAfter = d
				}
			case "grace":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.HeartWatch.Grace = d
				}
			case "hold_down":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.HeartWatch.HoldDown = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.HeartWatch.RenotifyAfter = d
				}
			}
		case "crew_reset":
			switch key {
			case "enabled":
				cfg.CrewReset.Enabled = val == "true"
				cfg.crewResetEnabledSet = true
			case "after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CrewReset.After = d
				}
			case "renotice_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CrewReset.RenoticeAfter = d
				}
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CrewReset.Interval = d
				}
			case "exclude":
				cfg.CrewReset.Exclude = parseStringArray(val)
				cfg.crewResetExcludeSet = true
			}
		case "blind_watch":
			switch key {
			case "enabled":
				cfg.BlindWatch.Enabled = val == "true"
				cfg.blindWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.BlindWatch.Interval = d
				}
			case "hold_down":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.BlindWatch.HoldDown = d
				}
			case "stale_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.BlindWatch.StaleAfter = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.BlindWatch.RenotifyAfter = d
				}
			case "mail":
				cfg.BlindWatch.Mail = val == "true"
				cfg.blindWatchMailSet = true
			case "out_of_band":
				cfg.BlindWatch.OutOfBand = val == "true"
				cfg.blindWatchOutOfBandSet = true
			}
		case "absent_watch":
			switch key {
			case "enabled":
				cfg.AbsentWatch.Enabled = val == "true"
				cfg.absentWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AbsentWatch.Interval = d
				}
			case "hold_down":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AbsentWatch.HoldDown = d
				}
			case "dormant_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AbsentWatch.DormantAfter = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AbsentWatch.RenotifyAfter = d
				}
			case "notify_to":
				cfg.AbsentWatch.NotifyTo = unquotedVal
			case "escalate_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.AbsentWatch.EscalateAfter = d
				}
			}
		case "progress_watch":
			switch key {
			case "enabled":
				cfg.ProgressWatch.Enabled = val == "true"
				cfg.progressWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.ProgressWatch.Interval = d
				}
			case "hold_down":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.ProgressWatch.HoldDown = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.ProgressWatch.RenotifyAfter = d
				}
			case "notify_to":
				cfg.ProgressWatch.NotifyTo = unquotedVal
			case "escalate_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.ProgressWatch.EscalateAfter = d
				}
			case "skip_dirs":
				cfg.ProgressWatch.SkipDirs = parseStringArray(val)
				cfg.progressWatchSkipDirsSet = true
			}
		case "first_turn":
			switch key {
			case "enabled":
				cfg.FirstTurn.Enabled = val == "true"
				cfg.firstTurnEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.FirstTurn.Interval = d
				}
			case "grace":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.FirstTurn.Grace = d
				}
			case "notify_to":
				cfg.FirstTurn.NotifyTo = unquotedVal
			}
		case "synth_watch":
			if key == "enabled" {
				cfg.SynthWatch.Enabled = val == "true"
				cfg.synthWatchEnabledSet = true
			}
		case "refusal_watch":
			if key == "enabled" {
				cfg.RefusalWatch.Enabled = val == "true"
				cfg.refusalWatchEnabledSet = true
			}
		case "turn_watch":
			switch key {
			case "enabled":
				cfg.TurnWatch.Enabled = val == "true"
				cfg.turnWatchEnabledSet = true
			case "max_age":
				if d, ok := positiveDuration(unquotedVal); ok {
					cfg.TurnWatch.MaxAge, cfg.TurnWatch.MaxAgeInvalid = d, ""
				} else {
					cfg.TurnWatch.MaxAge, cfg.TurnWatch.MaxAgeInvalid = 0, unquotedVal
				}
			case "hold_down":
				if d, ok := positiveDuration(unquotedVal); ok {
					cfg.TurnWatch.HoldDown, cfg.TurnWatch.HoldDownInvalid = d, ""
				} else {
					cfg.TurnWatch.HoldDown, cfg.TurnWatch.HoldDownInvalid = 0, unquotedVal
				}
			}
		case "wedge_watch":
			switch key {
			case "enabled":
				cfg.WedgeWatch.Enabled = val == "true"
				cfg.wedgeWatchEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WedgeWatch.Interval = d
				}
			case "marker_hold_down":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WedgeWatch.MarkerHoldDown = d
				}
			case "freeze_hold_down":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WedgeWatch.FreezeHoldDown = d
				}
			case "min_uptime":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WedgeWatch.MinUptime = d
				}
			case "ratio":
				if f, err := strconv.ParseFloat(unquotedVal, 64); err == nil {
					cfg.WedgeWatch.Ratio = f
				}
			case "coincidence_window":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WedgeWatch.CoincidenceWindow = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.WedgeWatch.RenotifyAfter = d
				}
			}
		case "midsession_wedge":
			switch key {
			case "enabled":
				cfg.MidSessionWedge.Enabled = val == "true"
				cfg.midSessionWedgeEnabledSet = true
			case "report_only":
				cfg.MidSessionWedge.ReportOnly = val == "true"
				cfg.midSessionWedgeReportOnlySet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.MidSessionWedge.Interval = d
				}
			case "quiescence":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.MidSessionWedge.Quiescence = d
				}
			case "max_attempts":
				if n, err := strconv.Atoi(unquotedVal); err == nil {
					cfg.MidSessionWedge.MaxAttempts = n
				}
			case "notify_to":
				cfg.MidSessionWedge.NotifyTo = unquotedVal
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.MidSessionWedge.RenotifyAfter = d
				}
			}
		case "done_reap":
			switch key {
			case "enabled":
				cfg.DoneReap.Enabled = val == "true"
				cfg.doneReapEnabledSet = true
			case "idle_grace":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.DoneReap.IdleGrace = d
				}
			}
		case "orchestration_resume":
			switch key {
			case "enabled":
				cfg.OrchestrationResume.Enabled = val == "true"
				cfg.orchResumeEnabledSet = true
			case "grace":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.OrchestrationResume.Grace = d
				}
			case "retry":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.OrchestrationResume.Retry = d
				}
			}
		case "gh_teardown":
			switch key {
			case "enabled":
				cfg.GHTeardown.Enabled = val == "true"
				cfg.ghTeardownEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GHTeardown.Interval = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GHTeardown.RenotifyAfter = d
				}
			case "notify_to":
				cfg.GHTeardown.NotifyTo = unquotedVal
			case "escalate_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GHTeardown.EscalateAfter = d
				}
			}
		case "gh_intake":
			switch key {
			case "enabled":
				cfg.GHIntake.Enabled = val == "true"
				cfg.ghIntakeEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GHIntake.Interval = d
				}
			case "grace":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GHIntake.Grace = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GHIntake.RenotifyAfter = d
				}
			case "notify_to":
				cfg.GHIntake.NotifyTo = unquotedVal
			case "escalate_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.GHIntake.EscalateAfter = d
				}
			case "repos":
				cfg.GHIntake.Repos = parseStringArray(val)
			}
		case "carrier_drift":
			switch key {
			case "enabled":
				cfg.CarrierDrift.Enabled = val == "true"
				cfg.carrierDriftEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CarrierDrift.Interval = d
				}
			case "ack_window":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CarrierDrift.AckWindow = d
				}
			case "stage_window":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CarrierDrift.StageWindow = d
				}
			case "closed_grace":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CarrierDrift.ClosedGrace = d
				}
			case "stages":
				cfg.CarrierDrift.Stages = parseStringArray(val)
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CarrierDrift.RenotifyAfter = d
				}
			case "notify_to":
				cfg.CarrierDrift.NotifyTo = unquotedVal
			case "escalate_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.CarrierDrift.EscalateAfter = d
				}
			case "include_shelved":
				cfg.CarrierDrift.IncludeShelved = val == "true"
			}
		case "review_decl":
			switch key {
			case "enabled":
				cfg.ReviewDecl.Enabled = val == "true"
				cfg.reviewDeclEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.ReviewDecl.Interval = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.ReviewDecl.RenotifyAfter = d
				}
			case "notify_to":
				cfg.ReviewDecl.NotifyTo = unquotedVal
			}
		case "prompt_edit":
			switch key {
			case "enabled":
				cfg.PromptEdit.Enabled = val == "true"
				cfg.promptEditEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.PromptEdit.Interval = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.PromptEdit.RenotifyAfter = d
				}
			}
		case "prompt_stale":
			switch key {
			case "enabled":
				cfg.PromptStale.Enabled = val == "true"
				cfg.promptStaleEnabledSet = true
			case "interval":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.PromptStale.Interval = d
				}
			case "renotify_after":
				if d, err := time.ParseDuration(unquotedVal); err == nil {
					cfg.PromptStale.RenotifyAfter = d
				}
			case "ref":
				cfg.PromptStale.Ref = unquotedVal
			case "skip_remote":
				cfg.PromptStale.SkipRemote = val == "true"
				cfg.promptStaleSkipRemoteSet = true
			}
		case "lineage":
			switch key {
			case "prompt_repo":
				if unquotedVal != "" {
					cfg.Lineage.PromptRepo = expandTildePath(unquotedVal)
					cfg.Lineage.PromptDeclared = true
				}
			case "prompt_ref":
				if unquotedVal != "" {
					cfg.Lineage.PromptRef = unquotedVal
					cfg.Lineage.PromptDeclared = true
				}
			case "prompt_subtree":
				if unquotedVal != "" {
					cfg.Lineage.PromptSubtree = unquotedVal
					cfg.Lineage.PromptDeclared = true
				}
			case "runner_repo":
				if unquotedVal != "" {
					cfg.Lineage.RunnerRepo = expandTildePath(unquotedVal)
					cfg.Lineage.RunnerDeclared = true
				}
			case "runner_ref":
				if unquotedVal != "" {
					cfg.Lineage.RunnerRef = unquotedVal
					cfg.Lineage.RunnerDeclared = true
				}
			case "runner_path":
				if unquotedVal != "" {
					cfg.Lineage.RunnerPath = unquotedVal
					cfg.Lineage.RunnerDeclared = true
				}
			}
		case "agents":
			switch key {
			case "autostart":
				cfg.Agents.AutoStart = val == "true"
				cfg.agentsAutoStartSet = true
			case "command":
				cfg.Agents.Command = unquotedVal
			case "provider":
				cfg.Agents.Provider = unquotedVal
			case "coordinator":
				cfg.Agents.Coordinator = unquotedVal
			case "escalation_box":
				cfg.Agents.EscalationBox = unquotedVal
			case "worker":
				cfg.Agents.Worker = unquotedVal
			case "sme":
				cfg.Agents.SME = unquotedVal
			case "wake":
				cfg.Agents.Wake = unquotedVal
			case "extra_path":
				cfg.Agents.ExtraPath = parseStringArray(val)
			case "pi_receipt_hook":
				cfg.Agents.PiReceiptHookOff = val == "false"
			}
		case "agents.crew":
			switch key {
			case "command":
				cfg.Agents.Crew.Command = unquotedVal
			case "provider":
				cfg.Agents.Crew.Provider = unquotedVal
			}
		case "agents.polecat":
			switch key {
			case "command":
				cfg.Agents.Polecat.Command = unquotedVal
			case "provider":
				cfg.Agents.Polecat.Provider = unquotedVal
			}
		}
	}

	return scanner.Err()
}

// unquote strips one matched pair of surrounding TOML string quotes — basic
// ("...") or literal ('...') — from val. Values without a matched pair are
// returned unchanged, so a bare (technically invalid, but historically
// accepted) value like `bind = 127.0.0.1` keeps working, and interior quotes
// are never eaten. This is the regression from mg-a616: `bind = "127.0.0.1"`
// used to keep its quotes and produce an unusable listen address.
func unquote(val string) string {
	if len(val) >= 2 {
		first, last := val[0], val[len(val)-1]
		if first == last && (first == '"' || first == '\'') {
			return val[1 : len(val)-1]
		}
	}
	return val
}

// parseReaperJobs turns raw "<label>|<heartbeat-path>|<period>" entries into
// ReaperJob values. Malformed entries (wrong field count, empty label/path, or
// an unparseable period) are dropped with a log line rather than failing the
// whole config load — a typo in one job should not take the reaper (or pogod)
// down. The flat single-line encoding is deliberate: pogo's config is
// hand-parsed flat TOML with no table-array support (see the [stall_watch]
// note), so a per-field nested block is not available.
func parseReaperJobs(entries []string) []ReaperJob {
	var out []ReaperJob
	for _, e := range entries {
		parts := strings.Split(e, "|")
		if len(parts) != 3 {
			log.Printf("config: [reaper] ignoring malformed job %q (want label|path|period)", e)
			continue
		}
		label := strings.TrimSpace(parts[0])
		path := strings.TrimSpace(parts[1])
		period, err := time.ParseDuration(strings.TrimSpace(parts[2]))
		if label == "" || path == "" || err != nil || period <= 0 {
			log.Printf("config: [reaper] ignoring invalid job %q", e)
			continue
		}
		out = append(out, ReaperJob{Label: label, Heartbeat: path, Period: period})
	}
	return out
}

// parseReconcileMirrors turns raw "<name>|<source>|<target>[|<label>]" entries
// into ReconcileMirror values. The label is optional (three or four fields).
// A leading ~ in source/target is expanded to the home directory so config can
// be written portably. Malformed entries (wrong field count or an empty
// name/source/target) are dropped with a log line rather than failing the whole
// config load — a typo in one mirror should not take reconcile (or pogod) down.
// The flat single-line encoding matches [reaper] jobs: pogo's config is
// hand-parsed flat TOML with no table-array support.
func parseReconcileMirrors(entries []string) []ReconcileMirror {
	var out []ReconcileMirror
	for _, e := range entries {
		parts := strings.Split(e, "|")
		if len(parts) != 3 && len(parts) != 4 {
			log.Printf("config: [reconcile] ignoring malformed mirror %q (want name|source|target[|label])", e)
			continue
		}
		name := strings.TrimSpace(parts[0])
		source := expandTildePath(strings.TrimSpace(parts[1]))
		target := expandTildePath(strings.TrimSpace(parts[2]))
		label := ""
		if len(parts) == 4 {
			label = strings.TrimSpace(parts[3])
		}
		if name == "" || source == "" || target == "" {
			log.Printf("config: [reconcile] ignoring invalid mirror %q", e)
			continue
		}
		out = append(out, ReconcileMirror{Name: name, Source: source, Target: target, Label: label})
	}
	return out
}

// expandTildePath expands a leading ~ to the user's home directory. A bare ~ or
// ~/... only; ~user is left untouched (unsupported). Mirrors the reaper's
// expandHome so config paths are written portably.
func expandTildePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// parseStringArray parses a minimal single-line TOML string array,
// e.g. `["/home/user/dev", "/work"]`, into a slice. Empty/blank entries are
// dropped. This is intentionally simple — it does not handle multi-line arrays.
func parseStringArray(val string) []string {
	val = strings.TrimSpace(val)
	val = strings.TrimPrefix(val, "[")
	val = strings.TrimSuffix(val, "]")
	var out []string
	for _, part := range strings.Split(val, ",") {
		part = strings.TrimSpace(part)
		part = strings.Trim(part, "\"'")
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
