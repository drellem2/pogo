package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGC_NoWorktreeFolders runs the compiled `pogo gc` over a finished
// --no-worktree worker's folder (drellem2/pogo#315): the dry run lists it and
// leaves it, --apply removes it, and a witnessed worker's folder stays.
func TestGC_NoWorktreeFolders(t *testing.T) {
	setup := func(f *gcFixture) string {
		dir := filepath.Join(f.pogoHome, "agents", f.name)
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	f := newGCFixture(t, "0d0e")
	dir := setup(f)
	stdout, stderr, code := f.runGC()
	if code != 0 || !strings.Contains(stdout, dir+" (owner 0d0e)") {
		t.Errorf("the dry run (exit %d) does not list %s\nstdout=%s\nstderr=%s", code, dir, stdout, stderr)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the dry run removed the folder: %v", err)
	}
	stdout, _, _ = f.runGC("--apply")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("--apply left the folder (stat err = %v)\nstdout=%s", err, stdout)
	}

	f = newGCFixture(t, "beef")
	dir = setup(f)
	f.witnessLivePolecat()
	stdout, _, _ = f.runGC("--apply")
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("--apply removed a running worker's folder: %v\nstdout=%s", err, stdout)
	}
}
