package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestScratchName pins the derivation against a session recorded on this
// machine on 2026-12-24 by Claude Code 2.1.358.
func TestScratchName(t *testing.T) {
	if got := scratchName("af4e7dee-a4f5-48b5-99b6-fd14199a924b"); got != "578423352759" {
		t.Fatalf("scratchName = %s, want 578423352759", got)
	}
}

func TestSessionScratchDirs(t *testing.T) {
	base := t.TempDir()
	temp, projects := filepath.Join(base, "claude-501"), filepath.Join(base, "projects")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	folder := func(session string) string {
		t.Helper()
		dir := filepath.Join(temp, "s", scratchName(session))
		if err := os.MkdirAll(filepath.Join(dir, "scratchpad"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	// record is the harness's environment record, naming dir. The harness
	// records the resolved path, so only the folder's own name can be compared.
	record := func(cwd, dir string) string {
		return fmt.Sprintf(`{"type":"attachment","cwd":%q,"attachment":{"type":"environment","snapshot":{"scratchpadDirectory":%q}}}`+"\n",
			cwd, filepath.Join("/private/elsewhere/s", filepath.Base(dir), "scratchpad"))
	}
	transcript := func(session, filedUnder, content string) {
		write(filepath.Join(projects, projectSlug(filedUnder), session+".jsonl"), content)
	}
	first := func(cwd string) string { return fmt.Sprintf(`{"type":"user","cwd":%q}`+"\n", cwd) }

	const work = "/h/.pogo/polecats/ab12"
	want := map[string]string{}

	// The session later cd'd: its owner is still where it started.
	owned := folder("owned")
	transcript("owned", work, `{"type":"mode"}`+"\n"+first(work)+record("/h/.pogo/polecats/other", owned))
	want[owned] = work

	want[folder("no-transcript")] = ""

	// A transcript that only TALKS about the folder does not confirm it.
	quoted := folder("quoted")
	transcript("quoted", work, first(work)+fmt.Sprintf(`{"type":"user","cwd":%q,"message":{"content":%q}}`+"\n", work, record(work, quoted)))
	want[quoted] = ""

	// Another session's record names this folder; the name does not derive
	// from that session, so it claims nothing.
	claimed := folder("claimed")
	transcript("liar", work, first(work)+record(work, claimed))
	want[claimed] = ""

	// The session's own record names some other folder.
	mismatch := folder("mismatch")
	transcript("mismatch", work, first(work)+record(work, owned))
	want[mismatch] = ""

	// Filed under a directory other than the one it says it started in.
	misfiled := folder("misfiled")
	transcript("misfiled", "/h/elsewhere", first(work)+record(work, misfiled))
	want[misfiled] = ""

	got, err := sessionScratchDirs(temp, projects)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Errorf("got %d folders, want %d: %v", len(got), len(want), got)
	}
	for dir, owner := range want {
		switch wds, listed := got[dir]; {
		case !listed:
			t.Errorf("%s is not listed", dir)
		case owner == "" && len(wds) != 0:
			t.Errorf("%s: owner %v, want unknown", dir, wds)
		case owner != "" && (len(wds) != 1 || wds[0] != owner):
			t.Errorf("%s: owner %v, want %s", dir, wds, owner)
		}
	}
}

func TestSessionScratchDirsWithoutARoot(t *testing.T) {
	if got, err := sessionScratchDirs(filepath.Join(t.TempDir(), "absent"), t.TempDir()); err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want nothing", got, err)
	}
}
