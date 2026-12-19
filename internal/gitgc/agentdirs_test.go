package gitgc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// agentsFixture is a scratch $POGO_HOME/agents. Its own parent is a git
// repository, because $POGO_HOME is one on the fleet this was written for and a
// broken .git inside a worker's folder then makes git answer for the parent.
type agentsFixture struct {
	t      *testing.T
	dir    string
	origin *testRepo
	opts   Options
}

func newAgentsFixture(t *testing.T) *agentsFixture {
	t.Helper()
	home := newTestRepo(t)
	f := &agentsFixture{t: t, dir: filepath.Join(home.dir, "agents"), origin: newTestRepo(t)}
	f.opts = Options{
		AgentsDir:    f.dir,
		AgentHomes:   map[string]bool{},
		LivePolecats: map[string]bool{},
		Tickets:      TicketIndex{},
	}
	f.write(".gitkeep", "")
	return f
}

func (f *agentsFixture) write(rel, content string) {
	f.t.Helper()
	p := filepath.Join(f.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// finished makes the folder of a worker whose item is archived, holding what
// pogod writes into every --no-worktree cwd.
func (f *agentsFixture) finished(name string) string {
	f.t.Helper()
	f.opts.Tickets["mg-"+strings.TrimPrefix(name, "p")] = TicketArchived
	f.write(name+"/.claude/settings.local.json", "{}")
	f.write(name+"/.claude/pogo-mailhook.stamp", "")
	return filepath.Join(f.dir, name)
}

// clone makes a clean clone of the origin at rel, with an identity configured.
func (f *agentsFixture) clone(rel string) *testRepo {
	f.t.Helper()
	r := &testRepo{t: f.t, dir: filepath.Join(f.dir, rel)}
	f.origin.git("clone", "-q", f.origin.dir, r.dir)
	r.git("config", "user.name", "test")
	r.git("config", "user.email", "test@test")
	return r
}

func (f *agentsFixture) sweep() Result {
	f.t.Helper()
	res, err := SweepAgentDirs(f.opts)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(res.Errors) > 0 {
		f.t.Fatalf("sweep errors: %v", res.Errors)
	}
	return res
}

// wantKept sweeps and requires name's folder to survive with a reason that
// contains why. A second, finished folder must go in the same pass, so a sweep
// that did nothing at all cannot pass.
func (f *agentsFixture) wantKept(name, why string) {
	f.t.Helper()
	control := f.finished("pc0c0")
	res := f.sweep()
	if exists(control) {
		f.t.Errorf("control: the finished folder was not removed, so a keep proves nothing")
	}
	if !exists(filepath.Join(f.dir, name)) {
		f.t.Fatalf("%s was removed", name)
	}
	for _, a := range res.AgentDirsKept {
		if a.Owner == name {
			if !strings.Contains(a.Reason, why) {
				f.t.Errorf("%s kept for the wrong reason\n got: %s\nwant: %s", name, a.Reason, why)
			}
			if !strings.Contains(res.Summary(), a.String()) {
				f.t.Errorf("the keep is not in the summary:\n%s", res.Summary())
			}
			return
		}
	}
	f.t.Errorf("%s survived but was not reported: %+v", name, res)
}

func (f *agentsFixture) wantRemoved(name string) {
	f.t.Helper()
	res := f.sweep()
	if exists(filepath.Join(f.dir, name)) {
		f.t.Fatalf("%s was kept: %+v", name, res.AgentDirsKept)
	}
	if !slices.ContainsFunc(res.AgentDirsRemoved, func(a AgentDirAction) bool { return a.Owner == name }) {
		f.t.Errorf("%s went but was not reported: %+v", name, res)
	}
}

func TestAgentDirRemovedWhenWorkerFinished(t *testing.T) {
	for _, state := range []TicketState{TicketDone, TicketArchived} {
		t.Run(state.String(), func(t *testing.T) {
			f := newAgentsFixture(t)
			f.finished("pab12")
			f.opts.Tickets["mg-ab12"] = state
			f.wantRemoved("pab12")
		})
	}
}

func TestAgentDirDryRunListsAndRemovesNothing(t *testing.T) {
	f := newAgentsFixture(t)
	dir := f.finished("pab12")
	tmp := fakeSessionTemp(filepath.Join(t.TempDir(), "claude-501"))
	scratch := mkSessionTemp(t, tmp, dir, dir)
	f.opts.SessionTempDirs = tmp
	f.opts.DryRun = true
	res := f.sweep()
	if !exists(dir) || !exists(scratch) {
		t.Fatal("a dry run deleted something")
	}
	if s := res.Summary(); !strings.Contains(s, dir) || !strings.Contains(s, scratch) {
		t.Errorf("the dry run does not list both:\n%s", s)
	}
}

func TestAgentDirTakesItsSessionTempDir(t *testing.T) {
	f := newAgentsFixture(t)
	tmp := fakeSessionTemp(filepath.Join(t.TempDir(), "claude-501"))
	f.opts.SessionTempDirs = tmp
	gone := mkSessionTemp(t, tmp, f.finished("pab12"), f.dir)
	f.write("pcd34/notes.md", "work")
	kept := mkSessionTemp(t, tmp, f.finished("pcd34"), f.dir)
	f.wantRemoved("pab12")
	if exists(gone) {
		t.Error("the removed folder's session temp dir is still there")
	}
	if !exists(kept) {
		t.Error("a kept folder lost its session temp dir")
	}
}

// Everything that shares ~/.pogo/agents with the workers, by kind. The sweep
// knows none of these names.
func TestAgentDirKeepsEverySharedFolder(t *testing.T) {
	f := newAgentsFixture(t)
	shared := []string{
		// standing agents' homes
		"architect", "mayor", "pa", "doctor", "pm-pogo", "pm-example",
		// shared state
		"pm", "crew", "templates", "dropins", "sockets", "turnlog", "receipts", "pa-state",
		"pi-extensions", "prime", "representative-state", ".runtime",
		// hand-made
		"p", "pdisk", "stdinctl", "trustA",
	}
	for _, name := range shared {
		f.write(name+"/.claude/settings.local.json", "{}") // nothing in it to keep it
	}
	f.write("mayor.md", "# prompt")
	f.finished("pab12")
	f.wantRemoved("pab12")
	res := f.sweep()
	for _, name := range append(shared, "mayor.md") {
		if !exists(filepath.Join(f.dir, name)) {
			t.Errorf("%s was removed", name)
		}
	}
	for _, name := range shared {
		if !slices.Contains(res.AgentDirsNotWorkers, name) {
			t.Errorf("%s is not listed among the folders that were never candidates", name)
		}
	}
}

// OwnerState reads a hex run out of any name, so these crew names resolve to
// archived items. Only AgentHomes tells them from a worker.
func TestAgentDirKeepsCrewWhoseNameReadsAsAnItem(t *testing.T) {
	f := newAgentsFixture(t)
	for _, name := range []string{"pm-cafe", "beef"} {
		f.write(name+"/.claude/settings.local.json", "{}")
		f.opts.AgentHomes[name] = true
	}
	f.opts.Tickets["mg-cafe"], f.opts.Tickets["mg-beef"] = TicketArchived, TicketArchived
	if id, _ := f.opts.Tickets.OwnerState("pm-cafe"); id != "mg-cafe" {
		t.Fatalf("precondition: pm-cafe resolves to %q, so this test shows nothing", id)
	}
	f.finished("pab12")
	f.wantRemoved("pab12")
	if !exists(filepath.Join(f.dir, "pm-cafe")) || !exists(filepath.Join(f.dir, "beef")) {
		t.Error("a crew agent's home was removed")
	}
}

func TestAgentDirsNotSweptWithoutHomes(t *testing.T) {
	f := newAgentsFixture(t)
	dir := f.finished("pab12")
	f.opts.AgentHomes = nil
	res, err := SweepAgentDirs(f.opts)
	if err != nil {
		t.Fatal(err)
	}
	if !exists(dir) || len(res.Errors) != 1 {
		t.Errorf("want no removal and one error, got %+v", res)
	}
}

func TestAgentDirKeepsLiveWorker(t *testing.T) {
	f := newAgentsFixture(t)
	f.finished("pab12")
	f.opts.LivePolecats["pab12"] = true
	f.wantKept("pab12", "live polecat")
}

func TestAgentDirKeepsUnconcludedItem(t *testing.T) {
	for _, state := range []TicketState{TicketAvailable, TicketClaimed, TicketPending, TicketShelved, TicketUnknown} {
		t.Run(state.String(), func(t *testing.T) {
			f := newAgentsFixture(t)
			f.finished("pab12")
			f.opts.Tickets["mg-ab12"] = state
			f.wantKept("pab12", "mg-ab12 "+state.String())
		})
	}
}

func TestAgentDirKeepsLooseFiles(t *testing.T) {
	for _, rel := range []string{
		"STARTED.txt", "a/b/c/notes.md",
		".claude/agent-memory/x.md",       // written by the agent, though the harness owns the directory
		"sub/.claude/settings.local.json", // pogod writes that one at the root only
	} {
		t.Run(rel, func(t *testing.T) {
			f := newAgentsFixture(t)
			f.finished("pab12")
			f.write("pab12/"+rel, "work")
			f.wantKept("pab12", "1 file(s) outside any checkout: "+rel)
		})
	}
}

// --force is aimed at one repository's worktrees and must not reach these.
func TestAgentDirForceDoesNotDiscard(t *testing.T) {
	f := newAgentsFixture(t)
	f.finished("pab12")
	f.write("pab12/notes.md", "work")
	f.opts.Force = true
	f.wantKept("pab12", "outside any checkout")
}

func TestAgentDirKeepsUnreadableFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	f := newAgentsFixture(t)
	f.finished("pab12")
	locked := filepath.Join(f.dir, "pab12", "locked")
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	f.wantKept("pab12", "could not be read to the end")
}

func TestAgentDirGitCheckouts(t *testing.T) {
	// why "" means the folder goes.
	for _, tc := range []struct {
		name, why string
		setup     func(f *agentsFixture)
	}{
		{"clean clone", "", func(f *agentsFixture) { f.clone("pab12/deep/er/src") }},
		{"pushed branch", "", func(f *agentsFixture) {
			r := f.clone("pab12/src")
			r.git("checkout", "-q", "-b", "topic")
			r.commit("x.txt", "x")
			r.git("push", "-q", "origin", "topic")
		}},
		{"branch landed rebased", "", func(f *agentsFixture) {
			r := f.clone("pab12/src")
			r.git("checkout", "-q", "-b", "topic")
			r.commit("x.txt", "x")
			f.origin.commit("other.txt", "other")
			f.origin.commit("x.txt", "x")
			r.git("fetch", "-q")
		}},
		{"ignored build output", "", func(f *agentsFixture) {
			f.origin.commit(".gitignore", "target/\n")
			f.clone("pab12/src")
			f.write("pab12/src/target/out.o", "o")
		}},
		{"modified file", "has 1 uncommitted change(s)", func(f *agentsFixture) {
			f.clone("pab12/deep/er/src")
			f.write("pab12/deep/er/src/seed.txt", "edited")
		}},
		{"untracked file", "has 1 uncommitted change(s)", func(f *agentsFixture) {
			f.clone("pab12/src")
			f.write("pab12/src/new.go", "package x")
		}},
		{"unpushed commit", "has unpushed commits", func(f *agentsFixture) {
			f.clone("pab12/src").commit("x.txt", "x")
		}},
		{"unpushed commit on a branch not checked out", "refs/heads/topic", func(f *agentsFixture) {
			r := f.clone("pab12/src")
			r.git("checkout", "-q", "-b", "topic")
			r.commit("x.txt", "x")
			r.git("checkout", "-q", "main")
		}},
		{"stash", "stashed changes", func(f *agentsFixture) {
			r := f.clone("pab12/src")
			f.write("pab12/src/seed.txt", "edited")
			r.git("stash", "-q")
		}},
		{"no remote", "has unpushed commits", func(f *agentsFixture) {
			r := f.clone("pab12/src")
			r.git("remote", "remove", "origin")
			r.commit("x.txt", "x")
		}},
		{"dirty clone in an ignored directory of a clean one", "git checkout src/target/inner has 1", func(f *agentsFixture) {
			f.origin.commit(".gitignore", "target/\n")
			f.clone("pab12/src")
			f.clone("pab12/src/target/inner")
			f.write("pab12/src/target/inner/new.go", "package x")
		}},
		{"bare repository in an ignored directory", "bare git repository src/target/b.git", func(f *agentsFixture) {
			f.origin.commit(".gitignore", "target/\n")
			r := f.clone("pab12/src")
			r.git("init", "-q", "--bare", "target/b.git")
		}},
		{"git directory git does not accept", "not one git accepts", func(f *agentsFixture) {
			if err := os.MkdirAll(filepath.Join(f.dir, "pab12", "src", ".git"), 0o755); err != nil {
				f.t.Fatal(err)
			}
		}},
		{"dangling worktree pointer", "could not be read", func(f *agentsFixture) {
			f.write("pab12/src/.git", "gitdir: /nonexistent/repo/.git/worktrees/src\n")
		}},
		{"clone that owns a worktree elsewhere", "worktree outside this folder", func(f *agentsFixture) {
			r := f.clone("pab12/src")
			r.git("worktree", "add", "-q", "-b", "elsewhere", filepath.Join(f.t.TempDir(), "wt"))
		}},
		{"linked worktree on a branch", "", func(f *agentsFixture) {
			wt := filepath.Join(f.dir, "pab12", "wt")
			f.origin.git("worktree", "add", "-q", "-b", "topic", wt)
			(&testRepo{t: f.t, dir: wt}).commit("x.txt", "x") // the branch outlives the folder
		}},
		{"linked worktree, detached, own commit", "only copy of some commits", func(f *agentsFixture) {
			wt := filepath.Join(f.dir, "pab12", "wt")
			f.origin.git("worktree", "add", "-q", "--detach", wt)
			(&testRepo{t: f.t, dir: wt}).commit("x.txt", "x")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAgentsFixture(t)
			f.finished("pab12")
			tc.setup(f)
			if tc.why == "" {
				f.wantRemoved("pab12")
			} else {
				f.wantKept("pab12", tc.why)
			}
		})
	}
}

// gc can read only git. A checkout of any other tool is kept, with or without
// edits, and also where the git checkout around it ignores it.
func TestAgentDirKeepsCheckoutOfAnotherTool(t *testing.T) {
	for _, dir := range []string{"deep/er/src", "src/target/inner"} {
		t.Run(dir, func(t *testing.T) {
			f := newAgentsFixture(t)
			f.origin.commit(".gitignore", "target/\n")
			f.finished("pab12")
			f.clone("pab12/src")
			f.write("pab12/"+dir+"/.othervcs/checkout", "x")
			f.write("pab12/"+dir+"/a.go", "package a")
			f.wantKept("pab12", "checkout "+dir+" could not be read (.othervcs/checkout is not git's)")
		})
	}
}

// Sweep, the entry point `pogo gc` uses, runs the phase too.
func TestSweepCoversAgentDirs(t *testing.T) {
	f := newAgentsFixture(t)
	dir := f.finished("pab12")
	f.opts.Repo = f.origin.dir
	res, err := Sweep(f.opts)
	if err != nil {
		t.Fatal(err)
	}
	if exists(dir) || len(res.AgentDirsRemoved) != 1 {
		t.Errorf("Sweep left the folder: %+v", res)
	}
}
