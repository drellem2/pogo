package main

// check-staleness: the two witnesses for "what is running is not what shipped,
// and the mechanism that should have refreshed it did not run" (mg-dd49).
//
// Newest of the check-* family and the only one whose subject is an ABSENCE.
// Same posture as its siblings: it reports and never acts, and exits 1 when it
// has anything to say.
//
// It exists because five consecutive nights of a missed redeploy produced no
// signal at all. Four nights the job never fired (the box was powered off
// through each 03:00 window and launchd does not replay a calendar interval
// across a power cycle); the fifth it fired and died one second in. pogod went
// on serving 52-commit-old code and every polecat dispatched ran a superseded
// template. Both were found by hand, one by running `ls` on a binary and one by
// a dispatch eating a 409.
//
// WHY NEITHER EXISTING DETECTOR SAW IT — and the reason this is one command
// with two halves rather than an extension of either:
//
//	the deploy's own output   A fire that never happens writes no log line and
//	                          exits nothing. Every detector downstream of the
//	                          runner is blind to the case by construction, which
//	                          is exactly why four nights passed unnoticed under a
//	                          runner that alerts loudly when it fails.
//	`pogo doctor --check`     Its prompt-drift check compares the installed
//	                          corpus against the running binary's EMBEDDED copy.
//	                          A missed redeploy staled both together, so the two
//	                          matched and it passed — truthfully, and about the
//	                          wrong question.
//
// So: half one reads an EXPECTATION (when should the nightly have run?) against
// the attempt record, and half two reads a GIT REF against the installed prompt
// tree. Neither consults the deploy's output and neither consults this binary's
// own build or embed — which is what lets a stale install still raise the alarm
// about itself, the property the ticket asked for when it said to prefer an
// out-of-tree witness.
//
// SCOPE, stated so it is not re-litigated. This is the general witness. It does
// not subsume its two siblings and does not overlap them:
//
//	mg-fc99  the installed plist declares one fire where the code declares
//	         three, so the retry half of mg-8f7e is inert. That is a check of
//	         the plist against deployHours, BEFORE a night needs it. This
//	         witness reads neither plist nor code schedule for that comparison;
//	         it would see the CONSEQUENCE the next morning, never the cause.
//	mg-0d70  a sync failure is reported with the wrong cause attached. That is
//	         about the content of an alert this witness does not emit; here a
//	         non-zero rc is reported as a non-zero rc, with the log named.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/cli"
	"github.com/drellem2/pogo/internal/config"
	"github.com/drellem2/pogo/internal/revcheck"
	"github.com/drellem2/pogo/internal/selfdrift"
	"github.com/drellem2/pogo/internal/service"
	"github.com/drellem2/pogo/internal/staleness"
	"github.com/drellem2/pogo/internal/version"
)

// defaultStampPath mirrors pogo-deploy.sh's own resolution order, so the
// witness reads the file the runner writes rather than a second guess at where
// it lives.
func defaultStampPath() string {
	if p := os.Getenv("POGO_DEPLOY_STAMP"); p != "" {
		return p
	}
	return filepath.Join(config.PogoHome(), "deploy-attempt.stamp")
}

// defaultReferenceRepo prefers the dedicated deploy checkout over the working
// tree. It is the tree the nightly actually builds from, it is not a place a
// human is mid-edit, and it exists on exactly the hosts that have a nightly.
// Falling back to the working directory keeps the command usable from a
// checkout, which is where its own tests and a developer run it.
//
// A declared `[lineage] prompt_repo` comes first (drellem2/pogo#125): it is the
// operator naming the corpus's upstream, which on an org-templated host is not
// the deploy checkout at all.
func defaultReferenceRepo(declared string) string {
	if declared != "" {
		return declared
	}
	src, ok := staleness.DeployReferenceRepo(config.PogoHome())
	if ok {
		return src
	}
	cwd, err := os.Getwd()
	if err != nil {
		return src
	}
	return cwd
}

func newCheckStalenessCmd(jsonOutput *bool) *cobra.Command {
	var (
		refRepo      string
		ref          string
		subtree      string
		promptsDir   string
		stampPath    string
		logPath      string
		nowFlag      string
		skipDeploy   bool
		skipPrompt   bool
		skipRemote   bool
		doFetch      bool
		skipCeilings bool
	)

	cmd := &cobra.Command{
		Use:   "check-staleness",
		Short: "Report a nightly redeploy that did not happen and a prompt corpus that differs from its reference (never fixes)",
		Long: `Two witnesses for the same failure: the fleet is running something older than
what shipped, and nothing said so.

  redeploy   Was there a SUCCESSFUL nightly deploy on every night that should
             already have settled? Judged against an expectation — the deploy
             schedule and the clock — not against the deploy's output, because a
             fire that never happens writes no output to read. A night with no
             record is reported as ` + "`no-fire`" + `; a night whose record carries a
             non-zero rc is reported as ` + "`failed`" + `.

  prompts    Does the installed prompt corpus under ~/.pogo/agents match the one
             a git ref ships? Compared file by file on a hash of the body, in
             both directions. The reference is repo + ref + subtree, from
             --repo/--ref/--subtree, else the [lineage] block in config.toml,
             else ~/.pogo/deploy-src @ origin/main : internal/agent/prompts.

WHY IT IS NOT ALREADY COVERED. On 2026-08-04 the nightly had not succeeded since
07-31 — four nights it never fired at all, and nothing alarmed on any of them —
so pogod was 52 commits and 6 days stale and all nine shipped prompts differed
from main. Both were found by hand.

  A missed run is invisible from inside the runner. There is no log line for a
  fire that did not occur, so the only way to see one is to compare against when
  it should have run.

  ` + "`pogo doctor --check`" + ` compares the installed prompts against THIS BINARY's
  embedded copy. A missed redeploy stales the binary and the prompts together,
  so they still matched and it passed. That check answers "did the installer run
  since this binary was built". This one answers "is what the fleet reads what
  the repo ships", and only a comparison against the repo can.

NEITHER HALF READS THIS BINARY's BUILD OR EMBED, deliberately. A staleness alarm
that a stale install disables has failed at the first failure it exists to
catch. The redeploy half reads a text file and a schedule constant; the prompt
half reads a git ref.

LENGTH IS NEVER THE PREDICATE, and the installed tree is not simply an older
main. On 2026-08-04 ` + "`polecat-build-pr.md`" + ` was 231 lines installed against 230 on
main — LONGER — while the other eight were shorter. The decision is a hash of
the file body with the install stamp stripped; line counts are printed for a
human to orient on and are consulted for nothing.

THE REFERENCE IS ITSELF STALE BY CONSTRUCTION, and the row says so (mg-afd0).
` + "`--repo`" + ` defaults to the deploy checkout at ~/.pogo/deploy-src, which the nightly
fetches AT DEPLOY TIME and never after — so its ` + "`origin/main`" + ` is frozen at the
DEPLOYED revision, not the live remote head, and anything that shipped since the
last deploy is invisible to the comparison. That window is the only one in which
the fleet is running something older than what shipped, which is what this
command's first line claims to witness. Measured 2026-08-13: the reference stood
17 commits behind origin/main, five of them touching the corpus, and the report
read "ok: all 9 shipped prompt(s) match the reference."

So every run now prints WHEN the reference last fetched (from FETCH_HEAD's
mtime) and asks the remote, with ` + "`git ls-remote`" + `, whether it has moved since.
When the reference already holds those objects the gap is quantified: N commits
have shipped since, M of them touching the corpus, named. When it does not — the
usual case for a mirror that has not fetched since 03:00 — the gap is reported
as unknown rather than as zero, and unknown is a finding.

Still nothing fetches by default: a detector that mutates the tree it is judging
has made itself a participant, and ` + "`ls-remote`" + ` is a query that writes nothing.
` + "`--fetch`" + ` opts into refreshing the one remote-tracking ref, which makes the whole
comparison run against what shipped; it also names where the reference stood
BEFORE the fetch, because that is the deployed revision and the fetch is the
only thing that erases it. ` + "`--skip-remote`" + ` disarms the query for an offline host.

THE REMEDY NAMES WHAT EACH INSTALLER CARRIES (mg-1e8e). A prompt corpus is
capped at the revision of the process that installs it, so a stale corpus is not
on its own evidence that anything is broken — and until this block existed the
Fix line named two installers without having read either. Measured 2026-09-08 on
this host, the three rows disagreed three ways: the pogod ON DISK carried the
reference, the RUNNING pogod carried byte-for-byte what was already installed,
and the dev build printing the report carried a third version newer than the
reference. The corpus was 129 lines stale, the installer was healthy, and the
remedy was a RESTART rather than an install — a distinction no count of stale
files can make.

That third cell is why the block does not simply say can / cannot. An installer
carrying neither the reference nor what is installed is usually one that is
AHEAD of ~/.pogo/deploy-src, itself a lagging snapshot; the report says so and
sends you to ` + "`" + `--fetch` + "`" + ` rather than to a reinstall that would decide nothing.

It is an UPPER BOUND, not a forecast. Content an installer does not carry it
cannot write; content it does carry it may still decline to write, because a
hand-edited canonical takes the conflict cell and gets a .dist sidecar
(` + "`" + `pogo check-prompt-edits` + "`" + ` owns that half). ` + "`" + `--skip-ceilings` + "`" + ` drops the block, and
with it one HTTP call to the daemon and two git reads.

A DIFFERENCE IS NOT A DIRECTION (drellem2/pogo#125). A hash says two files
differ; it cannot say which is newer, so the report says "differs from the
reference" and never "superseded" or "behind". On a host whose ~/.pogo comes
from an org template, drellem2/pogo is not the corpus's upstream: its current
prompts differ from drellem2/pogo's because the org customized them. Name the
real upstream in config.toml so every run — this command and pogod's sweep —
judges against it:

  [lineage]
  prompt_repo    = "~/src/org-dotpogo"
  prompt_ref     = "origin/main"
  prompt_subtree = "agents"

Until a lineage is declared (or --repo/--subtree name the reference), a report
whose installed tree holds files the reference does not ship is HEDGED: it says
the reference may not be this corpus's upstream, and prescribes no install.
pogod's sweep sends no mail in that state.

WHAT IT DOES NOT JUDGE, and says so every run: files under the corpus
directories that the ref does not ship. ~/.pogo/agents holds plenty of
legitimately local material — the crew/pm-*.md stubs, pm/anti-drift-protocol.md, the
per-PM .toml configs — and reporting those as findings would train readers to
skip the report, which is the line a real staleness surfaces on.

SIBLINGS IT DOES NOT REPLACE. mg-fc99 checks the installed plist's fire hours
against the schedule the code declares, which catches an inert retry BEFORE a
night needs it; this command would only see the consequence the next morning.
mg-0d70 is about a sync failure's alert naming the wrong cause; this command
emits no such alert and reports a non-zero rc as a non-zero rc.

CONSTRUCTING THE POSITIVE CONTROL. An alarm that has only ever been silent has
not been shown to work, and silence is what the five missed nights produced. Both
halves take their inputs as flags so both states are constructible by hand,
without waiting a night or moving the system clock:

  # RED — a stamp five nights old, and a corpus compared against a newer ref
  printf '2026-07-31 1 0\n' > /tmp/stale.stamp
  pogo check-staleness --stamp /tmp/stale.stamp --now 2026-08-05T09:00:00Z

  # QUIET — the same witness, a healthy night
  printf '2026-08-05 1 0\n' > /tmp/fresh.stamp
  pogo check-staleness --stamp /tmp/fresh.stamp --now 2026-08-05T09:00:00Z --skip-prompts

Exit status is 0 when both halves are clean, 1 when anything is reported —
including when a half could not run. A check that could not run has not found
its subject healthy.`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			now := time.Now()
			if nowFlag != "" {
				parsed, err := time.Parse(time.RFC3339, nowFlag)
				if err != nil {
					cli.ExitWithError(*jsonOutput, fmt.Sprintf("--now must be RFC3339: %v", err), cli.ExitError)
				}
				now = parsed.Local()
			}
			if stampPath == "" {
				stampPath = defaultStampPath()
			}
			// An explicit --repo or --subtree is the caller naming the
			// reference, which counts as declaring its lineage for this run;
			// --ref alone does not, since it moves along the same upstream.
			lineage := config.Load().Lineage
			declared := lineage.PromptDeclared || cmd.Flags().Changed("repo") || cmd.Flags().Changed("subtree")
			if refRepo == "" {
				refRepo = defaultReferenceRepo(lineage.PromptRepo)
			}
			if ref == "" {
				ref = lineage.PromptRef
			}
			if subtree == "" {
				subtree = lineage.PromptSubtree
			}
			if promptsDir == "" {
				promptsDir = agent.PromptDir()
			}

			hours, minute := service.DeploySchedule()
			sched := staleness.DeploySchedule{Hours: hours, Minute: minute, Grace: staleness.DefaultGrace}

			// An explicit --deploy-log is the caller ASSERTING which record to
			// judge, so it arms the did-not-run witness on its own. Without it
			// the witness is armed only where the nightly LaunchAgent is
			// installed, matching pogod's own gate (internal/driftwatch): on a
			// host with no nightly there is nothing to be silent, and reporting
			// "no deploy log" there would make every dev box and every sandbox
			// fail a check that has nothing to check.
			logExplicit := logPath != ""
			if logPath == "" {
				logPath = service.DeployLogPath()
			}
			deployInstalled, deployPlist := service.DeployStatus()
			noFireArmed := logExplicit || deployInstalled

			var (
				deployRep  staleness.DeployReport
				noFireRep  staleness.NoFireReport
				promptRep  staleness.PromptReport
				deployRan  bool
				promptsRan bool
				findings   int
			)

			if !skipDeploy {
				deployRan = true
				line, err := os.ReadFile(stampPath)
				deployRep = staleness.CheckDeploy(stampPath, string(line), err == nil, now, sched)
				if !deployRep.Clean() {
					findings++
				}

				// The DID-NOT-RUN half (mg-2416), read from the log rather than
				// the one-line stamp. The stamp can only speak for the most
				// recent night; the log holds every night it covers, which is
				// what it takes to name a RUN of silent ones — and the four
				// nights of 2026-08-01..08-04 are exactly that shape.
				if noFireArmed {
					text, err := os.ReadFile(logPath)
					noFireRep = staleness.CheckNoFire(logPath, string(text), err == nil, now, sched)
					if !noFireRep.Clean() {
						findings++
					}
				}
			}
			if !skipPrompt {
				promptsRan = true
				promptRep = staleness.CheckPrompts(cmd.Context(), staleness.PromptOptions{
					Repo:          refRepo,
					Ref:           ref,
					Subtree:       subtree,
					Declared:      declared,
					InstalledRoot: promptsDir,
					SkipRemote:    skipRemote,
					Fetch:         doFetch,
					Now:           now,
					Ceilings:      promptCeilings(refRepo, skipCeilings),
				})
				if !promptRep.Clean() {
					findings++
				}
			}

			if *jsonOutput {
				out := map[string]any{"findings": findings, "now": now.Format(time.RFC3339)}
				if deployRan {
					out["redeploy"] = deployRep
					out["nofire_armed"] = noFireArmed
					if noFireArmed {
						out["nofire"] = noFireRep
					}
					out["schedule"] = map[string]any{
						"hours": hours, "minute": minute, "grace_seconds": int(staleness.DefaultGrace.Seconds()),
					}
				}
				if promptsRan {
					out["prompts"] = promptRep
					// The hedge is a judgement over the report, not a field of
					// it; surfaced so a script can tell "differs" from "differs
					// from something that may not be the upstream".
					out["prompts_hedged"] = promptRep.Hedged()
				}
				cli.PrintJSON(out)
			} else {
				if deployRan {
					printDeployWitness(deployRep, sched)
					fmt.Println()
					if noFireArmed {
						printNoFireWitness(noFireRep)
					} else {
						printNoFireDisarmed(deployPlist)
					}
				}
				if promptsRan {
					if deployRan {
						fmt.Println()
					}
					printPromptWitness(promptRep)
				}
			}
			if findings > 0 {
				os.Exit(cli.ExitError)
			}
		},
	}

	cmd.Flags().StringVar(&refRepo, "repo", "", "Git repo to read the shipped corpus from (default: [lineage] prompt_repo, else ~/.pogo/deploy-src, else the working directory)")
	cmd.Flags().StringVar(&ref, "ref", "", "Git ref holding the shipped prompt corpus (default: [lineage] prompt_ref, else origin/main)")
	cmd.Flags().StringVar(&subtree, "subtree", "", "Path inside the repo where the corpus lives (default: [lineage] prompt_subtree, else "+staleness.DefaultPromptsSubtree+")")
	cmd.Flags().StringVar(&promptsDir, "prompts-dir", "", "Installed prompt corpus to judge (default: ~/.pogo/agents)")
	cmd.Flags().StringVar(&stampPath, "stamp", "", "Deploy attempt record to read (default: $POGO_DEPLOY_STAMP, else ~/.pogo/deploy-attempt.stamp)")
	cmd.Flags().StringVar(&logPath, "deploy-log", "", "Deploy log to read the did-not-run witness from (default: ~/Library/Logs/pogo/pogo-deploy.log)")
	cmd.Flags().StringVar(&nowFlag, "now", "", "RFC3339 instant to judge against instead of the clock — for constructing the positive control")
	cmd.Flags().BoolVar(&skipDeploy, "skip-redeploy", false, "Do not run the missed-redeploy witness")
	cmd.Flags().BoolVar(&skipPrompt, "skip-prompts", false, "Do not run the prompt-corpus witness")
	cmd.Flags().BoolVar(&skipCeilings, "skip-ceilings", false,
		"Do not measure what each installer carries (skips one HTTP call to the daemon and two git reads)")
	cmd.Flags().BoolVar(&skipRemote, "skip-remote", false, "Do not ask the remote whether the reference is behind (no network)")
	cmd.Flags().BoolVar(&doFetch, "fetch", false, "Refresh the reference's remote-tracking ref first, so the comparison is against what SHIPPED rather than what was deployed")
	return cmd
}

func printDeployWitness(r staleness.DeployReport, sched staleness.DeploySchedule) {
	fmt.Printf("redeploy — expectation: a successful deploy every night, settled by %02d:%02d local + %s grace\n",
		sched.Hours[len(sched.Hours)-1], sched.Minute, staleness.DefaultGrace)
	fmt.Printf("  record:       %s\n", r.StampPath)
	fmt.Printf("  last due:     %s\n", r.LastDueNight)

	switch {
	case !r.StampFound:
		fmt.Printf("  NO RECORD: nothing has ever recorded a deploy attempt at %s.\n", r.StampPath)
		fmt.Println("             Either the nightly has never run on this host or the record was removed.")
		fmt.Println("             Check: launchctl print gui/$UID/com.pogo.deploy")
	case r.ParseErr != "":
		fmt.Printf("  UNREADABLE RECORD: %s\n", r.ParseErr)
		fmt.Println("             A record this witness cannot read is a record it cannot vouch for.")
	case r.MissedTotal == 0:
		fmt.Printf("  ok: last attempt %s (attempt %d, rc %d) — no night since is unaccounted for.\n",
			r.Last.Date, r.Last.Attempts, r.Last.RC)
	default:
		fmt.Printf("  MISSED: %d night(s) due through %s produced no successful redeploy (last record: %s, attempt %d, rc %d).\n",
			r.MissedTotal, r.LastDueNight, r.Last.Date, r.Last.Attempts, r.Last.RC)
		for _, m := range r.Missed {
			switch m.Reason {
			case "failed":
				fmt.Printf("    %s  failed   the deploy ran and exited %d — read the log\n", m.Date, m.RC)
			default:
				fmt.Printf("    %s  no-fire  no attempt was recorded for this night at all\n", m.Date)
			}
		}
		if r.Truncated {
			fmt.Printf("    ... %d more (enumeration clipped; the count above is exact)\n", r.MissedTotal-len(r.Missed))
		}
		// Only the most recent night's outcome is knowable: the record holds a
		// single line. Saying so keeps a reader from taking "no-fire" on an
		// older night as evidence that it did not also fail.
		fmt.Println("  The record holds one line, so only the most recent night's outcome is known;")
		fmt.Println("  earlier nights are judged on the absence of a record, which is the signature")
		fmt.Println("  of a fire that never happened.")
	}
}

// printNoFireDisarmed says, out loud, that the did-not-run witness did not run.
//
// It is printed rather than skipped for the same reason pogod logs its own
// disarm: this witness's finding is an ABSENCE, so a witness that produced no
// output and a host whose deploy fired every night look identical. Declaring the
// silence is what keeps "nothing reported" from being read as "nothing wrong".
func printNoFireDisarmed(plistPath string) {
	fmt.Println("did-not-run — NOT ARMED on this host, so nothing was checked. This is not an all-clear.")
	if plistPath == "" {
		fmt.Println("  The nightly deploy LaunchAgent is not installed (non-macOS host), so there is no")
		fmt.Println("  nightly whose silence could be a finding.")
	} else {
		fmt.Printf("  No nightly deploy LaunchAgent at %s, so there is no\n", plistPath)
		fmt.Println("  nightly whose silence could be a finding.")
	}
	fmt.Println("  To judge a log anyway — another host's, or one you have copied here — pass --deploy-log.")
}

// printNoFireWitness renders the DID-NOT-RUN half (mg-2416).
//
// It is printed beside the stamp witness rather than folded into it because the
// two answer different questions from different records, and the difference is
// the whole reason four nights went unseen. The stamp says how the most recent
// night ENDED; the log says which nights STARTED. Only the second can name a
// run of nights on which nothing happened at all.
func printNoFireWitness(r staleness.NoFireReport) {
	fmt.Printf("did-not-run — expectation: the job STARTS and FINISHES every night; read from the deploy log, never from an exit code\n")
	fmt.Printf("  record:       %s\n", r.LogPath)
	fmt.Printf("  last due:     %s\n", r.LastDueNight)

	// The hang half FIRST when there is one (mg-56ac). A reader who stops after
	// the first finding must not stop on the weaker one, and a run that started
	// and never came back is the one with a fleet possibly stopped under it.
	if r.HungTotal > 0 {
		fmt.Printf("  HUNG: %d run(s) STARTED and did not finish inside %s. A hung night is not a missed one —\n",
			r.HungTotal, staleness.HumanDuration(r.HungAfterSeconds))
		fmt.Println("        it has a start line, which is why it used to be counted as a night that ran.")
		for _, h := range r.Hung {
			if h.Terminated {
				fmt.Printf("    %s  hung   %s -> %s (%s end to end)\n",
					h.Night, h.Start, h.End, staleness.HumanDuration(h.ElapsedSeconds))
			} else {
				fmt.Printf("    %s  hung   %s -> NO terminal line (%s and counting)\n",
					h.Night, h.Start, staleness.HumanDuration(h.ElapsedSeconds))
			}
			if h.SilentSeconds > 0 {
				fmt.Printf("             silent %s after: %s\n", staleness.HumanDuration(h.SilentSeconds), h.StalledAfter)
			}
		}
		if r.HungTruncated {
			fmt.Printf("    ... %d more (enumeration clipped; the count above is exact)\n", r.HungTotal-len(r.Hung))
		}
		fmt.Println("  A hung run holds the deploy lock for its whole length, and if it hung after quiescing")
		fmt.Println("  the fleet then the fleet is still quiesced. Check what is running, not only the deploy:")
		fmt.Println("    curl -s http://127.0.0.1:10000/version && pogo agent list")
	}
	if r.HangUnjudged > 0 {
		fmt.Printf("  NOT JUDGED FOR HANGING: %d run(s) wrote no terminal line, and this log does not establish\n", r.HangUnjudged)
		fmt.Println("             that the runner of their day ever wrote one. Excluded from the count and from the")
		fmt.Println("             all-clear — before the first `pogo-deploy: end` line the absence is about the runner.")
	}

	switch {
	case !r.LogFound:
		fmt.Printf("  NO LOG: nothing has ever been written to %s.\n", r.LogPath)
		fmt.Println("             On a host with the deploy agent installed the job has never once started.")
		fmt.Println("             Check: launchctl print gui/$UID/com.pogo.deploy")
	case r.MissedTotal == 0:
		fmt.Printf("  ok: %d fire(s) recorded", r.Fires)
		if r.DryRuns > 0 {
			fmt.Printf(" (+%d dry run(s), which do not count)", r.DryRuns)
		}
		if r.ClosedBy != "" {
			fmt.Println("; every night since the newest clean run had a start line.")
		} else {
			fmt.Println("; every night this log covers had a start line.")
		}
		if r.HungTotal == 0 && r.HangArmed {
			fmt.Println("      and no run judged here hung.")
		}
	default:
		fmt.Printf("  DID NOT RUN: %d night(s) due through %s have no `pogo-deploy: start` line at all.\n",
			r.MissedTotal, r.LastDueNight)
		for _, night := range r.Missed {
			fmt.Printf("    %s  no-fire  the job never started — there is no exit code to read\n", night)
		}
		if r.Truncated {
			fmt.Printf("    ... %d more (enumeration clipped; the count above is exact)\n", r.MissedTotal-len(r.Missed))
		}
		fmt.Println("  Do NOT read `runs` from launchctl as a cross-check: it counts spawns on the CURRENT")
		fmt.Println("  bootstrap, so re-installing the plist resets it to 0 — measured 0 on this box after")
		fmt.Println("  seven fires. The log is the only record that dates a night's fire.")
	}

	if r.Horizon != "" {
		fmt.Printf("  log covers:   from %s", r.Horizon)
		if r.EarliestJudged != "" {
			fmt.Printf(" (oldest night judged: %s)", r.EarliestJudged)
		}
		fmt.Println()
	}
	if r.ClosedBy != "" {
		fmt.Printf("  closed:       through %s — the newest run that started and finished in time began %s,\n", r.ClosedNight, r.ClosedBy)
		fmt.Println("                and closes every older missed night and hang (mg-4d6b1).")
	}
	if r.HorizonLimited {
		fmt.Println("  Nights before that are NOT judged either way — this log does not cover them, and a")
		fmt.Println("  rotated-away night must not be reported as a silent one.")
	}
	if r.Unparsed > 0 {
		fmt.Printf("  UNREADABLE: %d start line(s) carried a timestamp this witness could not parse, so they\n", r.Unparsed)
		fmt.Println("             could not be credited to any night.")
	}
}

func printPromptWitness(r staleness.PromptReport) {
	fmt.Printf("prompts — installed corpus vs a git ref (never this binary's own embed)\n")
	fmt.Printf("  installed:    %s\n", r.InstalledRoot)
	if r.Err != "" {
		fmt.Printf("  reference:    %s @ %s : %s\n", r.Reference.Repo, r.Reference.Ref, r.Reference.Subtree)
		printReferenceLimit(r.Reference, r.Remote.Fetched)
		fmt.Printf("  COULD NOT CHECK: %s\n", r.Err)
		fmt.Println("             This is not an all-clear. Nothing was compared.")
		return
	}
	fmt.Printf("  reference:    %s @ %s = %s (committed %s)\n",
		r.Reference.Repo, r.Reference.Ref, shortSHA(r.Reference.Commit), r.Reference.CommitTime)
	fmt.Printf("  subtree:      %s\n", r.Reference.Subtree)
	if r.Reference.Declared {
		fmt.Println("  lineage:      declared — this reference was named as the corpus's upstream")
	} else {
		fmt.Println("  lineage:      not declared — defaults; see [lineage] in `pogo check-staleness --help`")
	}
	printReferenceLimit(r.Reference, r.Remote.Fetched)
	printRemoteWitness(r.Remote)

	if len(r.Unreadable) > 0 {
		fmt.Printf("  UNREADABLE: %d installed file(s) could not be read, so their content is unknown:\n", len(r.Unreadable))
		for _, u := range r.Unreadable {
			fmt.Printf("    %s\n", u)
		}
	}
	if len(r.Deltas) == 0 {
		fmt.Printf("  ok: all %d shipped prompt(s) match the reference.\n", r.Shipped)
	} else {
		fmt.Printf("  DIFFERS from the reference: %d of %d prompt(s) the reference ships (%s @ %s : %s).\n",
			len(r.Deltas), r.Shipped, r.Reference.Repo, r.Reference.Ref, r.Reference.Subtree)
		// Say what decided this, in the output and not only in the source. The
		// line counts on the right are the most legible thing on the screen and
		// a reader will reach for them; the measurement that produced mg-8bcb's
		// withdrawn "installed LONGER than main" was exactly a `wc -l` pair, and
		// it was wrong by one stamp line on the one file that was up to date.
		fmt.Println("  Decided on a sha256 of each file BODY (install stamp stripped), both directions.")
		fmt.Println("  The line counts below are for orientation and decided nothing: the ordinary")
		fmt.Println("  shape of a prompt edit swaps one line for another and no length test can see it.")
		for _, d := range r.Deltas {
			fmt.Printf("    %-34s %-14s %s\n", d.Path, d.Kind, d.LineNote())
		}
		// No sentence about which side is newer (drellem2/pogo#125). The hash
		// establishes difference; "every agent is running a superseded
		// prompt" asserted an order it had no way to know, and on an
		// org-templated host it was false for every file it named.
		fmt.Println("  A hash says these DIFFER; it does not say which side is newer.")
		if r.Hedged() {
			// The installer remedies are withheld: `pogo agent prompt install`
			// writes this binary's embed, which is not the reference either,
			// and on a host downstream of another upstream every install
			// would overwrite current prompts with generic defaults.
			fmt.Printf("  HEDGED: the reference may not be this corpus's upstream — %d installed file(s) are\n", len(r.Unjudged))
			fmt.Println("          not in it (listed below) and no [lineage] is declared. If this host's ~/.pogo")
			fmt.Println("          comes from an org template, these differences are probably its customizations.")
			fmt.Println("  Fix: none prescribed. Declare the real upstream in config.toml ([lineage] prompt_repo,")
			fmt.Println("       prompt_ref, prompt_subtree) or pass --repo/--ref/--subtree, then re-run.")
		} else {
			printCeilings(r.Ceilings)
			if remedy := staleness.CeilingRemedy(r.Ceilings); remedy != "" {
				fmt.Printf("  %s\n", remedy)
			} else {
				fmt.Println("  Fix: redeploy from the reference. (`pogo agent prompt install` writes THIS binary's embed,")
				fmt.Println("       which is not the reference; it helps only when this binary was built from it.)")
			}
		}
	}
	// The census, clean or not — the same posture check-prompts takes with the
	// flag values it cannot decide. A report that printed only its findings
	// would read as though it had judged everything it walked past.
	why := "locally added"
	if !r.Reference.Declared {
		why = "locally added — or shipped by an upstream that is not this reference"
	}
	fmt.Printf("  not judged: %d installed file(s) the reference does not ship (%s)\n", len(r.Unjudged), why)
	for _, u := range r.Unjudged {
		fmt.Printf("    %s\n", u)
	}
}

// promptCeilings names the installers that can write ~/.pogo/agents and says
// where to read what each one carries (mg-1e8e).
//
// THREE ROWS, BECAUSE THEY ANSWER THREE DIFFERENT QUESTIONS, and on the box
// this was written for they gave three different answers on the same morning:
//
//	this pogo binary        the remedy a reader can type RIGHT NOW
//	the running pogod       the installer that has ALREADY been running — why
//	                        the corpus on disk is what it is
//	the pogod on disk       what the NEXT boot would install — whether waiting
//	                        for a restart is a remedy or a no-op
//
// Collapsing them would lose the finding. On 2026-09-08 rows one and three were
// at or past the reference and row two was nineteen days behind (7edd223, still
// running from a 09-01 boot because the nightly's restart half has been failing
// since 09-01, mg-bead) — so the corpus was stale, the installer was healthy,
// and the fix was a restart rather than an install. A single "the installer"
// row cannot state that.
//
// Every reading is best-effort and every failure becomes an UNKNOWN row rather
// than a missing one: an installer whose contents could not be read has not
// been shown to be capable OR incapable, and a witness that silently drops the
// row it could not take reports a narrower gap than it measured.
func promptCeilings(refRepo string, skip bool) []staleness.CeilingSource {
	if skip {
		return nil
	}
	// Both readings are taken HERE and handed down, so the seam below is pure.
	// They are also the only two calls in this command that can hang on
	// something other than git — one HTTP GET with its own timeout, one file
	// read — and keeping them at the edge is what lets a test exercise the
	// naming and the ordering without a daemon on the box (mg-d64b: one test
	// that named a machine-specific path turned main red for five days).
	bin := selfdrift.InstalledBin("pogod")
	return promptCeilingSources(refRepo,
		version.Get().Commit,
		revcheck.RunningRevision(config.Load().ServerURL()),
		bin, revcheck.BinaryRevision(bin))
}

// promptCeilingSources is promptCeilings with the world already read.
func promptCeilingSources(refRepo, thisRev, runningRev, pogodBin, pogodBinRev string) []staleness.CeilingSource {
	embed := staleness.EmbedCeilingSource("this pogo binary",
		"`pogo agent prompt install` — runs now, from this binary's embed",
		agent.DefaultPromptsFS())
	embed.Revision = thisRev

	return []staleness.CeilingSource{
		embed,
		staleness.RevisionCeilingSource(
			"the running pogod",
			"agent.InstallPrompts, in-process at every pogod boot (already ran; see the prompt_refresh events)",
			refRepo, runningRev,
			"pogod did not answer /version, so what its boot installer carries is unknown — NOT that it is current"),
		staleness.RevisionCeilingSource(
			"the pogod on disk",
			"agent.InstallPrompts at the NEXT pogod boot ("+pogodBin+")",
			refRepo, pogodBinRev,
			"no VCS stamp could be read from "+pogodBin+", so what the next boot would install is unknown"),
	}
}

// printCeilings prints what each installer CARRIES (mg-1e8e).
//
// It sits between the deltas and the Fix line on purpose. The remedy is the
// part a reader acts on, and until this block existed it named installers
// without saying what any of them held — on 2026-09-08 that line sent readers
// at a `pogo agent prompt install` while the installer that had actually been
// running, pogod's in-process boot call, was a 2026-08-20 binary carrying
// exactly the bytes already on disk, and had reported ok=true doing it seven
// times.
func printCeilings(ceilings []staleness.InstallerCeiling) {
	if len(ceilings) == 0 {
		return
	}
	fmt.Println("  INSTALLER CEILING: what each installer CARRIES, which bounds what it can write.")
	fmt.Println("  An upper bound, NOT a prediction: content an installer does not carry it cannot")
	fmt.Println("  write; content it does carry it may still decline to write, because a hand-edited")
	fmt.Println("  canonical takes the conflict cell and gets a .dist sidecar ('pogo check-prompt-edits').")
	for _, c := range ceilings {
		fmt.Printf("    %-24s %-13s %s\n", c.Name, shortSHA(c.Revision), c.Verdict())
		fmt.Printf("      how:    %s\n", c.How)
		if c.Source != "" {
			fmt.Printf("      read:   %s\n", c.Source)
		}
		// The paths it cannot close, named. A count is enough to decide and not
		// enough to act on: a reader whose one stale prompt is in the carried
		// half needs to know that before reaching for a bigger remedy.
		if c.Known() && len(c.Closes) > 0 && (len(c.Frozen) > 0 || len(c.Third) > 0) {
			fmt.Printf("      leaves: %s\n", strings.Join(c.Leaves(), ", "))
		}
	}
}

// printReferenceLimit makes the reference row carry its own limit (mg-afd0).
//
// The row used to read `reference: ~/.pogo/deploy-src @ origin/main = 082ec38b`
// and a reader took `origin/main` for the live remote head, because that is
// what the string says. It is this mirror's last fetch, which the nightly
// performs at deploy time and nothing performs after — so the label was a claim
// the row could not support, and the caveat that would have supported it lived
// in `--help`. A caveat that does not travel with the output does not exist:
// this is the line, beside the number, in every run.
// refreshed says the reference was brought up to date by THIS run, which
// retires the limit rather than restating it. Printing "anything pushed since
// is invisible" under a --fetch that just made it visible would be this
// ticket's own defect committed by its own fix: a caveat that no longer holds,
// travelling with the output that disproves it.
func printReferenceLimit(ref staleness.Reference, refreshed bool) {
	// Refreshed FIRST, before the known/unknown split. A run that has just
	// fetched knows the ref is live whether or not it can date the previous
	// fetch, and "how much this reference can have seen is unknown" printed
	// under a --fetch would be the same unsupported claim in the other
	// direction — pessimistic instead of optimistic, and equally wrong.
	if refreshed {
		fmt.Println("                REFRESHED BY THIS RUN (--fetch), so the ref above is the live remote head.")
		if ref.Fetch.Known() {
			fmt.Printf("                The deploy's own last fetch was %s (%s before this run), from %s.\n",
				ref.Fetch.At, staleness.HumanDuration(ref.Fetch.AgeSeconds), ref.Fetch.Source)
		} else {
			fmt.Println("                When the DEPLOY last fetched is still unknown, which is a fact about this")
			fmt.Println("                reference repo and not about the comparison below.")
		}
		return
	}
	if !ref.Fetch.Known() {
		fmt.Println("                FETCH TIME UNKNOWN, so how much this reference can have seen is unknown too.")
		if ref.Fetch.Why != "" {
			fmt.Printf("                %s\n", ref.Fetch.Why)
		}
		return
	}
	fmt.Printf("                LAST FETCHED %s (%s ago) — that ref is this repo's own copy, not the live\n",
		ref.Fetch.At, staleness.HumanDuration(ref.Fetch.AgeSeconds))
	fmt.Printf("                remote; anything pushed since is invisible to the comparison below. (%s)\n", ref.Fetch.Source)
}

// printRemoteWitness renders the reference judged against the live remote head.
//
// It sits ABOVE the corpus verdict rather than below it, because it decides how
// to read that verdict: "matches the reference" means one thing when the
// reference is the remote head and another when the reference is where the
// deploy left it seventeen commits ago, and a reader who stops after the first
// green line must not have stopped before the qualifier.
func printRemoteWitness(r staleness.RemoteState) {
	switch {
	case !r.Armed:
		fmt.Println("  remote:       NOT CONSULTED — no remote head to compare this reference with.")
		if r.Err != "" {
			fmt.Printf("                %s\n", r.Err)
		}
		fmt.Println("                This is not an all-clear: nothing here can see what has shipped since.")
		return
	case r.Err != "":
		fmt.Printf("  remote:       COULD NOT CONSULT %s (%s)\n", r.Target.Name, r.Target.URL)
		fmt.Printf("                %s\n", r.Err)
		fmt.Println("                Not counted as a finding — an offline host must not fail this check forever —")
		fmt.Println("                and not an all-clear either. The fetch age above is all the limit that is known.")
		return
	}

	if r.Fetched {
		fmt.Printf("  remote:       FETCHED by this run from %s (%s)\n", r.Target.Name, r.Target.URL)
		if r.Was != "" && r.Was != r.Head {
			fmt.Printf("                before the fetch the reference stood at %s — that is the DEPLOYED revision,\n", shortSHA(r.Was))
			fmt.Println("                and the fetch is the only thing that erases the local record of it.")
		} else if r.Was != "" {
			fmt.Printf("                the reference was already at the remote head (%s); the fetch moved nothing.\n", shortSHA(r.Was))
		}
		if r.FetchStampMoved {
			fmt.Println("                NOTE: FETCH_HEAD now dates THIS run, not the deploy's fetch —")
			fmt.Printf("                %s\n", r.FetchStampReason)
		}
	}

	if !r.Behind {
		if !r.Fetched {
			fmt.Printf("  remote:       %s (%s) is at %s — the reference is level with it.\n",
				r.Target.Name, r.Target.URL, shortSHA(r.Head))
		}
		return
	}

	if !r.Fetched {
		fmt.Printf("  BEHIND THE REMOTE: %s is at %s, which this reference does not have.\n",
			r.Target.Name, shortSHA(r.Head))
	}
	switch {
	case !r.Counted:
		fmt.Println("                How many commits have shipped since, and whether any touch the corpus, CANNOT")
		fmt.Println("                be determined from here — the reference has not fetched those objects. The")
		fmt.Println("                verdict below is 'installed matches what was DEPLOYED', not 'matches what shipped'.")
		fmt.Println("                To answer it: re-run with --fetch.")
	case r.CorpusCommits == 0:
		fmt.Printf("                %d commit(s) have shipped since, NONE of them touching %s —\n",
			r.Commits, remoteSubtree(r))
		fmt.Println("                so the corpus verdict below is about the live corpus after all. Not a finding here;")
		fmt.Println("                a stale BINARY is a different subject and this witness does not judge it.")
	default:
		fmt.Printf("                %d commit(s) have shipped since, %d of them touching %s:\n",
			r.Commits, r.CorpusCommits, remoteSubtree(r))
		for _, c := range r.Corpus {
			fmt.Printf("                  %s  %s\n", c.SHA, c.Subject)
		}
		if r.Truncated > 0 {
			fmt.Printf("                  ... %d more (enumeration clipped; the count above is exact)\n", r.Truncated)
		}
		fmt.Println("                Every agent is reading a corpus that predates those, whatever the verdict below says.")
		fmt.Println("                Fix: redeploy, or 'pogo agent prompt install' from a build of the remote head.")
	}
}

// remoteSubtree names the path a RemoteState's corpus count was taken under.
// A state built without one (older JSON, a hand-built test value) is about the
// default subtree, which is the only one that existed before drellem2/pogo#125.
func remoteSubtree(r staleness.RemoteState) string {
	if r.Subtree != "" {
		return r.Subtree
	}
	return staleness.DefaultPromptsSubtree
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
