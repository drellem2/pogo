package gitgc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSweepOrphanDirsKeepsOtherCheckouts: a finished polecat's folder with no
// .git may be a checkout made with another tool, whose edits pogo cannot see.
// It is kept and reported, in a dry run, with --apply and with --force; a plain
// leftover still goes, and a live owner's folder stays (mg-6b4ad).
func TestSweepOrphanDirsKeepsOtherCheckouts(t *testing.T) {
	r := newTestRepo(t)
	for _, mode := range []struct {
		name          string
		dryRun, force bool
	}{{"dry run", true, false}, {"apply", false, false}, {"force", false, true}} {
		t.Run(mode.name, func(t *testing.T) {
			polecats := t.TempDir()
			tickets := TicketIndex{}
			mk := func(name string, files ...string) string {
				dir := filepath.Join(polecats, name)
				for _, f := range append(files, "main.go") {
					p := filepath.Join(dir, f)
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				tickets["mg-"+name] = TicketDone
				return dir
			}
			// Kept folder -> the marker its reason must name.
			kept := map[string]string{
				mk("aaa1", ".hg/dirstate"):              ".hg",
				mk("aaa2", ".jj/repo/store"):            ".jj",
				mk("aaa3", ".svn/wc.db"):                ".svn",
				mk("aaa4", ".somevcs/state"):            ".somevcs",
				mk("aaa5", ".github/x", ".zvcs/state"):  ".zvcs",
				mk("aaa6", ".othervcs/checkout"):        ".othervcs/checkout",
				mk("aaa7", ".config/checkout", "a/b.c"): ".config/checkout",
			}
			linked := mk("aaa8")
			if err := os.Symlink(t.TempDir(), filepath.Join(linked, ".linkedvcs")); err != nil {
				t.Fatal(err)
			}
			kept[linked] = ".linkedvcs"

			plain := []string{
				mk("bbb1"),
				mk("bbb2", ".github/workflows/ci.yml", ".claude/settings.local.json", ".pogo/x", ".gitignore"),
			}
			live := mk("cccc")

			res, err := Sweep(Options{
				Repo: r.dir, Tickets: tickets, PolecatsDir: polecats,
				LivePolecats: map[string]bool{"cccc": true},
				DryRun:       mode.dryRun, Force: mode.force,
			})
			if err != nil || len(res.Errors) != 0 {
				t.Fatalf("Sweep: %v, errors %v", err, res.Errors)
			}
			lines := strings.Split(res.Summary(), "\n")
			for dir, marker := range kept {
				if _, err := os.Stat(filepath.Join(dir, "main.go")); err != nil {
					t.Errorf("%s was not kept: %v", dir, err)
				}
				if l := findLine(lines, "    "+dir+" "); !strings.Contains(l, marker+" ") {
					t.Errorf("the report does not say %s was kept for %s: %q", dir, marker, l)
				}
			}
			for _, dir := range plain {
				if _, err := os.Stat(dir); os.IsNotExist(err) == mode.dryRun {
					t.Errorf("plain leftover %s: stat err = %v", dir, err)
				}
			}
			if len(res.WorktreesRemoved) != len(plain) {
				t.Errorf("want only the plain leftovers removed, got %+v", res.WorktreesRemoved)
			}
			if _, err := os.Stat(live); err != nil {
				t.Errorf("the live owner's folder was removed: %v", err)
			}
			if l := findLine(lines, "    "+live+" "); !strings.Contains(l, "live polecat cccc") {
				t.Errorf("the live owner's folder is not reported as live: %q", l)
			}
		})
	}
}

// TestSweepOrphanDirsKeepsUnreadable: a folder whose top level cannot be listed
// may hold a marker nobody saw.
func TestSweepOrphanDirsKeepsUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: chmod cannot make a directory unreadable")
	}
	r := newTestRepo(t)
	polecats := t.TempDir()
	dir := filepath.Join(polecats, "aaaa")
	// Searchable but not listable; empty, so RemoveAll would succeed.
	if err := os.Mkdir(dir, 0o311); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	res, err := Sweep(Options{Repo: r.dir, Tickets: TicketIndex{"mg-aaaa": TicketDone}, PolecatsDir: polecats})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("an unreadable folder was removed: %v", err)
	}
	if len(res.WorktreesKept) != 1 || !strings.Contains(res.WorktreesKept[0].Reason, "could not be read") {
		t.Errorf("want one keep naming the read failure, got %+v", res.WorktreesKept)
	}
}
