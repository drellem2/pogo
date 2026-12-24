package gitgc

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ScratchAction records the GC decision for one harness session scratch folder,
// or for one checkout or build output directory inside it.
type ScratchAction struct {
	Path string
	// Owner is the worker or agent whose session the folder was made for, ""
	// when that is not known.
	Owner  string
	Reason string
}

// String renders one scratch action as a GC log line.
func (a ScratchAction) String() string {
	owner := a.Owner
	if owner == "" {
		owner = "unknown"
	}
	return fmt.Sprintf("%s (owner %s): %s", a.Path, owner, a.Reason)
}

// SweepSessionScratch runs only the session-scratch phase. Like the agent
// folders, the scratch folders belong to no repository, so a caller that sweeps
// several repositories calls this once beside them.
func SweepSessionScratch(opts Options) (Result, error) {
	res := Result{DryRun: opts.DryRun}
	tickets := opts.Tickets
	if tickets == nil {
		loaded, err := LoadTicketIndex()
		if err != nil {
			return res, fmt.Errorf("load ticket index: %w", err)
		}
		tickets = loaded
	}
	sweepSessionScratch(opts, tickets, &res)
	return res, nil
}

// sweepSessionScratch cleans the scratch folders of finished workers' sessions.
//
// The owner is the session's starting directory, as the provider established
// it: PolecatsDir/<name>, or AgentsDir/<name> for a --no-worktree worker. The
// folder is cleaned only when that name is not live, is not a standing agent,
// and resolves to a concluded work item. An owner that is unknown is kept and
// reported; nothing is inferred from a folder's age or contents.
//
// Cleaning removes checkouts that hold no work of their own and build output
// that labels itself as such, then the folder if that left it empty. Loose
// files stay: nothing says whether they matter, and what fills a disk is the
// other two. opts.Force is not consulted, for the reason sweepAgentDirs gives.
func sweepSessionScratch(opts Options, tickets TicketIndex, res *Result) {
	if opts.SessionScratchDirs == nil {
		return
	}
	dirs, err := opts.SessionScratchDirs()
	if err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("session scratch folders not swept: %v", err))
		return
	}
	paths := make([]string, 0, len(dirs))
	for p := range dirs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, path := range paths {
		owner, reason, report := scratchOwner(opts, tickets, dirs[path])
		if reason != "" {
			a := ScratchAction{Path: path, Owner: owner, Reason: reason}
			if report {
				res.ScratchKept = append(res.ScratchKept, a)
				opts.logf("kept session scratch folder %s", a.String())
			} else {
				res.ScratchInUse = append(res.ScratchInUse, a)
			}
			continue
		}
		cleanScratch(opts, tickets, path, owner, res)
	}
}

// scratchOwner names the owner of a folder made for sessions started in
// workdirs. A non-empty reason means the folder must be kept, and report that
// someone should be told: an owner that is simply still working is routine.
func scratchOwner(opts Options, tickets TicketIndex, workdirs []string) (owner, reason string, report bool) {
	if len(workdirs) == 0 {
		return "", "no session transcript says whose it is", true
	}
	for _, wd := range workdirs[1:] {
		if wd != workdirs[0] {
			return "", "sessions in different directories claim it: " + strings.Join(workdirs, ", "), true
		}
	}
	workdir := workdirs[0]
	if name := childName(opts.PolecatsDir, workdir); name != "" {
		owner = name
	} else if name := childName(opts.AgentsDir, workdir); name != "" {
		owner = name
		if opts.AgentHomes == nil {
			return owner, "cannot tell whether the owner is a standing agent", true
		}
		if opts.AgentHomes[name] {
			return owner, "standing agent " + name, false
		}
	} else {
		return "", "made for a session in " + workdir + ", which is no worker's", false
	}
	if opts.LivePolecats[owner] {
		return owner, "live polecat " + owner, false
	}
	id, state := tickets.OwnerState(owner)
	if id == "" {
		return owner, "owner's name resolves to no work item", true
	}
	if !state.Concluded() {
		return owner, fmt.Sprintf("owner's ticket %s %s", id, state), false
	}
	return owner, "", false
}

// childName returns the first element of p below dir, or "" when p is not below
// it. Both spellings of dir are tried, because a harness records the resolved
// path of its cwd, and p itself may no longer exist to be resolved.
func childName(dir, p string) string {
	if dir == "" {
		return ""
	}
	spellings := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		spellings = append(spellings, real)
	}
	for _, d := range spellings {
		if rel, err := filepath.Rel(d, p); err == nil && rel != "." && within(p, d) {
			return strings.Split(rel, string(filepath.Separator))[0]
		}
	}
	return ""
}

// cleanScratch removes what can go from one finished owner's folder.
func cleanScratch(opts Options, tickets TicketIndex, folder, owner string, res *Result) {
	id, state := tickets.OwnerState(owner)
	concluded := fmt.Sprintf("owner's ticket %s %s", id, state)
	keep := func(path, why string) {
		a := ScratchAction{Path: path, Owner: owner, Reason: concluded + ", but " + why}
		res.ScratchKept = append(res.ScratchKept, a)
		opts.logf("kept in session scratch: %s", a.String())
	}
	// remove reports whether path is gone, or in a dry run would be.
	remove := func(path, what string) bool {
		a := ScratchAction{Path: path, Owner: owner, Reason: what + ", " + concluded}
		if opts.DryRun {
			opts.logf("would remove from session scratch: %s", a.String())
		} else {
			if err := os.RemoveAll(path); err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("remove %s from session scratch: %v", path, err))
				return false
			}
			opts.logf("removed from session scratch: %s", a.String())
		}
		res.ScratchRemoved = append(res.ScratchRemoved, a)
		return true
	}

	var (
		empties  []string // directories visited outside any kept checkout
		files    int
		bytes    int64
		stays    bool   // something other than a loose file was kept
		checkout string // the kept checkout the walk is inside, "" for none
	)
	err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if checkout != "" && !within(path, checkout) {
			checkout = ""
		}
		if !d.IsDir() {
			if checkout == "" {
				files++
				if fi, err := d.Info(); err == nil {
					bytes += fi.Size()
				}
			}
			return nil
		}
		if checkout != "" && d.Name() == ".git" {
			return fs.SkipDir
		}
		// The folder and its top level are the harness's own directories. A
		// build pointed straight at one labels the worker's files as cache too.
		if path != folder && filepath.Dir(path) != folder && isBuildOutput(path) {
			why, err := buildOutputWork(path, checkout)
			if err != nil {
				return err
			}
			if why == "" {
				if !remove(path, "build output") {
					stays = true
				}
				return fs.SkipDir
			}
			stays = true
			keep(path, why)
		}
		if checkout != "" {
			// A checkout nested in a kept one may be part of it (a submodule),
			// and is named by the outer one's reason if it holds work.
			return nil
		}
		is, err := isCheckout(path)
		if err != nil {
			return err
		}
		if !is {
			empties = append(empties, path)
			return nil
		}
		// root is the checkout itself, not the folder: a repository with a
		// worktree elsewhere in the folder waits until that worktree has gone,
		// which for a clean one is the next pass.
		if work := agentDirWork(path, opts.TargetBranch); len(work) > 0 {
			stays, checkout = true, path
			keep(path, strings.Join(work, "; "))
			return nil
		}
		if !remove(path, "checkout with no unsaved work") {
			stays = true
		}
		return fs.SkipDir
	})
	if err != nil {
		keep(folder, fmt.Sprintf("it could not be read to the end (%v)", err))
		return
	}
	if files > 0 {
		res.ScratchLoose = append(res.ScratchLoose, ScratchAction{
			Path: folder, Owner: owner, Reason: fmt.Sprintf("%d loose file(s), %d bytes", files, bytes),
		})
		res.ScratchLooseBytes += bytes
		return
	}
	if stays {
		return
	}
	// Nothing but directories is left. Remove, not RemoveAll: a file that
	// appeared since the walk makes it fail and keeps the folder.
	a := ScratchAction{Path: folder, Owner: owner, Reason: "nothing left in it, " + concluded}
	if opts.DryRun {
		opts.logf("would remove session scratch folder %s", a.String())
	} else {
		for i := len(empties) - 1; i >= 0; i-- {
			if err := os.Remove(empties[i]); err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("remove session scratch folder %s: %v", folder, err))
				return
			}
		}
		opts.logf("removed session scratch folder %s", a.String())
	}
	res.ScratchRemoved = append(res.ScratchRemoved, a)
}

// isCheckout reports whether dir is a checkout of any tool agentDirWork knows
// how to recognise, or a bare repository.
func isCheckout(dir string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	marker, err := otherCheckoutMarker(dir)
	return marker != "" || looksLikeBareRepo(dir), err
}

// cacheDirSignature opens a valid CACHEDIR.TAG (https://bford.info/cachedir/),
// the file by which build tools mark a directory as output they can regenerate.
const cacheDirSignature = "Signature: 8a477f597d28d172789f06886806bc55"

// isBuildOutput reports whether dir carries that label. A directory merely
// called target or build is not enough.
func isBuildOutput(dir string) bool {
	tag := filepath.Join(dir, "CACHEDIR.TAG")
	if fi, err := os.Lstat(tag); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(tag)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(cacheDirSignature))
	n, _ := f.Read(head)
	return string(head[:n]) == cacheDirSignature
}

// buildOutputWork says why labelled build output must stay, or "". It must hold
// no checkout, and no file that the git checkout around it (if any) tracks.
func buildOutputWork(dir, checkout string) (string, error) {
	found := ""
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		is, err := isCheckout(path)
		if is {
			found = path
			return fs.SkipAll
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if found != "" {
		return "the build output holds a checkout, " + found, nil
	}
	if checkout == "" {
		return "", nil
	}
	if _, err := os.Lstat(filepath.Join(checkout, ".git")); err != nil {
		return "", nil // not git's, so there is no index to ask
	}
	out, err := runOutput("git", "-C", checkout, "ls-files", "--", dir)
	if err != nil {
		return fmt.Sprintf("git could not say whether the build output is tracked (%v)", err), nil
	}
	if len(out) > 0 {
		return "the build output holds files git tracks", nil
	}
	return "", nil
}
