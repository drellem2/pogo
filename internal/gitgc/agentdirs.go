package gitgc

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/drellem2/pogo/internal/config"
	"github.com/drellem2/pogo/internal/hookarm"
	"github.com/drellem2/pogo/internal/vcs/gitvcs"
)

// DefaultAgentsDir returns the directory a --no-worktree polecat's folder is
// created under ($POGO_HOME/agents, default ~/.pogo/agents) — the value callers
// pass as Options.AgentsDir. Must match internal/agent.PromptDir, which the
// spawn path joins the polecat's name onto.
func DefaultAgentsDir() string {
	return filepath.Join(config.PogoHome(), "agents")
}

// AgentDirAction records the GC decision for one folder under Options.AgentsDir.
type AgentDirAction struct {
	Path string
	// Owner is the folder's basename: the polecat spawned into it.
	Owner  string
	Reason string
}

// String renders one agent-folder action as a GC log line.
func (a AgentDirAction) String() string {
	return fmt.Sprintf("%s (owner %s): %s", a.Path, a.Owner, a.Reason)
}

// SweepAgentDirs runs only the agent-folder phase (drellem2/pogo#315): it
// reclaims the folders finished --no-worktree polecats left in opts.AgentsDir.
//
// The folders belong to no repository, so a caller that sweeps several repos
// calls this once beside them rather than setting AgentsDir on each Sweep.
func SweepAgentDirs(opts Options) (Result, error) {
	res := Result{DryRun: opts.DryRun}
	tickets := opts.Tickets
	if tickets == nil {
		loaded, err := LoadTicketIndex()
		if err != nil {
			return res, fmt.Errorf("load ticket index: %w", err)
		}
		tickets = loaded
	}
	sweepAgentDirs(opts, tickets, &res)
	return res, nil
}

// sweepAgentDirs decides every folder directly under opts.AgentsDir.
//
// That directory is shared: crew homes, prompts, templates, sockets, receipts
// and memory stores live beside the finished polecats' folders. So a folder is
// a candidate only on POSITIVE evidence — its name resolves to a work item, by
// the resolver worktrees use (OwnerState), and that item has concluded. What
// does not resolve is never a candidate, whatever it is called; there is no
// list of shared names to keep up to date.
//
// One positive fact outranks the name. OwnerState's last resort reads any
// bounded hex run as an item code, so a crew agent called "pm-cafe" resolves to
// mg-cafe. opts.AgentHomes holds the names that have an agent prompt installed,
// and a standing agent's home is never a finished worker's folder. A caller
// that supplies no AgentHomes gets no sweep rather than an unprotected one.
//
// opts.Force is deliberately not consulted. `pogo gc --force` is scoped to one
// repository's worktrees, and these folders belong to none: honouring it would
// make a force aimed at one repo discard every worker's loose files. A kept
// folder is cleared by hand.
func sweepAgentDirs(opts Options, tickets TicketIndex, res *Result) {
	if opts.AgentsDir == "" {
		return
	}
	if opts.AgentHomes == nil {
		res.Errors = append(res.Errors, fmt.Sprintf(
			"agent folders in %s not swept: the caller did not say which names are standing agents", opts.AgentsDir))
		return
	}
	entries, err := os.ReadDir(opts.AgentsDir)
	if err != nil {
		if !os.IsNotExist(err) {
			res.Errors = append(res.Errors, fmt.Sprintf("read agents dir %s: %v", opts.AgentsDir, err))
		}
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue // prompt files, and symlinks: pogod creates real folders
		}
		name := e.Name()
		path := filepath.Join(opts.AgentsDir, name)
		id, state := tickets.OwnerState(name)
		if id == "" || opts.AgentHomes[name] {
			res.AgentDirsNotWorkers = append(res.AgentDirsNotWorkers, name)
			continue
		}
		keep := func(reason string) AgentDirAction {
			a := AgentDirAction{Path: path, Owner: name, Reason: reason}
			res.AgentDirsKept = append(res.AgentDirsKept, a)
			return a
		}
		if opts.LivePolecats[name] {
			keep("live polecat " + name)
			continue
		}
		if !state.Concluded() {
			keep(fmt.Sprintf("owner's ticket %s %s", id, state))
			continue
		}
		if work := agentDirWork(path, opts.TargetBranch); len(work) > 0 {
			a := keep(fmt.Sprintf("owner's ticket %s %s, but %s — rescue what matters, then delete the folder by hand",
				id, state, strings.Join(work, "; ")))
			opts.logf("kept agent folder %s", a.String())
			continue
		}
		action := AgentDirAction{Path: path, Owner: name, Reason: fmt.Sprintf("owner's ticket %s %s", id, state)}
		if opts.DryRun {
			opts.logf("would remove agent folder %s", action.String())
		} else {
			if err := os.RemoveAll(path); err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("remove agent folder %s: %v", path, err))
				continue
			}
			opts.logf("removed agent folder %s", action.String())
		}
		res.AgentDirsRemoved = append(res.AgentDirsRemoved, action)
		reclaimSessionTemp(opts, name, path, action.Reason, res)
	}
}

// agentScaffolding is the set of files, relative to the folder, that pogod or
// the harness writes into a worker's cwd. Exact paths, not all of .claude/: a
// harness also keeps things an agent wrote there (worktrees, memory, commands).
// The liveness stamp is matched separately, because it follows the session's
// cwd and so lands in a .claude/ at any depth.
var agentScaffolding = map[string]bool{
	filepath.ToSlash(hookarm.SettingsRelPath): true,
	".claude/scheduled_tasks.lock":            true,
}

func isAgentScaffolding(rel string) bool {
	rel = filepath.ToSlash(rel)
	return agentScaffolding[rel] || gitvcs.IsPogodArtefact("?? "+rel)
}

// looseFilesShown bounds how many loose files a keep line names.
const looseFilesShown = 3

// agentDirWork returns one phrase per reason root may hold work that exists
// nowhere else, or nil when it holds nothing but scaffolding and checkouts
// whose every edit and commit is somewhere else too. Anything it cannot read is
// a reason.
//
// It walks the whole folder, including inside checkouts: a checkout nested in
// another one's ignored directory is invisible to the outer `git status`.
// Files inside a checkout are that checkout's to answer for, so, as with a
// worktree, files it ignores do not count. Every other file is loose.
func agentDirWork(root, target string) []string {
	var (
		work      []string
		checkouts []string
		loose     []string
	)
	inCheckout := func(p string) bool {
		for _, c := range checkouts {
			if within(p, c) {
				return true
			}
		}
		return false
	}
	rel := func(p string) string {
		if r, err := filepath.Rel(root, p); err == nil {
			return r
		}
		return p
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			// A .git file is its checkout's own marker, and the checkout was
			// recorded when its directory was visited.
			if !inCheckout(path) && !isAgentScaffolding(rel(path)) {
				loose = append(loose, rel(path))
			}
			return nil
		}
		if path != root && d.Name() == ".git" {
			return fs.SkipDir
		}
		_, gerr := os.Lstat(filepath.Join(path, ".git"))
		if gerr != nil && !os.IsNotExist(gerr) {
			return gerr
		}
		if gerr == nil {
			checkouts = append(checkouts, path)
			if why := gitCheckoutWork(path, root, target); why != "" {
				work = append(work, fmt.Sprintf("git checkout %s %s", rel(path), why))
			}
		}
		marker, merr := otherCheckoutMarker(path)
		if merr != nil {
			return merr
		}
		if marker != "" {
			checkouts = append(checkouts, path)
			work = append(work, fmt.Sprintf("checkout %s could not be read (%s is not git's)", rel(path), marker))
		} else if gerr != nil && looksLikeBareRepo(path) {
			// Outside a checkout its files are loose anyway. Inside one it may
			// be ignored, and then nothing else would name it.
			work = append(work, fmt.Sprintf("bare git repository %s", rel(path)))
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		work = append(work, fmt.Sprintf("the folder could not be read to the end (%v)", err))
	}
	if n := len(loose); n > 0 {
		sort.Strings(loose)
		shown := strings.Join(loose[:min(n, looseFilesShown)], ", ")
		if n > looseFilesShown {
			shown += fmt.Sprintf(" (+%d more)", n-looseFilesShown)
		}
		work = append(work, fmt.Sprintf("%d file(s) outside any checkout: %s", n, shown))
	}
	return work
}

// otherCheckoutMarker returns the record a version control tool other than git
// keeps at the top of a checkout: a file named "checkout" in a dot directory.
// gc cannot ask such a tool what was committed or pushed, so the checkout is one
// whose state cannot be read. Without this, one nested in a directory git
// ignores would go unnoticed.
func otherCheckoutMarker(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == ".git" || !strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(dir, e.Name(), "checkout")); err == nil && fi.Mode().IsRegular() {
			return e.Name() + "/checkout", nil
		}
	}
	return "", nil
}

// looksLikeBareRepo reports whether dir has the three entries git requires of a
// repository directory.
func looksLikeBareRepo(dir string) bool {
	for _, n := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); err != nil {
			return false
		}
	}
	return true
}

// gitCheckoutWork says what dir, a directory with a .git entry, holds that
// deleting root would lose, or "" for nothing.
func gitCheckoutWork(dir, root, target string) string {
	out, err := runOutput("git", "-C", dir, "rev-parse", "--path-format=absolute",
		"--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return fmt.Sprintf("could not be read (%v)", err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	// git passes over a .git it does not accept and answers for a repository
	// further up; $POGO_HOME is one on this fleet. See PolecatTreeRepos.
	if len(lines) != 3 || !samePath(lines[0], dir) {
		return "could not be read (its .git is not one git accepts)"
	}
	dirty, files, err := WorktreeDirty(dir)
	if err != nil {
		return fmt.Sprintf("could not be read (%v)", err)
	}
	if dirty {
		return fmt.Sprintf("has %d uncommitted change(s)", len(files))
	}
	if !samePath(lines[1], lines[2]) {
		// A linked worktree: its refs live in the source repository and
		// outlive the folder, so this is exactly RemoveWorktree's question.
		if oerr := checkOrphanCommits(dir, "", target); oerr != nil {
			// Not refusalReason: it offers --force, which does not reach here.
			return fmt.Sprintf("may hold the only copy of some commits (%v)", oerr)
		}
		return ""
	}
	return cloneWork(dir, root, target)
}

// cloneWork asks the question a linked worktree never has to: dir IS its
// repository, so deleting it takes every ref with it, not only HEAD.
func cloneWork(dir, root, target string) string {
	// Another tree somewhere else may be a worktree of this clone.
	wts, err := ListWorktrees(dir)
	if err != nil {
		return fmt.Sprintf("could not be read (%v)", err)
	}
	for _, wt := range wts {
		if !wt.Main && !wt.Prunable && !withinReal(wt.Path, root) {
			return "is the repository of a worktree outside this folder, " + wt.Path
		}
	}
	unpushed := func(revs ...string) (bool, error) {
		args := append([]string{"-C", dir, "rev-list", "--max-count=1"}, revs...)
		out, err := runOutput("git", append(args, "--not", "--remotes")...)
		return len(strings.TrimSpace(string(out))) > 0, err
	}
	any, err := unpushed("--all", "HEAD")
	if err != nil {
		return fmt.Sprintf("could not be read (rev-list: %v)", err)
	}
	if !any {
		return ""
	}
	// Something is on no remote-tracking ref. BranchDurable spares a branch
	// whose commits landed rebased, the same allowance a polecat branch gets —
	// but without origin/<target> it compares against the LOCAL target, which
	// here is deleted along with everything else, so then it is not asked.
	if target == "" {
		target = DefaultTargetBranch
	}
	_, terr := resolveCommit(dir, "refs/remotes/origin/"+target)
	out, err := runOutput("git", "-C", dir, "for-each-ref", "--format=%(refname)")
	if err != nil {
		return fmt.Sprintf("could not be read (for-each-ref: %v)", err)
	}
	for _, ref := range append([]string{"HEAD"}, strings.Fields(string(out))...) {
		if strings.HasPrefix(ref, "refs/remotes/") {
			continue
		}
		has, err := unpushed(ref)
		if err != nil {
			return fmt.Sprintf("could not be read (rev-list %s: %v)", ref, err)
		}
		if !has {
			continue
		}
		if ref == "refs/stash" {
			return "has stashed changes"
		}
		if terr != nil {
			return fmt.Sprintf("has unpushed commits: %s is on no remote-tracking ref", ref)
		}
		if verdict, detail := BranchDurable(dir, ref, target); verdict.AtRisk() {
			return "has unpushed commits: " + detail
		}
	}
	return ""
}

// withinReal is within with symlinks resolved on both sides, since git prints
// canonical paths. A path that no longer resolves is compared as given.
func withinReal(p, dir string) bool {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	return within(p, dir)
}
