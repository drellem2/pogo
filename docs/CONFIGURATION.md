# Configuring pogo

A map of pogo's customization points — what you can tune, where each setting
lives, and which doc to read for depth. This is a survey, not a reference. For
the guided walkthrough of reshaping pogo for a non-coding workflow, start with
[docs/customizing.md](customizing.md).

## What runs by default

Read this before you upgrade pogod across a long gap. Every section of
`config.toml` that your file does not name runs at the default in this table,
because the effective configuration is **your file plus pogo's defaults**
(see "Where `config.toml` lives" below for how two files layer). The table has
one row per section the parser reads, plus one row per switch inside
`[stall_watch]`. `internal/config/defaults_table_test.go` checks it against
`config.Load()` and against the parser's section and key names, so a section
cannot ship without a row and a row cannot claim a default the code does not
have.

How to read the columns:

- **Key** is the switch, spelled as `config.toml` spells it. `—` means the
  section has no on/off switch.
- **Default** is what you get when your file does not name the key. `on` and
  `off` are the switch's value. `inert` means the section is on in principle
  but does nothing until you give it a list, such as `repos` or `jobs`.
  `—` means there is nothing to switch.
- **Kind** answers the safety question. `observes` means it reads, then
  mails, logs, or emits events, and changes nothing else. `ACTS` means it can
  change something outside its own state files, and the last column names
  the action. `plumbing` means it sets how pogod itself runs, and there is
  nothing to observe or act on.

Two defaults depend on a config file existing at all. A pogod with **no**
config file (a sandbox, CI, a test) does not auto-start the crew, does not
refresh installed prompts, and does not arm the stall watcher. A pogod with any
config file, even an empty one, gets all three. Every other row is the same
with or without a file.

To turn a row off, set its key in your file: `enabled = false` under the
section. For `[dispatch]`, set `max_polecats_per_repo = 0` for the per-repo
cap and `load_gate_fleet_share = 0` for the host load gate.

<!-- defaults-table:begin -->
| Section | Key | Default | Kind | What it does when it fires |
|---|---|---|---|---|
| `[server]` | — | — | plumbing | Sets pogod's listen port and bind address. |
| `[search]` | — | — | plumbing | Sets `index_roots` (directories whose new git repos are registered automatically) and `index_interval` (how often they are scanned). Project index only; file search was removed (mg-14647). |
| `[service]` | — | — | plumbing | Sets which program `pogo service install` writes into the launchd plist or systemd unit (`launcher`; default: pogod on PATH). Read only by the installer and the plist audit, never by pogod. See [Service launcher](#service-launcher). |
| `[heartbeat]` | — | — | plumbing | Sets the tick that drives every watcher below, and the clock-jump threshold. |
| `[agents]` | `autostart` | on | ACTS | Starts every configured crew agent (the coordinator and the PMs) when pogod boots, and again when an orchestration restart runs. Needs a config file. See [Crew auto-start](#crew-auto-start). |
| `[agents.crew]` | — | — | plumbing | Sets the harness command and provider for crew agents. |
| `[agents.polecat]` | — | — | plumbing | Sets the harness command and provider for polecats. |
| `[refinery]` | `enabled` | on | ACTS | Acts only on branches someone ran `pogo refinery submit` for. It runs the gate, merges the branch into its target, pushes the target to `origin`, marks the work item done, stops the merged polecat, and mails the coordinator. See [Refinery / build.sh gates](#refinery--buildsh-gates). |
| `[gitgc]` | `enabled` | on | ACTS | Once at boot, then every `interval`: acts only where no live polecat owns the branch or tree and the work item is done or archived. It force-deletes local `polecat-*` branches (`git branch -D`); a done item's branch must be merged into `main` first, while an archived item's branch is deleted even if it never merged. It removes a registered polecat worktree unless the tree is dirty or holds commits no ref reaches. It removes an orphan directory under `$POGO_HOME/polecats` (one git no longer knows as a worktree) with no dirty check, because there is no index to check against, but keeps and logs one whose top level cannot be read or holds a dot directory that is not a known tool folder, since that may be another version control tool's checkout. With either removal it also deletes the polecat's harness session temp dir (for Claude Code, `${CLAUDE_CODE_TMPDIR:-/tmp}/claude-<uid>/<slug-of-workdir>`, declared by the provider), and it deletes such a dir whose polecat directory is already gone under the same live-and-concluded gate; crew and non-pogo session dirs are never candidates, and the durable transcript store (`~/.claude/projects`) is never touched. Once per pass it also removes the folder a finished `--no-worktree` polecat left in `$POGO_HOME/agents`, under the same live-and-concluded gate, unless the folder holds a git checkout with uncommitted or unpushed work, a checkout it cannot read (any that is not git's counts), or a loose file; crew homes and the shared folders there are never candidates. Once per pass it also cleans the per-session scratch folders of finished workers (for Claude Code, `${CLAUDE_CODE_TMPDIR:-/tmp}/claude-<uid>/s/<digits>`): the session's transcript says whose folder it is, and under the same live-and-concluded gate it removes git checkouts with no uncommitted or unpushed work, directories labelled as build output by a `CACHEDIR.TAG`, and a folder with nothing left in it. Loose files stay; a folder with no known owner, and a checkout that holds work or cannot be read, are kept and logged; crew agents' folders and other sessions' are never candidates. It keeps anything it cannot classify. It mails the coordinator when a sweep fails. Code: `internal/gitgc`. |
| `[stall_watch]` | `enabled` | on | ACTS | Types a nudge into the coordinator's terminal when its unclaimed work or unread mail passes a threshold. The same switch drives the nudges about an available item a live worker is already on, an item whose work sits uncommitted in a retained worktree, and an item whose work is pushed but not merged. If the terminal is busy, it mails instead. Needs a config file. See [Stall watcher](#stall-watcher). |
| `[stall_watch]` | `priority_wake_enabled` | on | ACTS | Sends the same nudge sooner for a high-priority available item. See [Priority wake](#priority-wake). |
| `[stall_watch]` | `blocked_reminder_enabled` | on | ACTS | Nudges, or mails, the agent named in a `blocked:<agent>` assignee that a decision is owed. The notices stop at a cap. Silent for a block that agent set on itself, and for an item tagged `waiting-on-purpose` (`blocked_reminder_waiver_tags`). `false` is an alias for muting `stall_watch.blocked_reminder`: the check still runs and records its events, and only the nudge is withheld. See [Muting an alert](#muting-an-alert-alertsname-mute). |
| `[stall_watch]` | `indefinite_hold_report_enabled` | on | ACTS | Types a read-only digest of holds that nothing scheduled will ever release into the coordinator's terminal, through the same nudge channel as the rows above. If the terminal is busy, it mails instead. It releases nothing. See [A hold with no driver is invisible](#a-hold-with-no-driver-is-invisible). |
| `[dispatch]` | `max_polecats_per_repo` | on | ACTS | Refuses to spawn a worker into a repo that already has 3 live workers. While the refinery holds a merge request for that repo, it holds back 1 of the 3 slots. Default `max_polecats_per_repo = 3`; `0` turns it off. See [Dispatch cap](#dispatch-cap--how-many-workers-may-enter-one-repository). |
| `[dispatch]` | `load_gate_fleet_share` | on | ACTS | Refuses to spawn any worker while the fleet holds 50% or more of this host's cores. Non-fleet CPU is not counted. Default `load_gate_fleet_share = 0.50`; `0` turns it off. See [Host load gate](#host-load-gate--load_gate_fleet_share). |
| `[dispatch_pairing]` | `repos` | inert | ACTS | Once you list `repos`, it refuses to dispatch an item in those repos until its paired item is filed. See [Dispatch pairing](#dispatch-pairing--items-that-owe-a-paired-work-item). |
| `[audit_successor]` | `repos` | inert | observes | Once you list `repos`, `pogo doctor` warns about merged audits that no successor answered. It runs only inside `pogo doctor`, never in pogod, and it never refuses. See [Audit successors](#audit-successors--merged-audits-that-nothing-answered). |
| `[reaper]` | `enabled` | on | ACTS | Inert until you list `jobs`. It runs `launchctl kickstart` on a declared launchd job whose heartbeat file has gone stale, and after `max_kickstarts` tries it mails the coordinator (`[agents] coordinator`, `mayor` by default) and the [escalation box](#the-escalation-mailbox) (`human` by default). See [Heartbeat reaper](#heartbeat-reaper-tier-1). |
| `[reconcile]` | `mirrors` | inert | observes | Declares host mirrors. pogod never reconciles them. `[drift_watch]` reads the list, and `pogo service reconcile` copies files only when you run it. See [Host reconcile + drift check](#host-reconcile--drift-check). |
| `[drift_watch]` | `enabled` | on | observes | Mails when a mirrored host artifact drifts from its source, when the running pogod is behind, or when the nightly deploy did not fire. It never reconciles. |
| `[cred_expiry]` | `enabled` | on | observes | Mails before the fleet's harness credential expires. It never re-mints. See [The credential-expiry warner](#the-credential-expiry-warner). |
| `[gh_teardown]` | `enabled` | on | observes | Mails when a done gh-issue carrier's GitHub issue is still open. It never closes or comments. See [The gh-issue teardown detector](#the-gh-issue-teardown-detector). |
| `[gh_intake]` | `enabled` | on | observes | Mails when an open GitHub issue has no carrier work item. It never files an item or comments. See [The gh-issue intake detector](#the-gh-issue-intake-detector). |
| `[carrier_drift]` | `enabled` | on | observes | Mails when a live carrier's GitHub issue has moved on without it. It never comments, closes, or edits. Code: `internal/carrierdrift`. |
| `[review_decl]` | `enabled` | on | observes | Mails when a work item is missing its `reviews:` declaration. It never writes one. Code: `internal/reviewdecl`. |
| `[prompt_edit]` | `enabled` | on | observes | Mails when an installed prompt was hand-edited after install. It never rewrites the prompt. Code: `internal/promptedit`. |
| `[prompt_stale]` | `enabled` | on | observes | Mails when the installed prompts differ from the reference corpus. It never reinstalls, and it sends no mail when the reference may not be the corpus's upstream (see [Lineage](#lineage--naming-your-configurations-upstream)). Code: `internal/promptstale`. |
| `[lineage]` | — | — | plumbing | Names the upstream of this host's prompt corpus (`prompt_repo`, `prompt_ref`, `prompt_subtree`) for `pogo check-staleness` and `[prompt_stale]`, and of its deploy runner (`runner_repo`, `runner_ref`, `runner_path`) for the payload audit, `pogo service install-deploy` and the nightly's runner self-refresh. With no block they use drellem2/pogo's defaults and hedge their verdict. See [Lineage](#lineage--naming-your-configurations-upstream). |
| `[ack_watch]` | `enabled` | on | observes | Mails when an agent completes too few of its scheduled fires. See [ack-watch](#the-scheduler-completion-deficit-detector-ack-watch). |
| `[deaf_watch]` | `enabled` | on | observes | Mails when a running agent has no mail loop that could wake it. See [deaf-watch](#the-missing-mail-loop-announcer-deaf-watch). |
| `[conditions]` | `mail` | on | observes | Mails the coordinator when one of pogod's own conditions appears, such as a scheduler that did not load, an agent that failed to start or restart, or an unwritable heartbeat. `off` stops all condition mail. The conditions are still recorded in events.log as `notified=false`, `reason=mail_disabled`, and for most of them that is then the only reader. See [pogod's own conditions](#pogods-own-conditions-conditions). |
| `[conditions]` | `out_of_band` | on | observes | `off`: no mail from this watcher to [agents] escalation_box; the coordinator and events.log are unchanged. See [pogod's own conditions](#pogods-own-conditions-conditions). |
| `[conditions]` | `disable` | inert | observes | Lists conditions by id whose mail is off, for example `["scheduler_load_failed", "autostart_failed"]`. A disabled condition has no reader but events.log. See [pogod's own conditions](#pogods-own-conditions-conditions). |
| `[wake_watch]` | `enabled` | on | ACTS | Types a pointer of at most 100 characters into an agent's terminal when mail or an assignment arrives for it, re-points work left unconsumed and then mails `mayor`, and mails the sender and `mayor` when mail goes to an agent that is not running. For a polecat the pointer is the only wake: pogod registers no mail-check timer for it. See [wake-watch](#the-pointer-waker-wake-watch). Code: `internal/wakewatch`. |
| `[events]` | `corr_tag_prefix` | on | observes | Copies a work item's correlation id onto its worker's lifecycle events. When the item carries a tag `<prefix><value>` (default prefix `mail:`, first match wins), pogod adds `details.corr = <value>` to `agent_spawn_requested`, `agent_spawned`, `agent_stopped`, `agent_crashed` and `agent_restarted`, and, while `corr_is_msg_id` is on, `wake_pointer_sent` carries `corr` equal to its `msg_id`. `""` turns it off and no event carries `corr`. See [Event correlation](#event-correlation-events-corr_tag_prefix). |
| `[events]` | `corr_is_msg_id` | on | observes | States that the values of tags under `corr_tag_prefix` are mail MSG-IDs, so `wake_pointer_sent` may carry `corr` equal to its `msg_id`. A config layer that sets `corr_tag_prefix` without also setting this key turns it off. Off: the pointer carries no `corr`; worker events are unchanged. See [Event correlation](#event-correlation-events-corr_tag_prefix). |
| `[heart_watch]` | `enabled` | on | observes | Mails when a crew heartbeat goes stale. `restart_after` is a threshold in the notice; heart-watch restarts nothing. See [heart-watch](#who-reads-the-crew-heartbeat-when-the-coordinator-is-dark-heart-watch). |
| `[crew_reset]` | `enabled` | on | ACTS | Mails a crew agent whose session has run 4h, asking it to write a handoff note at its next safe point and run `pogo agent stop` on itself, so restart_on_crash brings it back in a fresh session. It asks at most twice per session and stops nothing itself. See [crew-reset](#crew-context-reset-crew-reset). Code: `internal/crewreset`. |
| `[blind_watch]` | `enabled` | on | observes | Mails when wedge-watch keeps declining to judge an agent. See [blind-watch](#who-reads-a-detector-that-says-it-cannot-answer-blind-watch). |
| `[blind_watch]` | `mail` | on | observes | `off` stops all blind-watch mail. Sampling continues, and the findings are still recorded in events.log as `notified=false`, `reason=mail_disabled`, which is then their only reader. See [blind-watch](#who-reads-a-detector-that-says-it-cannot-answer-blind-watch). |
| `[blind_watch]` | `out_of_band` | on | observes | `off`: no mail from this watcher to [agents] escalation_box; the coordinator and events.log are unchanged. See [blind-watch](#who-reads-a-detector-that-says-it-cannot-answer-blind-watch). |
| `[absent_watch]` | `enabled` | on | observes | Mails when a configured agent is missing from the registry. It never starts the agent. See [absent-watch](#the-absent-agent-announcer-absent-watch). |
| `[progress_watch]` | `enabled` | on | observes | Mails when the fleet is landing no work. See [progress-watch](#is-the-fleet-getting-anything-done-progress-watch). |
| `[first_turn]` | `enabled` | on | observes | Mails when an agent never completes its first turn. See [first-turn](#the-first-completed-turn-floor-first-turn). |
| `[synth_watch]` | `enabled` | on | observes | Pages `human` when an agent's turns fail synthetically. `off` stops only the page. The respawn suppression that stops pogod restarting such an agent stays on, and has no key. See [Switching off synthwatch, refusal-watch and turn-watch](#switching-off-synthwatch-refusal-watch-and-turn-watch). |
| `[refusal_watch]` | `enabled` | on | observes | Mails on a run of consecutive refused turns. It never restarts or nudges. |
| `[turn_watch]` | `enabled` | on | observes | Mails when agents stop completing turns (the fleet-down floor). `max_age` (3h) and `hold_down` (30m) set how soon; see [Switching off synthwatch, refusal-watch and turn-watch](#switching-off-synthwatch-refusal-watch-and-turn-watch). |
| `[wedge_watch]` | `enabled` | on | observes | Emits events for agents parked at a dead-end prompt or with a frozen work counter. It sends no mail. See [wedge-watch](#the-wedged-agent-detector-wedge-watch). |
| `[midsession_wedge]` | `enabled` | on | ACTS | Types a bare Return into an agent whose composer holds an unsubmitted message. The attempts are bounded, and when they run out it mails the coordinator. At a dialog, an empty composer or a screen it does not recognise it types nothing and mails. `report_only = true` withholds the Return. See [mid-session wedge](#the-mid-session-wedge-detector-midsession_wedge). |
| `[done_reap]` | `enabled` | on | ACTS | Stops a polecat whose work item is done, or parked at `stage: gated`, once its terminal has been quiet for `idle_grace` — or, for a done item, 10m after it was first seen done. See [done-reap](#the-done-item-polecat-reaper-done-reap). |
| `[orchestration_resume]` | `enabled` | on | ACTS | Restarts the whole fleet when orchestration was stopped and nothing resumed it within `grace`, then mails the coordinator. See [Orchestration resume deadline](#orchestration-resume-deadline). |
<!-- defaults-table:end -->

### Acting behaviours that deliberately have no key

These run whatever your `config.toml` says. None of them has an on/off
switch, and that is deliberate.

- **Crew restart on crash.** pogod respawns a crew agent that exits
  unexpectedly. The switch is `restart_on_crash` in that agent's prompt
  frontmatter, not in `config.toml`. pogod suppresses the respawn when
  synthwatch finds the agent is failing every turn.
- **Worktree cleanup on polecat exit.** On every polecat exit, normal or
  forced, pogod removes the polecat's worktree. It keeps a worktree that is
  dirty, holds commits no ref reaches, or cannot be checked.
- **Harness dialogs.** At spawn, pogod accepts the harness's workspace-trust
  dialog. For an agent's whole life, it dismisses the rating dialog and the
  rate-limit-options modal with their menu keystrokes.
- **Kickoff re-delivery.** After a spawn, if the agent shows no sign that it
  started, pogod re-sends a bare Return so a kickoff stuck in the input buffer
  is submitted.
- **Scheduler fires.** pogod types each `pogo schedule` entry into its target
  agent's terminal when it comes due. It fires only entries that someone
  registered.
- **Prompt refresh at boot.** When a config file exists, pogod rewrites
  installed prompts under `$POGO_HOME/agents/` that are behind the binary's
  embedded copies. It declines a prompt that has local edits, and mails about
  it.
- **Dispatch-time gates.** A spawn is refused when its item is assigned to
  `human` or `parked`, is at `stage: gated`, or has already merged. pogod
  claims the work item at spawn.
- **Condition notices.** pogod mails the coordinator about its own faults
  (a failed git GC sweep, a failed prompt refresh, a failed restart, and
  others), and queues a terminal wake when the coordinator needs one.

## PM TOMLs

Per-product-manager config lives in `~/.pogo/agents/pm/<name>.toml` —
`repos`, `tags_any`, and `sources` define what a PM owns and scans during a
sweep. A PM crew prompt (`crew/pm-<name>.md`) composes by extending the shared
`pm-template` *with* its TOML (see the synthesis pattern below). To add one,
drop a new `<name>.toml` and a matching `crew/pm-<name>.md` stub.
See [docs/prompt-customization.md](prompt-customization.md).

`sources` is the per-PM extension point: entries there are scanned *in addition
to* the baseline in `pm-template.md`, and the list is the source of truth — a
source in the list is scanned, one that is not is skipped. One entry has a spec
of its own, because it closes a gap the baseline cannot see: `"open-prs"`, the
open-PR pass — see [docs/pm-open-pr-pass.md](pm-open-pr-pass.md).

## Prompt templates

Agent behavior is defined by prompt files under `internal/agent/prompts/` —
`mayor.md` (the coordinator), `crew/doctor.md`, `pm/pm-template.md`, and the
`templates/polecat.md` / `templates/polecat-qa.md` /
`templates/polecat-build-pr.md` / `templates/polecat-triage.md` /
`templates/polecat-review.md` / `templates/polecat-architect.md` templates for polecats
(disposable worker agents); installed copies live in `~/.pogo/agents/`. The `extends <template> with config <toml>`
directive synthesizes a crew prompt from a base plus a TOML. See
[docs/prompt-customization.md](prompt-customization.md) and [PROMPT_GUIDELINES.md](PROMPT_GUIDELINES.md).

## Lineage — naming your configuration's upstream

`pogo check-staleness` and pogod's `[prompt_stale]` sweep compare the installed
prompts in `~/.pogo/agents` against a corpus in git. By default that corpus is
drellem2/pogo's: `~/.pogo/deploy-src` at `origin/main`, under
`internal/agent/prompts`. If your `~/.pogo` comes from an org template, that is
the wrong upstream. Your current prompts differ from drellem2/pogo's because your
org customized them, not because they are out of date. Declare the real upstream:

```toml
[lineage]
prompt_repo    = "~/src/org-dotpogo"   # a git checkout; ~ is expanded
prompt_ref     = "origin/main"
prompt_subtree = "agents"              # where the corpus lives in that repo
```

| Key | Default | Meaning |
|-----|---------|---------|
| `prompt_repo` | `~/.pogo/deploy-src` (else, for the CLI only, the working directory) | Git repo holding the corpus. If it is not a checkout, pogod disarms the sweep and does not fall back to the default. |
| `prompt_ref` | `[prompt_stale] ref`, else `origin/main` | Ref inside the repo. `[prompt_stale] ref` still works when no lineage ref is set. |
| `prompt_subtree` | `internal/agent/prompts` | Corpus root inside the repo. Its layout must mirror `~/.pogo/agents`. |

Setting any of the three keys **declares** the lineage. `--ref` alone does not.
On the command line, `--repo`, `--ref` and `--subtree` override the block, and
an explicit `--repo` or `--subtree` counts as a declaration for that run.

**Without a declaration the verdict is hedged.** The check compares hashes, so it
can tell that two files differ but not which one is newer. If prompts differ
*and* the installed tree has files the reference does not ship, the report says
the reference may not be this corpus's upstream. In that case it prescribes no
install, and pogod's sweep logs the result instead of mailing it. On a host that
really does track drellem2/pogo, those extra files are usually local stubs.
Declaring the default reference explicitly
(`prompt_subtree = "internal/agent/prompts"`) removes the hedge.

### The deploy runner

`pogo service install-deploy` copies drellem2/pogo's
`scripts/launchd/pogo-deploy.sh` to `~/.pogo/bin/pogo-deploy.sh`, and the nightly
refreshes that copy from `~/.pogo/deploy-src`. If your runner comes from an org
template instead, declare where it lives:

```toml
[lineage]
runner_repo = "~/src/org-dotpogo"    # a git checkout; ~ is expanded
runner_ref  = "origin/main"
runner_path = "bin/pogo-deploy.sh"   # the runner's path in that repo
```

| Key | Default | Meaning |
|-----|---------|---------|
| `runner_repo` | `~/.pogo/deploy-src` | Git repo holding the runner. |
| `runner_ref` | `origin/main` | Ref inside the repo. It does not inherit `prompt_ref`. |
| `runner_path` | `scripts/launchd/pogo-deploy.sh` | The runner's path inside the repo. |

Setting any of the three keys **declares** the runner lineage. The prompt keys
and the runner keys are separate, so a host can take its prompts from an org
repo and still run drellem2/pogo's runner. A declaration changes three things:

- The payload audit (`pogo doctor --check`, `pogo check-activation`) compares
  the installed runner against `<runner_repo>@<runner_ref>:<runner_path>` rather
  than this build's copy. It reads the ref as it stands and does not fetch.
- If the declared repo's `origin` is not drellem2/pogo (or cannot be read),
  `pogo service install-deploy` refuses to replace an installed runner that
  differs from this build's copy. Pass `--force` to replace it anyway; the
  previous copy is kept as `pogo-deploy.sh.prev`.
- In the same case, the nightly's runner self-refresh logs
  `runner: not-checked reason=lineage` and leaves the runner alone.

**Without a declaration** the payload audit still compares against this build's
copy and still reports a difference, but it no longer tells you to run
`install-deploy`: the difference may be an older install, or a runner from
another upstream. The plist audit does the same for any job whose
`ProgramArguments` differs from what this build renders: it says which program
the job runs and what the installer would replace it with, and gives no command.

## Where `config.toml` lives, and how the two files combine

pogo reads up to two config files and **layers them key by key**, lowest
precedence first:

1. `~/.config/pogo/config.toml` (or `$XDG_CONFIG_HOME/pogo/config.toml`)
2. `$POGO_HOME/config.toml` — only when `POGO_HOME` is set

A key set in the `POGO_HOME` file overrides the same key in the XDG file. Every
key it does *not* set keeps the XDG file's value. So a `$POGO_HOME/config.toml`
holding nothing but `[server] port = 10001` changes the port and nothing else.

This used to be whole-file precedence: whichever file existed at the higher
layer was the *only* file read. That made `$POGO_HOME/config.toml` a trapdoor —
anything that created a partial one silently dropped every key the user's real
config carried, including the `[agents]` role pin the migration guard writes
there (below). Layering closes it (mg-cf9e).

Two consequences worth knowing:

- **Writes still go to one file.** `pogo install`'s role pin writes to
  `$POGO_HOME/config.toml` when it exists, otherwise the XDG file. It skips any
  role key already set in *either* layer, so pinning never overrides a value you
  set in the other file.
- **`Config.Sources`** lists the files that were actually read, in precedence
  order; `Config.Source` is the highest-precedence one. A daemon with neither
  file has an empty `Source` and does not auto-start crew (mg-3dc3).

Environment variables (`POGO_PORT`, `POGO_AGENT_COMMAND`, `POGO_AGENT_PROVIDER`,
`POGO_EXTRA_PATH`, `POGO_AGENT_AUTOSTART`, …) override both files.

## Listen address and the unauthenticated-bind opt-in

pogod listens on `127.0.0.1:10000` by default. Set the address with
`[server] bind` / `port`, the `POGO_BIND` / `POGO_PORT` environment variables, or
the `--bind` / `--port` flags (flags win).

pogod's HTTP API has **no authentication**, and it can spawn agents, so anyone
who can reach the port can run commands as the pogod user. Its trust model is
loopback. pogod therefore **refuses to start** when the bind address is not
loopback, which includes `0.0.0.0`, `::`, an empty bind, a LAN address, or a
hostname that does not resolve only to loopback. It exits non-zero with a
message naming the opt-in:

```
POGO_ALLOW_UNAUTHENTICATED_BIND=1
```

With the opt-in set (`1`, `true`, `yes` or `on`), pogod listens on the address
and logs a `WARNING: serving an UNAUTHENTICATED API` line at every start. Set it
only when something in front of pogod, such as a gateway, an authenticating
proxy, or a private network, controls who can reach the port. The shipped
`Dockerfile` binds `0.0.0.0` but does not set the opt-in, so a container
started without `-e POGO_ALLOW_UNAUTHENTICATED_BIND=1` exits at startup.

## Coordinator name

The coordinator role is called "mayor" by default, but the name is policy, not
mechanism — rename it with:

```toml
[agents]
coordinator = "boss"   # default "mayor"
```

**A running coordinator is never renamed.** Whatever config resolves to, if a
coordinator process is currently running under a different name, pogo refuses the
rename, keeps the running name, and logs the refusal. Stop the coordinator first
if the rename is intended:

```
pogo agent stop mayor     # then edit [agents] coordinator, then start it again
```

The refusal is what keeps a config mishap from being fatal. The coordinator's
name is load-bearing — it is the agent's `mg` mailbox, its `mail-check-<name>`
schedule id, the name the stall watcher arms on, the address the refinery mails
merge results to, and the name pogod auto-starts. Renaming it out from under a
live process orphans all of that. Before the guard, the only thing preventing it
was the pinned config key below; now a lost pin leaves the wrong name in a file
that the next resolve overrides from the live process.

Mechanically: the agent registry writes `$POGO_HOME/coordinator.json` (name +
pid) when it spawns the coordinator and removes it when the process exits. A
record whose pid no longer answers signal 0 counts as "not running", so a
coordinator that stopped — or one whose pogod was `SIGKILL`ed — never freezes the
name permanently. Source of truth: `internal/config/coordinator.go` (mg-cf9e).

The configured name decides the coordinator's agent name (and therefore its
`mg` (the task-store CLI) mailbox, its `mail-check-<name>` schedule id, and
where pogod's refinery (the merge queue) and stall watcher address their
mail/nudges), and what the shipped prompts call the
role: prompt files reference the coordinator via `{{.Coordinator}}` (and
`{{.CoordinatorTitle}}` for headings), resolved at prompt-synthesis time.
Polecat templates resolve it through the same text/template pass as `{{.Id}}`;
static prompts (mayor.md, crew, pm-template) get a plain string substitution,
so user prompts containing other `{{` sequences are untouched. Two things stay
fixed regardless of the name: the prompt file path `~/.pogo/agents/mayor.md`,
and the `"mayor"` category label in `pogo agent prompt list --json`.

**Watcher `notify_to` defaults follow the name.** Every watcher whose findings
default to the coordinator — `[gh_teardown]`, `[gh_intake]`, `[carrier_drift]`,
`[review_decl]`, `[ack_watch]`, `[deaf_watch]`, `[absent_watch]`,
`[progress_watch]`, `[first_turn]` and `[midsession_wedge]` — resolves an
unset `notify_to` to the configured coordinator, so a renamed coordinator is
mailed rather than a `mayor` box nobody reads. An explicitly set `notify_to`
always wins. The `notify_to = "mayor"` lines in the examples below show the
value on an unrenamed install (mg-152d1).

**Naming the coordinator after a crew agent shadows that crew prompt.** A name
is one address, so `coordinator = "doctor"` makes `doctor` the coordinator, and
`~/.pogo/agents/crew/doctor.md` is then unreachable — nothing can start it. The
collision is not silent: prompt resolution logs which crew prompt the
coordinator name shadowed and which file won, so the fix (rename the crew
prompt, or pick a coordinator name no crew prompt uses) is in the log rather
than left to be discovered. If `~/.pogo/agents/mayor.md` is absent, the
coordinator falls through to `crew/<name>.md` rather than failing on a path
nobody configured, and a lookup that finds nothing names every path it tried
(mg-4469).

## Worker name

The worker role (the disposable per-task agents) is called "pogocat" by default.
Like the coordinator name it is policy, not mechanism — rename the display name
with:

```toml
[agents]
worker = "critter"   # default "pogocat"
```

**This is a display-only knob, and that is the important difference from the
coordinator.** The coordinator name IS an address — it decides a mailbox,
schedule ids, and prompt-file paths — so renaming it moves real routing. A
worker is never addressed by its role word: every polecat is reached by its bare
agent name (e.g. `30d5`), so the configured `worker` name feeds **only prose** —
prompt files reference it via `{{.Worker}}` (and `{{.WorkerTitle}}` for
headings), resolved at prompt-synthesis time the same way `{{.Coordinator}}` is.

Renaming the worker changes what the prompts *call* the role and nothing else.
Five load-bearing identifiers stay frozen at `polecat` regardless of the display
name (a rename touching any of them would orphan on-disk state or break a
cross-tool contract):

| Identifier | Value | Why frozen |
|---|---|---|
| Branch prefix (`gitgc.BranchPrefix`) | `polecat-` | GC, stranded-work, the live-owner gate, the dispatch cap and verdictwatch all match branches by this prefix |
| Polecats dir (`gitgc.DefaultPolecatsDir`) | `~/.pogo/polecats` | orphan-sweep reads the dir back from disk |
| Agent-type key (`agent.TypePolecat`) | `polecat` | written to `POGO_AGENT_TYPE`; matched by reap/park/gitgc/config lookups |
| Event-log actor prefix | `cat-<name>` | persisted actor identity; `classify.go` parses it back |
| Role env var | `POGO_ROLE=polecat` | cross-tool contract consumed by `mg prime` / role detection |

**The `polecat-` branch prefix is frozen on purpose, not left over.** It is the
one identifier every reader of a polecat's work agrees on: the gc sweep, the
stranded-work guards, the live-owner gate, the per-repo dispatch cap and
verdictwatch each find a polecat's branch by this prefix. A configurable prefix
would have to reach every one of them, and a reader that is missed does not
fail loudly — it stops seeing the branch, which silently orphans the work or
lets gc delete it. Renaming `worker` therefore never changes branch names.

For a role-neutral spelling at the CLI, `pogo agent spawn-worker` is an alias
for `pogo agent spawn-polecat`. The alias is static — it does not follow the
`worker` name — and `spawn-polecat` remains the primary name.

The `[agents.polecat]` config sub-table key (for per-worker provider overrides)
is likewise a frozen identifier, not a display name — it stays `polecat` even if
you rename the display. And `--type polecat` on the CLI keeps naming the frozen
accepted value: the flag documents an identifier, not the display role, so it is
deliberately *not* driven by the `worker` name.

## The product SME

The gh-issue triage workflow has a consult step: before a triage worker
finalizes its recommendation, it mails the draft to a product subject-matter
expert and waits for a reply. That SME is named here, and **there is no default
name**:

```toml
[agents]
sme = "pm-yourproject"   # default "" — no SME, consult step omitted
```

Unset is the shipped state and it means the consult does not happen: the triage
prompt renders without the step, and the recommendation packet reports
`"sme_consulted": false`. That is a stated absence, not a skipped obligation.

**Why there is no fallback name.** `sme` is a mail target, and mail is where a
wrong name hides. `mg mail send` creates a maildir for an unrecognized recipient
rather than refusing, so a consult addressed to an agent that does not exist
succeeds, is never read, and cannot be told apart from one that was answered.
This setting once *was* a hard-coded `pm-pogo` inside the shipped prompt
(mg-f04b) — one deployment's PM — so every other install's triage worker mailed
that void and then held for two hours waiting for the reply. An empty default
cannot make that mistake; a guessed one can only make it quietly.

## The escalation mailbox

Four watchers — `ackwatch`, `deafwatch`, `ghintake`, `ghteardown` — first mail a
fleet agent, and then, once a finding has persisted long enough that the fleet
has demonstrably not cleared it, **also** mail a box where a person will see it.
That second recipient is named here:

```toml
[agents]
escalation_box = "operator"   # default "human"
```

The default is `human` — the same box the whole fleet already writes — so an
install that has never heard of this setting escalates exactly where it always
did. **Most deployments should leave it alone.**

**pogo ships NO reader for `human`.** Nothing in this repo polls that box or
turns its mail into a notification: on this project's own host that is done by
out-of-process launchd jobs (the pogo-reminders deadman/notifier), which a fresh
install does not have. So on a fresh install every escalation below lands in a
box nobody reads, until either this setting names a box a person actually reads
or a reader (a notifier, or a relay agent) runs on `human` (drellem2/pogo#148).

Six senders address this box **directly**, with no fleet agent first, because
in the states they report the coordinator is a casualty or cannot act:
`synthwatch` (agents failing turns), the fleet usage-limit coordinator (its
episode-start and episode-cleared mails), `driftwatch` (mirror drift, a stale
running revision, a nightly that did not fire), `credexpiry` (a credential
approaching expiry, or unreadable), the consecutive-refusal alarm
(`refusalwatch`) and the tier-1 heartbeat reaper's give-up mail (sent alongside
the `[agents] coordinator`, once only if this box is the coordinator). They used
to hard-code `human` (and the reaper `mayor`); they now follow this setting like
everything else.

**pogod registers this box, and the coordinator's, each time it boots**
(mg-d2342), because mg refuses mail to a name it has never seen and a fresh
install has no mailboxes. Mail already in a box is not touched. It also means a
mistyped `escalation_box` becomes a real mailbox that nobody reads, so check the
name with `pogo config get agents.escalation_box`. A value that is not a valid
agent name is not registered; pogod logs it and mail to it stays refused.

The same box is also copied, immediately and with no age gate, on every alarm
whose trigger means **pogod is unhealthy or the coordinator is down** (mg-875d):
pogod's own conditions for a scheduler that did not load, a coordinator that
failed to auto-start or restart, an unwritable heartbeat, a log that is not
being written, and orchestration left stopped; `firstturn` when the dark agent
is its own addressee; and `midsessionwedge` when the wedged agent is. Addressed
to the coordinator alone, each of those is a circular route. See
`docs/investigations/alarm-routing-audit-2026-09-26.md`. For pogod's own
conditions, `[conditions] out_of_band = false` withholds that copy without
moving this box for anything else (see
[pogod's own conditions](#pogods-own-conditions-conditions)).

**When to change it: you have put a RELAY in front of `human`.** pogo supports a
*representative* pattern (designed in mg-b17b, built in mg-65d2) in which a crew
agent owns `human` as its inbox, reads it, and rewrites what matters into a
separate terminal box that the desktop notifier polls. The point of that
inversion is that it moves two READERS instead of twenty-one writers: every
`mg mail send human` in the fleet — and every one that does not exist yet —
stays correct, and no prompt or watcher needs re-pointing.

Escalation is the one exception, and it is not a matter of taste. Once a
representative owns `human`, an escalation reading *"the representative is deaf"*
is delivered into the inbox of the agent it is reporting as unable to read its
inbox. The bypass has to be **structural** rather than a timeout, because a
wedged relay noticing anything is precisely what cannot be relied on. Set this
to the relay's OUTPUT box and the loop cannot form.

**Point it at a terminal box** — one no agent reads as its inbox. Nothing
validates that; a mailbox is created on first delivery, so a name that is merely
plausible is delivered to, filed, and never read, and no instrument tells that
apart from a working channel (mg-f04b).

**It is one setting and not four.** "Which box does a person actually read" is a
fact about the deployment, not a per-watcher preference, and four knobs that must
agree are four knobs that can disagree — mg-b201 is the incident where three
artifacts declaring one schedule drifted apart. `pogod` resolves the value once
at startup and hands the same string to every watcher that escalates and to the
six direct senders above; the log line for each escalating watcher prints its
`escalate_to=` so the running value is observable without reading config.

Note that a watcher drops the second recipient when it equals the first, so
setting this to a watcher's `notify_to` disables that watcher's escalation
rather than double-sending it.

**The nightly deploy follows it too, out of process.**
`scripts/launchd/pogo-deploy.sh` is not part of pogod and bounces it, so it
cannot ask the daemon. It reads `[agents] coordinator` and this setting through
`pogo config get agents.coordinator` / `pogo config get agents.escalation_box`,
which resolve the config files in-process — with pogod's defaults — and answer
while pogod is down. Its alerts go to the coordinator (or
`POGO_DEPLOY_ALERT_TO`) and always copy this box (or
`POGO_DEPLOY_ESCALATION_BOX`), once if they are the same. **Every failure of
that read falls back to `mayor` / `human`** — a missing or older `pogo` CLI
(including the first night after upgrading, before the deploy has installed one
with `config get`), a timeout, or output that is not a mailbox name — and the
run log says which, because a nightly alert that cannot be delivered is worse
than a mis-routed one.

## Alerts — listing every mail pogod sends (`pogo alerts`)

Every mail pogod sends on its own initiative — a watcher's finding, a refinery
verdict, a stranded-work notice — is an **alert** with a stable name,
`<family>.<kind>` (for example `ack_watch.finding`, `refinery.merge_failed`,
`condition.out_of_band`). The names are declared once, in `internal/alerts`,
and every send goes through that package; a build that adds a send around it
fails its tests.

**Nudges are alerts too.** Text pogod types into an agent's terminal to tell it
something is muted, routed and listed under the same names, with `VIA` (`channel`
in `--json`) reading `nudge`:

| Nudge | Default recipient |
|-------|-------------------|
| `stall_watch.unclaimed_items`, `.priority_wake`, `.unread_mail`, `.indefinite_hold`, `.worked_unclaimed`, `.preserved_worktree`, `.stranded_push`, `.orphaned_claim` | the agent `[stall_watch] agent` watches (the coordinator by default) |
| `stall_watch.blocked_reminder` | the agent an item is blocked on |
| `condition.wake` | the condition's addressee, woken to read the notice |
| `crew_reset.pointer` | the crew agent (sent only when wake-watch is off) |

A stall-watch nudge that cannot be typed is mailed instead as
`stall_watch.mail_fallback`, a separate alert. Nudges that only deliver
something else are **not** alerts: wake-watch's mail-arrival pointers
(`wake_watch.pointer` — the mail is the message), the kickoff prompt and its
re-sent Enter (`agent.kickoff`), the mid-session-wedge submit
(`mid_session_wedge.submit`), scheduler deliveries by nudge
(`scheduler.nudge_delivery`) and an operator's own `pogo nudge`
(`operator.nudge`). `pogo alerts --all` lists them as delivery mechanics
(`CLASS` `delivery`, marked `(delivery)` beside the name); they cannot be muted
or routed, and an `[alerts]` entry naming one is ignored with a startup
warning.

```bash
pogo alerts           # every alert: muted state, effective and default recipient
pogo alerts --all     # also the delivery mechanics (mail and nudges) that are not alerts
pogo alerts --json    # the same rows as GET /alerts
```

`DEFAULT` is the built-in rule; `$coordinator` and `$escalation_box` stand for
[`[agents] coordinator`](#coordinator-name) and
[`[agents] escalation_box`](#the-escalation-mailbox). `EFFECTIVE` is that rule
resolved against the config the running daemon loaded. `SOURCE` names the key
that changed the recipient or muted the alert (an `[alerts."<name>"] route`,
a watcher's `notify_to`, an `[alerts."<name>"] mute`, or one of the alias keys
below), or `default`. A route whose box pogod could not find at startup shows
its fallback in `EFFECTIVE`, and in `--json` as `route_invalid`. Muted alerts
are listed first.

### Quiet defaults

Most of what a fleet spends on "alerting" is not alerts at all: it is
scheduled fires and notices that wake an agent into a turn with nothing to do.
These are the levers that cut those empty turns, roughly in order of volume
(drellem2/pogo#299).

| Lever | Where | Shipped default | Quieter setting |
|-------|-------|-----------------|-----------------|
| Crew mail-check cadence | each crew agent's `mail-check-<name>` schedule, registered by its prompt on startup | 30 minutes (`:02`/`:32`) for PMs; the doctor stays on 10 | wider still, or none for a pointer-woken agent (below) |
| `mg schedule` sweep cadence | the coordinator's `mg-schedule-sweep` schedule | hourly | leave it — it is already a backstop |
| Mute one alert | `[alerts."<name>"] mute = true` | nothing muted | e.g. `filer_notify.completed`, `stall_watch.mail_fallback` |
| Wake agents by pointer | `[agents] wake = "pointer"` | `"mail-check"` | `"pointer"` |

**Crew mail-check cadence.** A mail-check fire is a backstop, not the main
wake channel: when mail lands, wake-watch already sends the recipient a short
pointer nudge naming the sender and the command to run. The fire only catches
mail a pointer missed, so its cadence is how long you let that case wait. Keep
any cadence off the round minutes (`2,32`, not `*/30`) so a daily job someone
later adds at a round hour cannot land in the same wake cycle. A schedule keeps
the cadence it was registered with: an agent registered on an older cadence
keeps it until it re-registers. Change one directly with `pogo schedule <agent>
--cron "…" --id mail-check-<agent> …` (the same `--id` replaces the entry).

A mail-check fire whose terminal wake the wake-cycle policy declines (the agent
was already woken in this silence, or is inside a provider limit episode) is
**dropped**, not mailed: a mailed "check your mail" is one more unread message
whose only instruction is to read the box. It is recorded as
`scheduler_fire_delivered` with `nudge_delivery = "suppressed"`. Every other
kind of schedule — a sweep, a one-shot reminder — still falls back to a mailbox
copy when its wake is declined, because that copy is the only delivery of
something the agent cannot get by reading its mail.

**`mg schedule` sweep cadence.** The sweep no longer has to be frequent. `mg`
itself opens an elapsed snooze on every call (`mg list`, `mg show`, anything),
and `mg done` opens the dependents of what it completes at that instant. The
sweep only backs those up, so hourly is enough.

**Mutes.** See the next section. The two most often muted for noise are
`filer_notify.completed` (the "your filed item finished" notice to a
non-coordinator filer — on by default, because for those agents it is the only
completion notice they get) and `stall_watch.mail_fallback` (the mailed copy of
a stall-watch nudge that could not be typed). Mutes are resolved **once, when
pogod boots**: editing `[alerts]` in a running install does nothing until pogod
restarts, and the startup line naming every muted alert is the confirmation.

**Pointer wake.** `[agents] wake = "pointer"` (see "Wake mode default" below)
declares that agents are woken by wake-watch pointers rather than a mail-check
timer, so an agent with no mail-check schedule is not reported as missing one.
It does not remove anyone's existing schedule; drop those with `pogo schedule
rm mail-check-<name> --agent <name>` once the agents are declared pointer-woken.

### Muting an alert (`[alerts."<name>"] mute`)

Any alert can be muted (drellem2/pogo#262). The name is quoted because it
contains a dot:

```toml
[alerts."ack_watch.finding"]
mute = true

[alerts."condition.scheduler_load_failed"]   # one condition row
mute = true
```

A muted alert is **not sent**, and nothing else changes: its detector still
runs, still emits its own event, and keeps its own renotify state as if the
mail had gone. In place of the send pogod records an `alert_muted` event
(`alert`, `to`, `subject`, and `reason` — the key that muted it), and pogod.log
says once per alert per process that a send was withheld.

There is **no alert that cannot be muted** — including stranded work and a
scheduler that did not load. The safety net is that a mute is loud instead: at
startup pogod logs one line naming every muted alert and the key that muted it
(`pogod: ⚠ N ALERT(S) MUTED — sent to NOBODY …`), and `pogo alerts` lists muted
alerts first. A name that is not an alert (a typo, or the `scheduler.delivery`
mechanic, which is not an alert) is ignored with a startup warning.

`mute` is different from a watcher's `enabled = false`: `enabled` switches the
detector off, so it records nothing at all. Those switches are unchanged.

**The older silencing keys are aliases.** They keep working, and `pogo alerts`
names them as the source of the mute:

| Alias key | Mutes |
|-----------|-------|
| `[conditions] mail = false` | `condition.notice` and `condition.out_of_band` |
| `[conditions] out_of_band = false` | `condition.out_of_band` |
| `[conditions] disable = ["<id>", …]` | `condition.<id>` for each listed id |
| `[blind_watch] mail = false` | `blind_watch.finding`, `blind_watch.cleared`, `blind_watch.out_of_band` |
| `[blind_watch] out_of_band = false` | `blind_watch.out_of_band` |
| `[stall_watch] blocked_reminder_enabled = false` | `stall_watch.blocked_reminder` |

An `[alerts]` entry wins over an alias key, in both directions:
`[alerts."condition.notice"] mute = false` unmutes the coordinator's copy even
with `[conditions] mail = false`, and pogod warns at startup that it did. A
later config layer's `[alerts]` entry replaces an earlier layer's for the same
name.

`condition.wake` follows `condition.notice`: while the notice is muted
(by `[conditions] mail = false` or an `[alerts]` entry) there is nothing to wake
the addressee for, so `pogo alerts` lists the wake as muted too, with
`follows condition.notice` as its source (an `[alerts."condition.wake"] mute =
false` cannot override that, and pogod warns that it did nothing).
`condition.wake` can also be muted on its own, leaving the notice mailed.

One behaviour change rides on the last alias: `blocked_reminder_enabled = false`
used to switch the blocked-reminder check off; it now leaves the check running
(its `stall_watch_fired` events carry `nudge_delivery = "muted"`) and withholds
only the nudge, so a muted item's backoff and notice cap still advance.

A `[conditions] disable` entry or an `[alerts."condition.<id>"]` name must
name a real condition row: an exact id (`scheduler_load_failed`), a
per-subject id (`autostart_failed:doctor`), or a per-subject prefix's stem
(`autostart_failed`, every subject). Anything else — a typo — is ignored with
a startup warning listing the ids, rather than being listed as muted while
muting nothing.

### Routing an alert (`[alerts."<name>"] route`)

Any alert can be sent to a different agent or mailbox (drellem2/pogo#262):

```toml
[alerts."stranded_work.branch"]
route = "$escalation_box"

[alerts."refinery.merged"]
route = "pm-pogo"
```

The value is **one** agent or box name, or a role: `$coordinator` or
`$escalation_box`, which name `[agents] coordinator` and
`[agents] escalation_box` as configured (so a re-pointed box is followed).
`route = ""` clears a route an earlier config layer or a `notify_to` set.

**A route moves the alert's primary copy, and only that copy.** Which copy is
primary is the alert's default rule as `pogo alerts` shows it under DEFAULT:

| DEFAULT starts with | The routed copy | Not rerouted |
|---------------------|-----------------|--------------|
| `$coordinator` | the one sent to the coordinator (or the watcher's `notify_to`) | the escalation box's copy of an escalating finding; a failed merge's copy to its author; a stranded branch's copy to `pm-<repo>` |
| `$escalation_box` | the one sent to the escalation box | — |
| anything else (the filer, the crew agent, the condition's addressee) | every send | — |

So `[agents] escalation_box` stays the default target of every escalation: a
route does not move escalation copies. Routing a tiered watcher's alert *to* the
escalation box therefore means an escalating finding arrives there twice.

**A route never drops mail.** pogod checks every routed box with `mg` at
startup and logs a warning for one that does not exist
(`pogod: ⚠ … routes <name> to <box>, but there is no mailbox named <box> — until
it exists, <name> is sent to <default> instead`), recording an
`alert_route_invalid` event (`phase = "load"`). The route stays installed: at
send time the box is checked again, and if it is still unknown — or the routed
send fails — the mail goes to the alert's **default recipient** (the coordinator
or escalation box its rule names; for a per-message alert, the recipient the
send addressed) and an `alert_route_invalid` event (`phase = "send"`) records
it. A box created later is picked up without a restart. pogod also logs one
line at startup naming every route set by `[alerts]`.

`mute` wins over `route`: a muted alert is sent nowhere. A condition row
(`condition.<id>`) cannot be routed on its own — every row is sent as
`condition.notice`; route that. `scheduler.delivery` is not an alert.

**Nudges route the same way.** A routed nudge is typed at the route's agent
instead, by the same rule: a stall-watch check's nudge moves only when it is
addressed to the watched agent, and the blocked reminder, `condition.wake` and
`crew_reset.pointer` move on every send. The fallback is the same too: if the
route's agent has no mailbox, or the routed nudge fails (for stall-watch, the
agent is not running *and* the mail fallback to it failed), the nudge goes to
its default recipient and `alert_route_invalid` records it. A stall-watch
nudge falls back to the agent `[stall_watch] agent` names. Routing
`condition.wake` moves only the wake: it still points at the mailbox the notice
went to, so route `condition.notice` as well to move both. Likewise
`crew_reset.notice` and `crew_reset.pointer` route independently.

**Every watcher's `notify_to` is an alias.** `[ack_watch] notify_to = "pm-pogo"`
routes every alert that watcher sends (`pogo alerts` names
`[ack_watch] notify_to` as its source). As an alias it gains the route's
fallback: a `notify_to` naming a box that does not exist is now delivered to the
coordinator instead of refused. An `[alerts]` route for one of the watcher's
alerts wins over `notify_to`, and pogod warns at startup that it did.

## pogod's own conditions (`[conditions]`)

pogod mails the coordinator when it hits one of its own conditions: a
scheduler that did not load, a crew agent that failed to auto-start or restart,
an unwritable heartbeat, a log that is not being written, orchestration left
stopped, a gh-issue detector that is not armed, and the rest of the conditions
listed in `cmd/pogod/conditions.go` (mg-342d). Each condition mails when it
first appears, again when it materially changes, and then at most once a day
while it stays live. The conditions whose trigger means pogod is unhealthy or
the coordinator is down are also copied to the
[escalation box](#the-escalation-mailbox).

Every part of that can be switched off (drellem2/pogo#238):

```toml
[conditions]
mail = false          # default true: no condition mail at all
out_of_band = false   # default true: no copy to [agents] escalation_box
disable = ["scheduler_load_failed", "autostart_failed"]   # default []: per condition
```

| Key | Default | Effect when changed |
|-----|---------|---------------------|
| `mail` | `true` | `false`: no condition mail to anyone, and no wake nudge. |
| `out_of_band` | `true` | `false`: no mail from this watcher to [agents] escalation_box; the coordinator and events.log are unchanged |
| `disable` | `[]` | No mail for the listed conditions. An entry names a condition id. For a per-subject condition (`autostart_failed:doctor`, `restart_failed:mayor`, `unknown_provider:…`, `gitgc_sweep_failed:…`), the part before the colon disables every subject and the full id disables one. |

These three keys are aliases for alert mutes (`condition.notice`,
`condition.out_of_band`, `condition.<id>`); an `[alerts."<name>"] mute` entry
takes precedence. See [Muting an alert](#muting-an-alert-alertsname-mute).

The ids are the `condition` field of the `pogod_condition` event:
`pogo events --type pogod_condition` lists the ones this host has raised.

**What it costs.** For most of these conditions the coordinator's mail is the
only reader. A disabled condition has no reader but events.log. With
`out_of_band = false`, if the coordinator is itself down or pogod is unhealthy,
nobody outside the fleet hears about it.

**The record stays honest.** A disabled send is never logged as mailed and never
recorded as delivered. Each raise still emits `pogod_condition` with
`notified=false` and `reason=mail_disabled`, and pogod.log says once per
condition that it was raised and not mailed. At startup pogod logs a line naming
what is disabled, and the per-boot `pogod_condition_summary` event carries a
`disabled` count. The escalation box itself is unchanged: ack-watch, deaf-watch,
the reaper and every other watcher still escalate to `[agents] escalation_box`.

## Crew auto-start

At boot pogod starts every crew agent whose prompt frontmatter says
`auto_start = true` — but only when a `config.toml` exists (a daemon with no
config file is treated as unconfigured/isolated and never spawns agents;
mg-3dc3). A *configured* daemon can turn the whole sweep off with the global
switch (mg-9a1c):

```toml
[agents]
autostart = false   # default true
```

`POGO_AGENT_AUTOSTART` (true/false) overrides the file setting. This is the
knob for sandboxes and tests that need a config file (e.g. an `[agents]`
command override) without putting a crew fleet on the machine. Per-agent
opt-out stays in prompt frontmatter — see
[docs/customizing.md](customizing.md) §"Opt out of auto-start".

## Wake mode default (`[agents] wake`)

How agents are woken to read their mail, for every agent whose prompt does not
say (drellem2/pogo#232, #236):

```toml
[agents]
wake = "pointer"   # default "mail-check"
```

`"mail-check"` means a `mail-check-<name>` schedule wakes the agent, and an
agent without one is `no_mail_loop` to diagnose, deaf-watch and
`pogo check-mailloops`. `"pointer"` means wake-watch's pointer nudges wake it,
and it is owed no mail-check: it is listed as not judged (`pointer_wake`) rather
than as missing. A prompt's frontmatter `wake` overrides this default in both
directions — see [docs/customizing.md](customizing.md) §"Declare how an agent
is woken". pogod logs the value at startup, and logs an unrecognised value as an
error; agents are then judged as `mail-check`. This is the one switch wakewatch
phase 3 (mg-a2ff) uses to take crew off their timers.

## Event correlation (`[events] corr_tag_prefix`)

Which work-item tag pogod reads as the item's correlation id, so a mail can be
joined to the worker it caused (drellem2/pogo#307):

```toml
[events]
corr_tag_prefix = "mail:"   # the default; "" turns correlation off
corr_is_msg_id = true       # the default: the tag values are MSG-IDs
```

When a worker's work item carries a tag that starts with this prefix, pogod
copies the rest of the tag onto that worker's `agent_spawn_requested`,
`agent_spawned`, `agent_stopped`, `agent_crashed` and `agent_restarted` events
as `details.corr`. If the item has more than one such tag, the first one wins.
While the prefix is set and `corr_is_msg_id` is on, `wake_pointer_sent` also
carries `details.corr`, equal to its `msg_id`. See [docs/event-log.md](event-log.md) §"Correlating a mail
with the work it caused".

This is a **convention, not a rule pogod enforces.** pogod does not know what
the value means. The `mail:` default matches the shipped coordinator prompt,
which tags an item it files from mail `mail:<MSG-ID>` with the id of the first
mail that caused it. If your coordinator tags items another way, set your own
prefix (for example `corr_tag_prefix = "src:"`). Then a `mail:` tag is ignored.

`corr_is_msg_id` says the tag values are MSG-IDs. Only then can the pointer's
`corr`, which is a msg_id, equal a worker's `corr` (drellem2/pogo#310). It stays
with the prefix it was stated for: a config layer that sets `corr_tag_prefix`
without also setting `corr_is_msg_id` turns it off. So `corr_tag_prefix = "src:"`
alone leaves `wake_pointer_sent` with no `corr` rather than a `corr` that can
never join. No prefix value is special: writing `corr_tag_prefix = "mail:"`
explicitly turns it off too, unless you add `corr_is_msg_id = true`.
To turn correlation off, set `corr_tag_prefix = ""`. Then no event carries
`corr`, whatever tags an item has.

pogod never guesses a value. If the item has no matching tag, or pogod cannot
read the item, `corr` is left out. The tag is read once, when the spawn is
requested, and a respawned worker keeps the same `corr`. pogod logs the prefix
at startup, or logs that correlation is off.

## Agent PATH (extra_path)

Under launchd/systemd pogod inherits a minimal PATH, so spawned harnesses must
resolve from what `internal/pathenv` repairs at startup: the pogod binary's own
directory, the inherited PATH, discovered per-user toolchain dirs (`~/.local/bin`,
every installed nvm Node version's bin — newest first, the npm global prefix
from `~/.npmrc`, `~/.npm-global/bin`, `~/.volta/bin`), then system fallbacks. If a harness
runtime lives somewhere the probe can't find (gh #25 — pi under an exotic Node
install), add it explicitly:

```toml
[agents]
extra_path = ["~/my-node/bin", "/opt/tools/bin"]   # prepended to pogod's PATH
```

`POGO_EXTRA_PATH` (colon-separated) overrides the file setting. Entries support
`~` and `$HOME` expansion and win over every discovered location.

## pi submission receipts (`[agents] pi_receipt_hook`)

pogod confirms a nudge by the harness's own receipt when it can (see
[confirmed nudge delivery](investigations/confirmed-nudge-delivery-2026-07-29.md)).
For pi agents the receipt comes from a small extension that ships inside the
pogo binary. When pogod starts a pi agent it writes the extension to
`$POGO_HOME/agents/pi-extensions/pogo-submit-receipt.ts` and adds
`-e <that path>` to the pi command, right after `pi`. Nothing is written into
the agent's working directory, and there is nothing to install.

The extension records a receipt on pi's `input` event, through
`pogo hook prompt-submit`. pi exits at startup if an `-e` extension fails to
load, so pogod first preflights the extension: it runs
`pi -e <extension> --list-models` and checks for a probe file the extension
writes once it has loaded. This runs once per pi binary and extension version,
and takes about half a second. If the preflight fails (pi too old, extension
API or loader changed), pogod logs why and starts pi **without** `-e`, on
wait-idle. Each agent's extension also writes `<receipt>.loaded` when its
session starts. Until that marker exists, pogod treats the agent as having no
receipt and nudges it with wait-idle, as before. The flag rides on the pi
command line only when the command runs `pi` itself. A wrapper command (an
`[agents] command` that starts with something else) gets no receipt, and pogod
logs why.

```toml
[agents]
pi_receipt_hook = false   # default true: nudges to pi agents use wait-idle again
```

Known limit: pi fires `input` when it receives input, before it accepts it
(earendil-works/pi#12333). A pi receipt means "received", not "accepted".
Unlike Claude Code, pi does fire `input` for a prompt submitted mid-turn, at
submit time, so confirm mode can confirm a nudge to a working pi agent. See
[the calibration](investigations/pi-submit-receipt-2026-12-02.md).

## Service launcher

`pogo service install` writes a launchd plist (macOS) or systemd unit (Linux)
that runs pogod. The program it runs — `ProgramArguments[0]` in the plist,
`ExecStart` in the unit — is chosen in this order:

1. the `POGOD_LAUNCHER` environment variable;
2. `launcher` under `[service]` in config.toml;
3. `pogod` found on `PATH`.

```toml
[service]
launcher = "~/.pogo/bin/pogod-launch.sh"
```

Set it when the host starts pogod through a wrapper, for example a script that
injects credentials and then execs pogod. A named launcher must exist and be
executable, or install fails. pogod itself never reads this key: only the
installer and the plist audit in `pogo doctor` / the nightly deploy do.

`POGOD_LAUNCHER` is for a **one-off install** only; `[service] launcher` is
the durable setting. The plist audit renders the expected plist through the
same order, so it reads the variable too. If `POGOD_LAUNCHER` is exported in
an interactive shell, `pogo doctor` run from that shell expects that launcher.
The nightly deploy runs under launchd without the variable, so it expects the
configured launcher, and the two audits disagree about the same plist. To
keep a launcher across installs and audits, set it in config.toml.

On macOS, install also checks the plist that is **already installed**. If its
`ProgramArguments[0]` is neither pogod on PATH nor the configured launcher,
install refuses before it stops anything, and names the program. Then either:

- set `launcher` to that path (keeps it for every later install), or
- `pogo service install --adopt-launcher` (keeps it for this install), or
- `pogo service install --force-launcher` (replaces it).

Every plist overwrite, by any `pogo service install*` command, first copies
the previous plist to `<plist>.bak.<timestamp>`. The name does not end in
`.plist`, so launchd does not load it as a second job.

The plist audit reports a daemon plist with a custom launcher as such, with
"set service.launcher first" as its remedy instead of `pogo service install`.
It also names a missing `ProcessType` and a `KeepAlive` that is not an
unconditional `true`, noting that `KeepAlive` restarts nothing on a host where
launchd dispatches no nondemand spawns (see `internal/reconcile`).
(drellem2/pogo#105)

## Scheduler

`pogo schedule` registers recurring (`--cron`) or one-shot (`--once --in N`)
wakeups that fire from pogod's heartbeat and survive host sleep and restarts.
`--id` makes a schedule idempotent (re-running replaces, not stacks); the
default `--replay once` is at-most-once, firing once after a long sleep then
rescheduling forward. Source of truth: `internal/scheduler/`; run
`pogo schedule --help` for the full flag set.

`once` is the default, not the only right answer — which policy a cadence wants
(`once` for sweeps and mail-checks, `skip` for pollers, `count` for counted batch
jobs) is a per-cadence choice. That table, and the argument for why it belongs in
the agent layer rather than a generic replay engine, is §2 of
[design/sleep-resilience-design.md](design/sleep-resilience-design.md#2-replay-policy-per-cron-default-at-most-once-catch-up).

## Stall watcher

A passive watcher inside pogod that rides the heartbeat loop and nudges the
mayor when work piles up *behaviorally* — the mayor's process is healthy but
its loop has stopped draining work. Two thresholds: an `available` work item
the mayor owns (assigned to it, or unassigned) sitting unclaimed past an age
limit, and the mayor's `new/` maildir holding an over-age message or more than
a count ceiling. On a cross it sends one nudge per offending batch and appends a
`stall_watch_fired` event to `~/.pogo/events.log`; a **per-item** escalating
cooldown caps the nudge rate (see "Repeat suppression" below). Running in
pogod's *independent* heartbeat is the point — a
watcher inside the mayor's own loop can't catch that loop skipping its own
check-work / check-mail steps (gh drellem2/macguffin #12). Configure under
`[stall_watch]` in `config.toml`:

```toml
[stall_watch]
enabled = true                          # default true
agent = "mayor"                         # which agent to watch (default: the
                                        # configured [agents] coordinator)
unclaimed_item_age_threshold = "10m"    # Threshold A
unread_mail_age_threshold = "10m"       # Threshold B (age)
max_unread_mail_count = 5               # Threshold B (count)
nudge_cooldown = "5m"                   # gap before the SECOND notice about an item
                                        # (defect alarms and unread mail)
repeat_backoff_cap = "4h"               # ceiling on the doubling repeat backoff
unclaimed_item_cooldown = "4h"          # gap before Threshold A names the same
                                        # item again (was 5m doubling; mg-b12da)
dispatch_notice_interval = "1h"         # min gap between two notices of the same
                                        # dispatch category; items due inside it
                                        # wait for the next one ("0s" = off)
mail_fallback_backlog_cap = 3           # consecutive mail fallbacks per recipient
                                        # before further ones are withheld
                                        # (negative disables the damping)

# Assignees that mean "do NOT dispatch this" — see "Ownership vs execution".
non_dispatchable_assignees = ["human", "parked"]  # everything else is watched

# Priority wake (gh #61): a high-priority available item skips the 10m gate.
priority_wake_enabled = true            # default true
high_priority_wake_delay = "30s"        # min age before a high-priority item wakes
high_priority_wake_cooldown = "4h"      # gap before the wake names the same item
                                        # again (was 3m doubling; mg-b12da)
fast_priorities = ["high"]              # Priority values that trigger the wake

# Blocked-reminder (mg-3844): tells the agent named in `blocked:<agent>` that a
# decision is owed. First notice immediately, then a doubling backoff, then quiet.
blocked_reminder_enabled = true         # default true
blocked_reminder_cooldown = "1h"        # base of the per-item backoff
blocked_reminder_max_notices = 4        # notices per item (negative = no cap)
blocked_reminder_count_ttl = "24h"      # keep an item's count this long after the
                                        # block clears; a re-block on the SAME
                                        # agent resumes it, a different agent
                                        # starts fresh. Persisted across restarts
                                        # (drellem2/pogo#300)
blocked_reminder_waiver_tags = ["waiting-on-purpose"]
                                        # an item carrying one draws no reminder;
                                        # it waives the NOTICE, the item stays
                                        # gated (drellem2/pogo#161)
# A block the named agent set on ITSELF draws no reminder either: the setter is
# read from macguffin's events.jsonl, and when it cannot be read with certainty
# the reminder is sent (fail open). See docs/design/blocked-reminder-design.md.

# Indefinite-hold report (mg-f398): a read-only daily digest of holds that
# nothing scheduled will ever open. See "A hold with no driver" below.
indefinite_hold_report_enabled = true   # default true
indefinite_hold_age_threshold = "24h"   # min age before a hold is reported
indefinite_hold_report_cooldown = "24h" # gap before the same hold is named again
```

### A hold with no driver is invisible

`snooze` and `depends` are holds with a driver: every `mg` call promotes an
elapsed snooze, `mg done` promotes the dependents of what it completes, and an
hourly `mg schedule` sweep backs both up. `parked` and `human` have none — nothing scheduled
ever evaluates their release condition, so an indefinite hold persists until a
person happens to look.

On 2026-08-10, 22 items were parked under a token-budget cap and released 2.5
days later, only because a coordinator happened to trace one ticket's park reason
while looking at something else. 21 of them carried a *circular* release
condition ("clear `parked` when the constraint lifts and this item is selected
for work" — `parked` is the state that removes an item from selection). The 22nd
did not: its condition named an event entirely outside itself and was
well-formed in every way, and it stranded for exactly as long. **The circularity
explained 21 cases and caused none of them.** There was no reader.

`indefinite_hold_report_enabled` adds one. Once a gated item has sat past
`indefinite_hold_age_threshold`, the coordinator receives a digest naming every
such item and how long each has been held, repeating every
`indefinite_hold_report_cooldown`.

**It is a reader, not a release path**, and every clause of that is deliberate:

- It **releases nothing** and **writes no field** on any item. Clearing a hold
  stays a coordinator/human judgement.
- It **reads no item text** — no title, no body, no release condition. It reports
  the *fact and age* of a hold and never its meaning. In particular there is no
  keyword sniff for "until"/"after" in a title: that rots on the next phrasing
  and fires on rows that are already right.
- It acquires **no dispatch capability**. Since mg-4798 the gate is enforced at
  the spawn point (`config.IsDispatchGated`, checked by
  `agent.MGDispatchGate`), so enumerating gated items confers no ability to
  dispatch one. One caveat worth knowing when weighing that: the spawn gate
  **fails open** on a store it cannot read — it logs `dispatching WITHOUT the
  assignee gate` and proceeds. That is pre-existing and a read-only reporter
  dispatches nothing under any branch, but the refusal is not unconditional.

Membership is a **rule**, not a list: everything `IsDispatchGated` holds by
assignee, minus the `blocked:<agent>` shape, which already has a reader (the
blocked-reminder tells the named agent a decision is owed). By default that is
`parked` and `human`, and a gate value added to `non_dispatchable_assignees`
later gets a reader for free.

Two deliberate differences from the blocked-reminder:

- **No notice cap.** The blocked-reminder stops after four because nagging an
  agent who has decided to wait is noise. Here the *silence* is the defect, so a
  cap would restore it. The cost is bounded by shape instead — one digest naming
  every held item, so a permanent hold is one line per day rather than a mail of
  its own.
- **The cadence is flat, not escalating.** `repeat_backoff_cap` (4h) is below
  this base (24h), so `repeatCooldown` returns the base unchanged. Raising the
  cap above 24h makes the digest double its interval instead, which is
  defensible for a weeks-old hold but should be a decision rather than a
  surprise.

Age is measured from the work item file's mtime, which is the store's only age
signal for a held item and a **conservative** one: an unrelated body edit moves
it, so a reported age can understate how long the hold has been in place. It
never overstates it. An item whose file cannot be stat'd is reported with
`age UNKNOWN` rather than dropped or given arithmetic on the zero time.

pogod's startup line prints `indefinite_hold=`, `hold_age=` and `hold_cooldown=`,
because the report emits events only when something is held — so "no
`indefinite_hold` events" and "the report is disarmed" are otherwise the same
observation.

### Repeat suppression is per item, and it backs off

Both work-item cooldowns are keyed on the **(category, item)** pair, not on the
category. The first notice about an item is immediate; each repeat about that
*same* item waits twice as long as the last — 3m, 6m, 12m, 24m… — up to
`repeat_backoff_cap`. A heartbeat tick on which every offending item is still
inside its own backoff sends nothing at all, and each nudge names only the items
that are actually due, marking any it has raised before with `[repeat] … (notice
#N)`.

This matters because the coordinator legitimately *holds* items — behind its
polecat cap, a snooze, a sequencing decision. Keyed per category (as it was
before mg-1693) the cooldown suppressed repeats of a *kind of alert* rather than
repeats *about a given item*, which broke it in both directions:

- A held item was re-detected and re-notified every cooldown, indefinitely. On
  the night of 2026-07-30, `mg-61f4` drew 22 notices and `mg-0e24` 27 — 212
  item-notices across 29 items in four hours. **Detection was correct in every
  one of those fires**; only the repetition was wrong, which is why the fix is
  here and not in the detector. Making detection stricter would have suppressed
  true positives — and a correct detector with a broken repeat-suppressor is
  indistinguishable from an over-firing detector unless you count *per item*.
- A genuinely new item arriving mid-cooldown was silently swallowed by the held
  item's timer. That half was never in the noise complaint, and it was a miss,
  not a nuisance.

Repeats back off rather than stopping outright so a genuinely forgotten item
still resurfaces; at the 4h default a held item settles to roughly one notice
per four hours. Setting `repeat_backoff_cap` at or below a category's base
cooldown disables the escalation and leaves a flat per-item cooldown. The state
is in-process, so a pogod restart re-notifies each held item once — deliberate,
since a restart is also when the coordinator's own picture of what it was
holding is gone.

`stall_watch_fired` events carry `repeat_counts` (item → notice number),
`backoff_suppressed_ids`, and `next_backoff` so the repetition stays countable
per item without hand-correlating ids across fires.

### The dispatch notices are quiet by default (mg-b12da)

The two dispatch notices — the priority wake and Threshold A — were still the
loudest things stall-watch sent after the per-item fix. Measured on the
maintainer's box over 2026-09-26..28 (55h of firing; the 7-day window held
nothing earlier): **72.7 priority-wake and 66.1 unclaimed-items fires a day.**
Most of that was repeats about items the coordinator was already holding —
often at their repo's worker cap — and repeats rarely led anywhere: a named item
was dispatched within 10 minutes of 18% of repeat priority-wake notices and
4.7% of repeat unclaimed-items notices, against 44% and 20% of first notices.
An outside operator measured the same shape (drellem2/pogo#211: 22 wake fires
in 66 minutes, median gap 180s) and the operator's verdict was "somewhat
annoying".

So, since mg-b12da:

- **A held item is named once, then at most every 4h.**
  `high_priority_wake_cooldown` went from 3m to 4h and Threshold A got its own
  `unclaimed_item_cooldown` (4h) instead of sharing `nudge_cooldown` (5m). Both
  equal `repeat_backoff_cap`, so the cadence is flat rather than doubling.
- **Each dispatch category sends at most one notice per
  `dispatch_notice_interval` (1h).** An item that becomes due inside the
  interval is held — nothing is recorded against it — and named in the next
  notice together with whatever else came due. This is what batches *first*
  notices, which arrive one item at a time and which the per-item keying
  cannot reduce. It delays a notice; it never drops one, which is the
  difference from the per-category cooldown described above. The cost is
  latency: after a quiet hour the next item still goes out on its first due
  tick, but a second one inside the hour waits for the rest of it.

Replayed against the same 55h of events, the model of these defaults gives
about **7 priority-wake and 11 unclaimed-items notices a day, down from 54 and
61 under the same model of the old defaults** (the model undercounts the old
behaviour by 5–25% against the recorded 72.7 and 66.1, so read the new figures
as a floor of that order too). The hard ceiling is now 24 notices a day per
dispatch category. The capacity split is unchanged: a notice whose items are all
at their repo's worker cap still reports without recommending a dispatch.

Set `dispatch_notice_interval = "0s"` and the two cooldowns back to `"3m"` /
`"5m"` to restore the previous behaviour. The worked-but-unclaimed, preserved-
worktree and stranded-push alarms are not dispatch notices and keep
`nudge_cooldown`.

### The mail fallback is damped per recipient

When the watched agent is running but too busy to go idle, the notice takes the
durable mail road instead of its terminal (mg-79dc). That fallback had no
damping term, and the direction it ran in was perverse: it fires *because* the
recipient is saturated, and it answers by adding work to that recipient's inbox.
The busier the coordinator, the more often the PTY refuses; the more it refuses,
the more stall-watch mails the agent it has just observed to be overloaded.

The `unread_mail` category closed the loop outright — its notice reads "your
inbox is too full" and arrives *as one more message in that inbox*, re-arming
its own trigger. Measured on one box over 20 000 events: 1814 stall fires took
the mail road, and the coordinator's maildir held 766 stall-watch messages, 742
of them fallbacks — the largest subject line in a 5978-message mailbox by nine
times — of which 179 were the self-referential unread-mail notice.

`mail_fallback_backlog_cap` (default 3) bounds it. It counts, per recipient,
consecutive fallbacks since the last **successful PTY delivery** — direct
evidence the agent went idle and can therefore drain. Past the cap further
fallbacks are withheld until that happens; the counter is not a measure of
inbox depth, so a coordinator's legitimate mail from other agents never silences
the watcher.

Withholding is not silence. The transition is logged loudly once per run, and
every suppressed fire stamps `nudge_suppressed_consecutive` into the
`stall_watch_fired` event — a value that keeps climbing means the coordinator
has not gone idle once across that whole run, which is a sharper signal than the
flood it replaces. A suppressed fire carries `nudge_delivery = "suppressed"` and
**no** `nudge_error`: nothing was delivered, but that was a decision rather than
a fault, and only the latter should read as an outage.

Nothing is lost to the deferral. Stall-watch re-derives every condition from
scratch each tick and never queues, so the moment the recipient becomes
reachable the *current* state fires, not a stale replay.

Two scope notes. The cap bounds the **fallback** road only — the offline road
(recipient not running) is undamped, because it has no reset signal and a cap
there would latch permanently the first time a coordinator went down. And a
recipient going offline clears its run, so a restarted coordinator is not
silenced by a run accumulated against the process that died.

On the 30s wait-idle budget this fallback hangs off: it is not worth
lengthening, and that is measured rather than assumed. Across 1702 recorded
fallbacks the gap since the coordinator's last PTY write *at the moment the
deadline expired* had a median of 218 ms and a p99 of 941 ms, against a 2 s idle
threshold — only 10 of 1702 had reached even one second. The coordinator is not
almost-quiet when the deadline fires; it is writing continuously. A longer
budget buys nothing and holds the heartbeat longer for it.

### Ownership vs execution — which items the work-item detectors watch

Both work-item detectors (Threshold A and the priority wake) watch **every**
available item **except** those whose assignee names a non-dispatchable executor
— by default `human` and `parked`. Ownership does not affect visibility: an item
owned by `pm-pogo`, by `pm-anyone-else`, or by nobody is watched identically.

That is because `assignee` carries two incompatible meanings:

| Value | Means | Coordinator should |
|---|---|---|
| `pm-pogo` (any agent) | **ownership** — who to ask about it | dispatch a worker |
| *(empty)* | unowned | dispatch a worker |
| `human` | **execution gate** — a person must do this by hand | never dispatch |
| `parked` | **execution gate** — deliberately set aside, nobody is expected to act on it now | never dispatch |
| `blocked:<agent>` | **execution gate** — waiting on a *named* agent (`blocked:mayor`, `blocked:daniel`) | never dispatch; ask that agent |

The last row is a **shape**, not a value in `non_dispatchable_assignees` — see
["blocked:&lt;agent&gt;"](#blockedagent--the-one-shape-the-gate-recognises) below.

`--assignee=human` is a *gate wearing an assignment's clothes*: `mayor.md` files
manual-QA items that way precisely so no worker is dispatched at them. So the
detectors test "is this gated?", never "is this assigned to the coordinator?".

**The gate is enforced at dispatch, not just at detection (mg-4798).**
`non_dispatchable_assignees` governs two different paths, and it is worth being
precise about which is which:

| Path | Question | Effect of a gated assignee |
|---|---|---|
| stall-watch (`internal/stallwatch`) | what to **watch** | no nudge about the item |
| `pogo agent spawn-polecat` (`internal/agent`) | what to **dispatch** | **the spawn is refused, HTTP 409** |

Until mg-4798 was built, only the first existed. The second was a *sentence in a
prompt template* — `mayor.md` asserted that a `--assignee=human` item "won't be
dispatched" — so the actual guarantee was that an agent had read and retained a
paragraph, and `pogo agent spawn-polecat --id <a human-assigned item>` would
spawn a worker without complaint. Both paths now read one predicate,
`config.IsDispatchGated`, so the vocabulary cannot mean one thing to the watcher
and another to the dispatcher.

**Tags never gate — not watching, not dispatch (pogo#211).** A tag is advisory.
No tag, whatever it spells, holds an item: `config.IsDispatchGated` reads the
assignee and nothing else, and it has exactly the two callers above. A tag
exclusion added to only one of them recreates the watch/dispatch drift mg-4798
closed (an item the watcher ignores but the dispatcher sends, or the reverse),
and one added to both is a second gate channel whose vocabulary is spelling —
`blocked-on-x`, `blocked_on_x`, `hold`, `wip` — so every variant nobody listed
fails open, silently. The reasoning is also recorded on
`config.BlockTagPrefix`. To hold an item, use a hold something reads:

- `--assignee=parked`, `--assignee=human`, or `--assignee=blocked:<agent>`;
- a sentinel of your own, added to `[stall_watch] non_dispatchable_assignees`;
- `mg snooze` (hold until a time) or `mg new --depends` (hold until another item
  is done). mg keeps both in `pending/`, which nothing dispatches from.

A `blocked-on-*` tag on an item whose assignee leaves it dispatchable produces
the `[block-intent]` advisory (see below) and is still watched and still
dispatched. That is the only tag read for *hold* intent, and it is read only to
advise. Other tags are read for other questions. The opt-in
[`[dispatch_pairing]`](#dispatch-pairing--items-that-owe-a-paired-work-item)
reads its pair, waiver and require tags to decide whether an item owes a paired
item. None of them expresses "not yet", and none reaches `IsDispatchGated`.

The refusal is `409 Conflict`, deliberately **not** the retryable `503` the
redeploy drain uses: retrying an unchanged request will be refused identically
forever. Reassign the item or clear its assignee. The refusal is recorded as an
`agent_spawn_failed` event carrying the reason, so a gap in the spawn record can
be read back to its cause.

**What the dispatch gate does not do.** It **fails open** when it cannot answer:
no `--id` (which is optional by design), an id absent from the store, or an
unreadable store all dispatch normally, the last with a loud log line. It stops a
coordinator dispatching a gated item it read out of `available/` — the actual
failure mode — and is not a proof that no worker can reach gated work. Failing
closed was rejected because `--id` is optional and because one bad path in
macguffin would then halt the whole fleet.

**The third condition the same gate answers: an unmet `depends:` (mg-e7ff).**
The gate object reads the item once and answers three questions, not one — the
assignee, the carrier's `stage: gated`, and now whether any `depends:` parent is
still outstanding. All three are the same class of "this item is deliberately
not ready", and unmet depends was the only one with no check at the spawn point.
It is not configurable: unlike `non_dispatchable_assignees` there is no
vocabulary to pick, because the condition is a fact about other work items
rather than a value someone types.

The refusal names each outstanding parent and what it is doing —
`mg-12aa (claimed)` — because "chase it, someone is on it" and "it is sitting in
`available/` unstarted" call for different next moves and the bare id cannot
tell them apart. When the gated item is itself in `available/`, the refusal also
says the **store is inconsistent**: mg parks a gated dependent in `pending/`,
which nothing dispatches from, so an item that is both gated and available was
placed there by a path that did not consult the edge. `mg schedule` reports
every item in that state.

This gate is *defence in depth* and is deliberately redundant with mg. mg's rule
is expressed as a **directory**, and a directory is a placement that some path
can get wrong. One did: releasing a claim returned an item to `available/`
without reading its depends (fixed in macguffin under the same ticket), and
status `available` is exactly what this gate's callers key on.

It fails open in the two directions that matter, **by construction rather than
by a check**: a parent is unmet only when positively found in `available/`,
`claimed/` or `pending/`, and every other answer — `done/`, the archive, a typo,
an unreadable store — is treated as satisfied. `internal/workitem` does not scan
the archive and mg archives completed work within minutes of `mg done`, so a
gate that read "absent" as "unfinished" would refuse nearly every dispatch whose
item has any dependency at all, which is how a gate gets disarmed rather than
fixed. mg remains the authority on satisfaction; this is the subset of it pogo
can verify without one.

Stated as plainly as possible, because it is the property an adopter meets
first (drellem2/pogo#201): **the depends refusal refuses only when a parent is
POSITIVELY found live** in `available/`, `claimed/` or `pending/`. A parent that
**cannot be parsed**, or **cannot be found at all**, reads as **satisfied** and
the spawn proceeds. That is fail-open, and it is by design, not an oversight:
pogo does not read the archive, so "not found" cannot be told apart from "done
and archived". An unparseable parent file is skipped **silently**, exactly as
a missing one is: no refusal and no log line. Only a status directory that
cannot be read at all logs `dispatch gate: could not resolve dependency … treating
it as satisfied`. One bad file never blocks a dispatch whose other parents are
fine.

The way out of a refusal is **per item**: finish the parent, or drop the edge
with `mg edit <id> --rm-depends=<parent>`. The refusal message names that
command. There is no config key that turns this refusal off fleet-wide; that is
tracked in drellem2/pogo#202.

**The gate's twin, which fails the other way (mg-9a04).** Sitting immediately
beside it in `handleSpawnPolecat` is the type→template router: with no
`--template`, the work item's `type` selects the worker template through a
**closed** map (`design` → `polecat-architect`, `qa` → `polecat-qa`), and any
other type — `scoping`, `audit`, `bug`, bare `task` — selects **none** and the
spawn is refused with the same `409`. That table had the same history as this
gate: it existed only as prose in `mayor.md`, so the routing guarantee was again
that an agent had read and retained a paragraph. The two directions differ
because the costs do: refusing a *dispatchable* item wastes work and can halt the
fleet on one bad file, while guessing a *template* wrong sends a design item to a
builder that implements it and merges it. Full rules in
[customizing.md](customizing.md#template-routing-is-closed).

**Why `parked` is a separate sentinel and not a convention about `human`
(mg-a3a2).** Until mg-a3a2, `human` was the only value that silenced these
detectors, so it accumulated three incompatible senses in one queue: *gated on
Daniel*, *parked, do not chase*, and *filed here because nothing else was
expressible*. Use `--assignee=parked` for the second.

This is not a discipline problem that a convention would fix. Two agents who
both understood the conflation misfiled items into `human` within a single
session, because the gate had exactly one expressible value. And the cost is not
confined to the misfiled rows: everything that reads `assignee` to decide what to
escalate — stall-watch, PM digests, mayor, architect — re-derives the same
conflation independently and *cannot see the error from the field*, because the
data does not record which sense was meant. Architect summarized the queue to
Daniel as "entirely gated on you" when most of it was parked fleet-internal work.
A convention about how to use `human` cannot be read back out of the data; a
distinct value can. `mg list --assignee=parked` is now an answerable question,
and `human` means "Daniel must decide" again — the only property that makes that
queue worth reading.

**What `parked` does not do.** It buys silence from the nudge channel, not
disappearance from listings (the `gh-open:` precedent, mg-6e57): a parked item
still shows up in `mg list` with its assignee and age. And every gate here is
**unconditional and permanent** — a gated item never ages and never re-alarms,
whatever sentinel it carries. That is correct for a detector whose job is
*dispatchable* work: aging gated items would re-alarm on exactly the things the
gate exists to silence. The aging belongs to the PM sweep, which reads the gated
queue anyway and can flag "gated N days" with no code change. Live example at
time of writing: `mg-0ffc` had been `available` and gated for eleven days, and
stall-watch is structurally incapable of noticing. Stated here so the gap has a
home rather than being assumed closed.

**Why a denylist of gates rather than an allowlist of agents.** Until mg-4bd4 the
predicate was `assignee == "" || assignee == "mayor"` — an allowlist of the
values a *dispatcher* carries, which skipped every item naming an *owner*. Since
`pm-template` files every ticket with `--assignee=pm-<name>`, that hid 13 of 14
available items on 2026-07-17. It was never silent — unassigned items fired
routinely, and both detectors fired 9 times that day — which is exactly why it
held confidence for so long: a detector watching a shrinking population looks
identical to a healthy queue.

An agent allowlist would have re-introduced the same bug on a timer, since it
must be edited every time an agent joins — and until someone noticed, the new
agent's work would be invisible exactly as `pm-pogo`'s was. The gate vocabulary
is closed instead of growing: it only changes if someone invents a second meaning
for "do not execute this automatically", and then it changes by a config line.

**The failure directions are asymmetric on purpose.** An unrecognized assignee is
watched. Guessing wrong costs one nudge about an item the coordinator cannot
dispatch — loud and self-correcting. The old default guessed the other way and
paid in silence, which is indistinguishable from having no stalls.

#### `blocked:<agent>` — the one shape the gate recognises

    mg edit <id> --assignee=blocked:mayor     # gates dispatch AND says who it waits on

`blocked:<agent>` is the only value the gate matches by **shape** rather than by
membership in `non_dispatchable_assignees`. It gates exactly as `human` and
`parked` do, and additionally records *who the item is waiting on* — so
`mg list --assignee=blocked:mayor` is an answerable question in the same way
`--assignee=parked` became one.

**Why a shape and not a third sentinel (mg-6fb0).** Within days of `parked`
shipping, three items were filed with an agent name as the assignee — `pm-pogo`
(mg-bb43), mg-779b, `mayor` (mg-bf5e) — each meaning *blocked pending this
agent*, and each correctly getting **no gate**: an item merely owned by mayor
*is* dispatchable. The gap was that "blocked on a named agent" could not be said
at all. A filer with that intent had to choose:

| what they wrote | what they kept | what they lost |
|---|---|---|
| `assignee=<agent>` | **who** | the gate |
| `assignee=parked` | the **gate** | who |

That is not a prediction — agents had already invented a channel for it. The
tags `blocked-on-daniel`, `blocked-on-daniel-confirm` and `blocked-on-redeploy`
exist in the store (mg-cf48, mg-e925, mg-a96c), and `mg archive` was taught to
respect them (mg-3c53). The intent was being expressed; the gate could not hear
it.

Three properties are deliberate:

- **One shape, not a roster.** `blocked:mayor`, `blocked:pm-anyone` and
  `blocked:an-agent-hired-next-year` all gate with no config line and no code
  change. An *allowlist of agents* would have to be edited every time the crew
  grows — that is mg-4bd4's defect, and this door does not reopen it.
- **Independent of the configured vocabulary.** Replacing
  `non_dispatchable_assignees` does not switch the shape off, because it is a
  structural rule about how the field is written rather than an entry in a
  denylist. A deployment that drops `parked` still gates `blocked:mayor`.
- **Additive; nothing was migrated.** `human` and `parked` read exactly as
  before. Measured before the change: zero of the eight then-`human` items
  carried a `blocked-on-*` tag, so any change that *stopped* reading `human`
  would have stranded all eight as dispatchable. There is no window in which the
  queue is unguarded.

A bare `blocked:` still gates — the author wrote "blocked", and declining to gate
on a truncated agent name would fail in the unsafe direction. The refusal says
the value names nobody and asks for it to be rewritten, rather than quietly
inventing an agent to blame.

**The gate reads `assignee`, and only `assignee`.** The `blocked-on-*` tags stay
what they are — human-facing markers — and are **never** consulted for gating.
Moving the gate onto tags would split it across two channels and forfeit the
property that makes the field worth reading: `mg list --assignee=…` is the single
answerable question about whether an item is dispatchable.

**The block-intent advisory.** Because the old tag idiom still exists, both paths
say so when an item *declares* a block in its tags while its assignee leaves it
dispatchable:

- stall-watch appends `[block-intent] mg-xxxx is tagged blocked-on-daniel but its
  assignee does not gate dispatch — if it is genuinely waiting, set
  --assignee=blocked:daniel` to the nudge it was already sending, and stamps
  `block_intent_mismatch_ids` into the event.
- `spawn-polecat` logs the same contradiction at the dispatch point and
  **dispatches anyway**.

It is advice, not a gate — a tag is not a gate, and making it one would be the
two-channel split just rejected. It fires only on the contradiction (declared
block + dispatchable assignee), never on ordinary ownership: `pm-template` files
every ticket with `--assignee=pm-<name>`, so an advisory on any named assignee
would ride on nearly every nudge and be trained away within a day. A
`blocked-on-mg-1234` tag names another *work item*, so the advice there points at
`mg new --depends`, not at the assignee field.

### Priority wake

Threshold A treats every unclaimed item the same — it waits out the full
`unclaimed_item_age_threshold` (10m) regardless of priority. That is the wrong
latency for urgent work: when the coordinator is idle and has backed its polling
off, a `priority = high` item with no accompanying mail could sit up to ~30
minutes before pickup (gh drellem2/pogo #61).

The priority wake is a priority-aware branch on the *same* 30s available/ scan.
An item that is **ready** (deps met — it is in `available/`, not `pending/`),
**awaiting the watched agent's dispatch** (see "Ownership vs execution" below),
and carries a priority in `fast_priorities` bypasses the 10m gate and is delivered after only
`high_priority_wake_delay` — via the **same wait-idle nudge**, so a busy agent is
never interrupted (the write lands at its next turn boundary) and an idle agent
is woken at once. A dedicated `high_priority_wake_cooldown` (4h) keeps an item that
stays available (e.g. it can't be dispatched yet) from re-nudging every tick —
per item, so an item is named once and then at most every 4h, and
`dispatch_notice_interval` batches items that become ready within the same hour
(see "The dispatch notices are quiet by default"); blocked (`pending/`) and already-claimed
(`claimed/`) items are never scanned, so they cannot loop-nudge either. When the wake is disabled, high-priority items
fall back to the standard 10m gate — disabling it never silences them.

This is a sanctioned system-event nudge (gh #33), not a producer-attributed ask:
the wake policy lives entirely in pogod, keyed off the generic
`WorkItem.Priority` field, so `mg` stays a decoupled work queue with no
pogo-specific "wake" flag.

Note on `pogo agent diagnose`: diagnose measures a coordinator's health against
its ~30-min backstop cron, so it does **not** surface this idle-latency gap — the
priority wake, not diagnose, is the real fast path for urgent work.

Source of truth: `internal/stallwatch/`; see
[docs/design/stall-watch-design.md](design/stall-watch-design.md) and
[docs/design/priority-wake-design.md](design/priority-wake-design.md).

## Dispatch cap — how many workers may enter ONE repository

**On by default, everywhere.** Unlike `[dispatch_pairing]` below, this section
carries platform behaviour rather than one deployment's policy: what it prevents
is a property of running a shared test suite concurrently, which every consumer
with a repo and more than one worker has.

```toml
[dispatch]
# Most workers that may be live in ONE repository at once.
# 0 = unlimited (the gate is disarmed). Default: 3.
max_polecats_per_repo = 3

# Slots withheld from worker dispatch while the refinery has a merge request
# for that repo — IN FLIGHT OR QUEUED. 0 = no reservation. Default: 1.
refinery_reserve = 1

# Live workers per repo NOT counted because their branch is in the refinery's
# merge queue (queued or in its gate) — they poll, they do not build.
# 0 = every live worker counts. Default: 2.
merge_queued_credit = 2
```

`pogo agent spawn-polecat --repo=<path>` refuses with **503** when the repo is
full. That is a **later, not a no**: nothing about the work item is wrong, and
the identical request succeeds once a worker there finishes. It is also
**repo-scoped** — a dispatch into a different repo is unaffected.

Read the count the daemon will enforce on:

```bash
pogo host load --repo=/Users/daniel/dev/pogo
```

### Why per-repo and not per-fleet

The shipped rule counted the fleet: *"a reasonable limit is 3-5 concurrent
workers"*. mg-3977 measured why the fleet is the wrong denominator. Seven
workers went into one Go repository on 2026-08-05; the 10-core host reached a
1-minute load average of **337**, commands began timing out, and the refinery
stopped starting gates — three merges sat queued **24+ minutes** without one
beginning.

Five workers across five repositories would have been fine. Five in one Go
repository is not: every worker verifies itself by running *that repo's* test
suite, and `go test ./...` parallelises across packages on its own. The unit of
contention is the repository.

### Why this is not the host load gate

`[dispatch]` and the host load gate (`pogo host load`) are complementary and
neither subsumes the other. The load gate refuses when the fleet is already
holding most of the host's CPU — a *measurement of load that has already
arrived*. Seven concurrent `go test ./...` runs do not saturate the host at the
moment the seventh is dispatched; they saturate it a minute later, when all
seven reach their compile phase together. A count is available at dispatch time
and a sample of the consequence is not.

### Why the refinery gets a reserved slot

The incident was self-defeating rather than merely slow: **the refinery runs the
same `./build.sh` the workers run**, so the workers verifying their branches
starved the one process that could merge them. A gate that does start under that
load can also fail with `signal: terminated`, which reads exactly like a real
verification failure on somebody else's branch (observed 2026-07-31, mg-069f).

**Queued merges reserve, not only in-flight ones.** Reserving only while a gate
is running would be close to useless — the starvation is built by workers
dispatched *before* the gate starts, and by then they cannot be taken back.

**The reserve can never take the last slot.** A `refinery_reserve` greater than
or equal to `max_polecats_per_repo` floors the effective cap at 1 rather than
refusing everything: on a repo whose merge queue is almost never empty, refusing
all dispatch would be a wedge with no way out but a config edit.

**What it cannot do.** It is enforced on the dispatch side only, because that is
the only side that can be told "not yet" — the refinery cannot evict a worker
that is already building. This prevents the starvation from forming; it does not
cure one that has already formed.

### Why a worker waiting on the merge queue is not counted (mg-976f)

The cap counts **processes**; the hazard it guards against is **CPU** — N
workers running one repo's test suite at once. A worker that has submitted its
branch runs nothing: it polls `pogo refinery show` until the merge lands and
pogod stops it. Measured 2026-09-07: three pogo polecats, all submitted and
waiting on a serial queue, held every slot while the fleet used 0.40 of 10
cores, and a ready high-priority item was refused for capacity nobody was
using. The worker whose branch is in the gate was also being counted twice —
once as a worker, once as the refinery's reserved slot.

So up to `merge_queued_credit` live workers whose merge request is queued or
in flight for the repo are left out of the count. A worker is recognised by the
MR's author (its work item id or agent name) or by its `polecat-<name>` branch.
`pogo host load --repo=<path>` lists them on a `Waiting:` line.

**Why it is bounded.** A submitted worker is not finished: a failed gate mails
it, and a rebase conflict or red build sends it back to building. The dispatch
its excused slot allowed cannot be taken back, so the credit is exactly the
most the repo can overshoot the cap by — and only if that many gates fail
while the replacements are still building. The default of 2 is the smallest
that frees a slot in the measured state (three waiting, reserve making the cap
2). A queue that cannot be read excuses nobody.

### Why a finished worker is not counted (drellem2/pogo#128)

A live worker whose **work item is already `done` or `archived`** has nothing
left to build: it is waiting for the done-reaper to stop it. It is left out of
the count and listed on a `Finished:` line in `pogo host load --repo=<path>`, and
named in the refusal when the repo is still full without it. Finished workers
are taken out before the merge-queue credit, so they never spend it. The status
is read from the macguffin store. A worker whose status **cannot be read** is
counted exactly as before — a cap fails open, and a worker nobody could classify
might be building. `pogo agent list` shows the same status on each row, as
`work-item=<id>(<status>)`, beside `repo=<path>`.

### Why a gh-issue build is charged two slots (mg-bf42)

On the gh-issue track the **build worker stays alive through review** — the
`reviews:` carrier line exists so the done-reaper does not stop a builder while
its reviewer runs (mg-aaf6, drellem2/pogo#131). So one gh-issue flow occupies
**two** slots for its whole review loop, and with the default cap of 3 (2 while
the refinery has work in the repo) a repository sustains **one** flow at a time.

The cap used to count only live workers, so three gh-issue builds were
admitted into one repo on 2026-09-08: three builders held all three slots, two
had PRs open, and no reviewer could ever start — while no builder could finish,
because finishing is what review unblocks.

The cap now applies the refinery reserve's idea to a second consumer:

- every live gh-issue builder (`workflow: gh-issue`, no `reviews:` line,
  `stage: build` or `review`) whose reviewer is not yet running **holds one
  slot** for it; an ordinary dispatch is refused when live + held reaches the cap;
- a new gh-issue **build** is admitted only when live + held + **2** fits;
- the **reviewer** a slot is held for (its item's `reviews:` names the builder)
  consumes that hold, and is admitted whenever the live count alone is under
  the cap.

A review ticket that omits its `reviews:` line reads exactly like a builder at
`stage: review`. Arriving at dispatch it is still admitted into a hold (a build
is dispatched at `stage: build`, never `review`), but once live it holds a slot
of its own and does not release its builder's — an over-count, never a
deadlock. Write the line.

A hold ends when the reviewer starts (it is then counted as a live worker), when
the build ticket moves to `stage: merge`, or when the builder exits. An item
whose carrier cannot be read holds nothing — the reserve fails open, like the
cap. `pogo host load --repo=<path>` serves `review_slot_holds` and
`would_refuse_gh_issue_build`; plan a batch of gh-issue dispatches from the
latter. With `max_polecats_per_repo = 1` no gh-issue flow can ever fit, and the
refusal says so.

### What the count is built from, and where it can be wrong

| Source | Covers | Note |
|---|---|---|
| pogod's in-memory registry | workers this daemon spawned | EMPTY after a restart, permanently — the registry has no adopt path (mg-13a3) |
| the persisted polecat witness | workers that outlived an earlier pogod | records written before mg-3977 carry no repo |

The two are unioned and deduplicated by name. Both failure directions **fail
open**: an unreadable witness store dispatches anyway (and says the count may be
missing survivors), and a refinery that cannot be asked reserves nothing.
Refusing on missing information would halt dispatch into every repo for a reason
the caller cannot check or clear.

Live workers whose repository is unknown — pre-mg-3977 witness records, and
`--no-worktree` polecats, which have no repo at all — are **reported but not
counted**. Attributing one to a repo on a guess would refuse a correct dispatch;
hiding it would let an undercount look exact.

A `--no-worktree` dispatch is never capped: it runs no repository's test suite.

Source of truth: `internal/config/dispatchcap.go`,
`internal/agent/dispatchrepocap.go` and `internal/agent/dispatchreviewslot.go`.

## Host load gate — `load_gate_fleet_share`

**On by default, everywhere.** `pogo agent spawn-polecat` refuses with **503**
while the fleet — pogod and every process under it — is holding at least this
share of the host's cores. CPU used by anything else (a VPN client, the system
indexer) is measured and reported, but it is never held against dispatch:
pausing fleet work would not give those cores back. The refusal is a **later,
not a no**. It applies to every repo at once, and it clears when the fleet's
core share falls, which is not the same event as an agent exiting.

```toml
[dispatch]
# Fraction of this host's cores the fleet must be holding before a dispatch
# is refused. 0 = the gate is DISARMED (nothing is refused on load).
# Values above 1 are clamped to 1. Default: 0.50.
load_gate_fleet_share = 0.50
```

Read what the daemon enforces, and the sample it would act on:

```bash
pogo host load          # first line: "Load gate: refuses at 50% ..." or "DISARMED by config"
pogo host load --json   # load_gate_fleet_share, load_gate_disarmed, would_refuse_dispatch
```

**The same value sizes the worker budget.** When no per-repo cap is armed
(`max_polecats_per_repo = 0`), the `$POGO_WORKER_CORES` a new worker is given
is this share of the host. With the cap armed, the budget is the core count
divided by the cap, as before. If both are off, the budget falls back to the
shipped 50% as advice and says so in its basis.

**Why 0 and not `enabled = false`.** One number says where the line is and, at
0, whether there is one: the same shape as `max_polecats_per_repo = 0`.

**A disarmed gate is loud on purpose.** pogod logs a `WARNING: host load gate
DISARMED by config` line at boot, `pogo host load` prints `DISARMED`, and the
JSON carries `load_gate_disarmed: true`. With the gate off, nothing stops more
fleet work being piled onto a full host, and a refinery gate that times out
under that saturation reads like a defect in the branch under test (mg-1b8c).
config.toml is read at boot, so a change takes effect on the next pogod start.

**What it deliberately does not have.** There is no per-dispatch
`--load-override`. A host the gate misjudges refuses *every* dispatch, so a
reason typed on each spawn would be noise; the lever is this key.

Why the shipped mark is half the host is argued at `hostload.FleetHeavyAt`.
Source of truth: `internal/config/dispatchloadgate.go`,
`internal/agent/dispatchload.go` and `internal/hostload/tracker.go`.

## Dispatch refusals and their levers

Every reason `pogo agent spawn-polecat` can refuse, in the order the spawn path
checks them, and the way past each one. **503** is retryable unchanged once the
condition clears. **409** is refused identically until something about the
item, the request or the fleet changes.

The rule for which refusals get a config key (drellem2/pogo#202): **a key only
where the failure is "no work happens", never where it is "work gets
destroyed".** A refusal that guards a running worker's tree or someone's
unmerged work has a per-item or per-dispatch lever that records a reason, or
no lever at all.

| Refusal | Status | Way past it | Config key? |
|---|---|---|---|
| pogod is draining for a redeploy | 503 | Wait for the redeploy to finish, then retry. | none — it clears by itself |
| **Live owner**: a live polecat already holds this name or work item (drellem2/pogo#167) | 409 | Stop the live worker (`pogo agent stop <name>`), or dispatch a different item. | **none, by design**. Dispatching over a live worker destroys its tree. No override flag either. |
| **Dispatch gate, assignee**: the item's assignee is `human`, `parked` or `blocked:<agent>` | 409 | Per item: `mg edit <id> --assignee=...`. See [Ownership vs execution](#ownership-vs-execution--which-items-the-work-item-detectors-watch). | `[stall_watch] non_dispatchable_assignees` sets which values gate. It names values, not an off switch. |
| **Dispatch gate, stage**: the item's carrier says `stage: gated` | 409 | This is the human gate. Per item: move the stage on once the decision is made. | none — per item |
| **Dispatch gate, carrier unreadable**: `workflow:`/`stage:` lines the parser cannot reach | 409 | Per item: fix the body so the carrier is the leading block. | none — per item |
| **Dispatch gate, depends**: a `depends:` parent is still live (drellem2/pogo#201) | 409 | Per item: `mg edit <id> --rm-depends=<parent>`, or finish the parent. | none — per item |
| *(not a refusal)* item tagged as blocked but its assignee does not gate | — | Logged, and dispatched anyway: a tag is not a gate. | — |
| **Target**: `--branch` contradicts the item's `branch:` field (drellem2/pogo#176) | 409 | Drop `--branch`, or fix the item's `branch:`. | none |
| **Pairing**: the repo requires a paired item that was never filed | 409 | File the pair, or `--pairing-override="<why>"`. | `[dispatch_pairing] repos` (inert unless set) |
| **Stranded work**: pushed, unmerged work on a polecat branch for this item | 409 | `--stranded-adopt="<why>"` to land the branch, or `--stranded-override="<why>"` to discard it. | none. The branch may be the only copy. |
| **Preserved worktree**: uncommitted work in a retained tree for this item | 409 | Read the tree (`pogo gc --list-preserved`), then `--preserved-override="<why>"`. | none. The tree may be the only copy. |
| **Merged work**: work for this item already merged to the target | 409 | `--merged-override="<why>"`. | none |
| **Per-repo cap**: the repo has its share of live workers | 503 | Wait, or dispatch into another repo. | `[dispatch] max_polecats_per_repo` (`0` = off), `refinery_reserve`, `merge_queued_credit` |
| **Host load**: the fleet holds at least the configured share of the host | 503 | Wait for the fleet's core share to fall. | `[dispatch] load_gate_fleet_share` (`0` = off) |
| Invalid agent name | 400 | Fix the name. | none |
| **Template routing**: the item's `type` routes to no template | 409 | `--template=<name>`, or fix the item's `type`. | none |
| Template, provider or model problems (template not found, frontmatter or model unparseable) | 400/404 | Fix the template or the flag. | none |
| Worktree would be cut from `$POGO_HOME` | 409 | Dispatch in place (`--no-worktree`). The refinery cannot merge `$POGO_HOME`. | none |
| **Claim**: the work item cannot be claimed (already claimed by someone else) | 409 | Find out who holds it (`mg show <id>`), and release it only if that owner is gone. | **none, by design**. A second claimant would run over the first worker's work. |

The per-dispatch `--*-override` and `--stranded-adopt` flags each require a
reason. The reason is recorded as an event beside the refusal it bypassed, so
an override is cheap but never silent. Each flag clears its own gate and no
other.

## Dispatch pairing — items that owe a paired work item

**Off by default, everywhere.** `[dispatch_pairing]` is empty unless a
deployment fills it in, and an empty repo list means the gate never fires. This
section is a *mechanism*; the policy it carries is one deployment's business.

The mechanism: **an item in a declared repository may not be dispatched until a
second work item exists that references it and carries a declared marker tag.**
`pogo agent spawn-polecat` refuses with **409** and a message naming the item,
the repo that put it in scope, how to file the pair, and how to waive.

```toml
[dispatch_pairing]
# Repos whose items owe a pair. Empty (the default) = the gate is inert.
# A path covers itself and everything beneath it, on path boundaries — so
# /r/prog does NOT cover /r/prog_v2.
repos = ["/Users/daniel/research/onethird_program"]

# Which items in those repos owe one. EMPTY MEANS EVERY ITEM — see below.
require_tags = []

# The marker a paired item carries. Required: a rule with no pair_tags can
# never be satisfied, so it is reported and NOT enforced rather than
# deadlocking the repo.
pair_tags = ["independent-audit"]

# The visible opt-out. An item carrying one of these dispatches. Empty means
# the repo has no opt-out at all.
waiver_tags = ["audit-waived"]
```

### Why the obligation is default-on inside a covered repo

`require_tags = []` means *every* item in the repo owes a pair. That is
deliberate. The rule this was built for — a research ticket owes a pre-filed
independent audit — existed in writing, was agreed by everyone involved, and was
missed **twice in two days** anyway. An over-filed pair costs one `mg shelve`; a
missed one reached the program's state document both times. Requiring a positive
act to *create* the obligation is the thing that failed, so the obligation exists
by default and the **opt-out** is the positive act.

Set `require_tags` if you want the narrower repo+tag shape instead.

### Why it routes on `repo`, and not on who filed the item

The rule failed twice because it lived in one agent's **filing checklist**: any
ticket that agent did not file bypassed it silently, by construction. A guard
owned by one filer cannot catch a filing that filer did not do. Dispatch is the
one place every item passes through before any worker touches it.

A filer-set marker (the `qa:` field shape) was considered and rejected for this
gate — not because filers are unreliable, but because a marker still requires
**someone to remember something at filing time**, which is the dependency being
removed. `repo:` is written by `mg` from the filing context; the gate reads it,
and nobody has to remember anything.

Note for anyone extending this: routing on *who filed* an item is not merely
undesirable, it is **unimplementable here**. Every agent on the host runs as one
unix identity and `creator` records that identity, so authorship is not
recoverable from the artifacts.

### The two failure directions

| Situation | Direction | Why |
|---|---|---|
| No `--id`, item not in the store, store unreadable, `[dispatch_pairing]` empty | **Open** — dispatches | `--id` is optional by design; a gate that halted the whole fleet over one repo's policy is worse than the miss |
| Item **is** covered, and the store scan then fails | **Closed** — refuses | "I could not check" is not "there is nothing to check". Blast radius is one repository |

### What it does not cover

- **A spawn with no `--id`.** Nothing links it to a work item, so there is no
  repo to route on.
- **Work that never passes through dispatch.** A deliverable produced by an agent
  working directly, or by a human, reaches the repo without a spawn. No gate at
  dispatch can see it — that half belongs to the owning PM's sweep, and the two
  halves are independent on purpose.
- **Quality.** It checks that a pair *exists*, never that it is any good. A pair
  filed to satisfy the gate and then shelved unread satisfies it.
- **Shelved and archived items** are not scanned as candidate pairs; a shelved
  pair is a dropped obligation, not a discharged one. `pending/` **is** scanned
  — see below.

### Which statuses count as a filed pair

`available`, `claimed`, `done` and **`pending`**.

`pending` is the load-bearing one. The canonical pair is filed with
`depends: [<target>]`, and `mg` parks an item whose depends are unmet in
`pending/` until `mg schedule` promotes it. The target of a pairing obligation is
by definition not done — it has not been dispatched yet — so **a correctly
pre-filed pair sits in `pending/` for exactly the window this gate runs in.** A
scan that skipped it read *pre-filed* as *never filed* and refused the very
dispatches the gate was built to permit.

`shelved/` and `archive/` stay out, and the asymmetry is the point: pending is a
pair waiting its turn, shelved is a pair somebody dropped. If shelving counted, an
obligation could be discharged by abandoning it.

### The escape hatch: `--pairing-override`

```bash
pogo agent spawn-polecat cat-1234 --id mg-1234 \
    --pairing-override="the audit is mg-9999, filed under a tag this config does not name"
```

A refusal with no override becomes a **wedge** the first time the marker is wrong
— a repo named too broadly, a pair filed under a tag `pair_tags` does not list —
and a wedge under time pressure gets resolved by disarming the gate. A cheap,
loud override is what keeps the gate armed.

- **It is a string, not a boolean.** A bare `--force` records that someone
  overrode the gate and loses the only thing a later reader needs: what they knew
  that the gate did not. An empty or whitespace value is not an override.
- **It is recorded.** Each use emits a `dispatch_pairing_overridden` event
  carrying the item, the stated reason, **and the bypassed refusal verbatim**.
  Those answer different questions — the reason is what the operator believed,
  the refusal is what the gate objected to, and only both together distinguish a
  config bug from an unaudited deliverable that shipped anyway.
- **It overrides this gate only.** The assignee gate, the type→template map, the
  drain gate and the load gate are untouched.

`waiver_tags` remains the other opt-out and they are not interchangeable: a
waiver tag says *this item never owed a pair* and lives on the item permanently;
an override says *this item owes one and I am dispatching anyway*, and lives in
the event log. Note that `waiver_tags` is itself optional, so a deployment that
sets `repos` without it has **no** item-side opt-out — `--pairing-override` is
then the only way out, which is why it does not depend on configuration.

### Choosing `pair_tags`

The tag does double duty: it marks a paired item, **and** it exempts an item from
owing one (otherwise an audit ticket filed into a covered repo would owe its own
audit forever). So it must be a *tight* marker. If a program uses its pair tag
loosely — `audit` on anything that touches the audit process — every
loosely-tagged item becomes exempt and the gate goes quiet exactly where the
program is busiest.

A pair is recognised by either reference channel the store already uses:
`depends: [mg-1234]`, or a tag containing the id (`mg-1234-followup`).

### Before you arm it: measure the refusal rate on your own store

Everything above describes a mechanism that works. Whether *your* `pair_tags`
match *your* store is a separate question, and it is the one that decides whether
arming this helps. Answer it with a number before you write the config, not
after — the gate goes live at the next daemon start, unattended, and the first
thing a mis-set marker produces is a wall of refusals aimed at the people already
filing pairs.

The measurement is a dry run of the gate's own predicate over two populations:

- **Completed dispatches** (`done/`, covered repo, not themselves pairs) — how
  many *would have been refused* had the gate been armed. This is the retrospective
  false-refusal rate.
- **The dispatchable backlog** (`available/` + `claimed/`) — how many refuse on
  the next dispatch.

For each item, ask what the gate asks: does any item in `available`, `claimed`,
`done` or `pending` carry a `pair_tags` tag **and** reference this item by
`depends:` or by a tag containing its id?

A high number is not automatically a veto — it can equally mean the discipline
lapsed and the gate would be corrective — but it is never a detail. Distinguish
the two by checking whether the pairs exist somewhere the gate cannot see
(`shelved/`, `archive/`) versus not existing at all, and by checking whether the
pair-tag convention is still in current use rather than historical.

Worked example, mg-bd92 on this deployment's store, `pair_tags =
["independent-audit"]`, `require_tags = []`:

| Population | n | owed | pair found | would refuse |
|---|---|---|---|---|
| Completed onethird dispatches | 47 | 43 | 6 | **37 (86%)** |
| Dispatchable onethird backlog | 40 | 20 | 3 | **17 (85%)** |

The pairs were not merely invisible — widening the scan to `shelved/` and
`archive/` recovered **zero** of the 37, so archive-blindness was not the cause.
The convention had drifted: recent audits carried the loose `audit` tag and often
no reference to their target at all, and no `require_tags` subset brought the
rate below 40%. That deployment was left **unarmed** on the strength of the
number, with the config recorded rather than written.

Source of truth: `internal/config/dispatchpairing.go` (policy vocabulary and
predicates) and `internal/agent/dispatchpairing.go` (the gate).

## Audit successors — merged audits that nothing answered

**Off by default, everywhere.** `[audit_successor]` is empty unless a deployment
fills it in, and an empty repo list means the detector examines nothing.

**This is a DETECTOR, not a gate.** It refuses nothing, blocks nothing, and has
no caller at dispatch. It reports on one line of `pogo doctor --check`, and the
line is a `warn` — never a `fail`, so it never changes doctor's exit code.

### What it covers, and why it is the shape it is

`[dispatch_pairing]` above enforces that a paired audit **exists at dispatch**,
and states its own limit: *it checks that a pair exists, never that it is any
good; an audit filed to satisfy the gate and then shelved unread satisfies it.*

That residue was covered by one agent remembering to read each audit as it
merged. On 2026-07-30 that produced three successor tickets filed by hand — every
one of which would otherwise have existed only in a commit message, where nothing
acts on it.

**The rule: an audit that MERGES with no successor inside a bounded window is a
computable failure.** A successor is another work item that references the audit
(`depends: [mg-1234]`, or a tag containing the id), or a clean verdict recorded
on the audit itself. It needs nobody to remember, and it fires on exactly the
case the gate cannot see.

It is a detector rather than a gate deliberately. A gate on this event would have
to decide whether an audit's findings **warrant** a successor, which is a
judgement and not mechanically decidable. What *is* decidable is that nothing
happened at all. Do not grow it into a refusal.

```toml
[audit_successor]
# Repos whose merged audits are checked. Empty (the default) = inert.
# Same path matching as [dispatch_pairing]: covers itself and everything
# beneath it, on path boundaries.
repos = ["/Users/daniel/research/onethird_program"]

# What marks an item whose deliverable is FINDINGS. Required — empty means
# inert, because with no marker every merged item in the repo would read as an
# audit owing a successor. Use the same tight marker as pair_tags.
audit_tags = ["independent-audit"]

# Carried BY THE AUDIT to record that it found nothing to repair. Optional;
# empty means a successor ticket is the only way to answer an audit.
clean_verdict_tags = ["audit-clean"]

# Grace period after the merge. Default 4h — see the calibration below.
window = "4h"
```

### The window, and what it was calibrated against

A window is a judgement, and an uncalibrated one is a number somebody invented.
This one was measured against **2026-07-30 in the onethird program**, whose store
held 30 items tagged `independent-audit`, 27 of them merged. Merge time was taken
from each item's `<id>.result.json` mtime, successor time from the successor's
`created:`:

| | |
|---|---|
| Merged audits examined | 27 |
| Produced a successor | 23 |
| First successor within 20 min | 21 of those 23 |
| Two slowest | 2h04m (mg-6653), 2h05m (mg-f7bc) |
| Produced nothing | 4 |

**4h is a little under twice the slowest successor actually observed.** That
leaves room for a lag half again as bad as the worst real one before a healthy
audit is reported, and still fires inside the working day the audit merged in —
which matters, because the person who can act on it is the one who still
remembers the audit.

That day is a usable positive control precisely because it is dense: audits
merged roughly hourly and repairs followed within minutes, so a silent one stands
out against the day's own pattern rather than against a threshold picked from
nothing. `TestCalibration_2026_07_30` replays every row above and fails if the
window drops below an observed healthy lag. Recalibrate against a comparable day
if the cadence changes; do not tune this to make a report go away.

### Two limits, stated rather than left to be discovered

1. **A recorded clean verdict is an artifact anyone can produce cheaply.**
   Tagging an unread audit `audit-clean` silences this detector exactly as filing
   an unread audit satisfies the pairing gate. This moves the proxy one step
   closer to *merged-and-acted-on* without reaching it. The `doctor` line says so
   on its face, so a reader does not have to rediscover it. The step is worth
   taking only because a successor ticket cannot express a genuinely clean audit
   at all.
2. **It detects after the fact rather than preventing.** By the time it fires the
   audit has merged and the window has elapsed. It buys nothing at the moment of
   the merge; it buys that the omission is findable afterwards by someone who was
   not watching. That is the right shape for a failure mode whose symptom is
   silence.

### It converts a filing race into a fallback

Two duties bound to two events seconds apart — a dispatcher's successor duty at
AUDIT-MERGE, a product owner's pre-file duty at FILE — and on 2026-07-30 both
fired and produced duplicate tickets. **The agreed line is that the product owner
files the repair, the dispatcher does not, and this detector observes the
silence.** Neither party has to be fast.

**What that line costs, and this detector does NOT cover:** the non-filer is
often the second reader and may hold findings the owner's ticket lacks (this
happened — four findings, filed separately as mg-f8fa). This sees whether *a*
successor exists, never whether it carries everything the audit found. **Reading
the audit and mailing what you find stays human and stays explicit.**

### What else it does not cover

- **Non-audit items.** Deliberately not widened: the signal is specific to a
  ticket whose deliverable is findings, and an untagged repo-wide check would
  report most of the repo as failing.
- **Whether a successor is any good.** Same class of residue the pairing gate
  has, one level along.
- **Audits with no recorded completion time.** `mg done` *renames* the item file,
  and a rename preserves mtime, so a done item's own mtime is its **filing**
  time. The merge instant comes from the sibling `<id>.result.json`; an item
  without one cannot be aged and is counted as `no recorded completion time`
  rather than folded into either verdict.
- **Shelved successors.** A shelved successor is a dropped one — same asymmetry
  the pairing gate draws. `pending/` counts: a successor parked behind an unmet
  `depends:` is filed and will run.

### Where it reports

One line on `pogo doctor --check`, named `audit successors`:

```
! audit successors  2 merged audit(s) answered by NOTHING after 4h: mg-f1b2
  (silent 11h17m, merged 2026-07-30 06:43Z), mg-3c24 (silent 10h39m, merged
  2026-07-30 07:21Z). Read each one and file a repair ticket referencing it …
  27 merged audit(s) examined: 23 answered by a successor, 0 by a recorded
  clean verdict, 2 still inside the 4h window, 0 with no recorded completion
  time
```

A checklist someone reads on purpose, rather than a maildir already carrying
hundreds of unread notices. The line renders on **every** run, including when the
detector is unconfigured or could not read the store — in both cases it says so
outright, because a detector whose subject is silence must never report its own
silence as a clean result. **Both limits above render on the clean line as well
as the warn line** (`auditSuccessorLimits`, pinned by
`TestAuditSuccessorLine_LimitsReachEveryVerdict`): the clean line is the one
nearly every run produces, and it is read by someone deciding whether to keep
reading.

**`pogo doctor --check` has no scheduled runner.** It is typed by a human or by
the `doctor` crew agent — which has `auto_start=false` by design. Nothing on this
host runs it unattended: not launchd, not `pogo schedule`, not the architect's
`deploy-verify` procedure. Arming this section makes the detector *work*; it does
not give it a *reader*. Verify who runs the checklist on your deployment before
counting this as instrumentation.

### Arming it: measure which tag your store actually uses

The same rule `[dispatch_pairing]` states above — measure before arming — with a
different failure to look for. There the question was whether the marker is
applied; here it is **whether a successor is recognisable**, which is a question
about the reference channel and not about the marker at all.

Dry-run the armed config against your own store before writing it, varying only
this section. `MG_ROOT` selects the store, so a copy under a scratch path is a
safe place to test a candidate:

```bash
MG_ROOT=/tmp/store-copy pogo doctor --check | grep 'audit successors'
```

Worked example, mg-7ff8 on this deployment, 2026-08-12:

| `audit_tags` | examined | answered | reported | false reports |
|---|---|---|---|---|
| `["independent-audit"]` | 4 | 4 | 0 | — |
| `["audit"]` | 9 | 6 | 3 | **2 of 3** |
| both | 9 | 6 | 3 | **2 of 3** |

`audit` is not a loose marker on this store — all nine `done` items carrying it
are titled *INDEPENDENT AUDIT of …*. It reports falsely for a different reason:
**in this program a repair ticket is tagged after the item that was AUDITED, not
after the audit.** `mg-07fd`'s repairs are carried by `mg-2f44`, tagged
`mg-3329-followup` — and `mg-3329` is what `mg-07fd` audited. `mg-5cba`'s are
carried by `mg-8d63` and `mg-b417`, both `mg-789d-followup`. The successors exist
and do the work; the detector cannot see them, because it looks for a reference
to the audit. Only the third report (`mg-a0d6`) was real, and its own verdict is
`pass` — an audit that upheld the landing, whose right answer is a clean-verdict
tag rather than a successor ticket.

So this deployment armed **narrow**, and the cost of that is recorded rather than
left to be inferred from a green line: five of the nine merged audits in the
store carry `audit` without `independent-audit` and **are not examined**. A
detector whose failure mode is silence should not have an unstated blind spot.

Widening is a convention question with two answers, and it is not settled by
tuning this key: either audits start carrying the tight tag, or repair tickets
start referencing the audit as well as the audited item.

### Which config FILE to put it in

Put `[audit_successor]` in the **XDG file** (`~/.config/pogo/config.toml`), not
in `$POGO_HOME/config.toml`.

`ConfigFilePaths` adds the `$POGO_HOME` layer **only when `POGO_HOME` is set in
the process environment**. On a host that exports it from shell init, that layer
is read from every login shell and is invisible to anything else — so a detector
configured there is armed when you test it by hand and inert under launchd, cron,
or any process that did not inherit a login environment. Measured on this host:

```
$ pogo doctor --check | grep 'audit successors'
✓ audit successors  no merged audit has gone unanswered past 4h — 4 merged audit(s) examined …
$ env -u POGO_HOME pogo doctor --check | grep 'audit successors'
✓ audit successors  not configured — [audit_successor] names no repos and no audit_tags …
```

Both readings are `pass`, and only one of them means the check ran. Any policy
whose whole value is *being on* belongs in the layer that is read
unconditionally.

Source of truth: `internal/config/auditsuccessor.go` (policy vocabulary,
predicates and the calibrated window), `internal/auditwatch/` (the scan) and
`cmd/pogo/auditsuccessors.go` (the rendered line).

## Heartbeat reaper (tier 1)

A goroutine inside pogod that watches a declared list of launchd jobs and
`launchctl kickstart`s any whose **heartbeat has gone stale**. Liveness here is
**heartbeat freshness, never process existence and never PID liveness**: a job
at `state = running` whose heartbeat state file has not been touched within its
period is *dead*, and the reaper says so and restarts it. This is the failure
class `KeepAlive` structurally cannot see — a wedged run loop, a closed socket,
a timer that never rearmed — because the process persists, so launchd sees a
healthy job forever. See [docs/design/reaper-design.md](design/reaper-design.md)
for the full rationale (mg-d18b).

Each job touches a state file at the end of every *successful* loop iteration
(e.g. `seen.json`, `bridget.seen`, or a dedicated
`~/.pogo/health/<job>.heartbeat`); the reaper keys on that file's mtime, never
on a log line — a poller logs only when it delivers, so a quiet mailbox is
indistinguishable from a dead poller. Configure under `[reaper]`:

```toml
[reaper]
enabled = true            # default true; with no jobs it is a logged no-op
interval = "60s"          # how often the reaper sweeps (default 60s)
max_kickstarts = 3        # consecutive kickstarts before GIVING UP + escalating
# Each job: "<launchd-label>|<heartbeat-path>|<period>". A leading ~ in the
# path is expanded to $HOME; period is a Go duration. The period doubles as the
# post-kickstart settle/backoff window.
jobs = [
  "com.pogo.watchdog|~/.pogo/health/watchdog.heartbeat|5m",
  "com.pogo.gh-issues|~/.pogo/gh-issues/seen.json|10m",
]
```

Three properties are load-bearing and every one is tested:

- **Loud.** Every kickstart logs the job, observed staleness, attempt number,
  and resulting pid; every recovery and every give-up logs too. A silent
  supervisor eventually becomes the thing concealing the failure.
- **Bounded, backed off, gives up loudly.** After `max_kickstarts` consecutive
  kickstarts that do not restore freshness, the reaper **STOPS** and mails both
  the coordinator (`[agents] coordinator`, `mayor` by default) and the escalation box (`[agents] escalation_box`, `human` by
  default), then stays quiet. This is the mg-1679 defense: a job that
  FATALs on every start (launchctl reports a fresh pid each time) would
  otherwise be kickstarted forever — a new self-concealing failure.
  `"Kickstarted 3 times, heartbeat still stale"` is the most important line the
  reaper emits. The `period` is the settle window: a just-kickstarted job is not
  re-judged until it has had that long to write a fresh beat.
- **Kickstart only.** The reaper never kills by pattern (`pkill -f` is banned —
  mg-8c9c); it only issues `launchctl kickstart -k gui/$UID/<label>`, a demand
  spawn, which works on this host even though the nondemand-spawn wedge
  (mg-50e0) blocks `KeepAlive`/`RunAtLoad`.

### The gap this tier does NOT close (known single point of failure)

The reaper can restart every `com.pogo.*` job **except pogod itself** — a child
agent cannot reap its parent, and launchd will not (mg-50e0). "Who reaps pogod"
(tier 2) is deliberately **unbuilt**: it is blocked on the open experiment of
whether a reboot unwedges `gui/501`. The obligation tier 1 *does* carry is
**detection, not recovery**: an unnoticed pogod death is indistinguishable from
a quiet afternoon. So pogod publishes its **own** heartbeat to
`~/.pogo/health/pogod.heartbeat` on every heartbeat tick (independently of
`[reaper]` enablement), so an external, human-held check — the digest, or
bridget once threading is on — can surface pogod's own liveness. That one check
is the named, accepted single point of failure until the reboot settles tier 2.

Source of truth: `internal/reaper/`; see
[docs/design/reaper-design.md](design/reaper-design.md).

## Host reconcile + drift check

`pogo service reconcile` and `pogo service check-drift` close the gap the reaper
does **not**: the repo is not the running system. A fix can merge correctly into
git, the code can be correct, and the running host can stay on the old behavior
— because pogo generates correct artifacts and, until this, had no step that
reconciled them onto the host and no check that noticed when the host had
drifted. That defect produced four incidents in a single day, none with a worker
at fault; one (a stale recovery plist) hid for **six weeks** because nothing
compared the *loaded* job to what the generator would produce (mg-be0c).

**Complementary to the reaper, not overlapping.** The reaper kickstarts a job
whose *heartbeat* is stale (a dead or wedged process). Reconcile restarts a job
after its *file* changed (an alive process running old code). A fresh heartbeat
proves the process is doing work, not that it runs the current code — a hardened
poller still executing its pre-hardening loop ticks its heartbeat perfectly, and
the reaper correctly leaves it alone. Neither covers the other's case.

Declare the host-side artifacts to manage under `[reconcile]`:

```toml
[reconcile]
# Each mirror: "<name>|<source>|<target>[|<launchd-label>]". A leading ~ in
# either path is expanded to $HOME. The label is optional — omit it for a file
# that is not a running launchd job. Host artifacts are COPIES of their source,
# never symlinks into a checkout.
mirrors = [
  "watchdog|~/dev/pogo-reminders/bin/watchdog.sh|~/.pogo/pogo-reminders/bin/watchdog.sh|com.pogo.watchdog",
  "gh-issues|~/dev/pogo-reminders/bin/poll-gh-issues.sh|~/.pogo/pogo-reminders/bin/poll-gh-issues.sh|com.pogo.gh-issues",
]
```

Four properties are load-bearing and every one is tested (`internal/reconcile`),
with an end-to-end acceptance in `scripts/reconcile-acceptance.sh`:

- **Copies, never symlinks.** A symlink from `~/.pogo/…/bin/*.sh` into a
  `~/dev/…` checkout would make an *uncommitted local edit instantly live in
  production* — no merge, no review — inverting the repo/host boundary this whole
  step defends. Copies preserve the boundary; the cost is that copies can drift,
  and drift is detectable (that is what `check-drift` is for).
- **Atomic replace, never in-place rewrite.** `reconcile` writes a temp file in
  the target's directory and `rename(2)`s it over the target. bash reads a
  script by byte offset; rewriting the file under a live interpreter can resume
  it at a shifted offset and execute garbage. The idle interpreter keeps its
  original inode until it is replaced wholesale.
- **Restart the process, never just the file.** Writing bytes changes nothing
  for a long-lived bash `while` loop — bash parses the loop once and never
  re-reads the file, so a patched poller can run its pre-patch code for its
  entire life. After replacing the bytes `reconcile` issues an explicit
  `launchctl kickstart` (a demand spawn, which works on this host despite the
  nondemand-spawn wedge, mg-50e0); delegating the restart to `KeepAlive` would
  restart nothing. A re-run also heals a box whose file is already correct but
  whose process started before the file was written.
- **check-drift reports, never fixes — and compares the RUNNING reality.** It
  never reconciles (an auto-fix loop fighting a genuinely-broken artifact is the
  unbounded-reaper failure shape); it exits 1 when any mirror drifts so a
  schedule or CI step can gate on it. It checks three dimensions: **file** (the
  on-disk copy no longer matches its source), **loaded** (the launchd job execs
  a *different program* than the target — the recovery-plist case, exactly how a
  stale plist hid for six weeks), and **process** (the running process started
  *before* the target was last written, so it parsed old bytes even at the
  correct path — pa's pollers ran 41 minutes of pre-patch code). The last two are
  the running-reality checks: *the file is not the process.*

### The built-in drift-check runner

`check-drift` is only useful if something actually runs it. mg-5701 shipped the
detector with **no runner** — "a detector you have to remember to ask," the
guard-that-depends-on-memory class that already failed twice on pa. So pogod runs
it for you: on a **coarse** interval, from the heartbeat `OnTick` loop, pogod
samples every `[reconcile]` mirror with the same `CheckDrift` the CLI uses and
**mails `human`** naming any drifted artifact (`internal/driftwatch`, mg-345b).

This is the **detection backstop** for the four deploy paths the refinery
`[deploy]` prevention (deploy-at-merge) does not cover (mg-75f9): a
`probeAlreadyMerged` early-return that resolves as merged but *skips* deploy, a
`deploy_command` that fails silently, a service that dies *after* a good deploy,
and any un-enrolled repo. Prevention keeps drift from opening; this catches it
when prevention was never in the path.

Three properties are deliberate and tested (`internal/driftwatch`):

- **Heartbeat, NOT launchd.** The nondemand-spawn wedge on this box (mg-50e0)
  means a launchd timer would silently never fire — the exact "inert while
  appearing correct" failure the detector exists to catch. The heartbeat already
  ticks ~30s and drives the reaper and stall-nudger; the runner rides it.
- **Report-only.** It mails; it **never** reconciles. An auto-fix loop fighting a
  genuinely-broken artifact is the unbounded-reaper failure shape. A human (or a
  deliberate `pogo service reconcile`) acts on the mail.
- **Coarse throttle.** It samples at most once per `interval` no matter how often
  the heartbeat ticks, which also rate-limits the mail: a persistent drift
  re-reports once per interval, never once per tick.

```toml
[drift_watch]
enabled = true       # default true; the mirror half is a no-op with no [reconcile] mirrors
interval = "15m"     # coarse sample/mail cadence (default 15m)
```

Source of truth: `internal/driftwatch/` (runner) and `internal/reconcile/`
(detector).

#### …and the revision-staleness check it also carries

The same runner answers a second question on the same coarse slot, and this one
is asked **positively**: *is the daemon running current code?* (mg-5bd2)

Every previous alarm on that question was indexed to the nightly deploy job's own
exit code, which answers a proxy — *did last night's job exit zero?* — and that
proxy goes dark exactly when the job stops running. On 2026-08-01..08-04 the job
never fired, so there was no exit code, so there was no alarm, and four silent
nights were indistinguishable from four healthy ones because health is also "no
alarm". By 2026-08-07 pogod was 85 commits behind `main`.

So the check does not consult the job at all. It reads the running process's own
`vcs.revision`/`vcs.time` build stamp and mails `human` when that **commit** is
older than `self_stale_after`. That fires under all three deploy failure modes —
the job failing loudly, the job never firing, and the job exiting 0 without the
new binary reaching the daemon — because all three produce the same observable:
the running revision stops advancing.

- **Armed with no configuration.** No repo, no network, no config key is needed
  for the verdict, because a detector that stays inert until somebody remembers
  to configure it is the failure this whole lineage keeps repeating. `enabled`
  is the off switch; a binary with no vcs stamp (any `go test` build) disarms
  itself and *says so once* rather than going quietly silent.
- **`vcs.time` is the COMMIT's time, not the build's** — and neither uptime nor a
  recent restart substitutes for it. On 2026-08-04 pogod restarted onto the same
  2026-07-30 binary; only the revision said which code was running.
- **The commits-behind number is context and never a gate.** `origin/main` is a
  remote-tracking ref that only a fetch refreshes, so suppressing on "0 behind"
  would go dark on an unfetched repo — the same proxy failure, one layer down.
  The cost is a false positive if `main` goes quiet longer than N while the
  daemon is genuinely current; that trade is deliberate and the right way round.
- **Bounded, because the condition lasts days.** At a 15-minute cadence an
  uncapped alarm would mail ~96 times a day. Notices double instead — at
  detection, +1d, +3d, +7d — and then stop for that revision. The `revision_stale`
  **event** is still emitted on every sample, so a spent mail budget never makes
  the condition invisible; see [event-log.md](event-log.md).

```toml
[drift_watch]
self_stale_after = "168h"          # N; default 7 days (see below)
self_repo = "~/dev/pogo"           # OPTIONAL; only adds the commits-behind number
```

**Why N = 7 days.** The deploy is nightly, so a healthy daemon sits on last
night's commit; seven days is seven consecutive missed deploys, well past any
single bad night or weekend. Against the incident that prompted it — a binary
built from a 2026-07-30 commit — it would have fired on 2026-08-06, a day before
a human noticed the gap by hand. It is not a threshold picked to be safely
un-fireable.

**Who is expected to act, and the honest caveat.** The notice goes to `human`,
the same maildir the five `pogo-deploy` REDs of this arc reached — all five
delivered, all five notified, and nothing acted on for a week. A sixth alarm on
that channel is only an improvement because of what differs: it fires on the
nights that produced *no* deploy mail at all, its subject states the consequence
with a number that **grows** (`pogod is running 8-day-old code — revision
d31297f4 (2026-07-30), 85 commits behind main`) rather than repeating a constant
string a filter can match, and it is capped so it cannot become background noise.
If it is nonetheless filtered the same way, that is a finding about the channel,
not about the detector — and the `revision_stale` event stream is the pull-side
answer that does not depend on anyone reading mail.

## The credential-expiry warner

The fleet's harness credential holds an OAuth refresh grant with a **hard 30-day
life that use does not extend**. When it lapses the fleet coasts on its last
8-hour access token and then stops. This has happened twice, and both times it
was noticed only after ~24h of destroyed output. Unlike the chronic rate/weekly/
spend limits, auth expiry is **periodic**, so it can be predicted rather than
merely detected: the expiry is a plain integer on local disk
(`refreshTokenExpiresAt`, in the `Claude Code-credentials` keychain item).

pogod reads it on a coarse heartbeat interval and mails `human` at **T−7d,
T−72h, T−24h and T−2h**, plus once on lapse. `pogo credential expiry` answers the
same question on demand. Both are **report-only, necessarily** — the fix is a
human running `/login`, and nothing here can re-mint a credential.

- **Only `refreshTokenExpiresAt` is predictive.** The 8-hour `expiresAt` is
  routinely in the past on a perfectly healthy machine, because the harness
  re-mints on demand without always rewriting the stored blob. Threshold-alerting
  on it would fire constantly and get the mechanism muted. It is reported for
  context only.
- **Unreadable is not healthy.** Three distinct outcomes: *present* warns on
  schedule; *absent* (no item, not macOS, no `security`) disarms silently in mail
  but **loudly in the log** plus a `cred_expiry_disarmed` event, so a sandbox
  stays quiet without ever claiming health; *unreadable* (present item, decode
  failure, timeout, or a moved harness schema) **mails**, throttled, to say the
  warning is blind. Collapsing the last case into "fine" is the absence-as-
  evidence error the check exists to avoid.
- **Escalation ratchets.** Tiers only deepen and each mails once, so a 15-minute
  cadence yields five mails per 30-day grant. A `/login` resets the ratchet so
  the next cycle escalates afresh.
- **Harness internals.** The keychain item name and JSON schema are observed
  values, not a pogo contract. The check probes, uses when present, and degrades
  as above when absent.
- **No token value** is ever read, echoed, logged, mailed or committed. The
  decoder has no field capable of holding one, and the raw blob is zeroed
  immediately after the two integers are extracted.

```toml
[cred_expiry]
enabled = true           # default true; self-disarms where there is no credential
interval = "15m"         # coarse sample cadence (default 15m)
blind_renotify = "24h"   # throttle on the "cannot read the credential" mail
```

Source of truth: `internal/credexpiry/`. Mechanism:
`docs/investigations/credential-expiry-mechanism-2026-07-23.md` (mg-ed45).
This complements, and does not replace, reactive detection — an early
**revocation** produces no warning here.

## Where the gh-issue detectors run

The three gh-issue detectors — [intake](#the-gh-issue-intake-detector),
[teardown](#the-gh-issue-teardown-detector) and the carrier re-read
(`[carrier_drift]`) — run in **`pogo gh-watch`**, not in pogod (mg-257a8).
Their config sections are unchanged; the job reads them.

Every one of them calls `gh`, which needs a GitHub credential, and launchd
starts pogod without a shell. pogod used to fetch a token at startup through a
zsh subshell and hold it for its whole life — a secret in a long-lived daemon,
frozen at exec (a rotation in `~/.zshenv` stayed invisible to the intake scan
for 173 hours, mg-4d59), and when the fetch failed every check read "unknown".
The job instead runs through a **login shell**:

```
pogo service install-gh-watch      # com.pogo.ghwatch: /bin/zsh -c -l 'exec <pogo> gh-watch --oneline'
pogo gh-watch --force              # one run by hand, every detector sampled now
```

- **Schedule.** launchd fires it at :00, :15, :30 and :45 of every hour
  (`StartCalendarInterval`) and at load; each detector
  keeps its own `interval` and skips a fire on which it is not due. `--force`
  clears only that interval check — an unchanged finding set is still not
  re-mailed before `renotify_after`, and escalation clocks are kept. It was a
  `StartInterval` of 900s until mg-d8160; on the reference box that class never
  fired after the load (`runs = 1`, `pended nondemand spawn = interval`) while
  the calendar jobs beside it ran, so the detectors were dark between hand runs.
- **State between runs.** A per-fire process would otherwise make every fire
  each detector's first. `$POGO_HOME/gh-watch/state.json` carries each
  detector's last-sample time, last-mailed fingerprint and per-finding
  escalation clocks; `cache.json` carries the mg-scan caches, so an unchanged
  store costs no `mg show` forks (drellem2/pogo#179).
- **The record.** `state.json` is also the run's result: per detector, whether
  it armed (`armed` / `disabled` / `no_gh_binary` / `no_credential`), whether it
  sampled this run, the last sample's event details, and every issue state the
  last sample read (`lookups`), so "closed" is distinguishable from "checked
  nothing". It also carries the intake watch list this run resolved and its
  source (`intake_watch`), every run. `pogo gh-watch --json` prints it.
- **pogod's part** is a witness: it reads the record and raises A13 when a
  detector did not arm (`ghteardown_not_armed`, `ghintake_not_armed`,
  `ghintake_no_credential`, routed as before), when intake armed with an empty
  watch list (`ghintake_watch_empty`, to the intake mailbox; drellem2/pogo#121),
  or when the job has not written a
  fresh record for an hour of pogod's own awake time (`ghwatch_not_reporting`,
  to the coordinator) — the one failure the job cannot report about itself.
  The awake-time rule is what keeps a host wake from raising it before launchd
  has fired the job.
- **Events** carry `"agent": "gh-watch"`; the event types are unchanged.
- **What pogod still uses a token for — per call, never held (mg-37183).**
  pogod no longer fetches a token at startup. Its remaining GitHub children —
  the refinery's PR-body closing-keyword guard, its external-PR close,
  strandedwork's awaiting-review probe, and every git **network** operation
  (fetch, push, ls-remote) — get one from `ghtoken.ChildEnv` at the moment they
  are spawned, in that child's environment only. git is on the list because an
  https github.com remote's credential helper here is `gh auth git-credential`,
  which reads `GH_TOKEN` from the git child: without it, the refinery's push to
  an https remote (onethird_program, `~/.pogo`) exits 128. See [Per-call
  credentials in pogod](#per-call-credentials-in-pogod).

## Per-call credentials in pogod

pogod never holds a GitHub token in its own environment (mg-37183). Before, it
called `ghtoken.Ensure()` at startup, which harvested the token and
`os.Setenv`'d it into pogod — so every agent, gate and hook it spawned
afterwards inherited the secret, and a rotated token stayed stale until a
restart (mg-4d59). Now each child that needs GitHub asks
`ghtoken.ChildEnv(base)` as it is built: the same chain (ambient `GH_TOKEN` /
`GITHUB_TOKEN` in the child's base env → the user shell → `gh auth token`),
returned in the child's env slice and written nowhere else. A probe costs a few
milliseconds; nothing is cached, so a rotation reaches the next call.

A call site whose child runs under a deadline (`exec.CommandContext(ctx, …)`)
uses `ghtoken.ChildEnvContext(ctx, base)` instead: the same chain, with each
source also cut off at `ctx`'s deadline. Without it the fetch runs before the
timed child starts and is bounded only by each source's own 15s probe timeout,
so a hung `gh auth token` on a host with no ambient `GH_TOKEN` turned a 300ms
PR lookup into 15s (mg-c258b). When the deadline ends the fetch, the child
gets no credential and fails as the timeout it already is, and this is not
logged as the credential going unavailable. The bounded sites are ghpr
`Lookup`, `lookupPRBody`, `ghClosePR`, `fetchPolecatBaseRefs`, strandedwork
`Fetch` and freshen's network git. The rest have no deadline and keep
`ChildEnv`.

Converted call sites (non-test code):

| Where | Child | Why it needs a credential |
|---|---|---|
| `internal/refinery/closingref_gate.go` `lookupPRBody` | `gh pr view` | PR-body closing-keyword guard — INDETERMINATE (merge proceeds) without one |
| `internal/refinery/merge.go` `ghClosePR` | `gh pr close` | external-PR close after merge |
| `internal/ghpr` `Lookup` (refinery `lookupPR`/`openPRNumber`, strandedwork `GitHubOpenPR`) | `gh pr view` | PR push-back/close; awaiting-review probe |
| `internal/refinery/merge.go` `gitCmdOutput` — fetch / push / ls-remote / pull / clone only | `git` | the merge pipeline's fetch, push, branch delete, post-merge push and ls-remote; `fastforward.go`, `recovery.go`, `postmerge.go`, `prune.go` go through it |
| `internal/refinery/refinery.go` `validateTargetRef`, `remoteDefaultBranch`, `createTargetRef` | `git ls-remote` / `fetch` / `push` | submit-time checks and target-branch creation |
| `internal/refinery/submitbranch.go` `validateSubmitBranch` | `git ls-remote` | submit-time branch check |
| `internal/agent/api.go` `fetchPolecatBaseRefs` | `git fetch` | polecat spawn freshness fetch |
| `internal/strandedwork` `Fetch` | `git fetch` | stranded-work scan |
| `internal/freshen` `git` — network ops only | `git fetch` / `ls-remote` | worktree freshen |
| `internal/staleness` `gitNetOut` | `git fetch` / `ls-remote` | driftwatch's reference check |

Deliberately **not** given one: local git operations (rebase, rev-parse,
update-ref …; `ghtoken.GitNeedsCredential` decides, so a token never travels
further than a remote op); the refinery's quality-gate and deploy commands
(`sh -c`, repo-supplied code — handing them a secret is a decision this change
does not make; before mg-37183 they inherited pogod's copy); and agents
themselves, whose shells read `~/.zshenv`. pogo and macguffin use ssh remotes and
never needed it.

Logging is existence-only and transition-only: nothing while credentials are
available, one `ghtoken: per-call gh/git credential UNAVAILABLE` line (with each
source's reason, never a value) when the chain stops yielding, and one line when
it recovers.

What else read the retired startup line: `internal/staleness/nofire.go` parses a
`GH_TOKEN:` line, but it is the **nightly deploy's** (`pogo-deploy.sh`, in
`~/Library/Logs/pogo/pogo-deploy.log`), not pogod's, and is unaffected.

`cmd/pogod`'s `TestPogodNeverWritesGHTokenIntoItsOwnEnvironment` fails if a
`ghtoken.Ensure` call reappears in pogod; each converted package has a
`childcred_test.go` proving its child receives the credential and pogod's own
environment never does, with a no-credential control arm.

## The gh-issue teardown detector

The gh-issue workflow ends by closing the GitHub issue behind a carrier work
item. That last step can silently not run. mg-07ba reached `status=done,
stage: merge` with every promise in the thread fulfilled — but nobody closed
drellem2/pogo#89, and it sat OPEN for four days. Nothing noticed: from the
outside, a carrier that completed its teardown and one that skipped it are the
same three characters. The miss is an **absence**, and an absence emits nothing.

`pogo check-teardown` audits it on demand; `pogo gh-watch` (the
`com.pogo.ghwatch` launchd job — see [Where the gh-issue detectors
run](#where-the-gh-issue-detectors-run)) runs the same detector on a coarse
interval and mails `notify_to`. Both are **report-only** — neither
closes an issue nor comments, because posting on an external thread is
outward-facing and stays human-gated.

- **The predicate** is `workflow: gh-issue` + `status=done` + a `gh:` issue that
  is still open. Deliberately NOT gated on `stage:`, which is not reliably
  maintained on live carriers.
- **Issue state is a tri-state**: open, closed, or **unknown**. A `gh` call that
  fails — expired auth, rate limit, renamed repo, transferred or deleted issue —
  produces no "OPEN" token, so a parse that reads "not open" as closed would
  report every carrier clean at exactly the moment the detector went blind. Only
  a positive, parsed `CLOSED` clears a carrier; everything else is reported and
  counts as actionable.
- **A failure to measure is not a measurement (mg-dd22).** Keeping "unknown" out
  of "closed" was necessary and not sufficient. On 2026-08-04 one network blip
  made all 12 carriers in a batch report `indeterminate` — technically correct
  and useless: 6 were clean, 6 were real teardown misses, and the report looked
  like a completed scan. It recurred 13-for-13 fifteen hours later. Two changes:

  - **Network-class failures are retried** with doubling backoff (3 attempts,
    2s then 4s) before anything is reported. **Only** network-class: auth, rate
    limits and unclassifiable failures are repeatable, so re-running them
    reproduces the same error while spending the sample window.
  - **A non-answer is reported in a different shape from an answer.**
    `indeterminate` now means the lookup *worked* and its answer is unusable — a
    determination about the carrier. **`not checked`** means the lookup failed
    and the carrier was never audited — a fact about us. `pogo check-teardown`
    prints them under separate headings, `--json` carries `not_checked` and a
    `class` on every finding (`network`, `auth`, `rate_limit`, `subject`,
    `unclassified`), and the event log gains `blocked_count` and
    `failure_classes`. Today's network outage no longer has to be
    hand-separated from mg-03ea's auth gap by reading `gh`'s error prose.

- **An all-blind run is reported as a broken instrument, not as a result
  (mg-dd22).** When *no* scanned carrier reaches a verdict, the report leads with
  `SUSPECTED INSTRUMENT FAILURE`, the mail subject says the run measured nothing
  instead of carrying a count that reads like a finding, `instrument_failure` is
  set on the event, and `pogo check-teardown` exits **3** rather than 1 — so a
  schedule can tell "the detector found something" from "the detector could not
  run" without parsing the report. N carriers all failing at once is not what N
  broken carriers look like. It takes 2 scanned carriers to make the claim: from
  a sample of one, a blind run and a blind carrier are the same observation.

  A blind run also **does not touch the escalation clocks** below. It observed
  nothing, so it is no evidence that a miss cleared — and on a box whose network
  is ~50% intermittent (mg-0ffc), letting a blip reset those clocks would be a
  standing mechanism for keeping a forgotten finding forgotten.
- **Open on purpose.** A carrier whose issue is legitimately open (waiting on a
  reporter, say) declares it in the carrier body:

  ```
  gh-open: waiting on reporter for a format-patch — closing would retract the ask
  ```

  It then stops counting as a miss, but stays LISTED under "declared open".
  Suppression buys silence from the alert channel, not invisibility: a
  declaration that outlives its reason is the same silent absence the detector
  exists to catch. Nothing infers this line — a human writes it, so an
  un-annotated carrier always fails toward being noticed.
- **Scope.** Scans `status=done` by default. Archived carriers need
  `--archived`: each carrier costs a network round-trip, and the store holds
  ~80 archived carriers against a handful of done ones. That is a real coverage
  gap, stated rather than hidden — a carrier archived while its issue is still
  open is the most thoroughly forgotten case of all.
- **Notification policy.** A changed set of findings mails immediately; an
  unchanged set stays quiet until `renotify_after`. Neither extreme is safe:
  mailing every interval trains a human to filter the sender, but going
  permanently quiet after one notice is how #89 stayed open for four days.
- **Routing (mg-b586).** Findings go to `notify_to`, a **fleet** mailbox
  (the coordinator by default) rather than `human`. The finding is "our gh-issue workflow's last
  step did not run on carrier X" — a workflow failure the fleet chases, not a
  decision a human can action better than the fleet can. The same reasoning that
  set the cadence sets the recipient: a human mailed operational work he can
  only forward back learns to filter the sender exactly as surely as one mailed
  too often. It also keeps the mail contract intact — `human` gets urgent items
  and one batched daily digest, and this class belongs in the digest.
- **Escalation.** Once a **single** finding has persisted unbroken for
  `escalate_after` (72h), the notice also copies `human`. At that point the news
  is no longer the teardown miss but "the fleet is not clearing it", and that
  one *is* a human's to know. Escalation copies rather than redirects — the
  fleet still owns the remedy — and ages each finding separately, so a new miss
  arriving cannot reset an older one's clock. The clock is in memory, so a pogod
  restart restarts it; the daily fleet notice is unaffected. Disable escalation
  with a negative duration (`escalate_after = "-1s"`); zero means "unset, use
  the default".
- **Arming.** The runner is skipped entirely when `gh` is not on PATH. Without
  it every lookup is indeterminate, and reporting an environment gap as a wall
  of findings would get the detector muted before the run that matters.
- **Authentication (mg-03ea).** Being on PATH is not enough — a `gh` that runs
  but cannot authenticate also returns indeterminate for every carrier. launchd
  execs pogod directly, without a shell, so the daemon inherits an environment
  with no `GH_TOKEN` and every lookup failed with "populate the GH_TOKEN
  environment variable". `internal/ghtoken` repairs this — for the `pogo` CLI
  (`pogo check-teardown`, `pogo gh-watch`) with `ghtoken.Ensure()`, and for
  pogod's children with the per-call `ghtoken.ChildEnv` (mg-37183; see [Per-call
  credentials in pogod](#per-call-credentials-in-pogod)): when the environment has no token, a **user shell** is asked for
  one (`zsh -c` sources `~/.zshenv` on every invocation, so the secret stays
  where it already lives), and failing that **`gh auth token`** is asked for the
  credential gh already holds (mg-fb29). The token is never written to a plist, a
  log, or an error message — pogod logs only *where* the token came from, and the
  startup line **names the winning source** (`source=ambient` / `source=shell` /
  `source=gh-auth-token`), because with more than one source a line that does not
  say which one won can no longer answer the question it was added to answer.
  Sibling of
  `internal/pathenv`: that one fixes children that cannot be **found** under
  launchd, this one fixes children that run and cannot **authenticate**. The
  value is read per call in pogod (a rotated token reaches the very next child)
  and once per process in the CLI, which for `pogo gh-watch` is a fresh process
  on every fire.
  The failure mode is a return to indeterminate, which is reported, never
  mistaken for closed.

  **`gh auth token` is what makes "no credential" a decidable fact.** It is the
  one link of the proposed configurable chain that writes no new copy of the
  secret — it reads a credential gh already holds — which is why it ships while
  the rest (an env-var name, a token file, a token command) stays reserved on
  mg-7d62 as a secret-handling decision. Its value is less the extra host it
  rescues than what it lets a caller conclude: before it, "no token harvested"
  did **not** mean "gh cannot authenticate", because `gh auth login` writes a
  `hosts.yml` this package could not see. After it, it does, and `pogo gh-watch`
  arms the gh-issue intake detector on exactly that predicate. A non-zero exit
  from `gh auth token` is **ordinary**, not a fault — a host that never ran `gh
  auth login` is a normal host — and nothing anywhere parses gh's stderr to
  classify anything: an English-message matcher stops working *silently* the
  first time gh rewords it. Residual, stated: it answers for gh's **default
  host**, so a fleet authenticated only against a GitHub Enterprise host would
  read as unauthenticated here.

  **Verifying — not with `ps` on pogod.** `ps eww -p <pid> | grep GH_TOKEN`
  shows only a process's **exec-time** environment, so it could never see
  `ghtoken.Ensure()`'s post-exec `os.Setenv` — the false negative behind two
  wrong "the daemon is tokenless" reports. Since mg-37183 pogod has no token
  at all and no longer logs a `GH_TOKEN:` startup line, so neither `ps` on pogod
  nor pogod.log can show a credential. The observable that changed is pogod's
  **children**: an agent pogod spawned after the change has no `GH_TOKEN` in its
  exec-time environment (`ps eww <agent pid>`, pid from `pogo agent list`; its
  shells still read `~/.zshenv`), while a gh/git child spawned by the refinery
  carries one for its lifetime only.

  Because every unit test in the package injects its lookup, they all pass just
  as happily when the real `gh` is unauthenticated. The guard against a silent
  re-break is therefore a **live control** that calls the real `gh` under a
  reproduction of launchd's minimal environment, against two issues whose state
  is externally known, and keeps the *failing* arm permanently:

  ```
  POGO_GH_TEARDOWN_CONTROL=1 go test ./internal/ghteardown/ -run TeardownTokenControl -v
  ```

  The raw arm must report `89=indeterminate 91=indeterminate` (the bug, still
  reproducible without the repair) and the repaired arm `89=closed 91=miss`. It
  needs network and a credential, so it is opt-in rather than part of
  `./test.sh`. A detector that only ever returns indeterminate must not be
  trusted as passing — that is what this control exists to make impossible.

```toml
[gh_teardown]
enabled = true             # default true; skipped when `gh` is unavailable
interval = "1h"            # coarse sample cadence (default 1h)
renotify_after = "24h"     # unchanged findings re-mail after this (default 24h)
notify_to = "mayor"        # mailbox findings go to (default [agents] coordinator, a FLEET box —
                           # name a PM here if one owns the gh-issue workflow)
escalate_after = "72h"     # one unresolved finding also copies `human` after this
                           # (default 72h; negative disables, zero means default)
```

Exit status of `pogo check-teardown` is **0** when nothing is actionable, **1**
when anything is found, and **3** when the run reached no verdict at all, so a
schedule or CI step can gate on findings without treating a blind run as a clean
one — or as a finding.

Source of truth: `internal/ghteardown/`.

## The gh-issue intake detector

The sibling of the teardown detector at the **other end** of the same workflow.
That one catches a carrier that finished while its issue stayed open; this one
catches an issue that never got a carrier at all.

A delivered `[gh]` mail can be dropped with nothing noticing. drellem2/pogo#99
was filed 2026-07-29 at 18:53:58Z; the poller mailed the coordinator 46 seconds
later, and again 20 minutes after that when Daniel commented. Both mails were
delivered. Neither produced a work item, and the issue went **~10 hours** with no
carrier — invisible to `mg list`, to `mg list --tag=gh-issue`, and to every other
board the fleet reads. Its paired issue #100, filed 19 minutes later, *was*
carried, so a pair filed to be considered together got split and the untracked
half went dark. It surfaced only because a PM ran an open-issue sweep by hand,
early, on a hunch.

Neither the poller nor mail delivery failed. What failed was follow-through, and
the coordinator prompt already names the failure mode and prescribes the fix
(`mg mail read` marks a message read immediately, so act-then-mark plus an
end-of-turn unread check). **Prescribing it was not sufficient — there was no
detector, only an instruction.** The set difference between open issues and
carried refs is trivially computable and nothing computed it.

`pogo check-intake` runs it on demand; pogod runs the same detector on a coarse
heartbeat interval. Both are **report-only** — neither files a work item nor
comments on an issue, because what an issue *is* (triage, duplicate, out of
scope, a question) is a judgement that stays with the coordinator.

- **The predicate** is the `gh:` **body marker**, at any work-item status
  including archived and shelved. Deliberately not the `gh-issue` tag (a carrier
  filed without the tag is still a carrier, and treating it as absent produces a
  finding nobody can clear) and deliberately not a title match (titles drift; the
  marker is a declaration, and it is the state carrier the playbook defines). For
  intake the question is only "does a carrier exist at all", so an archived
  carrier answers it yes.
- **A ref counts only on a structural line**: one starting with `gh:`, outside
  blockquotes and outside fenced code blocks. Prose citing an issue does not make
  an item its carrier — mg-039b's own body quotes the marker syntax and cites #99
  repeatedly, and a loose parse would have let the ticket silence its own
  positive control.
- **Both blind spots are named outcomes, not silences.** A failed `gh issue list`
  yields no issues, which folded into the scan would read as "no open issues,
  nothing uncarried, all clear" — so an unreadable repo is reported as a finding.
  A carrier scan that examined **zero** work items yields no carriers, which
  folded in would read as "every open issue is uncarried" — a wall of findings
  that is entirely an artefact of the scan, so it is reported as a **blind scan**
  instead. Opposite shapes (one silently clean, one loudly wrong), identical
  consequence: the detector stops being trusted.
- **Grace window.** An issue younger than `grace` (30m) is listed as **fresh**
  but never alarmed. The poller mails within ~60s of an issue being filed and the
  coordinator needs a turn to read it and file the carrier; alarming inside that
  window would fire on every new issue, and a detector that fires on the happy
  path gets muted. A negative `grace` reports immediately.
- **Ambiguous short ids are resolved, not reported.** Short ids are 4 hex digits,
  so the store collides: 12 pairs of archived twins in different monthly
  partitions already share an id, and `mg show <id>` refuses to guess between
  them. The first real run of this scan died on exactly that. The refusal is
  resolvable — the error names the colliding paths and mg accepts
  `<id>@<partition>` — so a collision is retried per partition and both twins'
  refs count. Anything still unreadable is listed as a **coverage gap** but is not
  actionable on its own: an item whose body cannot be read is an item whose
  marker cannot be seen, so it can only cause a *false* uncarried finding, never
  silence about a real one. Total blindness is a different fact and stays
  actionable via the blind-scan finding.
- **Notification policy is by condition, not by message.** A changed set of
  findings mails immediately — a newly uncarried issue is news. An unchanged set
  stays quiet until `renotify_after` (24h), so an issue uncarried for a week costs
  one mail a day rather than one a sample. Crossing the escalation threshold is
  itself a change and mails at once, so a slow renotify interval cannot postpone
  escalation.
- **Routing: the coordinator, not the PM and not `human`.** This is where the
  intake detector parts company with its sibling. The remedy for an uncarried
  issue is to file a carrier and dispatch triage, and the coordinator is the only
  agent that does either — "alarm the agent that can act". `human` would land it
  in a maildir carrying ~990 unread messages, where it could only be forwarded
  back. There is an added reason here: the failure being detected *is* a
  coordinator failure, so mailing the coordinator closes the loop on the agent
  whose dropped mail created the gap.
- **What happens if the coordinator is down.** The notice does not evaporate: mg
  mail is a durable maildir, so it waits, and the finding is recomputed from live
  state every interval regardless of who read what. But a durable notice nobody
  acts on is still an uncarried issue, so once a **single** issue has gone
  uncarried for `escalate_after` (4h — far shorter than the teardown detector's
  72h, because an uncarried issue is a reporter waiting with no acknowledgement
  and no record anywhere) the notice also copies `human`. At that point "the
  coordinator is not handling this" has become the news. Escalation ages each
  issue separately, so a new finding cannot reset an older one's clock.
- **The watch list** comes from `repos` if set, else from the issue poller's own
  state directory (`$POGO_HOME/gh-issues/seen-<owner>-<repo>.json`), else it is
  **empty** and the detector examines nothing. `pogo gh-watch` and
  `pogo check-intake` both read `repos`; `check-intake --repo` overrides it, and
  the report names the source (`--repo`, `config`, `poller state (...)` or `no
  repos configured`). Until drellem2/pogo#121 `check-intake` never loaded the
  config, so `repos` had no effect on it. There is no built-in repo list:
  one used to name pogo's own upstream repos, which meant an install that
  configured neither source reconciled a stranger's issue tracker against its
  local work items (mg-f04b).
- **An empty watch list is a finding: a BLIND WATCH LIST** (drellem2/pogo#121).
  Zero repos lists zero issues, so "0 uncarried" means nothing was looked at.
  It used to be reported as clean — `check-intake` exited 0 and the job emitted
  `gh_intake_watch_clean` with `scanned=0`. Now, like a blind store, it is
  actionable: `check-intake` exits 1, the report leads with a `BLIND WATCH
  LIST` banner, the job mails it (`blind_watch_list=true` on
  `gh_intake_watch_fired`), and pogod raises the A13 condition
  `ghintake_watch_empty` to the intake mailbox when the detector is armed and
  the job's record (`intake_watch` in `state.json`) carries an empty list. If a
  host should watch nothing, set `enabled = false`. Reading the poller's state rather than duplicating its list is
  the point: a repo added to the poller is covered on the next `pogo gh-watch`
  fire with no second edit to forget. It reads *state*, not the sent ledger — so a poller
  that is stopped, wedged, or has never delivered a mail still yields a correct
  watch list. The report says which source it used.
- **Why not in the poller?** The poller holds the *sent* side of the ledger, which
  is a real argument for putting the reconciliation there, and it was declined for
  three reasons. The sent ledger is the **wrong population** — what matters is not
  "did we mail about this" but "does a carrier exist for this open issue", and
  GitHub's open-issue list is authoritative. The poller is a standalone utility in
  another repo, deliberately kept a dumb transport. And decisively: it would make
  the poller responsible for the coordinator's follow-through while giving it no
  way to notice its own, where pogod already has the durable mail, condition
  annunciation, and escalation path this needs.
- **Arming.** Skipped entirely when `gh` is not on the `pogo gh-watch` job's
  PATH, since every repo lookup would fail and the runner would report an
  environment gap as a wall of unreadable repos. That state (read by pogod from
  the job's record) raises the A13 condition
  (`ghintake_not_armed`) to the intake mailbox — a separate notice from the
  teardown detector's on the same row, because one root cause with two readers
  needs two notices or one reader learns nothing.
- **Arming also requires a CREDENTIAL, not just the binary (mg-fb29).** Same
  argument, one step further: a `gh` that runs and cannot authenticate fails
  every repo lookup for one global reason, and the runner would report that one
  reason as N unreadable repos. The predicate is `internal/ghtoken`'s result,
  evaluated **once per `pogo gh-watch` run** — never by inspecting the per-repo
  failures. Without a credential the detector does not arm, the run records
  that, and pogod raises the A13 condition `ghintake_no_credential` from the
  record; its remedy (`gh auth login`, or an export in `~/.zshenv`; no restart —
  the next fire re-reads it) has nothing in common with the PATH case's, which is why it
  is a separate id rather than a sentence added to the other notice. The two are
  ordered: a host with no `gh` is told about `gh`, never about a credential it
  could not have obtained anyway.
- **An unreadable repo now names its cause, in three shapes.** Before this, one
  message covered every cause and listed *"expired or missing gh auth"* first
  among four equally-weighted guesses. It was wrong in both directions. On
  2026-08-14 it mailed *"2 unreadable repo(s)"* four times, leading with the auth
  guess, while the credential was valid with full scopes and the actual cause was
  a network/DNS outage corroborated by four other instruments in the same minutes
  (mg-c058) — and in the mirror case a genuinely missing credential arrived as N
  repo findings, none of which named the one thing to fix. So:
  - **credential missing** → one `NO GITHUB CREDENTIAL` finding, with the failed
    repos listed as its consequences and `gh auth login` as the single remedy;
  - **credential present** → the repo errors are reported with *"a credential WAS
    configured (source=…)"*, and the remaining causes are **ranked** — network/DNS
    first, then rate limiting, then a renamed repo, then an expired or revoked
    credential **last but not excluded**, since a startup predicate cannot see a
    revocation since;
  - **not evaluated** → says so, and claims nothing in either direction.

  The distinction reaches the **mail subject**, not just the body, because the
  subject line is the part that gets skimmed and forwarded — this ticket's own
  title came from one that counted repos instead of naming a cause. The subject
  states what was measured (*"a gh credential WAS configured"*) rather than the
  conclusion (*"not an auth fault"*), which the snapshot cannot support.

```toml
[gh_intake]
enabled = true             # default true; skipped when `gh` is off PATH, and
                           # also when no GitHub credential can be established
interval = "15m"           # coarse sample cadence (default 15m)
grace = "30m"              # how long an issue may go uncarried before it counts
                           # (default 30m; negative reports immediately)
renotify_after = "24h"     # unchanged findings re-mail after this (default 24h)
notify_to = "mayor"        # mailbox findings go to (default the coordinator, the ACTOR)
escalate_after = "4h"      # one uncarried issue also copies `human` after this
                           # (default 4h; negative disables, zero means default)
repos = ["owner/repo"]     # explicit watch list (read by gh-watch AND check-intake);
                           # unset falls back to poller state, then to watching
                           # nothing, which is reported as a blind watch list
```

Exit status of `pogo check-intake` is 0 when nothing is actionable and 1 when any
uncarried issue, unreadable repo, blind scan, or blind watch list is found, so it
can gate a schedule or CI step.

Source of truth: `internal/ghintake/`.

## The scheduler-completion deficit detector (ack-watch)

Since mg-a754 every scheduler fire carries a completion token and the agent
redeems it with `pogo schedule ack` when the fire's work is done. The scheduler
keeps `fires_delivered` / `fires_completed` / `unacked_streak` on each persisted
entry, and `pogo schedule list` renders them. **Nothing read them.**

On 2026-07-29 at 01:52 the table read:

```
mail-check-architect     751/757
mail-check-pa            753/757
mail-check-pm-onethird   751/757
mail-check-pm-pogo       270/757   <-- 36%
```

`pm-pogo` had been completing about a third of its mail-check fires **for its
entire run**, and the only path to noticing was a human reading that table and
comparing rows. Every liveness instrument said healthy — process alive,
`pogo agent diagnose` reporting `health=healthy` with last-activity 0s ago, PTY
output flowing. Claude Code's working spinner *is* PTY output, so no
output-based stall check can fire on a spinning agent. The completion ratio is
the one number that saw through it, because it measures **completed work**
rather than liveness.

`pogo check-acks` runs the detector on demand; pogod runs the same one on a
coarse heartbeat interval and mails `mayor`. Both are **report-only** — neither
nudges, restarts, nor unregisters anything.

- **The comparison is cross-agent, not self-historical.** `pm-pogo` was always
  broken; there was no regression for a self-comparison to find. A schedule is
  judged only against **peers**: same kind, same cadence, and a comparable
  number of fires since registration. 36% against ~99% on an identical cadence
  is a per-agent fault; everyone dark at once is a scheduler or fleet fault, and
  is reported once as a `COHORT DARK` rather than as N per-agent alerts.
- **Every trigger describes NOW, not a lifetime (mg-c232).** The cohort rule used
  to fire on the median of the cohort's **since-registration** ratios against the
  75% floor, and a cumulative ratio is monotone in past damage: no amount of later
  health pulls it back. On 2026-08-10 two outages that had **already ended** — the
  crew stopped 01:56–12:40Z, a network loss 14:24–17:15Z — put ~80 dead fires into
  every 10-minute schedule, the cohort median went 40% → 36% → 26% over a day the
  fleet spent *recovering*, and `1 whole cohort below the completion floor` stayed
  escalated to the mayor for **61 hours**. Its only exits were being ignored and a
  counter reset, and resetting the counter hides the signal rather than clearing
  it. The cohort rule now judges the **absolute completion rate over the trailing
  `blackout_window`**, behind the blackout arm's liveness gate, restricted to one
  cohort's schedules — so it clears on its own once the cohort completes fires
  again. Swept against this fleet's real events log for 2026-08-01…13: 274 judged
  samples, 77 firing, in **six bounded episodes, every one of which ended**. The
  instrument it replaced fired on 67 of 67 samples and ended none of them. The
  lifetime median is still rendered, labelled *context, not the trigger*.
- **The per-schedule rule keeps its lifetime ratio, plus a one-way veto.** A
  lifetime average is what makes turn-length noise cancel (see "What the ratio
  actually measures" below), so windowing that rule would trade one false-alarm
  source for another. Instead the recent window may **retire** a per-schedule
  finding — the schedule is below its peers over its history and is completing its
  fires now — and may never raise one. Because no branch of that check can create
  a finding, a statistic too noisy to trigger on is safe to acquit on. Retirements
  are counted as `retired_recovered` rather than dropped silently, so a newly
  quiet report is readable as "the fleet recovered" rather than "the detector
  stopped looking". A schedule with fewer than 6 fires in the window is not
  evidence of recovery and the finding stands.
- **No outage-suppression list, on purpose.** mg-c232 asked whether a cohort
  finding should be suppressed on a recent outage marker, the way stall-watch
  suppresses on a recent `system_wake`. Windowing subsumes it: an outage that
  ended leaves the trailing window by itself, with no list of causes to keep
  current. A suppression list would have to name every cause — model API, network,
  credentials, host sleep — and fail silently on the first one nobody added. The
  `system_wake` and restart suppressions stay, because those describe a distorted
  *measurement* (replayed fires, zeroed counters) rather than a fault that ended.
- **Two gates, not one.** A finding needs a rate **both** far below the peer
  median (`min_gap`, 20 points) **and** below an absolute floor (75%). They are
  tuned together: since a median cannot exceed 1, the floor would be dead weight
  if `1 - min_gap <= floor`. At the defaults the floor is what actually decides
  for a high-performing cohort, which is every healthy cohort observed.
- **Re-registration zeroes the counter, and that is load-bearing.** Registering
  a schedule with an existing `--id` *replaces* the entry, resetting
  `fires_delivered`/`fires_completed` to zero. Every crew agent re-registers its
  mail-check on startup, and mg-42ac made the redeploy nightly — so a naive
  absolute-floor rule would flag the whole crew every morning. Measured
  2026-07-29 03:03: `mail-check-mayor 6/7` before re-registration, `—` after,
  with one `pogo schedule` call in between. The detector treats a reset counter
  as what it is — a known-benign event after which the ratio is
  unrepresentative — via the same mechanism that handles `system_wake`. It does
  **not** try to preserve the counter across re-registration: a preserved ratio
  would mix fires from before and after a cadence or prompt change and describe
  no single regime.
- **Suppression.** A `system_wake` inside the settle window (30m) suppresses the
  whole report — post-sleep replay makes stale acks expected — as does the first
  30 minutes after a pogod restart. Both emit an `ack_watch_suppressed` event, so
  a deliberate silence is distinguishable from a clean scan.
- **What is deliberately not judged.** Schedules with a fresh counter, with
  fewer than 20 fires, that are not recurring, or with no comparable cohort are
  reported as **not judged** with a count per reason. They are unjudged, not
  healthy — a detector that lets "nothing measurable" read as "nothing wrong"
  reproduces the bug it was built to end.
- **A correct silence is recorded too.** A sample that ran and found nothing
  emits `ack_watch_clear` with `scanned`, `eligible` and the four skip counts
  (mg-ddf7). A silent correct outcome and a control that is not running are
  otherwise the same observation — and `eligible 3 of 41` and `eligible 41 of 41`
  are both no-findings, of which only one is a clean bill of health. Emitted on
  every clear sample, not only on transitions.
- **What the ratio actually measures — read this before tuning anything.**
  `FiresCompleted/FiresDelivered` is *exactly* the reciprocal of the agent's mean
  attention gap in cadence periods (measured to zero residual across 114
  schedules, mg-ddf7). An agent whose turns run longer than its cadence therefore
  **cannot** score 100%, however diligent: on the 2026-07-29 storm night `pa`
  acked every token it was handed and read 83%. Read the deficit as **delivery,
  not diligence**, and read `⚠ N unacked` — the run length — for the wedge this
  detector exists to catch, because it is the statistic that does not saturate.
  `pogo check-acks --populations` splits any deficit by mechanism. Two repairs
  have already been rejected with reasons recorded in `internal/ackwatch`; see
  [ack-deficit-populations-2026-07-30.md](investigations/ack-deficit-populations-2026-07-30.md)
  before proposing a third, and validate it against storm data rather than calm.
- **Never-acked.** A schedule with hundreds of fires and zero acks *is* a
  finding when the majority of its peers do ack — deliberately going beyond
  `scheduler.Entry.CompletionTracked`'s "untracked = unknown", because the
  cohort supplies the evidence that acking is expected here. A cohort where
  **nobody** has ever acked stays unknown; `pogo schedule completion` reports the
  tracked count for that case.
- **Routing.** Findings go to `notify_to` (`mayor`): the remedy is
  `pogo nudge <agent> --immediate` or a doctor restart, which is coordination
  work. A **standing** finding also copies the escalation box after
  `escalate_after` (24h, shorter than gh-teardown's 72h) — the coordinator is
  itself a crew agent and can have the exact defect being reported (mg-d385, the
  same night), so an alert routed only to the patient reaches nobody.
- **Notification policy.** Findings are fingerprinted by **identity**, not by
  rate: a ratio drifting from 36% to 34% is the same finding and must not
  re-mail. A changed set mails at once; an unchanged set waits `renotify_after`.

### The second arm: FLEET BLACKOUT (mg-e2a4)

Everything above is **peer-relative**, and a peer-relative test keys on
**dispersion**. The worse an outage is the more *uniform* it is, so that arm is
weakest exactly where the failure is worst: when every schedule degrades in
lockstep the median falls with the members and no gap clears `min_gap`.

Measured, 2026-08-09. Every agent stopped completing turns at ~12:50Z and
resumed at ~17:20Z (`ENOTFOUND` on the model API). `pogo schedule list` showed
every mail-check carrying the **same** `⚠ 27 unacked` — 27 × 10 min = 4.5 hours.
Over 13:20–17:20 the events log holds 251 `scheduler_fire_delivered` against
**3** `scheduler_fire_completed`. And every `ack_watch_fired` that day, including
the one at 16:12:59 in the middle of it, reported `deficit_count: 0`. A
100%-dead fleet produced zero per-schedule findings, because there was no
outlier to find.

So there is a second arm that keys on the **absolute** completion rate:

- **What it measures.** Fires delivered vs. fires completed across the fleet over
  a trailing **3 hours**, read from **events**, not the counters. No median, no
  peer set, nothing compared to anything — it gets *more* confident as the failure
  becomes more uniform, the exact inverse of the peer arm. Fires when the windowed
  rate is ≤ 10% with ≥ 24 deliveries across ≥ 3 schedules and ≥ 3 agents.
- **Two false-positive paths, both measured and both gated.** "Fires delivered,
  nothing completed" describes three situations and only one is a fault.
  1. *The fleet is not there.* Between 00:00 and 09:30Z on 2026-08-09 the
     scheduler delivered ~30 fires an hour and completed **zero**, every hour, all
     night — no crew agent was running. Ungated, this mails a person at 4am
     nightly, which is strictly worse than the silence it replaced. So the arm
     judges **running** agents only, and only those up for the *whole* window: a
     spawn 40 minutes ago cannot speak for the last three hours, and that produced
     a measured false positive at 10:00Z right after the crew came up.
  2. *The fleet is working in long turns.* A fire is only ackable at the end of an
     agent turn, so completions arrive in bursts — the same day had a **two-hour**
     stretch, all six agents up and working, with 84 fires delivered and none
     completed.

  The window was swept against that day's real log to pick the shortest value
  with no false positive: 1h → 9 FPs, 2h → 4, 2h30m → 1, **3h → 0**, 4h → 0. With
  both gates the arm fired on 4 samples across the whole day, all inside the
  outage.
- **The cost is stated, not hidden.** Detection lands about **three hours** into
  an outage, not thirty minutes, and an outage shorter than roughly three hours
  is not caught by this arm at all — no completion-based measurement can separate
  it from healthy bursty acking any sooner. Three hours is still the difference
  between a notice and none: on the day this was filed nothing reached a person
  for 4.5 hours and the human found out because it was his own wifi. Do not
  shorten the window without re-running the sweep on data containing a real
  outage.
- **Why events.** The counters are lifetime totals, so a low cohort median cannot
  tell "dead right now" from "carried a bad ratio for days"; and they are zeroed
  by re-registration, after which `min_fires` blinds the counter arms for over
  three hours. An outage starting just after the nightly redeploy is invisible to
  anything reading the table. That diagnosis was written when this arm was added
  and left the **cohort** rule running on the instrument it diagnosed; mg-c232 is
  the 61-hour escalation that cost, and the cohort rule now reads the same window
  (see "Every trigger describes NOW" above).
- **What the cohort rule still adds over this one.** A blackout aggregates every
  schedule of every running agent, so a single cohort going dark while the rest of
  the fleet works is averaged away. "Every sweep is failing while mail-checks are
  fine" is visible to the cohort rule and invisible here.
- **Routing is structural, not a timer.** A blackout copies the escalation box on
  its **first** sample, ignoring `escalate_after` entirely — including a negative
  value, which disables the *age*-based escalation only. `notify_to` is an agent,
  and the subject of the finding is that no agent is completing work: on
  2026-08-09 the one notice a dead fleet produced was addressed to a coordinator
  whose own mail-check carried the same 27 unacked fires. The asymmetry that makes
  the out-of-band path work is that **pogod survived** — it kept sampling and
  writing while every agent it hosts was inert, and the escalation box is polled
  out of process, so no fleet agent, agent turn, or ack sits on that path. Set
  `[agents] escalation_box` if a relay agent owns `human`.
- **The recipient is checked against the population.** `ack_watch_fired` carries
  `notify_to_stalled` and `escalate_to_stalled`. If the escalation box is itself
  one of the stalled agents the mail says so in as many words, because that state
  — an alarm with no recipient outside the outage — is this defect one level in.
  A blackout notice every recipient refused emits
  `ack_watch_blackout_unreported`.
- **It renotifies on its own clock.** `blackout_renotify` (30m, the sampling
  interval) replaces `renotify_after` while a blackout stands. 6h is right for
  "one schedule lags its peers" and wrong for "nothing has completed a fire": the
  4.5-hour outage began and ended inside one 6-hour shadow, and a second identical
  outage 30 minutes later would have been suppressed entirely. Repetition is the
  signal here — the notice leaves for an out-of-process reader with no
  acknowledgement path back, and the all-clear is the notice stopping.
- **Blind is not calm.** A window that could not be measured — no measurement
  supplied, no running-agent set supplied, unreadable events log, too few
  deliveries, too few agents old enough to judge — is reported as
  `blackout_blind` with a reason, on both the fired and the `ack_watch_clear`
  paths (`blackout_judged`), and rendered in `pogo check-acks`. Zero completions
  is what a blackout *looks* like, so a failed read must never arrive looking
  like a measurement of zero. The cohort rule shares the window and therefore the
  blindness, and reports it the same way under `cohort_blind` / `cohort_judged`;
  a cohort with too little traffic to judge (a daily cadence inside a 3-hour
  window) is listed under `cohort_not_measured` rather than counted as healthy.
- **The one gate it keeps** is the disruption suppression: after a `system_wake`
  or a restart the traffic describes a regime that has just ended. The cost is
  bounded at 30 minutes, and unlike `min_fires` it does not scale with the
  cadence.

```toml
[ack_watch]
enabled = true             # default true; inert when no cohort can be formed
interval = "30m"           # coarse sample cadence (default 30m)
renotify_after = "6h"      # unchanged findings re-mail after this (default 6h)
blackout_renotify = "30m"  # renotify window while a FLEET BLACKOUT stands
                           # (default 30m — must be shorter than renotify_after)
notify_to = "mayor"        # mailbox findings go to (default [agents] coordinator)
escalate_after = "24h"     # one standing finding also copies the escalation box
                           # after this (default 24h; negative disables the AGE
                           # escalation, zero means default). A FLEET BLACKOUT
                           # escalates on its first sample regardless.
```

Exit status of `pogo check-acks` is 0 when nothing is actionable and 1 when any
deficit is found, so it can gate a schedule or CI step.

A default `pogo nudge` cannot reach the agent this typically finds: it waits for
2s of PTY silence, and a spinner guarantees that silence never arrives. Use
`pogo nudge <agent> --immediate`.

The detector's statistical knobs (`min_fires`, `min_peers`, `scale_band`,
`min_gap`, `floor`, `settle_after`, and the blackout arm's `blackout_window`,
`blackout_rate`, `blackout_min_deliveries`, `blackout_min_schedules`,
`blackout_min_agents`) are
compiled-in defaults in `ackwatch.Params` rather than config keys — they are
tuned against a specific observation and a wrong value produces either a
false-positive storm or silence, neither of which should be one line of TOML
away. Only the two routing/cadence knobs above are configurable, because "which
box does a person actually read" and "how often may this shout" are facts about
the deployment.

Source of truth: `internal/ackwatch/`.

## The pointer waker (wake-watch)

An agent is woken when there is something for it to do, and only then
(mg-5496). wake-watch was phase 1 of that rollout's 4; since phase 2
(mg-aa74) it is the only wake a polecat has. It tails macguffin's own
`~/.macguffin/events.jsonl` and acts on what that log already records.

- **Arrival.** A `mail.sent` to a running agent, addressed by its name or by
  the work-item box of the item it holds, gets ONE pointer nudge. So does an
  assignment: a `work.edited` with `fields=assignee` whose `assignee_after` is a
  running agent or `blocked:<agent>`, or a `work.created` whose item has an
  assignee. `work.created` does not carry the assignee today, so it is read from
  the item. The pointer is built by pogod and is **at most 100 bytes, enforced in
  code**. The command to run comes last, because the end of a line is the part
  that survives (mg-8a70). Examples:
  `mail from mayor: "please rebase" — mg mail list e00c` and
  `assigned: mg-1234 "fix the parser" — mg show mg-1234`. A recipient gets at
  most one pointer per `coalesce`, and anything arriving inside that window goes
  out as one pointer with a count (`2 new, latest …`).
- **Recovery.** Every `recovery_interval`, for each running agent, wake-watch
  takes the oldest mail with no `mail.read` and the oldest assignment the agent
  has not claimed or edited. Past `renudge_after` it re-sends the pointer
  (`still unread: …`), at most once per `renudge_every` and up to
  `max_renudges` times. After that it emits `wake_unconsumed` and mails the
  coordinator once. The mail names the item's status
  (`assignment mg-1234 (status available)`). Work that belongs to the
  coordinator itself gets the event only, with `notified=false
  reason=recipient_is_coordinator`. Recovery does not mail the coordinator about
  itself.
  Before it re-points an assignment, recovery looks up the item's status. An
  item that is **shelved**, **snoozed**, or **pending** (an unmet `depends:`) is
  one its assignee is right not to consume. It is never re-pointed or
  escalated. Its clock restarts on each pass that finds it held, and any budget
  already spent is dropped, so age counts only time the item could be acted on.
  This needs a lookup rather than an event, because macguffin emits no event
  when it promotes a pending item to available (macguffin#45, pogo#241).
- **Bounce.** Mail to a name that belongs to an agent that is not running gets a
  mail to the sender (if the sender is running, or is `human`) and to the
  coordinator: `recipient <x> is not running; your mail is unread in <box>`. That
  covers a reaped polecat, its work-item box, and a parked or configured-but-absent
  crew agent. Mail to a box that is no agent's, such as `human`, is neither pointed
  at nor bounced.
- **Retry.** A pointer whose send FAILED (the recipient was down or
  restarting, or the text was mangled into a just-spawned agent's kickoff
  prompt) is re-sent once the recipient is next seen running and has been
  running for at least 20 seconds. Retry *n* waits *n*×20s after the failure,
  up to 3 retries; a failed pointer also rides along with the recipient's next
  fresh pointer. Only triggers still unread or unclaimed at send time are
  re-sent, the queue is kept in `state.json` across a restart, and it is
  suspended while blind. The failed `wake_pointer_sent` carries `will_retry`,
  and a re-send carries `retry: <n>`. Past the budget, recovery's re-nudge
  after 15 minutes is the next attempt (mg-35a7e).

Every decision is an event in `events.log`, the silent ones included:
`wake_pointer_sent`, `wake_renudge`, `wake_unconsumed`, `wake_bounce`,
`wake_pointer_skipped` (self-sent, self-assigned, not an agent's box, pogod's own
mail), `wake_watch_armed`, `wake_watch_blind` and `wake_watch_sighted`. Each
carries the recipient, the trigger event, the msg id or item id, and `text_len`,
the length of the text sent. While `[events] corr_tag_prefix` is set and
`corr_is_msg_id` is on, `wake_pointer_sent` also carries `corr`, equal to its msg id (see
[Event correlation](#event-correlation-events-corr_tag_prefix)).

**A missing `events.jsonl` means no data, never no mail.** While the file is
absent, wake-watch is blind: it records `wake_watch_blind` once and suspends
recovery rather than re-nudge from a model that can no longer see reads. A
replaced file, whether rotated, rebuilt, or given a new inode, is read from its
start. Only events younger than 10 minutes count as arrivals, and a msg id
already seen is never pointed at twice. **A restart does not re-point old
mail**: the byte offset, the file's identity, the re-nudge budget and the names
of agents seen are kept in `$POGO_HOME/wakewatch/state.json`. With no state
file, only events written after start are arrivals.

**For a polecat the pointer is the wake.** pogod registers no mail-check timer
for a polecat (mg-aa74), so a pointer that fails is caught only by
`pogo check-strandedmail`. A crew agent's `mail-check-<name>` timer, if it has
one, is that agent's own `pogo schedule` registration; wake-watch points at its
mail whether or not the timer exists.

`pogo check-wakewatch [--since 24h] [--json]` measures the pointer against those
timers. It was the gate for dropping the polecat timer. It joins every
mail a timer-driven mail-check turn read (a read in one of the fire's boxes
within 10 minutes of a `mail-check-*` fire) against the pointers sent before it.
It prints the misses: `MISS` (no pointer), `MISS-LATE` (the only pointers came
after the read and none was delivered) and `MISS-FAILED` (a pointer was attempted
before the read and never delivered, then or later). Every other row is
explained: `COVERED`, `DELIVERED-LATE` (no pointer was delivered before the
read, but one was delivered after it: the timer won the race; the row shows
the send-to-pointer lag and the report shows the longest), `BOUNCED`,
`SKIPPED`, `PRE-ARM` and `NO-SEND-RECORD`. It exits 1 on any miss and 3 when it is blind.

```toml
[wake_watch]
enabled           = true
coalesce          = "60s"
recovery_interval = "5m"
renudge_after     = "15m"
renudge_every     = "15m"
max_renudges      = 3
lookback          = "24h"
```

## The missing-mail-loop announcer (deaf-watch)

An agent with no `mail-check-<name>` schedule can be mailed, and **nothing will
ever wake it to read the mail**. Every coordination path this fleet has runs
through mail, so such an agent is unreachable — while its process is alive, its
PTY output is flowing, and every liveness instrument reads green. mg-de08 spent
two hours of a fleet-wide mail outage on exactly that.

`pogo agent diagnose <name>` has reported this as `health=no_mail_loop` since
mg-de08, and mg-738f widened it to the **deaf survivor**: an `auto_start=false`
agent someone turned on, running with its loop dead underneath it. Both were
correct. Until mg-032b neither was **loud**: the only consumer was a subcommand
that takes the agent's *name* as an argument, and not knowing which name to type
is what this fault looks like from the outside. It was detectable, never
announced.

pogod now applies the **same** judgement across the whole registry on its
heartbeat and mails. `pogo check-mailloops` runs the same read on demand. Both
are **report-only**.

- **The judgement is not re-derived.** The source is
  `agent.Registry.MailLoopReport`, which runs diagnose's own `mailLoopFor` over
  every agent. Two implementations of "who is owed a mail loop" would drift, and
  the announcer would start reporting REDs `diagnose` denies.
- **Who is not judged, deliberately.** Polecats (since mg-aa74 they have no mail
  loop by design — wakewatch points them at mail on arrival, and
  `pogo check-strandedmail` is the backstop); a configured agent that is
  not running ("not there" is not a fault); an agent whose prompt tree cannot be
  read. That last one is the cry-wolf guard mg-738f argued for: a wrong "yes"
  costs a false RED, and a health signal that cries wolf gets ignored.
  And an agent that **declares pointer wake** (`wake = "pointer"` in its
  frontmatter, or the `[agents] wake` default — see
  [Wake mode default](#wake-mode-default-agents-wake)): it is owed no
  mail-check, so it is listed as not judged with reason `pointer_wake`. A
  removal event is never read as that declaration: `explicit_rm` is also what
  `pogo agent park` and any `pogo schedule rm` emit.
- **A hold-down, not an instant alarm.** A missing loop must persist unbroken for
  `hold_down` (15m) before it is announced. Spawn and schedule registration are
  not simultaneous, and a nightly redeploy (mg-42ac) re-runs that gap for the
  whole fleet — without the hold-down every restart would announce everyone. A
  loop that comes back **resets** the clock rather than accumulating toward one.
  Same mechanism, same reasoning, as mg-4904's hold-down on usage-limit hits.
  Each entry into the window emits `deaf_watch_pending`, so "saw it and waited"
  is distinguishable from "never saw it".
- **"Could not look" is never an all-clear.** A pogod with no mail-check provider
  (scheduler failed to load) emits `deaf_watch_error` and evaluates nothing;
  `GET /agents/mail-loops` answers **503**, not `200` with an empty list; and
  `pogo check-mailloops` exits non-zero with the reason. A report that judged
  nothing says so in as many words.
- **Routing, and the one rule unique to this detector.** Findings go to
  `notify_to` (`mayor`) — re-registering a loop and deciding whether the agent
  also needs a restart is coordination work. A standing finding also copies
  `human` after `escalate_after` (24h). **But a finding that names `notify_to`
  itself escalates immediately**, regardless of `escalate_after`: mailing an
  agent that has no mail loop about its own missing mail loop is not a weaker
  alert, it is *no* alert. The coordinator is itself a crew agent and has had the
  fleet's defects before its peers (mg-d385).
- **Episodes.** While at least one agent is unreachable an episode is open; a
  changed roster mails at once, an unchanged one waits `renotify_after`. On close
  the all-clear goes to **everyone who was alarmed**, and a generic
  `incident_episode_cleared{kind:"deaf_agent"}` event carries the roster and
  window (the mg-55b2 contract) so the notifier coalesces the close into one
  notification instead of a swarm.
- **It never registers the loop for you.** Doing so would paper over *why* the
  loop vanished — a reap, a failed registration, a manual `pogo schedule rm` —
  and that is the part worth knowing.
- **The `unjudged` field has two wire states, and a consumer never needs it to
  get the count.** `pogo check-mailloops --json` emits `"unjudged": null` when
  the running pogod does not report the set (it is older than the client — WHO
  and WHY are UNKNOWN), and `"unjudged": []` when the set is genuinely empty.
  Those are opposite statements and a reader that flattens them reports "0 not
  judged" over a fleet it never looked at. In **both** states `scanned` minus
  `judged` is the honest unjudged **count**, because those two fields are sent
  by every daemon version — the field carries the names and reasons, never the
  number. There is deliberately **no** field explaining the null: it would move
  the one documented bit out of the schema and into the payload, and the null
  branch only exists against a daemon older than the client, which a nightly
  redeploy retires (mg-4692; reopen only if a *third* wire state appears, such
  as a daemon that reports the set partially). Full text in `pogo
  check-mailloops --help`.

```toml
[deaf_watch]
enabled = true             # default true
interval = "5m"            # sample cadence (default 5m; the condition is a
                           # boolean state, not a rate — nothing to average)
hold_down = "15m"          # a missing loop must persist this long before it is
                           # announced (default 15m; negative disables — tests only)
renotify_after = "6h"      # an unchanged roster re-mails after this (default 6h)
notify_to = "mayor"        # mailbox announcements go to (default [agents] coordinator)
escalate_after = "24h"     # a standing finding also copies `human` after this
                           # (default 24h; negative disables AGE-based escalation
                           # only — a deaf `notify_to` still escalates at once)
```

Exit status of `pogo check-mailloops` is 0 when every judged agent has a loop and
1 when any agent is unreachable, so it can gate a schedule or CI step.

`deaf-watch` and `ack-watch` are **disjoint**, not redundant: ack-watch reads
schedules that *exist* and compares completion rates, so an agent with no
schedule at all has no counter row, joins no cohort, and disappears from it
silently. ack-watch catches "registered and not completing"; deaf-watch catches
"never registered, or reaped".

Source of truth: `internal/deafwatch/`, `internal/agent/mailloop_report.go`.

## The absent-agent announcer (absent-watch)

**Every other standing detector iterates the registry, and the registry holds the
agents pogod is running.** So an agent that was stopped is not a row with a bad
value in it — it is *no row at all*, and nothing distinguishes "this agent is
down" from "this agent was never configured on this machine".

`crew-doctor` was stopped on 2026-08-10T17:14:23Z during an auth-incident cleanup
and stayed down **2 days 21 hours**, until a person asked for it by hand. It is
on-demand by design (`auto_start = false`, `restart_on_crash = false`, shipped
deliberately by mg-b2cc for gh #18 so a stop *stays* stopped), so nothing was
going to restart it. The defect was that nothing said so:

- the **stall-watch** reads a sweep log's mtime, and a stopped agent writes no
  sweep log — a file that stops being written is indistinguishable from one
  nobody was watching;
- **ack-watch** measures completion against a schedule, and pogod had *removed*
  the mail-check at stop time (`reason=agent_gone`), so no schedule was left to
  under-complete;
- **deaf-watch** judges the registry, which this agent had left;
- **`pogo agent list`** did not show it at all, not even as `parked`.

Every instrument read GREEN over a fleet with its auditor missing. And the one
surface that reports on the fleet's checks, `pogo doctor --check`, is read on a
cadence by doctor and nobody else — so the instrument for doctor's absence *was*
doctor. That circularity is why this detector is **not** a check inside doctor
and must never become one (mg-7d20, mg-10e3).

absent-watch's population is the **configured** crew/mayor set
(`agent.Registry.RosterReport`), with presence as a property of each member
rather than the precondition for being looked at. Report-only.

- **Class decides how patient it is.** An absence is not automatically a fault,
  and a detector that mails about an on-demand agent being off is one that gets
  filtered — which is worse than none, because its presence is the reason nobody
  builds the one that would work.
  - `auto_start = true` (**supervised**) — pogod should be running this. Uses
    `hold_down` (15m), long enough to clear a boot sweep and a respawn's ~2s
    registry gap.
  - `auto_start = false` (**on-demand**) — **DELIBERATELY ABSENT**. Uses
    `dormant_after` (24h) and is then said **once**. See below.
  - **prompt unreadable** — treated as *supervised*. We know the agent was
    configured and cannot read what was wanted; rounding an unknown toward the
    quieter answer is this lineage's founding bug.
- **Parked is never a finding.** Park is the supported way to be down: declared,
  persistent, and already visible in `pogo agent list` as `status=parked`.
- **"Could not look" is never an all-clear.** An unreadable prompt tree, a
  missing registry, or a machine with zero configured prompts each emit
  `absent_watch_error` and evaluate nothing. `GET /agents/roster` answers **503**
  rather than `200` with an empty list.
- **Routing.** Fault findings go to `notify_to` (`mayor`); a standing one also
  copies `human` after `escalate_after` (48h). **A finding that names `notify_to`
  itself escalates immediately** — and here that rule is stronger than
  deaf-watch's, because the recipient is not merely unwakeable, it is not
  running, so the mail has no reader at all. It is also the one rule a *declared*
  absence keeps.
- **Episodes.** Same contract as deaf-watch, over the **fault** set only: a
  changed roster mails at once, an unchanged one waits `renotify_after`, the
  all-clear reaches everyone who was alarmed, and a generic
  `incident_episode_cleared{kind:"absent_agent"}` event carries the roster and
  window (mg-55b2).
- **It never starts the agent for you.** Doing so would paper over *why* it left
  — a requested stop, a crash with no respawn, an auto-start sweep that failed —
  and that is the part worth knowing.

### DELIBERATELY ABSENT: `auto_start = false` is a declaration, not a symptom

The first cut had two dials on one alarm — 15m for supervised, 24h for on-demand
— and after that they were the **same finding**: renotified every 12h, escalated
to `human` at 48h, open until the agent came back.

For an on-demand agent that ending does not exist. By 2026-09-07 the detector had
been escalating `doctor` and `representative` to the mayor for **132 unbroken
hours**, with the escalation preamble asserting that *"a fleet that has not
started it in 132h is not going to on its own"* — which is the **definition** of
an on-demand agent, not a fault in it. Both are `auto_start = false` by design
(doctor is additionally reaped nightly on purpose), so the finding could clear
only by starting an agent that is not supposed to be running. mg-c232 recorded
the cost of that shape in a different detector: **an alarm that cannot clear
trains its reader to ignore it** — and absent-watch has no redundancy, so a
reader who learns to skip it leaves the fleet with no sight of absence at all
(mg-c86d).

`parked` is the shape of the answer one layer over: an intentional absence that
stays visible without drawing nudges. `auto_start = false` **is** the same
declaration for an agent — already in the config, already what `pogo agent
roster` reads — so nobody has to add a suppression flag. The confirmed set is
partitioned:

| | members | treatment |
|---|---|---|
| **fault** | supervised, unclassifiable | an episode: renotified, escalated on age, cleared when the agent returns |
| **declared** | on-demand (`auto_start = false`) | reported **once** per unbroken absence, then carried as roster **context** in fault mail |

A declared absence opens no episode, is never renotified, and **never ages into
an escalation at any `escalate_after` setting**. It is announced again only after
the agent has come back and gone away once more, and it emits
`absent_watch_declared` rather than `absent_watch_fired`, so a reader counting
alarms does not count it.

**Quieted, never hidden.** mg-f341 is the opposite failure and one line away — an
`auto_start = false` agent that is *invisible* while absent, which is the hole
absent-watch was built to close. So a declared absence is still announced once at
`dormant_after`, still named in the `ALSO ABSENT, BY DECLARATION` section of every
fault mail and every all-clear, still counted in the denominator those mails
print, and still shown by `pogo agent roster`. What changed is that it stopped
being an *open finding*.

Three edges worth knowing:

- **The absent-coordinator rule survives the partition.** If a declared absence
  names `notify_to` itself, its single notice still copies `escalate_to` — that is
  not patience, it is a mail whose reader does not exist.
- **Reclassifying an absent agent closes its episode without restoring it.**
  Editing `auto_start = false` onto an agent that is already absent is a plausible
  response to this alarm; the close then reads *"episode closed by DECLARATION"*
  and lists the agent under `STILL ABSENT`, never under `Restored`. That check
  reads the live snapshot, not the confirmed set, so it holds inside the window
  where the agent is too freshly absent to be confirmed in either.
- **The one-time ledger is in memory.** A pogod restart re-arms it, so a
  long-absent on-demand agent is announced once more roughly `dormant_after` after
  each restart. Bounded and honest — the same property the episode ids and
  renotify clocks already have.

```toml
[absent_watch]
enabled = true             # default true
interval = "5m"            # sample cadence (default 5m)
hold_down = "15m"          # a SUPERVISED absence must persist this long before
                           # it is announced (default 15m; negative disables —
                           # tests only)
dormant_after = "24h"      # when an ON-DEMAND absence gets its ONE notice
                           # (default 24h). A separate knob, not a multiple of
                           # hold_down: they answer different questions, and
                           # tying them would make tuning one retune the other.
renotify_after = "12h"     # an unchanged FAULT roster re-mails after this
                           # (default 12h). Declared absences are never
                           # renotified, at any setting.
notify_to = "mayor"        # mailbox announcements go to (default [agents] coordinator)
escalate_after = "48h"     # a standing FAULT also copies `human` after this
                           # (default 48h; negative disables AGE-based escalation
                           # only — an absent `notify_to` still escalates at once).
                           # A DECLARED absence never ages into an escalation at
                           # any setting: there is no duration after which
                           # `auto_start = false` becomes a fault.
```

`pogo agent roster` is the pull surface for the same report, and `pogo agent
list` prints the absences as a footer under its (unchanged) registry listing.
`--json` on `pogo agent list` is deliberately untouched: eight callers consume
that array and assume every element has a process behind it, so the new
information gets its own endpoint rather than changing what an existing contract
means.

`absent-watch` and `deaf-watch` are **disjoint**, not redundant:

| | population | fault |
|---|---|---|
| deaf-watch | the registry | the agent is RUNNING and nothing can wake it |
| absent-watch | the configured set | the agent is not running at all, and nothing says so |

deaf-watch's source explicitly declines to judge "a configured agent that is not
running" — correct for it, and precisely the hole here.

### The coupled lifecycle flags

`pogo agent roster` also reports a configuration invariant it is uniquely placed
to see, because it parses every configured prompt's frontmatter: **`auto_start =
true` with `restart_on_crash = false`**. That pairing is the only shape that can
reach pogod's desired-state fall-through with `expected=true` over a durably dead
agent, leaving a mail-check firing at nobody (mg-8677). Both-true is the safe
form, and is what every healthy crew agent already has. The same rule is enforced
over the prompts pogo *ships* by a test in `internal/agent`; the roster is the
reader for a deployment's own `~/.pogo` tree, which no repo test can reach.

It is reported here and **not** added to `pogo doctor --check`, for the reason at
the top of this section.

Source of truth: `internal/absentwatch/`, `internal/agent/roster.go`.

## Who reads the crew heartbeat when the coordinator is dark? (heart-watch)

Every crew agent refreshes a heartbeat line in its `sweep.log` on every
mail-check — a ten-minute cadence — and the file's mtime is this fleet's
tightest liveness signal, ten times tighter than the turnlog. Reading those
mtimes has been written down since mg-60ca, in `mayor.md` §3a: list the sweep
logs, nudge at 90 minutes, restart at 120.

**It had exactly one executor, and that executor was a step in the
coordinator's own coordination loop.** So it did not degrade when the
coordinator stopped: it stopped. Measured (mg-d616):

```
pm-onethird sweep.log   mtime stale 14d      (~168x past T_restart=120m)
pm-riemann  sweep.log   mtime stale 14d      (~168x past T_restart=120m)
neither was nudged or restarted by anything
```

Both PMs asked, independently and in the same hour, whether they had been
classified as expected-quiet alongside the two dormant PMs. **That hypothesis is
refuted and is recorded as refuted**, because it is the natural one and it sends
the fix at the classifier. They were not misclassified. The reader was down.

Raising `T_stall`/`T_restart` is explicitly *not* the fix, and neither is a
fourth detector that also reports to the coordinator. `internal/heartwatch` is a
POGOD-RESIDENT second executor with the routing split turn-watch already had:

- **Population is pogod's registry, evidence is the mtimes.** It iterates the
  population and looks up the file, never the other way round. This box carries
  three `sweep.log` files whose agents have not existed for months; a tree-first
  scan reports those forever, and a permanently red detector is one nobody
  reads.
- **Two path shapes are searched per agent** — `agents/pm/<name>/sweep.log` and
  `agents/<name>/sweep.log` — and the newest that exists wins. A fresh heartbeat
  anywhere under an agent's name means that agent is alive.
- **`missing` is never folded into `fresh`.** An agent that is present and
  publishes no heartbeat gets its own verdict, and the row carries the paths that
  were searched so a reader can check the claim rather than take it.
- **Zero examined is an instrument failure, not a clear.** It emits
  `heart_watch_error` and, importantly, does **not** close an open episode.
- **A finding about the coordinator goes to the escalation box, never to the
  coordinator.** That message arrives only when the claim is false.
- **REPORT-ONLY, unlike the prompt it mirrors.** A stale heartbeat has two causes
  that look identical from outside and take opposite responses — a wedged session
  (restart is right) and an agent failing every turn in ~10ms on an expired
  credential (restart destroys the transcript that diagnoses it, and the
  replacement inherits the credential). On 2026-07-22 that distinction cost
  23h30m.
- **A recent `system_wake` holds the announcement, not the reading.** Post-sleep
  schedule replay makes a stale heartbeat expected; the verdicts are still
  computed, still in the report, and a `heart_watch_skipped` event carries the
  finding count. A detector that goes blank after a host sleep goes blank at
  exactly the moment the fleet is most likely to be stuck.

```toml
[heart_watch]
enabled = true             # default true
interval = "5m"            # sample cadence (default 5m)
stall_after = "90m"        # mayor.md §3a's T_stall (default 90m)
restart_after = "2h"       # mayor.md §3a's T_restart (default 2h). Clamped up to
                           # stall_after if set lower — a misconfiguration must
                           # not remove a verdict from the answer space.
grace = "30m"              # post-start window in which an agent owes no
                           # heartbeat yet (default 30m; negative disables, which
                           # makes every spawn a finding)
hold_down = "10m"          # a late reading must persist this long before it is
                           # announced (default 10m; negative disables)
renotify_after = "6h"      # an unchanged roster re-mails after this (default 6h)
```

`pogo check-heartbeats` is the pull surface for the same reading, with
`--probe` as its positive control: it builds a throwaway tree holding a fresh
agent, one past `T_stall`, one past `T_restart` and one that publishes nothing,
and requires this same check to report the last three and leave the first alone.
The probe runs in `go test ./...`, so every merge exercises the failing arm —
this check spent its whole life never having been observed firing, and when it
was finally measured it had not fired for two agents across fourteen days.

`heart-watch` and `turn-watch` are **two witnesses on one question**, not a
duplicate:

| | evidence | clock | what its silence means |
|---|---|---|---|
| heart-watch | `sweep.log` mtime, refreshed by a mail-check | 90m / 2h | the agent has stopped taking mail-check turns |
| turn-watch | `turnlog/<name>.log`, one line per completed turn | 3h | the agent has completed nothing |

A heartbeat is the weaker evidence on the faster clock — a present-but-idle
agent keeps touching it. Keeping both means an agent that stops writing turnlog
lines while still refreshing a heartbeat stays visible, and the converse.

Source of truth: `internal/heartwatch/`, `cmd/pogo/checkheartbeats.go`.

## Crew context reset (crew-reset)

A crew session's context only grows, and every turn pays for all of it.
mg-c2d5's audit estimated that resetting crew context every four hours would
save about 22% of crew tokens. `[crew_reset]` (mg-5b58d) is the gentle version
of that: pogod **asks**, and the agent decides when.

When a crew agent's current session passes `after` (4h), pogod mails it one
notice from `pogod`. The notice tells it to:

1. at its next safe point (not mid-task, and not while it holds unread or
   unhandled mail), write a handoff note where its prompt already keeps state:
   a dated entry in its own `sweep.log`, plus anything durable in its memory
   directory. There is no new store;
2. run `pogo agent stop <itself>`.

The respawn is the existing supervisor path. `Registry.Stop` leaves a
restart_on_crash agent in the registry, and pogod's exit hook respawns it about
2s later into a fresh session (no `--continue`) that runs the prompt's
"On Startup". A self-issued stop is safe:

- the stop runs inside pogod's HTTP handler, which does not depend on the
  requesting `pogo` process surviving (it is a child of the session being
  stopped, and often dies with it);
- a crew agent holds no work-item claim to release, and the claim release on
  stop is scoped to polecats and skipped on the respawn path;
- schedules are kept: the mail-check reaper removes a schedule only when an
  agent exits unsupervised, and a restart_on_crash stop is not that;
- the respawned session has a new start time, so crew-reset counts it as a new
  session and does not ask again until that one passes `after`.

`internal/agent`'s `TestSelfIssuedStopRespawnsRestartOnCrashAgent` covers this.
The agent itself runs `DELETE /agents/<self>` from inside its own process tree
and must come back with a new pid and a new start time.

**Who is asked.** Only running crew agents that have restart_on_crash, have
auto_start = true, and are not parked. Those are the agents for which a
self-stop is a reset and not an outage. Parked agents and on-demand
(`auto_start = false`) agents are never asked. Polecats are out of scope.

**Bounded.** A session gets at most two notices: the first at `after`, and one
reminder if the same session is still up `renotice_after` later. After that
pogod is quiet for the rest of that session. A notice whose mail failed is not
counted, so the next sample retries it. The notice carries the session's start
time, so a fresh session that finds it still unread knows it is not addressed
to it.

**The pointer.** With `[wake_watch]` on (the default), wake-watch already types
a short pointer for every mail to a running agent, and crew-reset adds none.
With wake-watch off, crew-reset types its own pointer of at most 100 bytes.

Each notice emits `crew_reset_notice` (agent, notice number, uptime, session
start). A failed mail or an unreadable population emits `crew_reset_error`.
Nothing is persisted: a pogod restart takes the crew down with it, so every
session the next pogod sees is a new one.

**Default on, and why.** It changes crew behaviour for every operator, which is
why it is in the changelog. It is on by default because the change is limited:
it only asks, at most twice per session, and only agents whose respawn the
supervisor already guarantees. Turn it off with `enabled = false`, or leave out
single agents with `exclude`.

```toml
[crew_reset]
enabled = true             # default true
after = "4h"               # session uptime that triggers the first notice
renotice_after = "1h"      # gap before the single reminder (then silence)
interval = "5m"            # sample cadence
exclude = []               # agent names never asked, e.g. ["mayor"]
```

## Who reads a detector that says it cannot answer? (blind-watch)

`wedge-watch` is careful about its own blindness. An agent whose declared-work
counter it cannot parse is never folded into healthy: it becomes `stateBlind`
and a `wedge_watch_error` event whose message ends *"The agent could NOT be
judged, which is not the same as healthy."*

**What it did not have was a reader.** Measured in `~/.pogo/events.log`
(mg-d616):

```
2609  wedge_watch_error  identity=crew-pm-riemann
first 2026-08-16T22:10:37   — 18 days before the ticket
```

Eighteen days of an instrument declining to answer, out loud, 2609 times, into a
channel with no consumer — while the crew heartbeat check above had stopped
entirely. Nothing was watching either.

**Why the source is not the event log.** "Give `wedge_watch_error` a consumer"
reads like a job for a log reader, and a log reader is the wrong instrument:
wedge-watch emits nothing on a clean pass, so *no rows* is the same reading
whether it judged everyone healthy or stopped sampling. That is this ticket's own
defect one level out. `internal/blindwatch` reads
`wedgewatch.Watcher.Judgement()` instead, which carries the blind set **and** the
last completed sample time **and** the population size, so three conditions are
worded apart:

| kind | condition |
|---|---|
| `blind` | the detector ran and could not judge N agents |
| `stopped` | it has produced no verdict at all since `stale_after` |
| `empty` | its last sample examined a population of zero |

`stopped` subsumes the other two — a detector that is not sampling has an empty
blind set and a zero population *for the same reason*, and reporting all three
would be one fault wearing three labels. The blind clocks are not advanced while
it is stopped either: an agent it stopped looking at is unlooked-at, not
unjudgeable, and merging the two would date the wrong fault.

A finding **about the detector** (`stopped`, `empty`) escalates rather than going
to the coordinator: a broken instrument is not the coordinator's task, and it is
one of the few things that could have reported the coordinator's own liveness. A
finding naming the coordinator escalates for the usual reason.

```toml
[blind_watch]
enabled = true             # default true
interval = "15m"           # sample cadence (default 15m)
hold_down = "2h"           # a blindness must persist this long before it is
                           # announced (default 2h; negative disables). Blindness
                           # flickers; the standing condition is the one worth a
                           # notice, and mg-d616's ran 18 days.
stale_after = "1h"         # the detector may go this long without completing a
                           # sample before its SILENCE is the finding (default
                           # 1h; negative disables that arm — which is the arm
                           # that keeps "nothing blind" from meaning "no
                           # detector")
renotify_after = "24h"     # an unchanged finding re-mails after this (default
                           # 24h). 2609 notices is the failure mode on the other
                           # side.
mail = true                # default true: false sends no blind-watch mail at all
out_of_band = true         # default true: false sends no copy to
                           # [agents] escalation_box
```

**Its mail can be switched off without switching off the watcher**
(drellem2/pogo#244). `enabled = false` stops the sampling too, and with it every
`blind_watch_*` event. These two keys keep the runner and the events, and use
the same names and meaning as [`[conditions]`](#pogods-own-conditions-conditions):

| Key | Default | Effect when changed |
|-----|---------|---------------------|
| `mail` | `true` | `false`: no mail from this watcher to anyone. Every `blind_watch_finding` and `blind_watch_clear` is still emitted, with `notified=false` and `reason=mail_disabled`. |
| `out_of_band` | `true` | `false`: no mail from this watcher to [agents] escalation_box; the coordinator and events.log are unchanged |

Both are aliases for alert mutes: the escalation box's copy is its own alert,
`blind_watch.out_of_band`, and the coordinator's copies are
`blind_watch.finding` and `blind_watch.cleared`. An `[alerts."<name>"] mute`
entry takes precedence. See [Muting an alert](#muting-an-alert-alertsname-mute).

**What it costs.** The findings about the detector itself (`stopped`, `empty`),
and any naming the coordinator, go to the escalation box ALONE. With
`out_of_band = false` those are mailed to nobody and become event-only, so a
stopped or empty wedge-watch is back in a channel with no reader, which is the
condition mg-d616 built this watcher to end. Findings routed to the coordinator
still mail.

**The record stays honest.** A withheld send is never logged as mailed. Each
event carries `mail_suppressed` and, when a box was withheld, `suppressed` with
its name; `notified` lists the boxes actually mailed, or is `false` with
`reason=mail_disabled` when none was. At startup pogod logs whether blind-watch
is armed and which of its mail is off; with `enabled = false` it logs
`blind-watch NOT armed (disabled by config)`.

**It is REPORT-ONLY and it does NOT route wedge-watch's findings.** Escalating a
confirmed fleet-level wedge outside the wedged party is mg-fc8d item (3), an
alerting-policy decision reserved to Daniel and deliberately still not built.
This reports on the *instrument*, not on the fleet: nothing in a blind-watch
notice says any agent is wedged.

Source of truth: `internal/blindwatch/`, `internal/wedgewatch/watcher.go`
(`Judgement`).

## Is the fleet getting anything done? (progress-watch)

**Every other instrument on this box answers "is it dead?" or "is it
erroring?".** A worker blocked on a slow or unreachable model API is neither: it
is ALIVE, NOT FAILING, and producing nothing. On 2026-08-14 the fleet sat in
exactly that state for ~30 minutes —

```
pogo agent list        ->  all 7 polecats PTY-active within 4 minutes
worktree file mtimes   ->  NONE had written a file in 15 minutes
pogo host load         ->  fleet holding 0.10 of 10 cores
                       and no merge landed in ~30 minutes
```

— and **no alarm fired, nor could one have**. It was found because a coordinator
ran three checks by hand and noticed a routine liveness check came back
*confusing* rather than red (mg-516e, mg-c058).

progress-watch measures the **conjunction** and reports the numbers. Its
population is the live **workers**; its question is the FLEET's output.
Report-only.

- **Four measurements, all at one instant.**

  | | source | why this one |
  |---|---|---|
  | awake | per-worker PTY last-write, from pogod's registry | the signature is workers demonstrably *not* wedged |
  | writing | newest file mtime anywhere in the worker's worktree | the walk stats the whole tree; a stat of the root is blind to a file three levels down |
  | computing | each worker's **process subtree** | a parent reads 0.0% while its children burn cores (mg-eb47), and a worker running the gate is silent on PTY *and* worktree by construction (mg-27c0) |
  | landing | the refinery's merges and submissions, plus closed work items | a submission is a worker having finished; a closed item is work landing even when it produces no merge |

- **Any one alone is ordinary** — an agent thinking, a read-only task, a quiet
  minute, a long gate. The conjunction is not, and it has one ordinary
  explanation: everyone is waiting on the same remote.
- **Seven at once is the signal; one is a Tuesday.** The same zero-writes shape
  was measured *benign* on a young polecat still reading its ticket. So a worker
  under `min_worker_age` is not judged at all, and fewer than `min_workers`
  blocked is not a finding.
- **A merge in flight excuses the fleet** — it runs in pogod's subtree where no
  worker measurement can see it — but only while it is younger than the
  completion window. A gate that has held the slot longer than the fleet has
  been silent is part of what is being reported, not an alibi for it.
- **"Could not measure" is a third answer, never a quiet green.** An unreadable
  worktree is not an unwritten one, and an unresolvable CPU sample reports zeros
  that mean *this host cannot tell*. Any such gap suppresses the finding, emits
  `fleet_progress_error`, and — if it persists past `blind_for` — **mails about
  the detector itself**. An instrument whose failure is visible only in
  `events.log` is the shape of the bug, not of the fix.
- **The reported value is the measurement, not a state token** (mg-c058).
  "nothing landed in 31m, 7 workers PTY-active, worker subtrees at 0.10 of 10
  cores" is actionable; `STALLED` invites the present-tense over-reading that
  once paged a sleeping human over 2 errors in a trailing 30 minutes.
- **Routing and episodes.** Findings go to `notify_to` (`mayor`); a standing one
  also copies `human` after `escalate_after`, and crossing that threshold
  escapes the renotify floor rather than waiting it out. The all-clear reaches
  everyone who was alarmed and carries a generic
  `incident_episode_cleared{kind:"fleet_progress"}` (mg-55b2).
- **It restarts nothing.** A fleet waiting on a remote is not fixed by killing
  the agents that are waiting.

```toml
[progress_watch]
enabled = true             # default true
interval = "5m"            # sample cadence (default 5m). Each sample costs one
                           # process-table pair plus a walk per live worktree.
hold_down = "10m"          # the conjunction must hold CONTINUOUSLY this long
                           # before anybody is mailed (default 10m — two samples,
                           # because the CPU member is instantaneous; negative
                           # disables — tests only)
renotify_after = "2h"      # an open, unchanged episode re-mails after this
notify_to = "mayor"        # mailbox findings go to (default [agents] coordinator)
escalate_after = "2h"      # a standing finding also copies `human` after this
                           # (default 2h; negative disables age-based escalation)
skip_dirs = ["node_modules", ".pnpm"]
                           # directory names the worktree walk prunes, at any
                           # depth, besides .git (this is the default; [] walks
                           # everything but .git)
```

**What a sample costs, and what bounds it (gh #156).** The CPU read runs first,
on its own 10s budget. The worktree walks run after it, under a separate 30s
budget that every walk checks. Each worktree gets an equal share of what is
left: the remaining budget divided by the worktrees still to walk. A tree that
finishes early passes its unused time to the trees after it. The share is
derived this way, not set as a per-tree constant, because walk cost per entry
differed about 50x between two measured hosts. A constant tuned on one host
would be wrong on the other. A walk that runs out of its share does not report
a partial newest-write time. That worker's writes term reads as unmeasurable
(`worktree walk over its share of the sample budget: ...`), and the CPU term
and the other workers are unaffected. Before #156, slow walks used up the
CPU read's time and blinded the computing term for the whole fleet.

`skip_dirs` exists because a JS worktree's dependency store can hold over 99%
of its entries, and an install writes it, not the agent's edits. Both names are
in the default because pnpm's `.pnpm` store can sit beside `node_modules`.
Skipping `node_modules` alone was measured to still walk 42.7% of one such
tree. The list deliberately did not copy the search indexer's exclusions (that
indexer was deleted in mg-14647): those skipped `build/` and `dist/` because
they hold no source, but build output is often the newest thing an agent
wrote. **`skip_dirs` applies only to this
detector.** The gc age report (`untouched N` in `pogo gc --list-preserved` and
on the cannot-tell refusal line) is what an operator reads before clearing a
permanent pin. It still measures every entry except `.git`, whatever this key
says.

The four thresholds themselves are **not** config: they are
`internal/progresswatch`'s exported defaults, each set against the 05:17Z
measurements and documented with the number it had to catch —
`DefaultPTYActiveWithin` 10m, `DefaultQuietWritesFor` 10m, `DefaultIdleCores`
0.5, `DefaultNoProgressFor` 30m, `DefaultMinWorkers` 3, `DefaultMinWorkerAge`
15m.

`pogo check-progress` is the pull surface, reading `GET /health/progress` on
pogod. It samples fresh rather than serving the runner's last verdict, prints
all four measurements on a **clean** reading as well as a finding (which of them
rescued the fleet is what a coordinator chasing a hunch needs), and exits 0 / 1 /
3 on clean / finding / measured-nothing. A daemon with the detector disarmed
answers **503**, never `200` with an empty reading.

**Machine consumers switch on `verdict`, never on `stalled` (mg-e75b).**
`stalled` is the conjunction, and it is `false` for a clean reading *and* for a
blind one — a run that measured nothing has no conjunction to report. Until
mg-e75b the only thing separating the two in the JSON was the presence of the
`blind` array, which is `omitempty`: the distinguishing evidence was **absent in
exactly the case that looked healthy**. `verdict` is emitted on every reading,
never omitted, and is one of `clean` / `stalled` / `blind` / `unknown`, mapping
one-to-one onto exit 0 / 1 / 3 / 3. It is *derived* from `stalled` and `blind`
rather than stored beside them, so it cannot drift from them and it is still
correct for a reading decoded from a pogod that predates the field. `unknown` is
the zero `Reading` — it exists so that a value nobody evaluated cannot answer
`clean`, which is the same false-green one level down. The human render is
unchanged and still prints **no verdict token** (mg-c058); the two modes switch
on one value, so they cannot disagree about which state a run was in.

**A registered worker whose worktree is GONE gets its own line, and it is not
the `blind` line (mg-17a2).** A polecat that is registered and pid-alive whose
recorded worktree no longer exists — routine reap, or a tree removed under a
live worker — is a real state with a distinct remedy: nothing it does can land,
so it wants stopping or respawning. `WorkerProgressAt` records the worktree path
at spawn and never re-checks it, so this reading is the only place the fact is
noticed. It is reported as `worktree_gone_workers` (a count, never `omitempty`,
so a consumer gets an answer on a healthy reading too) and `worktree_gone_names`,
with its own row in the human render.

It is deliberately **not** on `blind` and it does **not** feed `verdict`: `blind`
means "I could not take this measurement", and this measurement was taken. Nor
is it a finding — those workers are excluded from `judged_workers` and
`blocked_workers`, because a worker with no tree cannot be asked whether it wrote
in one, and routing seven reaped trees into the judged set evaluates to
`verdict="stalled"`, `blocked=7`. An otherwise-clean fleet stays `clean` with
workers on this line. An *unreadable* worktree — EACCES on the root — is a
different answer and still blinds the reading, which is the control that makes
the distinction mean anything.

**A worker spawned `--no-worktree` gets its own field too, and is not blind
(mg-ac972).** Box-ops run without a worktree, so the writes term has nothing to
ask them. That is a spawn choice known before anything is measured, not a
failed measurement, so it is reported as `no_worktree_workers` (never
`omitempty`) and `no_worktree_names`, and in the `Measurements` line — never on
`blind`. Unlike a gone worktree these workers *are* judged (age and PTY), but
they are excluded from the writes term and so can never be `blocked`: an unknown
write term is never quiet. Before this, one box-op beside a working fleet made
every reading `blind`.

Each worker on the `worktree unreadable` blind entry now carries the walk's
error in parentheses — `p1 (worktree walk over its share of the sample budget:
…)` or the filesystem error — so the `fleet_progress_error` event records *why*,
not only *who*.

progress-watch is disjoint from its nearest neighbours:

| | population | question |
|---|---|---|
| synthwatch | agents with transcripts | are its turns ERRORING **in the last 30m**? (a blocked worker errors nothing — it waits) |
| refusal-watch | agents with transcripts | are its turns erroring **IN A ROW**, and did the alarm REACH anybody? |
| turn-watch | present crew agents | has it completed a turn in 3h? (the FLEET DOWN floor, deliberately coarse) |
| progress-watch | live workers | is the FLEET landing anything in the last 30m? |

synthwatch and refusal-watch read the same files and are **not** duplicates. A
window's count is bounded by how busy the agent is: the longest run in this
fleet's history — 661 consecutive failing turns over 2026-08-14..08-19 — reads
out of synthwatch's 30-minute window as `2 errors in 30m`, indistinguishable
from one bad afternoon. They also do opposite jobs: synthwatch's output is a
restart SUPPRESSION, refusal-watch's is a delivery to a person.

A 30-minute stall of seven workers sits entirely inside turn-watch's blind spot,
and mg-c058 could be fixed completely without making it visible.

Source of truth: `internal/progresswatch/`, `cmd/pogod/progresswatch.go`.

## The first-completed-turn floor (first-turn)

**A spawn is not a success.** `autostart: started pm-pogo (pid=41773)` plus a
registered mail-check schedule is evidence that pogod did its job, and no
evidence whatever that the agent is alive in the only sense that matters. On
2026-08-11 this daemon logged that line five times at 03:01, re-registered every
schedule, and passed its own post-check ("5 mail-check schedule(s) present")
ninety seconds later — over a fleet that then completed **zero turns for
seventeen hours**. Everything pogod asserted was true.

first-turn watches for each agent's **first completed fire after each spawn** and
alarms when it never arrives. Report-only.

### It does not replace the blackout arm — read this before assuming it does

ack-watch's FLEET BLACKOUT arm (above) **fired 33 consecutive times through that
same 22-hour outage**, correctly, naming all five agents, escalating each one to
the escalation box, and the out-of-process notifier surfaced them. Detection,
routing and delivery all worked. The premise "no instrument saw it" is false and
should not be repeated.

What that arm cannot do is speak about a **fresh** agent, and that is not a
defect in it. It judges an absolute completion *ratio* over a trailing window, so
`RunningSince` holds an agent ineligible until it has been up for the whole
window — a gate that is load-bearing, because "fires delivered, nothing
completed" is also exactly what an *empty* fleet looks like, every night between
midnight and 09:30. The cost is arithmetic: after a bounce the earliest it can
say anything is one full window later. Measured on the outage above, its first
post-bounce firing was at 05:03:36Z, 3h02m after the 02:01:33Z spawn. first-turn
is red at 02:46:33Z.

| arm | claim | earliest |
|---|---|---|
| ack-watch blackout | the fleet **was** alive and went dark | one 3h window |
| first-turn | the fleet was **never** alive | 45m grace |

### Why the grace is 45 minutes

It is a measurement, not a preference. Every crew `agent_spawned` on this box
since completion tracking existed (2026-07-23), paired with the first
`scheduler_fire_completed` addressed to that agent at or after the spawn — 87
spawns, bimodal, with nothing at all in the middle:

| population | n | spawn → first ack |
|---|---|---|
| healthy | 67 | max **33.7 min** (p50 12.6 min) |
| outage | 20 | min **150.8 min** (max 1139 min = 19h) |

The 20 in the upper mode *are* the three outages: the 2026-08-10 spend-limit
episode (150–181 min), the 2026-08-11 nightly-deploy spawn of five inert agents
(1044–1064 min), and the 2026-08-08 hung-deploy outage (1139 min). 45 minutes
sits inside the empty band — 1.33× the healthy maximum, 3.35× below the smallest
real outage. **Rerun the sweep before moving it**; a threshold justified by a
measurement whose data has moved is justified by nothing.
`TestGrace_SitsInsideTheMeasuredEmptyBand` pins both edges.

### The rules

- **Crew only.** A polecat's first ack legitimately trails its first real work,
  which is a task of unbounded length, so the separation above is a property of
  the crew population and does not transfer. Polecats have stall-watch and
  wedge-watch.
- **Evidence is the events log, not the counters.** `scheduler.Entry`'s
  completion counters are zeroed by re-registration, and every crew agent
  re-registers on startup — so on precisely the boot this floor exists to judge,
  the counters read 0/0 for reasons that have nothing to do with the agent.
- **A completion before the spawn does not count.** The 2026-08-11 events log
  holds thousands of completions; every one belonged to the incarnation that died
  the previous evening. A detector matching "has acked at some point" reads green
  through the whole outage.
- **The evidence spans the rotated logs, not just the live one.** pogod rotates
  `events.log` at 100MB and keeps five chunks; a rotation inside an agent's
  lifetime used to move its completions out from under this reader, which then
  reported their absence as a measurement — the same false positive as mg-21ad
  by a second route, reachable at 5,434 instants of this box's recorded history
  (mg-9d55). The read now walks the retained chunks newest-first and stops at the
  first one that begins before the lookback floor. When even those do not reach
  an agent's spawn, the agent is reported as `truncated` and judged neither way:
  a count over a shorter window than the agent's life is a floor, not an answer.
- **An agent nothing was asked of is not blamed.** A finding needs at least 2
  fires actually *delivered* since spawn. Fewer, and the agent is reported as
  `never_addressed` — that is deaf-watch's finding and a different remedy.
- **Routing.** A single dark agent goes to `notify_to` (`mayor`): restarting one
  crew agent is coordination work. The **fleet-wide** case escalates immediately
  and structurally to `[agents] escalation_box`, not on any age gate — the mayor
  is inside every fleet outage in this system's history (mg-e2a4), and a fleet
  that has never come up cannot be the thing that fixes it.
- **The subject line carries a duration that grows.** Repeats climb a doubling
  ladder (+1h, +3h, +7h, +13h, capped at 6h apart), each naming how long this has
  been going on. This is deliberate contrast with the blackout arm, whose 33
  notices through the outage carried a byte-identical subject: the 33rd held no
  more information than the 1st, and none of them ever said how long.
- **Quiet is recorded.** A clean sample emits `first_turn_watch_clear` with its
  judged roster and the populations it declined to judge. A silent correct
  outcome and a control that is not running are otherwise the same observation —
  which is this whole ticket, one level up.
- **Blind is never calm.** No registry, an unreadable events log, or a source
  error emits `first_turn_watch_blind` and judges nothing.
- **A notice that reached nobody** emits `first_turn_watch_unreported`.
- **Report-only.** It never restarts, nudges or respawns. No member of the
  synthetic-failure class is fixable by a restart (mg-18d0), and pogod may
  already be suppressing respawns for that reason when this fires.

```toml
[first_turn]
enabled = true             # default true
interval = "10m"           # sample cadence (default 10m; well under the grace)
grace = "45m"              # a spawned agent may complete nothing for this long
                           # (default 45m — see the sweep above before changing)
notify_to = "mayor"        # SINGLE-agent findings go here (default [agents] coordinator); the
                           # fleet-wide case always also goes to
                           # [agents] escalation_box
```

Source of truth: `internal/firstturn/`.

### `pogo check-strandedmail` — mail in a mailbox nobody reads

A third disjoint question, and the one neither of the above can ask. deaf-watch
asks whether an agent can be **woken**; ack-watch asks whether its schedule is
**completing**. Both are satisfied by a mail-check that fires perfectly into the
wrong mailbox — which is what every polecat had before mg-aa96, when the message
body derived the mailbox from the **work item** while correspondents address the
**agent name** (`--from=$POGO_AGENT_NAME`).

Registration now refuses that mismatch (`Entry.Validate`, see
`internal/scheduler/mailbox.go`), but a refusal only governs schedules registered
from now on. **Repointing an existing one only changes where the agent looks
next**: everything already delivered to the abandoned box stays there, and the
repoint turns a misdelivery into an orphan — mail exists, nobody reads it,
nothing says so, which is the same shape as the bug it fixes. The 2026-08-05
sweep of the live fleet found one such message, an urgent correction to a builder
mid-flight.

`pogo check-strandedmail` takes every live mail-check, derives the mailbox it
*would* have read under the old work-item form, and asks `mg mail list --json`
whether anything unread is sitting in it. Findings name the sender and subject —
**corrections** are the traffic most at risk, because they are sent off-cadence
to an agent already working — and print the exact `mg mail read <box>/<id>
--force` that opens each one. `--force` is required rather than decorative: mg
refuses a cross-box read without it, and nobody running this report is the
abandoned mailbox.

It **reports only**. Re-delivering would mean `mg mail send` writing a new
message under a new `From`, and a correction whose provenance is a lie is worse
than one that arrived late; if the recipient is still running, the original
sender must re-send. A sweep with no mail-checks to judge says so rather than
printing an all-clear. Exit status is 0 when nothing is stranded and 1 when
anything is, so it can gate a schedule or CI step.

**Live polecats are enumerated directly (mg-aa74).** Since mg-5496 phase 2 a
polecat has **no mail-check schedule**: pogod no longer registers one at spawn,
and wakewatch sends the polecat a short pointer nudge when mail arrives in
either of its boxes. A sweep built only on schedules would therefore stop
looking at polecat boxes without saying so. The sweep now also lists running
polecats from pogod and, for each one with no mail-check of its own, judges both
of its boxes (`mailbox.PolecatBoxes`: the agent name and the work-item id — the
same set spawn provisions). Unread mail older than `--grace` (default `15m`,
wakewatch's re-nudge threshold) is reported as `unconsumed_polecat_mail`. With
the timer gone, that is most likely a pointer that failed, and this sweep is
the only remaining backstop. Younger mail is left to wakewatch. The recovery
printed for these findings is a `pogo nudge`, **not** a forced read: the polecat
is alive and is the right reader, and reading its mail for it would mark the
mail read and hide it from the polecat. A polecat that still has a mail-check (one
spawned before mg-aa74) is left to that schedule.

Source of truth: `internal/strandedmail/`, `cmd/pogo/checkstrandedmail.go`.

### `pogo check-verdicts` — landed work no checked channel told the filer about

A fourth disjoint question, at the other end of the loop. The three above ask
whether an agent can be reached; this one asks whether the party who FILED a
piece of work was told how it came out.

The predicate is one line, and every half comes from macguffin's own store:
**an item reaching `done` (or `archived`) that none of the channels below carried
a verdict to its filer over is a dropped verdict.** The landing comes from
`work.done` / `work.archive` in `events.jsonl`, the filer from the item's
`creator:` frontmatter, the worker from `polecat-<name>` in its result sidecar.
Findings are ordered **oldest landing first**, because the report exists so a
backlog can be *recovered* and not merely alarmed about.

**The channels are enumerated, and the report prints the list** (mg-4e02):

| channel | what is looked at |
|---|---|
| `worker-mail` | a message in the filer's mailbox — unread, read **or archived** — whose `From:` is the item's worker |
| `pogod-notify` | pogod's own completion notice for that item (`From: pogod`, subject `COMPLETED: <id> — …`), the Creator-notification mg-f120 added |

Enumerating them is not documentation for its own sake. Until mg-4e02 this
command measured *"the worker mailed the filer"* and reported *"no verdict
reached you"* — the same sentence until 2026-08-12, and not afterwards. mg-f120's
notice is macguffin mail, in the filer's own mailbox, about the right item, with
a different **sender**, so from its go-live at 02:01:35Z every item that backstop
covered scored `DROPPED`. Two mechanisms built weeks apart against the same gap,
neither aware of the other: the fix for verdict delivery was being measured by an
instrument structurally unable to register it working, and the `DROPPED` count
would have climbed as the fix took effect. When a channel is added to the fleet,
add it here and to `verdictwatch.Channels()`; leaving it out does not narrow the
report, it falsifies it.

**A relay is not a delivery.** A coordinator forwarding "your item is done" is
not counted, however plainly it names the item — each channel matches a *sender*
plus that sender's own notice shape. The question is who discharged the
obligation, and a predicate that cannot tell a verdict from a mention of one
counts talk about the thing alongside the thing.

Three kinds, not two. `DROPPED` is the finding. `DELIVERED` **names the channel
that carried it**, because "a polecat did its job" and "a backstop caught it" are
different facts about fleet health; archived mail counts, which is why this reads
the maildir directly instead of `mg mail list --all`, whose output excludes
archived messages. `UNDECIDABLE` is the detector's own reach: an item whose worker
cannot be resolved is counted and listed on its own rather than folded into either
verdict, and it does **not** make the run actionable.

**The dropped rows split in two, on a second axis that is never added to the
first.** `ROUTING` means the verdict IS recorded in the item's result sidecar and
no channel carried it — the report **prints that verdict**, with the explicit path
and the command that reproduces it, because this detector opens that file anyway to
resolve the worker and a row that says "nobody was told" alongside what they should
have been told is recoverable in one pass. `LOST` means nothing was delivered and
nothing recorded either, and it is the only class that is an actual loss. Each row
also carries a `reach`, which separates a filer that could not be reached at all —
no mailbox, or a notice pogod redirected to the coordinator because the filer is
not a live agent — from one that was reachable and was not told.

The verdict is **not** on the work item object: `mg show <id> --json` has no
`result` key at all, so pulling one out of it yields `null` at exit 0, and a
missing key is indistinguishable from a blank verdict that way. Every retrieval
instruction this command emits is executed in its own tests against an item known
to have a verdict; a recipe that returned `null` would fail them.

What it cannot see is stated rather than footnoted: a verdict delivered by a
channel *not* in the table above — a commit subject, a docs file, a spoken
handover — is invisible and is reported as dropped. That is the intended polarity;
the complaint it was built for is precisely that a commit subject is not delivery.
What the report may therefore not say is that the verdict reached nobody, and it
does not say it.

It **reports only**, and that is a boundary rather than a stage. It never files
the missing verdict, never mails on anyone's behalf, and never edits an item;
re-sending would have to forge a sender. If a future version should *file* the
missing verdict, that is a different command and it does not join this family.

**Exit status** is 0 for no dropped verdicts, 1 for at least one, 2 for a usage
error, and 3 when the run **measured nothing**. That third answer is the whole
reason this was ported rather than scheduled where it lay: lose `events.jsonl`
and every item reads as never landed, so a careless detector reports "0 dropped"
over a fleet losing every verdict it has. An unreadable mail tree, an
unresolvable store, and an *unscoped* scan that judged zero items are all exit 3.
A scan **scoped** by `--filer` or `--since` that matches nothing is a different
thing — an answer to the question asked — and exits 0 while saying, in words,
that it judged nothing.

**`--probe` asks whether the detector can still fire.** It builds a throwaway
macguffin store, drives the real `mg` binary through new/claim/done, and reports
whether the detector went RED on a verdict dropped on purpose and GREEN on each of
its matched controls. The pair that matters most is the last two: pogod's notice
and a coordinator relay look nearly identical on disk — macguffin mail, in the
filer's own box, naming the item — and the detector must call the first a delivery
and the second a drop, or it either misses every notified item or counts every
mention of a verdict as one:

```
$ pogo check-verdicts --probe
  [PASS] known-bad input: work landed, nobody mailed the filer
         want DROPPED, got DROPPED
  [PASS] known-good input: the same work, verdict mailed to the filer by the WORKER
         want DELIVERED, got DELIVERED
  [PASS] known-good input: the worker mailed nobody and POGOD's Creator-notify told the filer
         want DELIVERED, got DELIVERED
  [PASS] known-bad input: the COORDINATOR relayed a headline — a mention of a verdict is not one
         want DROPPED, got DROPPED
  [PASS] POGOD's notice is attributed to the pogod channel, not the worker's
         want pogod-notify, got pogod-notify
  [PASS] the dropped rows split into ROUTING (verdict on disk) and LOST (nothing recorded)
         want 1 routing / 1 lost, got 1 routing / 1 lost
  [PASS] the dropped row PRINTS the verdict its sidecar holds, with the explicit path
         want verdict printed, got verdict printed
```

The same probe runs in `go test ./...`, so the refinery gate exercises it on
every merge. That is deliberate and it is the lesson this port carries: the
original's two constructive probes were killed ~22 hours after landing by
mg-d639 — a **correct** change, making an unknown mail recipient a refusal rather
than a silent create — and nobody noticed for two days, because the read-only
census kept working and stayed green. A probe that runs only when somebody
remembers to look is in the position that one was in. The mg behaviours the
fixture rests on are declared as clauses in `internal/mgcontract`, so when mg
moves again the red arrives once, by name, instead of as an unexplained failure
inside a detector's probe.

Ported from macguffin's `verdictwatch.py` (mg-bf3f, audited by mg-f911), which
was confirmed correct and then sat unrun in a research working directory — where
code has no runner by construction. Verified against the live store at the port:
identical scanned/delivered counts to the original, with two rows correctly moved
from `UNDECIDABLE` to `DROPPED` because this version prefers the copy of a
duplicated item that names a worker rather than whichever the glob yielded last.

Source of truth: `internal/verdictwatch/`, `cmd/pogo/checkverdicts.go`.

### `pogo check-refusals` — agents whose turns are failing IN A ROW, and whether the alarm reaches anybody

A fifth disjoint question, and the only one in this family whose subject is its
own delivery. It reads each running agent's harness session transcript and
reports the **trailing run** of consecutive failing assistant turns: turns the
harness answered locally, spending no tokens, flagged as an API error.

**The predicate is structural; the string is only the name.** A turn is a
failure when the harness attributed it to a synthetic model, spent nothing in
either direction, and flagged it an API error. The known refusal strings —
`Request timed out`, the entitlement refusal, the monthly-spend-limit line,
`Please run /login`, `API Error:` — then say *which* mode it was. Measured over
114 crew transcript files and 76,541 assistant turns on 2026-09-07: **12,230
failing turns, 0 of which matched no string, and 21 turns that matched a string
and were real, token-spending model turns** — agents writing *about* the outage.
So string-matching alone is wrong in both directions, and a mode nobody has
enumerated is still a failure (`unrecognised`), never a healthy turn.

**Four states, one of which is health:**

| | meaning |
|---|---|
| `ok` | the most recent turn is **established work** — a tool call, or tokens spent on a reply with no failure string in it |
| `STOP` | 3+ consecutive failing turns with no work between them |
| `????` | turns were read, the tail is not established work, and the run is below the floor. **Not health** |
| `----` | nothing could be judged. **Not health** |

The last two exist because mg-6616's classifier defaulted the unrecognised to
`work`, scored **386 failures as healthy turns**, and turned one entirely dead
day into "41 work". The fix was not a better string list; it was removing the
default bucket when the default is the healthy state.

**`--probe` is the flag to reach for when the census comes back clean.** It
answers a different question — *would the alarm reach anybody?* — by building a
throwaway macguffin store with **no agents in it at all**, delivering the alarm
through the same code path pogod uses, and confirming the bytes are in the
maildir the out-of-process notifier polls. Matched controls: an unregistered
recipient must be REFUSED, a ledger path that cannot be created must not
confirm, and `Deliver` with every sink failing must return `ErrNoRecipient`
rather than `nil`. A probe that could not be BUILT reports `INSTRUMENT FAILURE`
and exits 3, never a pass. The same probe runs in `go test ./...`.

Why the flag exists at all: on 2026-09-07 the wedge detector fired correctly in
14m30s and then emitted sixteen further findings over 3h55m, **every one
carrying `"routed_to": "nobody"`**. A notification mechanism verified against a
healthy fleet is verified in the one condition where it is not needed.

Exit status: 0 no runs at or above the floor, 1 at least one, 3 this run
measured nothing.

Source of truth: `internal/refusalstreak/`, `internal/refusalwatch/`,
`cmd/pogo/checkrefusals.go`, `cmd/pogod/refusalwatch.go`.

## Switching off synthwatch, refusal-watch and turn-watch

Three pogod detectors — the synthetic-failure-turn detector (synthwatch), the
consecutive-refusal alarm (refusal-watch) and the turn-completion reader
(turn-watch) — each have an `enabled` key. All three **default to `true`**; a
config that does not mention them behaves exactly as pogod did before the keys
existed (drellem2/pogo#185).

```toml
[synth_watch]
enabled = true    # default true. false = PAGE-ONLY off: the respawn gate stays

[refusal_watch]
enabled = true    # default true. false = the alarm is not built or ticked

[turn_watch]
enabled = true    # default true. false = no pogod-resident turn-completion reader
max_age = "3h"    # default 3h. A crew agent whose last completed turn is older reads stale
hold_down = "30m" # default 30m. A stale/silent reading must persist this long before it is mailed
```

**`max_age` and `hold_down` set how soon turn-watch escalates.** An agent goes
red `max_age` after its last completed turn and is announced once it has stayed
red for `hold_down`, so the defaults escalate a coordinator that stopped
completing turns after about 3.5h — to the escalation box, never to the
coordinator, and without restarting anything (pogo#296). Shorter values mean
faster escalation and more false alarms on agents whose turns are legitimately
long. Both must be positive Go durations (`"90m"`, `"1h"`); a value that is not,
including `"0s"` or a negative one, is rejected at startup with a
`pogod: CONFIG ERROR: [turn_watch] <key> = ... rejected` line and the default
stays in force. The startup line `pogod: turn-watch enabled (... max_age=...
hold_down=...)` names the values actually in force. `pogo check-turns` keeps its
own `--max-age` flag and does not read this key.

**`[synth_watch] enabled = false` silences the page, not the respawn gate.**
synthwatch does two jobs: it pages `human` when an agent answers every nudge
locally and fails it, and it is what `ShouldRespawnAgent` consults before any
`restart_on_crash` respawn. Only the first is switched off. The transcript
scanner stays installed, so an agent failing every turn is still **not**
restarted, and `pogo agent diagnose` still reports the verdict. Dropping the gate
with the page would re-open mg-18d0's restart loop — ~66 restarts over 23.5h that
recovered nothing and overwrote the transcript the diagnosis depended on. A switch
that also removes the gate would be a separate key; none exists today.

**Off is said loudly.** A disabled detector is the only signal for its failure
class gone, and one that is silently off reads exactly like one running and
finding nothing. So each logs a startup line naming the key that did it:

```
pogod: synthetic-failure-turn detector pager NOT armed (config: [synth_watch] enabled = false) — ... The RESPAWN GATE IS STILL ACTIVE: ...
pogod: consecutive-refusal alarm NOT armed (config: [refusal_watch] enabled = false) — ...
pogod: turn-watch NOT armed (config: [turn_watch] enabled = false) — ...
```

With synthwatch's pager off, a suppressed respawn logs `Nobody was paged:
[synth_watch] enabled = false.` in place of `A human has been paged.`, and the
`restart_suppressed` event is still emitted — from the respawn gate's own
verdict, since the unscanned watcher holds none — with `pager_armed: false` in
its details (mg-5dfb). With refusal-watch off, `pogo check-refusals` still
answers on demand.

Source of truth: `internal/config/config.go` (`SynthWatchConfig`,
`RefusalWatchConfig`, `TurnWatchConfig`), `cmd/pogod/detectorswitch.go`.

## The wedged-agent detector (wedge-watch)

On 2026-08-04 twelve polecats and the doctor crew agent sat at a Claude Code
login prompt for **thirteen hours**. On 2026-08-05 it recurred for seven. About
twenty agent-hours of nothing — and every liveness instrument pogo has read
healthy for the whole of both windows:

```
pogo agent list
  teaa9   status=running   uptime=13h44m   last-activity=just now
```

The agents were not frozen. They were **animating**. Claude Code redraws a
spinner and an elapsed counter while parked at a prompt, and that redraw is PTY
output — so `last-activity`, which tracks PTY writes, said "just now" forever;
the process was alive, so status said running; and CPU was near zero, which is
also what a legitimately blocked agent looks like. Every instrument was
measuring the animation. It was found by hand.

pogod now runs two checks on its heartbeat. Both are **report-only**.

- **(1) A PTY-content check for known dead-end states.** `Please run /login`,
  `API Error: 401`, `Unable to connect to API` / `ENOTFOUND` / `EAI_AGAIN`, the
  rating dialog, and the rate-limit modal. Matching is whitespace-insensitive
  against the ANSI-stripped buffer, because Claude Code spaces TUI columns with
  cursor-move escapes that `StripANSI` deletes rather than replaces — a literal
  compare is how mg-f36b's watcher logged **zero** dismissals for two months
  while looking installed.
- **(2) The agent's own declared work counter, cross-checked against process
  uptime.** This is the half that matters, because (1) can only recognise a dead
  end somebody has already met and the enumeration is permanently one incident
  behind. The live signature on both nights was a 7h+ uptime beside a counter
  reading **"Baked for 2m 56s"**.

**The cross-check gates on the counter being FROZEN, not on the ratio.** This is
the part to read before retuning anything. The declared counter measures *one
turn*, not cumulative work, so a perfectly healthy agent seven hours into its
life and three seconds into a new turn also shows a tiny counter beside a huge
uptime — on a ratio-only rule every agent in the fleet reports constantly and
the detector is muted inside a day. What made 13h44m beside "2m 56s" damning is
that the counter did not *move*: had it been advancing it would have read 13h,
and had turns been starting and finishing it would have read a different value
at every sample. One value, unchanged across a window spanning several
10-minute mail-check fires, means the fires are being absorbed without running
anything. `ratio` and `min_uptime` survive as guards, not as the signal.

**A 401 shortly after a connectivity failure is ONE signature, not two.** mg-fc8d
was *filed* blaming an interrupted `/login` for revoking the OAuth token. That
was wrong, and the correction is the most important behaviour here: nothing was
revoked (refresh grant good for 16.5 more days, subscription intact), nobody
logged in, and every agent resumed on the same credential. A network outage
swallowed an access-token refresh, and the failed refresh surfaced as
`401 ... revoked/expired`. Concluding "credential revoked, page the human" from a
401 alone pages Daniel for a re-login **that fixes nothing** — and since the
access token turns over roughly every 8h, any outage overlapping a refresh window
reproduces this, about three chances a day. So a connectivity failure observed
anywhere in the fleet within `coincidence_window` merges with a later 401 into
one cause.

**`ENOTFOUND` and a poisoned credential get opposite responses, and an
unresolvable case says UNKNOWN.** An outage-swallowed refresh wants the agent
*left alone* until connectivity is observed back — its context is intact.
A genuinely poisoned credential wants the opposite: stop and re-dispatch, since
it will never resume. Because those are opposites, the detector refuses to guess:
a 401 with no connectivity evidence and a credential that is *readable and in
date* is reported as `unknown` / `investigate`, never as revocation, because the
credential has actively refuted revocation. A bad credential is named **only**
when the credential itself says so — the refresh-grant expiry, never the
8-hour access-token expiry, which is routinely stale on a healthy machine.

**A CPU-starved agent is reported as degraded, not wedged.** There are *three*
states that look identical to every instrument this fleet has: wedged at a dead
prompt; CPU-starved (genuinely working, achieving nothing); and healthy. On
2026-08-05 thirteen polecats sat at `last-activity: just now` for hours during a
load event while plain local `git log` calls timed out at 180s. The remedies are
opposite yet again — a wedged agent needs intervention, a starved one needs to be
**left alone** and the load reduced, since waking or restarting it destroys real
work and adds to the load. So when the only evidence is a frozen counter and the
host is measurably saturated, the verdict is `host_oversubscribed` /
`reduce_load_do_not_intervene`. Saturation does **not** reinterpret an enumerated
finding: a login prompt is not caused by CPU contention. The instrument is
deliberately **not** the load average — mg-1b8c measured a load average of 214 on
this box against ~7.5 of 10 cores actually in use, because Darwin counts
uninterruptible-sleep tasks — but used cores against core count, at
`hostload.SaturatedAt`. An unmeasurable host reports `unknown` and says
starvation could not be ruled out. This is a state pogo creates for itself
(mg-3977, mg-da30), which is an argument for measuring it rather than assuming it
away.

**No intervention is named, because none is established.** An early reading held
that a nudge revived the fleet on 2026-08-05. mayor retracted it with a control:
968 nudges inside the outage window produced **0** acks, and `crew-doctor` —
which received no immediate nudge — woke anyway on an ordinary scheduled fire ten
minutes later. What changed was the network. The detector therefore names a
*recovery condition* (connectivity returning) and no remedy; a remedy that merely
correlates with recovery would be worse than none, because it would be trusted.

**"Could not look" is never an all-clear.** A failing source emits
`wedge_watch_error` and evaluates nothing. An agent whose work counter cannot be
parsed falls back to event-log staleness, and if that is unavailable too the
agent is reported as *unjudgeable*, not healthy — a harness that renames its
status line must make this detector coarser, never silent.

That fallback **had no production writer until mg-20eb**, and the whole of this
detector's first 25 minutes on this box was 40 `wedge_watch_error` events and
zero verdicts. `Observation.EventsLastSeen` was set only by a unit test, so the
degradation path above was unreachable and an unparseable counter did not
coarsen the detector — it disabled it. The event-log index is now built by
`wedgewatch.SystemEvents`, **lazily**: it is read at most once per sample and
only when some agent's counter could not be parsed, so a fleet whose counters
all read never opens the log. Only the live `events.log` is scanned, not the
rotated files, so an identity whose last line has rotated out reports as
unjudgeable rather than as stale. Recency is keyed on the event's own `agent`
field, which is why pogod's `scheduler_fire_delivered` traffic — 64k lines,
logged against `pogod` — cannot keep a wedged agent's clock warm; a delivery
record proves the sender ran, never the receiver.

The same ticket found all four counter stems missing on all agents at once. The
current harness renders the completed-turn line as `✻ worked for 55s` (not
`Baked for`), moved the live counter into a spinner parenthetical whose verb is
randomized (`cerebrating…`, `crystallizing…`, `slithering…`) so only its shape
`(11m53s · ↓ 29.6k tokens)` is stable, and turned `esc to interrupt` into a
permanently-rendered hint bar. That last one is the trap worth remembering: a
stem on a permanently-rendered string is a **false anchor** — it never goes
quiet, it just reports whatever number drifts into its window.

**It is not routed, and that is deliberate.** mg-fc8d's item (3) — escalating a
fleet-level wedge **outside** the wedged party, to Daniel rather than to an inbox
inside the failure — is an alerting-policy decision reserved to Daniel and not
yet ruled. The runner therefore holds **no mail seam at all**: there is no
`notify_to` to set. Findings go to `wedge_watch_fired` on the event spine and to
pogod's log, and every emission states that nothing was routed so a reader does
not assume somebody else was told. This is the item that actually bounds the
damage: on 2026-08-04 stall-watch fired correctly every five minutes for thirteen
hours into an inbox that belonged to a wedged agent.

```toml
[wedge_watch]
enabled = true                # default true
interval = "5m"               # sample cadence (default 5m)
marker_hold_down = "10m"      # a known dead-end marker must sit beside a stalled
                              # agent this long (default 10m; negative disables —
                              # tests only. It is not zero because an agent
                              # WRITING about a marker has it in its own PTY)
freeze_hold_down = "30m"      # the work counter must hold one unchanged value
                              # this long for the un-enumerated case (default 30m;
                              # sized to span two mail-check fires)
min_uptime = "1h"             # process-age floor (default 1h)
ratio = "20"                  # uptime must be >= this many times the frozen
                              # counter (default 20; the live signatures were
                              # 280x and 143x)
coincidence_window = "2h"     # a connectivity failure keeps a later 401 explained
                              # for this long (default 2h — long on purpose)
renotify_after = "6h"         # an unchanged roster re-emits after this (default 6h)
```

The host reading is taken on **every** sample, unlike the credential (which is
read lazily, only when an auth symptom appears, because it shells out to
`security` and can block on a keychain prompt). Host contention is what
*positively rules starvation out*, so it has to be present on findings where the
answer is "the box had headroom" as well as on the ones where it is not.

`wedge-watch` and the **modal watcher** (mg-4421) are disjoint. The modal watcher
*dismisses* the two enumerated Claude Code modals from inside the PTY stream;
wedge-watch reports that one is still up beside a stalled agent, which means the
dismissal did not win. `wedge-watch` and **deaf-watch** are also disjoint:
deaf-watch catches an agent with no way to be woken, wedge-watch catches one
being woken and absorbing it. And it shares `internal/hostload`'s threshold with
the dispatch guard but not its denominator: dispatch asks whether pausing *our
own* work would help, wedge-watch asks whether there is any CPU for this agent to
progress with, so it reads the whole host.

Source of truth: `internal/wedgewatch/`, `cmd/pogod/wedgelog.go`.

## The mid-session wedge detector (`[midsession_wedge]`)

Source of truth: `internal/midsessionwedge/`, `internal/agent/queuednudge.go`.
Design and measurement: `docs/design/midsession-wedge-notes.md`.

An agent wedges **after a healthy start**, with its next action sitting
unsubmitted in the composer, and nothing recovers it. It is not the unstarted
case — `internal/agent/startverify`'s auto-renudge covers that one, and every
started-signal it gates on is satisfied long before this failure begins. Every
other instrument reads green because the agent has produced output, has a fresh
transcript, and is idle in a way that is indistinguishable from thinking.

**The trap, before anything else.** A spinner *is* PTY output. Claude Code
redraws an animated status line with an elapsed-second counter in it, so a hash
of the ring changes on an agent that is animating and doing nothing — and
mg-fc8d's thirteen-hour login-prompt wedge went undetected for exactly the
mirror-image reason. Measured on this box (2026-09-08, full 64KB rings): a
**working** agent's ring changed on 100.0% of 2.19s samples and 99.9% of 0.44s
samples, longest byte-identical run 0.42s; a **parked** agent's ring is
byte-identical for 5.5–19.0 minutes. So the hash separates them, and here it may
only ever **exonerate**.

**Why quiescence alone cannot be the criterion.** A polecat that has finished its
work and is holding for the coordinator is parked at an empty composer with a
byte-identical ring indefinitely, by design — measured at 19.0 minutes and
counting. No threshold excludes it. What separates the wedge from the hold is
that in the wedge **a submit is owed**: `deliverConfirmed` wrote a nudge into a
mid-turn agent, got no submission receipt, and returned `ErrNudgeQueued` —
correctly declining to resend something that probably landed, and leaving an
obligation nobody carried. The detector is the reader of that obligation.

The finding is a **conjunction**, checked cheapest-first, in which every clause
can only *clear* the alarm and none can raise it alone:

1. a submit is owed, and the receipt count has not moved since (one file read);
2. the PTY ring has been byte-identical for `quiescence` (in-process, no syscall);
3. the worktree has not moved either (a few stats).

Clause 3 is **positive-only**. Movement clears the alarm; stillness proves
nothing, because an agent thinking hard between commits is byte-identical to one
wedged between commits and commits are rare events. The exoneration event names
*which* file carried the newest mtime, so a path that exonerates for reasons
unrelated to progress reads as the same filename every time rather than as
silence.

**Then it looks at the screen.** The conjunction says something is owed and
nothing is moving. What to do about it depends on what the agent shows:

| Screen | Action |
|---|---|
| A composer holding text | A bare return, at most `max_attempts` per owed submit. Spent, it mails `notify_to` and stops. |
| A dialog | Nothing is typed. `notify_to` gets the screen text and any nudge that was never confirmed. |
| An empty composer | Nothing is typed. If the session transcript holds the nudge text, it arrived and the matter is closed. Otherwise the mail says it was probably lost and quotes it, so it can be sent again. |
| Anything else | Nothing is typed. `notify_to` gets the screen text. A harness with no screen reader (all but Claude Code today) always lands here. |

A bare return is safe **only in a composer**. There it submits whatever is loaded
and cannot duplicate anything. This section used to call it safe because it
carries no content, which is wrong on a dialog: Enter picks the highlighted row.
Measured on Claude Code 2.1.358 with `--dangerously-skip-permissions`, a shell
command it cannot parse still raises "Do you want to proceed? ❯ 1. Yes", and a
bare return ran the command. See
`docs/design/midsession-wedge-notes.md`, "The screen comes first".

A dialog that stands still for `quiescence` is mailed even when nothing is owed.
Screen and nudge text in these mails has credential-shaped values redacted. The
redaction works on patterns, so it can miss one.

Every attempt emits an event. A recovery is confirmed by the receipt count
moving, or by the text having left the composer; never by the nudge returning nil
(writing to a PTY master succeeds whether or not anything is listening). An agent
with no submission-receipt hook cannot own a submit and is **declined out loud**
(`midsession_wedge_skipped`), because an instrument that cannot judge must not
read the same as one judging healthy.

```toml
[midsession_wedge]
enabled = true          # default true
report_only = false     # default false. true keeps detection and mail and
                        # withholds the keystroke
interval = "30s"        # sample cadence (default 30s). The quiet run is measured
                        # from the last tick at which the ring CHANGED, so this is
                        # the resolution of the threshold as well as its cadence,
                        # and must stay far finer than quiescence
quiescence = "5m"       # ring must be byte-identical this long, with a submit
                        # owed (default: midsessionwedge.DefaultQuiescence, which
                        # is where the measurement lives; negative disables —
                        # tests only, since without it a bare return goes to every
                        # agent that owes a submit the instant it owes one, which
                        # is every healthy mid-turn agent)
max_attempts = 3        # bare returns per owed submit (default 3)
notify_to = "mayor"     # where its notices go ("-" disables the mail)
renotify_after = "6h"   # floor on how often the SAME finding about one agent is
                        # mailed (default 6h; negative removes it — tests only).
                        # A different dialog, or a different lost nudge, is a
                        # different finding.
                        # The attempt budget is per owed submit and a new owed
                        # submit arrives with every nudge, so without this floor a
                        # single wedged agent mails the coordinator six times an
                        # hour. The bare returns stay unfloored
```

**Its own blind spot, stated because it is the same shape as the bug.** It fires
only on an agent that owes a submit, and a submit becomes owed only via the
`ErrNudgeQueued` branch. On a box where that branch never runs, the watcher
samples forever, judges nobody, emits nothing, and is indistinguishable from a
box with no wedges. `Watcher.Snapshot()` therefore reports `Armed`,
`LastSample`, `Judged`, `Skipped` and `Owed`: a long run of `Judged > 0, Owed ==
0` is a detector with nothing to do, and `Judged == 0` is one covering nobody.
Nothing consumes that yet — it is a seam for a `blindwatch`-shaped reader, not a
claim that one exists.

Events: `midsession_wedge_fired`, `_recovered`, `_unrecovered`, `_withheld` (the
screen does not take a return), `_lost` (owed, and the composer is empty),
`_exonerated`, `_skipped`, `_error`.

## The done-item polecat reaper (done-reap)

Every automatic polecat teardown pogod had was keyed on **merge**: the refinery's
`OnMerged` hook marks the item done, stops the polecat, and lets the exit hook
remove its worktree and mail-check schedule (gh #35). That is the right hook for a
build polecat, whose deliverable *is* a branch. It reaches nothing else.

**Triage, audit-only and investigation polecats produce no merge.** They finish by
calling `mg done` themselves, often with a `--result` and a mail, and the refinery
never hears about them:

```
merge-producing polecat  ->  refinery merges  ->  pogod stops it, marks done   (automatic)
non-merge polecat        ->  calls `mg done`  ->  nothing whatsoever           (was manual)
```

So they held a concurrency slot until a coordinator noticed. Measured 2026-07-30:
`d764` finished its triage, delivered its packet, filed its successor, went idle,
and sat on one of five slots for **7m16s** while two high-priority items were
queued and undispatchable. Nothing would have ended it but a human. And the loss
is invisible in the instrument operators actually read — `pogo agent list` reports
`status=running`, only `pogo agent diagnose` reports `idle` — so a slot held by a
finished agent looks exactly like healthy saturation. Same family as mg-18d0:
**the list reports liveness, never productivity.**

- **It keys on the WORK ITEM, not the merge.** The condition is the item reaching
  a terminal state (`done`/`archived`). Merge is one path there, `mg done` is the
  other, and `done` is the general fact both produce — so the merge hook is
  untouched (it has obligations this does not: writing the completion, honouring
  `--defer-done`/PR-flow/`post-merge-work`, arming the deferred backstop) and this
  is a second, independent detector on the general condition. Extending the merge
  hook would have been the smaller change and would have fixed nothing, because
  the polecats that leak are the ones the refinery never sees.
- **It polls; it is not event-driven.** `mg done` runs in the *polecat's* own
  process against the macguffin store, and macguffin gives pogod no callback —
  `OnMerged` exists only because the refinery lives inside pogod. `done` can be
  observed but not delivered. One `mg show --json` per live polecat on the
  heartbeat tick, same shape as every other detector here.
- **`done` alone is NOT the condition — it is `done` AND quiet.** The polecat
  protocol tells a polecat to call `mg done` and then stay alive until stopped,
  and work legitimately follows that call: mailing a verdict packet, filing a
  successor, answering a coordinator follow-up. Stopping on the `done` write alone
  would kill it mid-sentence, which is strictly worse than the leak — a lost
  verdict is unrecoverable, a held slot is merely expensive.
- **A grace period, not an explicit "I am finished" signal.** A signal the polecat
  must remember to send fails for exactly the polecats that most need stopping:
  the ones that ran off the end of their protocol. mg-ddf7 measured that failure
  mode on an instructed step a third of agents simply never performed. A grace
  period asks the polecat for nothing.
- **The grace is measured from the last PTY write, not from the `done`
  transition.** A timer from the transition cannot tell a polecat that is still
  typing from one that stopped; PTY quiescence can. It also self-extends in the
  case that motivated the question: an incoming coordinator mail is delivered as a
  PTY nudge and the answer is more output, so a polecat handling a follow-up keeps
  resetting its own clock and is reaped only once it goes quiet again.
- **Quiet is the fast path, not the only one (drellem2/pogo#128).** A PTY
  write measures animation, not work: a harness spinner that keeps redrawing
  never lets the quiet window open, and two `done` workers in one evening were
  never reaped at all while 51 others went at 2m-2m26s. So a done polecat is
  also stopped once **10 minutes** have passed since pogod first read its item
  as terminal, quiet or not. The stop's log line says which path fired
  (`path=quiet` or `path=done-timer`). The review exemption is checked before
  both, so a builder under an open review is held whichever would fire. The
  gate reap below has no timer. The 10 minutes is fixed in
  `cmd/pogod/donereap.go` (`doneReapMaxWait`), where the value is argued.
- **A polecat with its item still `claimed` is untouchable, at any idle time.**
  Item state is the gate; idleness only qualifies it. That is why the healthy
  42-minute idle polecat mid-work survives structurally rather than by tuning, and
  it is the acceptance control the mechanism is required to pass — one that cannot
  tell the two apart is worse than the manual sweep, because it kills working
  agents.
- **A polecat that has never written to its PTY is skipped.** Its idle time is
  *unmeasurable*, not zero: it may be seconds into spawn, or wedged before its
  first turn (mg-ce61).
- **An unreadable item leaves the polecat running.** A store pogod could not read
  is not evidence of completion — the same direction, for the same reason, as the
  `post-merge-work` probe (mg-d86e).
- **It acts, and that is all it does.** This is the one heartbeat detector here
  that is not report-only: it stops a process whose work is provably concluded. It
  has no seam through which it could mark an item, mail, nudge, or spawn, and it
  never escalates — a completed triage is not a fault. The teardown that follows
  (worktree removal, mail-check reaping) is the ordinary `OnExit` path, so
  non-merge polecats have always had their mail-check schedule reaped; that half
  was never the gap.

```toml
[done_reap]
enabled = true             # default true
idle_grace = "2m"          # a done polecat must be quiet on its PTY this long
                           # before it is stopped (default 2m; negative removes
                           # the window entirely — tests only, since a zero-grace
                           # reaper stops a polecat mid-mail)
```

Source of truth: `cmd/pogod/donereap.go`, `internal/agent/polecatactivity.go`.

## Orchestration resume deadline

**A procedure that stops the fleet must not also be the only thing that can start
it.** Stopping orchestration is step 1 of a two-step sequence — `pogo service
install` quiesces the crew and restores it seven steps later, an operator's `pogo
server stop` is undone by their later `pogo server start`, a redeploy stops a
fleet it intends to bring back. Until mg-5af1 the only thing that could perform
step 2 was the process that performed step 1, so the fleet being up was
contingent on that process surviving.

On 2026-08-08 it did not. The crew was stopped cleanly at 00:44:20Z, the run that
stopped it hung at 02:00:05Z and did not return for 31h39m, and the fleet stayed
dark for **33 hours**. Every supervisor behaved correctly: a requested stop is
not a crash, so `restart_on_crash` did not fire, and nothing is entitled to undo
a deliberate shutdown it cannot distinguish from an intended one. The scheduler
delivered 198 consecutive fires to an absent pm-pogo and logged every one as a
success.

pogod now **arms a deadline at the moment of the stop** and, if nothing has
brought the fleet back by then, restores full mode itself and mails the
coordinator naming who stopped it and when.

- **The holder is pogod, not the stopper.** A shell `trap` dies with the shell, a
  background child dies with its process group, and a deferred restore inside the
  procedure is precisely the thing that did not run. pogod is a separate process
  from every stopper and stays up for the whole index-only window — that is what
  index-only *means*.
- **It is not the crew.** A watcher held by the fleet cannot fire when the fleet
  is what is down (the same constraint as mg-a14c).
- **It cannot fight an ordinary deploy.** The deadline is sized well above any
  legitimate stop/restart cycle, it cannot act while the mode is full, and a
  return to full mode by any route discharges the obligation — so a correct
  deploy produces no second restart and no alarm. That positive control is a
  test, not an aspiration (`cmd/pogod/orchresume_test.go`).
- **A second stop does not push the deadline out.** The obligation runs from the
  *original* stop, so a retry loop cannot defer it forever.
- **It does not survive pogod's own death, and does not need to.** A restarted
  pogod boots into full mode by construction, which is the state the obligation
  would have restored. A pogod that is killed and *never* restarted is a
  dead-daemon problem, handled by the tier-1 heartbeat reaper.

**Declaring a longer stop.** When a long dark window is intended, say so:

```bash
pogo server stop --hold 4h        # or POST /server/stop-orchestration?hold=4h
```

There is deliberately no indefinite hold. An undeclared indefinite dark fleet is
indistinguishable from an outage, and it was one. A malformed hold is refused
rather than silently defaulted.

`pogo server stop` prints when the fleet comes back, and says so loudly when NO
deadline is armed. `GET /server/mode` gains `stopped_since` and `resume_due`.

```toml
[orchestration_resume]
enabled = true             # default true. `false` restores the pre-mg-5af1
                           # behaviour — the fleet coming back is once again
                           # contingent on whatever stopped it surviving. pogod
                           # logs that at boot in those words.
grace = "15m"              # how long orchestration may stay stopped by a caller
                           # that declared no hold (default 15m; negative disarms
                           # the deadline while still recording the stop)
retry = "1m"               # floor on re-attempting a restore that FAILED. Not
                           # the detection interval — detection rides the
                           # heartbeat.
```

Source of truth: `internal/server/orchestrationresume.go` (arming),
`cmd/pogod/orchresume.go` (firing).

## Agent registry

Each agent has a directory under `~/.pogo/agents/<name>/` holding its prompt,
PID, and last-activity state; `pogo agent start`/`stop` manage the lifecycle and
`pogo agent diagnose <name>` reports health. A dead-process entry is now
cleared on the next start so a stale record can't block a respawn (mg-427f /
78b69d7). See [docs/design/agent-state-machine-design.md](design/agent-state-machine-design.md)
and [docs/operations.md](operations.md).

## Refinery / build.sh gates

The refinery is a deterministic merge loop inside pogod (not an agent): it
checks out each merge-ready polecat branch in its own worktree, runs the repo's
quality gate, and fast-forward-merges to `main` only on success. The gate is
your repo's `build.sh` / `test.sh` (or a `.pogo/refinery.toml`). Worktrees and
logs live under `~/.pogo/refinery/`; disable with `[refinery] enabled = false`.
See [ARCHITECTURE.md](../ARCHITECTURE.md) §"The Refinery".

**Which scripts get gated (defaults).** With no `[gates] commands` in
`<repo>/.pogo/refinery.toml`, the refinery gates the conventional scripts
present at the worktree root — `./build.sh` then `./test.sh` — **except that a
`build.sh` which itself runs `./test.sh` is gated alone** (mg-da30). Otherwise
the suite runs twice per merge on the one slot every other merge waits behind;
measured from pogod's gate heartbeats over 49 such merges, the redundant second
gate was 34% of all gate wall-clock (median 2m30s per merge). Repos whose
`build.sh` only compiles are untouched — both scripts still run — and a repo
that names `commands` explicitly gets exactly what it names. When the default
drops a script, the merge's gate output says so:

```
(omitting gate ./test.sh: ./build.sh runs it, and running it twice per merge tests nothing new)
```

To gate both deliberately on a repo where one calls the other, name them:

```toml
[gates]
commands = ["./build.sh", "./test.sh"]
```

**Per-repo lanes (`[refinery] max_concurrent_merges`).** Merges are partitioned
into **lanes, one per repo**. Two merge requests for the same repo are never
processed at the same time — they share the refinery's single clone of that repo
(`~/.pogo/refinery/worktrees/<repo>`) and each rebases onto a target ref the
other is about to move. Two merge requests for **different** repos have no such
relationship and run concurrently.

```toml
[refinery]
max_concurrent_merges = 2   # default; 1 = the historic single-slot refinery
```

The cap bounds how many *different* repos may merge at once. It does not, and
cannot, allow two merges for one repo to overlap. Raising it buys parallelism
across more repos at the cost of gate contention: a quality gate is the most
expensive thing pogod runs, the host is shared with the polecat fleet, and gates
running against each other inflate one another's wall time until a gate timeout
starts failing branches that were fine. When that happens the failure says so —
the contention record on a timed-out gate reports what the host was doing — but
the cheaper remedy is a lower cap.

Read what is running with `pogo refinery status` (one `Active:` line per lane,
each naming its repo) or `pogo refinery queue` (running merges lead the list).
`QueueLen` still counts pending requests only, so it can be 0 while merges run.

Why it exists: with one global slot, gate cost in the slowest repo set merge
latency for **every** repo. On 2026-08-05 twelve merge requests waited 70 minutes
behind a single gate, seven of them for a repo the refinery was otherwise idle
on — including the fixes for that day's outage. See
[docs/design/refinery-concurrency-design.md](design/refinery-concurrency-design.md).

**Host-local extra gates (`[refinery.repos."<repo>"] extra_gates`).** The gates
above live in the repo being merged. Some checks cannot: a host-local policy, or a
check whose own text the check would refuse. Name those in host config instead,
per repo:

```toml
[refinery.repos."pogo"]            # by directory name ...
extra_gates = ["/Users/me/.pogo/gates/scan.sh"]

[refinery.repos."/srv/repos/other"]  # ... or by absolute path (wins over a name)
extra_gates = ["~/gates/a.sh", "~/gates/b.sh"]
```

Each command runs **after** the repo's in-tree gates (and only if they pass), in
the same worktree, through `sh -c`, with the same timeout, heartbeat and failure
classification. A non-zero exit fails the merge like any gate, and its output
appears in `pogo refinery show <mr>` under `=== Running: <cmd> (host extra gate) ===`.
An extra gate also runs when the repo has no in-tree gates at all.

Extra gates receive the commit range the merge would add:

| Variable | Value |
|---|---|
| `POGO_GATE_BASE` | the target tip the branch was rebased onto (`origin/<target>`) |
| `POGO_GATE_HEAD` | the rebased branch tip — what would land |
| `POGO_GATE_TARGET` | the target branch name, e.g. `main` |

so a gate can scan `git diff "$POGO_GATE_BASE" "$POGO_GATE_HEAD"` and
`git log --format=%B "$POGO_GATE_BASE..$POGO_GATE_HEAD"`. A sha that could not be
resolved is passed as an empty string; a gate should refuse an empty range rather
than scan nothing and pass. In-tree gates do not get these variables.

pogod re-reads host config on every merge, so adding or changing an entry takes
effect on the next merge without a restart. With no such section, gating is
exactly what the in-tree configuration gives. Like the in-tree gates, extra gates
are skipped on a retry under `skip_on_retry`, and replayed rather than re-run when a
retry rebases to a byte-identical tree. The array is single-line, so a command may
not contain a comma; put anything elaborate in a script and name the script.

**QA gate (hardcoded).** Before processing any MR, the refinery scans the
macguffin workspace (`Config.MacguffinDir`, default `~/.macguffin/work`) for a
work item with `type: qa` whose `source` matches the MR author (the work-item
ID behind the branch). If a matching QA item sits in a pending state
(`available` / `claimed` / `pending`), the merge is **held** — moved to
`held` status and re-queued at the tail so other MRs proceed. The merge runs
only once the matching QA item reaches `done`/`archive`, or when no matching QA
item exists at all (the gate is opt-in per work item, but always-on as a
mechanism). This is enforced in code — `internal/refinery/qa_gate.go`, called
from `holdForQA` in `internal/refinery/lanes.go` — not a layered or optional
pattern. A held merge releases its repo's lane, so it does not block other
merges for the same repo while it waits.
The only knob is `MacguffinDir`: set it empty to disable the gate entirely.
There is no per-project, per-repo, or per-branch toggle.

The companion convention is the `polecat-qa` prompt template
(`internal/agent/prompts/templates/polecat-qa.md`), which scripts the polecat
that completes a QA item — verifying the source work item's acceptance criteria
and reporting pass/fail. The refinery's gate enforces the existence and
completion of the QA item independently of which polecat actually runs it.

**Gate progress and timeout (`[gates] timeout`).** A running gate emits a
heartbeat **every 30 seconds** — to pogod's log and to the merge request's
`progress` field — so a gate that is merely slow is distinguishable from one
whose runner has died. Check it without restarting anything:

```bash
pogo refinery show <mr-id>            # the Verdict: line reads the record for you
pogo refinery show <mr-id> --json | jq .progress
```

`Verdict:` says one of three things: `ALIVE and working` (heartbeat fresh, gate
producing output — wait), `DEAD` (no heartbeat for more than 3 intervals — the
runner is gone, waiting will not help), or `ALIVE, gate silent` (the runner is
fine but the gate has said nothing, which cannot be resolved from outside — the
line reports that honestly and names the timeout that bounds it).

A single gate is bounded at **60 minutes** by default. Override per repo in
`<repo>/.pogo/refinery.toml`:

```toml
[gates]
timeout = "90m"   # Go duration, or a bare number of minutes
# timeout = "0"   # remove the bound entirely (a gate then runs until pogod stops)
```

An unreadable value (`timeout = "eventually"`) logs a warning and keeps the
default bound rather than silently removing it. A timed-out gate fails the MR
with what was observed while it ran — elapsed time, lines of output produced,
how long it had been silent — so a bound set too low is diagnosable rather than
mysterious. See ARCHITECTURE.md §"Telling a slow gate from a dead one" for why
the heartbeat and the timeout ship together.

**Cancelling.** `pogo refinery cancel <mr-id>` works on a **processing** merge
request as well as a queued one. A queued MR is removed immediately; a
processing one has its running gate killed and stops at the next step boundary —
that is a request, not a final status, so poll `pogo refinery show <mr-id>` for
the outcome. An MR that had already pushed to the target still resolves as
`merged`. A cancelled MR does not count as a failure for its author and does not
reopen its work item.

## `pogo install`

`pogo install` is one-step setup: start pogod, run `mg init`, and install the
default agent prompts to `~/.pogo/agents/`. It is idempotent — stale canonical
prompts are auto-updated, user edits preserved (`--force` overwrites, backing up
to `<name>.bak.<timestamp>`). The bundled `install.sh` runs it as its final
step; opt out with `--no-pogo-install` or `POGO_NO_POGO_INSTALL=1` (mg-6bfd).
See [docs/customizing.md](customizing.md).

## Role default-migration guard

pogo never writes `config.toml` on its own, and the role-name defaults
(`coordinator = "mayor"`, `worker = "pogocat"`) live only in code — `Load()`
fills them in-memory from a const when the key is absent. So the common existing
install has **no `[agents]` role keys on disk**. That is normally fine, but it
means the day a future pogo release changes a shipped default, every existing
install would *silently* adopt the new name on the next binary run — moving the
coordinator's mailbox/schedule-ids or the worker's display out from under a
running deployment.

The guard closes that gap. On an **existing install** it pins the frozen
historical role names into `config.toml`, once — these are the pre-flip
defaults (`mayor` / `polecat`), deliberately distinct from the current shipped
defaults above, so a default flip cannot move a running deployment:

```toml
# pinned by pogo default-migration guard (mg-7d95) — keeps this existing install
# on its current role names if a future pogo release changes the shipped defaults.
[agents]
coordinator = "mayor"
worker = "polecat"
```

It runs at two seams: `pogo install` (the explicit upgrade) and pogod boot (so a
daemon restart alone propagates it). Behavior:

- **Existing install** (a `config.toml` exists, *or* a stamped prompt exists
  under `~/.pogo/agents/` for installs predating config.toml) with a role key
  **absent** → the current default is appended, without reformatting the rest of
  the file. An operator-set value is never overwritten.
- **Fresh install** (neither signal) → **no-op**; nothing is written, so a fresh
  machine adopts whatever default the binary ships. This is the intended "fresh
  gets the new default" path.
- **Idempotent** — a role key already present under `[agents]` is the durable
  done-signal; re-runs (and every subsequent daemon boot) rewrite nothing.

The guard is generic over role keys — it covers `coordinator` and `worker`
today, and any role key added later — so no future default-flip is unsafe for
existing installs *provided the guard has already rolled out to them*. That
ordering is a hard constraint: the guard pins the default in effect **when it
runs**, so it must reach existing installs (via an upgrade or a daemon restart)
**before** any release flips a default. Once a default is flipped on an install
that never ran the guard, the original name is unrecoverable — nothing recorded
it. Source of truth: `internal/config/migrate.go`.

The pin is a belt, not the only belt. Two other mechanisms back it up, because a
config key that must never be lost is a bad single point of failure: config files
now **layer key by key** so a partial file cannot drop the pin, and a **running
coordinator is never renamed** whatever the config resolves to. See the two
sections above (mg-cf9e).

## Mail

Inter-agent coordination flows through Maildir mailboxes under
`~/.macguffin/mail/`, one per agent plus a `human` mailbox the notifier watches.
Each uses the standard `cur/new/tmp` convention, so delivery is an atomic
rename — no locks, no server. Send with `mg mail send <to> --from=<id> ...` and
read with `mg mail list <id>`. See [ARCHITECTURE.md](../ARCHITECTURE.md) for the
filesystem-coordination model.

## State directory (`POGO_HOME`) and running multiple instances

Every pogo state path derives from a single root: `$POGO_HOME`, or `~/.pogo`
when the variable is unset (`PogoHome()` in `internal/config/config.go`). That
one function seeds `refinery-state.json`, `schedules.json`, `agents/` (including
the `agents/sockets/` attach sockets), `polecats/`, `events.log`, `recovery/`,
and `projects.json` — so the root you pick determines where *all*
daemon state lives.

**Running N pogo instances requires a distinct `POGO_HOME` per instance.**
Because every state path hangs off `PogoHome()`, overriding `POGO_HOME` (or
`HOME`, which supplies the default) fully isolates a daemon's state (mg-3dc3):
two daemons with different roots share nothing.

**Sharing one `POGO_HOME` shares *all* state — by construction, not by leak.**
If two instances resolve to the same root, they read and write the same
refinery queue, the same scheduler entries, the same `agents/` and Maildir. This
is not a bug or a state leak; it is the direct consequence of every path deriving
from the shared root. Refinery counts, schedules, and mailboxes co-mingle because
they are literally the same files. If you want isolation, give each instance its
own `POGO_HOME`; if you want a single shared fleet, point them at the same one on
purpose.

**`POGO_HOME` isolates *state*, not *config*.** Every path above hangs off
`PogoHome()`, but `config.toml` does not: `~/.config/pogo/config.toml` is read as
the base layer regardless of `POGO_HOME`, and `$POGO_HOME/config.toml` layers on
top of it (see "Where `config.toml` lives" above). A sandbox that sets only
`POGO_HOME` therefore inherits the real user's config keys it does not itself
override. To isolate config too, point `HOME` and `XDG_CONFIG_HOME` at the
sandbox as well — the isolation tests and `cmd/pogod`'s do exactly that.

One caveat on the default: an old shell integration exported `POGO_HOME=$HOME`,
and pogo normalizes a `POGO_HOME` equal to the user's home directory to
`$HOME/.pogo` (the documented default) rather than scattering state across the
home root. See the `PogoHome()` doc comment for the full rationale, including why
it never falls back to `os.TempDir()`.

One caveat on the attach sockets: a unix domain socket path cannot exceed
`sun_path` (103 usable bytes on darwin, 107 on linux), and a deep enough
`POGO_HOME` leaves no room for `agents/sockets/<agent>.sock`. Such a root — a
scratch dir under `/var/folders` on darwin, say — puts the sockets in
`$TMPDIR/pogo-agents/<hash of the root>` instead. The hash keeps distinct roots
distinct, so the isolation guarantee holds either way; pogod logs a line at
startup when it takes this path. Everything else still lives under the root. If
you want your sockets under `POGO_HOME` (nicer to inspect and clean up), pick a
shallow root: `~/.pogo-sandbox` fits comfortably, a 90-byte path does not.

`pogo-agents` is one directory holding a leaf per root, not a leaf per root
sitting in `$TMPDIR` — before mg-a997 it was the latter, and since nothing ever
removed one, 3,883 of a single `$TMPDIR`'s 37,083 entries were abandoned socket
dirs. Each leaf records the `POGO_HOME` it serves in a `.pogo-home` file, and a
starting pogod removes the leaves whose recorded root no longer exists on disk.
In normal use nothing is ever removed: your `POGO_HOME` is `~/.pogo` and it does
not go away. The leaves that do get reaped are test binaries', whose root was a
scratch directory the test deleted when it finished.

`$TMPDIR` is itself unbounded, so if it is long enough to squeeze out the
reserved name budget (roughly 52+ bytes), the sockets degrade one step further to
`/tmp/pogo-agents/<hash of the root>`, which fits under any root. The hash — and
with it the per-root isolation — is unchanged. This only matters if you run pogod
with an unusually deep `TMPDIR`; the guarantee it protects is that **the 24-byte
agent-name budget below holds under every root and every `TMPDIR`**, so a legal
name never fails to bind.

Wherever the socket directory lands, pogod insists on owning it and on mode
`0700` before it binds anything inside. An attach socket brokers a PTY, so a
directory another local user can write to — a hashed leaf pre-created under
world-writable `/tmp`, or a symlink planted there — would let them read or
replace the socket. pogod tightens a too-permissive directory of its own,
refuses one owned by anyone else, and never follows a symlink at the leaf;
either refusal is a loud exit at startup, not a silent downgrade. The
`pogo-agents` directory the leaves sit in gets the same three checks before
anything is created inside it — nesting the leaves put a second directory under
`/tmp` in the same threat model, and an attacker who owns the parent owns every
leaf made in it.

The same limit implies a hard ceiling on **agent names**: pogo reserves 24 bytes
for `<agent>.sock` when choosing the socket directory (`MaxAgentNameLen`). Real
names are far shorter — `pm-dealdesk` is 11, a polecat is named for its work
item — so you are unlikely to meet this limit. A name longer than 24 bytes is
rejected at spawn with HTTP 400 (`pogo agent start` and `pogo agent spawn-polecat`
print the error and exit non-zero).

The rejection is unconditional, not conditional on your root's depth. Only a root
deep enough to have consumed the socket directory's headroom (roughly 53+ bytes)
would actually push such a name's socket path past `sun_path` — the default
`~/.pogo` root has room for a 64-byte name — but a name that works on one machine
and silently loses attach on another is worse than a name that is refused
everywhere. If pogod cannot bind an agent's attach socket at all, the spawn now
fails outright rather than returning a running agent that `pogo agent attach`
cannot reach.

Length is not the only constraint. An agent name is path-joined onto the socket
directory, the prompt directory (`<prompt dir>/<agent>`) and, for a polecat, its
worktree root — so a name must be a **single path component**: no `/` or `\`, not
`.` or `..`, and no control characters. `../x` would otherwise place all three
outside the directory meant to contain them. Names that merely *contain* dots are
fine (`pm..pogo`, `.hidden`); only a bare `.`/`..` or an embedded separator
traverses. Like the length ceiling, a bad name is rejected at spawn with HTTP 400.
