package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/config"
	"github.com/drellem2/pogo/internal/gitgc"
	"github.com/drellem2/pogo/internal/providers"
)

// startGitGC wires the polecat git garbage collector into pogod. It runs
// one sweep immediately — covering the gap where pogod itself died while
// polecats were running and so the per-exit cleanup never fired — and then
// a sweep every cfg.Interval as an ongoing backstop against future
// force-stops, crashes and stalls.
//
// The GC logic lives in internal/gitgc as a self-contained library; pogod
// only supplies the live-polecat exclusion set and the set of repos to
// sweep. See mg-30d5.
// notify is the mailbox that hears when the sweep degrades — enumeration row A9
// (mg-342d). A9's severity is not any single missed sweep; it is that the failure
// mode is UNBOUNDED GROWTH of branches and worktrees with no symptom at all until
// a disk fills or `git branch` becomes unusable. Empty disables annunciation.
func startGitGC(ctx context.Context, reg *agent.Registry, cfg config.GitGCConfig, notify string) {
	if !cfg.Enabled {
		log.Printf("pogod: git GC disabled")
		return
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = config.DefaultGitGCInterval
	}
	log.Printf("pogod: git GC enabled (interval %s)", interval)
	go func() {
		runGitGCSweep(reg, cfg, notify) // startup sweep
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runGitGCSweep(reg, cfg, notify)
			}
		}
	}()
}

// loadTicketIndexFn is the work-item lookup a sweep runs on, indirected so a
// test can drive runGitGCSweep end to end. It is the FIRST thing the sweep
// does and it shells out to `mg`, which a sandboxed test cannot reach — so
// without this seam the sweep returns at "cannot load work items" and nothing
// below it, including the Logf wiring, is reachable from a test at all. That
// unreachability is how the wiring came to have zero coverage in round 1 of
// this ticket's review: deleting the Logf line left the whole package green.
// Same shape as gitgc.removeWorktreeFn. Production always uses
// gitgc.LoadTicketIndex.
var loadTicketIndexFn = gitgc.LoadTicketIndex

// runGitGCSweep performs one GC pass over every repo known to pogod:
// repos listed in config, the source repo of every registered agent, and the
// repo of every polecat tree still on disk (see gitGCRepos).
// The live-polecat set is passed as the do-not-touch exclusion so a sweep
// can never disturb a running polecat's branch or worktree.
func runGitGCSweep(reg *agent.Registry, cfg config.GitGCConfig, notify string) {
	polecatsDir, pdErr := gitgc.DefaultPolecatsDir()
	repos := gitGCRepos(reg, cfg, polecatsDir)
	agentsDir := agent.PromptDir()
	if len(repos) == 0 && !hasSubdir(agentsDir) {
		return
	}
	tickets, err := loadTicketIndexFn()
	if err != nil {
		log.Printf("pogod: git GC skipped — cannot load work items: %v", err)
		// A9 (mg-342d). A total stop, and the safe direction — deciding a branch
		// is abandoned without knowing which work items exist would delete live
		// work (mg-0130) — but a total stop nonetheless, on every repo, silently.
		conditions.Raise(conditionGitGCNoTicketIndex(notify, err.Error()), time.Now())
		conditions.flush()
		return
	}
	conditions.Clear(rowA9TicketIndex, time.Now())
	// Orphan polecat dirs (files left behind with no .git when a polecat's
	// exit cleanup never ran — e.g. pogod died mid-polecat, gh #31) are only
	// reachable through the polecats-dir scan; scanning on every repo's sweep
	// is idempotent, so no dedup is needed. The submit-time worktree unlink
	// that once stripped a live polecat's registration was deleted (gh #88),
	// so new orphans of that shape no longer accrue; the scan stays for the
	// legacy dirs it left behind and the pogod-died-mid-polecat case.
	if pdErr != nil {
		log.Printf("pogod: git GC orphan-dir scan disabled: %v", pdErr)
		conditions.Raise(conditionGitGCOrphanScan(notify, pdErr.Error()), time.Now())
	} else {
		conditions.Clear(rowA9OrphanScan, time.Now())
	}
	live, err := livePolecatSet(reg)
	if err != nil {
		// The witness store is on disk but unreadable. It is the ONLY guard a
		// restart-surviving polecat's worktree has (worktree removal has no
		// merge gate), and an unreadable store is not an empty fleet — reading
		// it as "no polecats live" would delete a running polecat's work. Skip
		// the sweep, exactly as an unreadable ticket index does above (mg-0130).
		log.Printf("pogod: git GC skipped — cannot read polecat witness: %v", err)
		conditions.Raise(conditionGitGCNoWitness(notify, err.Error()), time.Now())
		conditions.flush()
		return
	}
	conditions.Clear(rowA9PolecatWitness, time.Now())
	// No death-evidence input is passed, and that is deliberate rather than
	// missing (gh #97). pogod CAN establish positive evidence of death from the
	// polecat witness, and an earlier revision of this fix fed it in so that a
	// worktree whose `git status` failed could still be reclaimed when its owner
	// was provably dead. That arm was withdrawn: death evidence is exactly what
	// a recent write contradicts, and the mtime veto built to catch the
	// contradiction could only ever expire rather than resolve it. So a tree we
	// cannot read is now refused unconditionally, and there is no verdict for
	// this caller to supply. See gitgc.RemoveWorktree.
	for _, repo := range repos {
		res, err := gitgc.Sweep(gitgc.Options{
			Repo:         repo,
			LivePolecats: live,
			Tickets:      tickets,
			PolecatsDir:  polecatsDir,
			// A dead polecat's harness session temp dir goes with its tree,
			// and orphaned ones under the same gate (gh #203). Supplied by the
			// providers, so gitgc names no harness's temp root.
			SessionTempDirs: providers.SessionTempDirs,
			// One line per ACTION, not just the counts below. The sweep
			// already assembles path, owner, branch and reason for every
			// decision and used to throw all of it away — so a removal in a
			// multi-megabyte log was a bare number, and "did the GC take my
			// worktree, and why" was unanswerable after the fact for any past
			// incident (gh #94). Only actions log: a keep-because-live line
			// per polecat per tick would be pure noise, and the two decisions
			// worth reading — something was destroyed, something dirty was
			// preserved — are exactly the ones the sweep emits.
			Logf: gitGCLogf(repo),
		})
		if err != nil {
			log.Printf("pogod: git GC sweep of %s failed: %v", repo, err)
			// A9, per repo (mg-342d). Keyed on the repo so one persistently
			// broken repo cannot suppress the alarm for a newly broken one.
			conditions.Raise(conditionGitGCSweepFailed(notify, repo, err.Error()), time.Now())
			continue
		}
		conditions.Clear(rowA9SweepFailedPrefix+repo, time.Now())
		if len(res.BranchesDeleted) > 0 || len(res.WorktreesRemoved) > 0 || len(res.SessionTempRemoved) > 0 || len(res.Errors) > 0 {
			log.Printf("pogod: git GC %s — deleted %d branches, removed %d worktrees, %d session temp dirs, %d errors",
				repo, len(res.BranchesDeleted), len(res.WorktreesRemoved), len(res.SessionTempRemoved), len(res.Errors))
			for _, e := range res.Errors {
				log.Printf("pogod: git GC %s error: %s", repo, e)
			}
		}
	}
	sweepAgentFolders(reg, agentsDir, tickets)
	sweepSessionScratch(reg, polecatsDir, agentsDir, tickets)
	// Persist whatever this sweep raised or cleared. The sweep runs on a ticker,
	// long after startup's report() has flushed, so it has to flush its own.
	conditions.flush()
}

// sweepAgentFolders reclaims the folders finished --no-worktree polecats left in
// $POGO_HOME/agents (drellem2/pogo#315). They belong to no repository, so this
// runs once per pass, and runs even when there is no repository to sweep. The
// live set is read again here: the repository sweeps before this can take
// minutes, and a worker spawned meanwhile already has its folder.
func sweepAgentFolders(reg *agent.Registry, agentsDir string, tickets gitgc.TicketIndex) {
	live, err := livePolecatSet(reg)
	if err != nil {
		log.Printf("pogod: git GC agent folders skipped — cannot read polecat witness: %v", err)
		return
	}
	homes, err := agent.HomeNames()
	if err != nil {
		log.Printf("pogod: git GC agent folders skipped — cannot tell which are standing agents' homes: %v", err)
		return
	}
	res, err := gitgc.SweepAgentDirs(gitgc.Options{
		AgentsDir:       agentsDir,
		AgentHomes:      homes,
		LivePolecats:    live,
		Tickets:         tickets,
		SessionTempDirs: providers.SessionTempDirs,
		Logf:            gitGCLogf(agentsDir),
	})
	if err != nil {
		log.Printf("pogod: git GC sweep of %s failed: %v", agentsDir, err)
		return
	}
	if len(res.AgentDirsRemoved) > 0 || len(res.Errors) > 0 {
		log.Printf("pogod: git GC %s — removed %d agent folders, %d session temp dirs, %d errors",
			agentsDir, len(res.AgentDirsRemoved), len(res.SessionTempRemoved), len(res.Errors))
	}
	for _, e := range res.Errors {
		log.Printf("pogod: git GC %s error: %s", agentsDir, e)
	}
}

// sweepSessionScratch cleans the per-session scratch folders finished workers
// left behind. The folders are listed BEFORE the live set is read, so a worker
// spawned meanwhile is either live or has a folder that is not in the list.
func sweepSessionScratch(reg *agent.Registry, polecatsDir, agentsDir string, tickets gitgc.TicketIndex) {
	const tag = "session scratch"
	dirs, err := providers.SessionScratchDirs()
	if err != nil {
		log.Printf("pogod: git GC session scratch skipped — cannot list it: %v", err)
		return
	}
	if len(dirs) == 0 {
		return
	}
	live, err := livePolecatSet(reg)
	if err != nil {
		log.Printf("pogod: git GC session scratch skipped — cannot read polecat witness: %v", err)
		return
	}
	homes, err := agent.HomeNames()
	if err != nil {
		log.Printf("pogod: git GC session scratch skipped — cannot tell which are standing agents: %v", err)
		return
	}
	res, err := gitgc.SweepSessionScratch(gitgc.Options{
		PolecatsDir:        polecatsDir,
		AgentsDir:          agentsDir,
		AgentHomes:         homes,
		LivePolecats:       live,
		Tickets:            tickets,
		SessionScratchDirs: func() (map[string][]string, error) { return dirs, nil },
		Logf:               gitGCLogf(tag),
	})
	if err != nil {
		log.Printf("pogod: git GC sweep of session scratch failed: %v", err)
		return
	}
	if len(res.ScratchRemoved) > 0 || len(res.ScratchKept) > 0 || len(res.Errors) > 0 {
		log.Printf("pogod: git GC %s — removed %d, kept %d, %d folders in use, %d holding only loose files (%d bytes), %d errors",
			tag, len(res.ScratchRemoved), len(res.ScratchKept), len(res.ScratchInUse), len(res.ScratchLoose), res.ScratchLooseBytes, len(res.Errors))
	}
	for _, e := range res.Errors {
		log.Printf("pogod: git GC %s error: %s", tag, e)
	}
}

// hasSubdir reports whether dir holds at least one directory. A dir that cannot
// be listed for any reason but absence counts as holding one, so that the sweep
// runs and reports the error rather than passing over it.
func hasSubdir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return !os.IsNotExist(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			return true
		}
	}
	return false
}

// gitGCLogf returns the per-action logger for one repo's sweep, tagging every
// line with the repo so a multi-repo sweep stays readable and greppable
// alongside the summary line runGitGCSweep already emits.
func gitGCLogf(repo string) func(string, ...any) {
	return func(format string, args ...any) {
		log.Printf("pogod: git GC %s — %s", repo, fmt.Sprintf(format, args...))
	}
}

// gitGCRepos returns the deduplicated set of repositories to sweep:
// configured repos, the source repo of every registered agent, and the repo of
// every linked worktree under polecatsDir.
//
// The third source is drellem2/pogo#162's second cause. Registered means
// RUNNING, and with no [gitgc] section cfg.Repos is empty, so the first two
// alone drop a repository from the sweep the moment its last polecat exits —
// and every tree that polecat left behind is then swept by nothing, however
// clean it is. Triage counted 18 of 42 trees in that state (mg-b292). Each
// tree names its own repository (gitgc.PolecatTreeRepos), so a repository stays
// in the set for as long as a tree of it does.
func gitGCRepos(reg *agent.Registry, cfg config.GitGCConfig, polecatsDir string) []string {
	seen := map[string]bool{}
	var repos []string
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			repos = append(repos, p)
		}
	}
	for _, r := range cfg.Repos {
		add(r)
	}
	for _, a := range reg.List() {
		add(a.SourceRepo)
	}
	treeRepos, skipped, err := gitgc.PolecatTreeRepos(polecatsDir)
	if err != nil {
		log.Printf("pogod: git GC cannot derive repos from polecat trees: %v", err)
	}
	for _, s := range skipped {
		log.Printf("pogod: git GC sweep set: %s", s)
	}
	for _, r := range treeRepos {
		add(r)
	}
	return repos
}

// livePolecatSet returns the names of every polecat a sweep must treat as live
// and therefore never disturb: this pogod's registry, unioned with the
// restart-surviving polecat witness.
//
// The union itself lives in agent.LivePolecatSet, which is where the whole
// argument for it is written down (mg-0130) and, since mg-1403, where `pogo gc`
// gets the same answer from. This function is only the registry projection —
// pogod holds a *Registry, the CLI holds pogod's /agents reply, and the shared
// function takes the one thing both can produce: the names.
func livePolecatSet(reg *agent.Registry) (map[string]bool, error) {
	var names []string
	for _, a := range reg.List() {
		if a.Type == agent.TypePolecat {
			names = append(names, a.Name)
		}
	}
	return agent.LivePolecatSet(names)
}
