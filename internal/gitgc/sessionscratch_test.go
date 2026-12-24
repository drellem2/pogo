package gitgc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scratchFixture is a scratch root of session folders, with the owners a
// provider would report for them.
type scratchFixture struct {
	t      *testing.T
	root   string
	origin *testRepo
	owners map[string][]string
	opts   Options
}

func newScratchFixture(t *testing.T) *scratchFixture {
	t.Helper()
	base := t.TempDir()
	f := &scratchFixture{t: t, root: filepath.Join(base, "s"), origin: newTestRepo(t), owners: map[string][]string{}}
	f.opts = Options{
		PolecatsDir:        filepath.Join(base, "polecats"),
		AgentsDir:          filepath.Join(base, "agents"),
		AgentHomes:         map[string]bool{"pm-cafe": true},
		LivePolecats:       map[string]bool{"cc33": true},
		SessionScratchDirs: func() (map[string][]string, error) { return f.owners, nil },
		Tickets: TicketIndex{
			"mg-aa11": TicketArchived, "mg-bb22": TicketDone, "mg-cc33": TicketDone,
			"mg-dd44": TicketClaimed, "mg-cafe": TicketArchived,
		},
	}
	return f
}

// folder makes session folder id, owned by sessions started in workdirs.
func (f *scratchFixture) folder(id string, workdirs ...string) string {
	f.t.Helper()
	dir := filepath.Join(f.root, id)
	if err := os.MkdirAll(filepath.Join(dir, "scratchpad"), 0o755); err != nil {
		f.t.Fatal(err)
	}
	f.owners[dir] = workdirs
	return dir
}

func (f *scratchFixture) worker(name string) string { return filepath.Join(f.opts.PolecatsDir, name) }

func (f *scratchFixture) write(path, content string) string {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// clone puts a clean clone, ignoring target/, at dir/scratchpad/name.
func (f *scratchFixture) clone(dir, name string) *testRepo {
	f.t.Helper()
	r := &testRepo{t: f.t, dir: filepath.Join(dir, "scratchpad", name)}
	f.origin.git("clone", "-q", f.origin.dir, r.dir)
	f.write(filepath.Join(r.dir, ".git", "info", "exclude"), "target/\n")
	return r
}

func (f *scratchFixture) buildOutput(dir string) string {
	f.t.Helper()
	f.write(filepath.Join(dir, "CACHEDIR.TAG"), cacheDirSignature+"\n# made by a build tool\n")
	f.write(filepath.Join(dir, "debug", "out.o"), "x")
	return dir
}

func (f *scratchFixture) sweep() Result {
	f.t.Helper()
	res, err := SweepSessionScratch(f.opts)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(res.Errors) > 0 {
		f.t.Fatalf("sweep errors: %v", res.Errors)
	}
	return res
}

func (f *scratchFixture) gone(paths ...string) {
	f.t.Helper()
	for _, p := range paths {
		if exists(p) {
			f.t.Errorf("%s was not removed", p)
		}
	}
}

func (f *scratchFixture) stays(paths ...string) {
	f.t.Helper()
	for _, p := range paths {
		if !exists(p) {
			f.t.Errorf("%s was removed", p)
		}
	}
}

func reasonFor(actions []ScratchAction, path string) string {
	for _, a := range actions {
		if a.Path == path {
			return a.Reason
		}
	}
	return ""
}

// TestSessionScratchOwners is the ticket's acceptance test. Every folder holds
// the same clean checkout with build output, so only the owner tells them apart.
func TestSessionScratchOwners(t *testing.T) {
	f := newScratchFixture(t)
	fill := func(dir string) string {
		f.buildOutput(filepath.Join(f.clone(dir, "repo").dir, "target"))
		return dir
	}
	agents := f.opts.AgentsDir
	finished := []string{
		fill(f.folder("01", f.worker("aa11"))),
		fill(f.folder("02", f.worker("bb22"))),
		fill(f.folder("03", filepath.Join(agents, "bb22"))), // --no-worktree
	}
	inUse := []string{
		fill(f.folder("10", f.worker("cc33"))),                 // live, item done
		fill(f.folder("11", f.worker("dd44"))),                 // item still open
		fill(f.folder("12", filepath.Join(agents, "pm-cafe"))), // crew; the name reads as mg-cafe
		fill(f.folder("13", "/somewhere/else/aa11")),           // not a worker's session
		fill(f.folder("14", f.worker("cc33/sub"))),             // started below a live worker's tree
	}
	reported := []string{
		fill(f.folder("20")), // no owner known
		fill(f.folder("21", f.worker("aa11"), f.worker("cc33"))), // two owners
		fill(f.folder("22", f.worker("nosuchitem"))),
	}

	f.opts.DryRun = true
	dry := f.sweep()
	f.stays(finished...)
	f.opts.DryRun = false
	res := f.sweep()
	if len(dry.ScratchRemoved) != len(res.ScratchRemoved) || len(dry.ScratchKept) != len(res.ScratchKept) {
		t.Errorf("the dry run and the apply disagree:\n%s\n%s", dry.Summary(), res.Summary())
	}

	f.gone(finished...)
	f.stays(inUse...)
	f.stays(reported...)
	for _, dir := range inUse {
		if reasonFor(res.ScratchInUse, dir) == "" {
			t.Errorf("%s is not counted as in use", dir)
		}
		f.stays(filepath.Join(dir, "scratchpad", "repo", "target", "debug", "out.o"))
	}
	for _, dir := range reported {
		if reasonFor(res.ScratchKept, dir) == "" || !strings.Contains(res.Summary(), dir) {
			t.Errorf("%s is kept but not reported:\n%s", dir, res.Summary())
		}
		f.stays(filepath.Join(dir, "scratchpad", "repo", "target", "debug", "out.o"))
	}
}

// TestSessionScratchKeepsWork: in a finished worker's folder, a checkout that
// holds work stays without its build output, and a clean one beside it goes.
func TestSessionScratchKeepsWork(t *testing.T) {
	cases := map[string]struct {
		work func(f *scratchFixture, r *testRepo)
		why  string
	}{
		"uncommitted edit": {func(f *scratchFixture, r *testRepo) {
			f.write(filepath.Join(r.dir, "seed.txt"), "edited")
		}, "uncommitted"},
		"untracked file": {func(f *scratchFixture, r *testRepo) {
			f.write(filepath.Join(r.dir, "new.txt"), "new")
		}, "uncommitted"},
		"unpushed commit": {func(f *scratchFixture, r *testRepo) { r.commit("a.txt", "a") }, "unpushed"},
		"a checkout of another VCS": {func(f *scratchFixture, r *testRepo) {
			if err := os.RemoveAll(filepath.Join(r.dir, ".git")); err != nil {
				f.t.Fatal(err)
			}
			f.write(filepath.Join(r.dir, ".othervcs", "checkout"), "")
		}, "not git's"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newScratchFixture(t)
			dir := f.folder("01", f.worker("aa11"))
			clean, held := f.clone(dir, "clean"), f.clone(dir, "held")
			tc.work(f, held)
			target := f.buildOutput(filepath.Join(held.dir, "target"))

			res := f.sweep()
			f.gone(clean.dir, target)
			f.stays(filepath.Join(held.dir, "seed.txt"))
			if why := reasonFor(res.ScratchKept, held.dir); !strings.Contains(why, tc.why) {
				t.Errorf("reason %q does not say %q", why, tc.why)
			}
		})
	}
}

// TestSessionScratchLooseFilesAndUnlabelledOutput: neither says whether it
// matters, so both stay, and what is recognised beside them still goes.
func TestSessionScratchLooseFilesAndUnlabelledOutput(t *testing.T) {
	f := newScratchFixture(t)
	dir := f.folder("01", f.worker("aa11"))
	pad := filepath.Join(dir, "scratchpad")
	target := f.buildOutput(filepath.Join(pad, "target"))
	note := f.write(filepath.Join(pad, "note.md"), "finding")
	unlabelled := f.write(filepath.Join(pad, "build", "out.o"), "x")
	wrong := f.write(filepath.Join(pad, "other", "CACHEDIR.TAG"), "not the signature")

	res := f.sweep()
	f.gone(target)
	f.stays(note, unlabelled, wrong)
	if why := reasonFor(res.ScratchLoose, dir); !strings.Contains(why, "3 loose file(s)") {
		t.Errorf("loose files reported as %q", why)
	}
}

// TestSessionScratchBuildOutputThatIsNotDisposable covers labels that must not
// be taken at their word.
func TestSessionScratchBuildOutputThatIsNotDisposable(t *testing.T) {
	f := newScratchFixture(t)

	// A build pointed at the scratchpad itself labels the worker's own files.
	top := f.folder("01", f.worker("aa11"))
	f.buildOutput(filepath.Join(top, "scratchpad"))
	note := f.write(filepath.Join(top, "scratchpad", "note.md"), "finding")

	// A checkout with work inside labelled output.
	nest := f.folder("02", f.worker("aa11"))
	inner := f.clone(nest, "target/repo")
	f.buildOutput(filepath.Join(nest, "scratchpad", "target"))
	f.write(filepath.Join(inner.dir, "new.txt"), "new")

	// Labelled output that git tracks, with an uncommitted edit in it.
	tracked := f.folder("03", f.worker("aa11"))
	repo := f.clone(tracked, "repo")
	fixture := f.buildOutput(filepath.Join(repo.dir, "fixture"))
	repo.git("add", "-A")
	repo.git("commit", "-q", "-m", "fixture")
	edited := f.write(filepath.Join(fixture, "debug", "out.o"), "edited")

	res := f.sweep()
	f.stays(note, filepath.Join(inner.dir, "new.txt"), edited)
	if why := reasonFor(res.ScratchKept, fixture); !strings.Contains(why, "tracks") {
		t.Errorf("tracked build output kept because %q", why)
	}
}

// TestSessionScratchWorktreeBeforeItsRepository: a clone whose worktree is
// beside it goes only once the worktree has.
func TestSessionScratchWorktreeBeforeItsRepository(t *testing.T) {
	f := newScratchFixture(t)
	dir := f.folder("01", f.worker("aa11"))
	repo := f.clone(dir, "a-repo")
	tree := filepath.Join(dir, "scratchpad", "b-tree")
	repo.git("worktree", "add", "-q", "-b", "side", tree)
	f.write(filepath.Join(tree, "new.txt"), "new")
	f.sweep()
	f.stays(repo.dir, tree)

	if err := os.Remove(filepath.Join(tree, "new.txt")); err != nil {
		t.Fatal(err)
	}
	f.sweep()
	f.gone(tree)
	f.sweep()
	f.gone(dir)
}

func TestSessionScratchNotSweptWhenOwnersCannotBeListed(t *testing.T) {
	f := newScratchFixture(t)
	dir := f.folder("01", f.worker("aa11"))
	f.opts.SessionScratchDirs = func() (map[string][]string, error) { return f.owners, errors.New("unreadable") }
	res, err := SweepSessionScratch(f.opts)
	if err != nil || len(res.Errors) != 1 {
		t.Errorf("want one reported error, got %v, %v", res.Errors, err)
	}
	f.stays(dir)

	// Without the standing agents' names, nobody under AgentsDir is finished.
	f = newScratchFixture(t)
	dir = f.folder("01", filepath.Join(f.opts.AgentsDir, "pm-cafe"))
	f.opts.AgentHomes = nil
	if res := f.sweep(); reasonFor(res.ScratchKept, dir) == "" {
		t.Errorf("not reported: %+v", res)
	}
	f.stays(dir)
}
