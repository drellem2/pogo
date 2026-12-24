package main

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/config"
	"github.com/drellem2/pogo/internal/gitgc"
)

// TestRunGitGCSweepCleansSessionScratch drives pogod's own sweep over Claude
// Code's per-session scratch folders, with the owner read from transcripts laid
// out as the harness lays them out: a finished worker's folder goes, and a
// running crew agent's and one with no transcript stay (mg-2fac8).
func TestRunGitGCSweepCleansSessionScratch(t *testing.T) {
	home := sandboxPogoHome(t)
	logged := captureLog(t)
	writeCrewPrompt(t, "pm-cafe", false)

	folder := func(session, workdir string) string {
		sum := sha256.Sum256([]byte(session))
		name := fmt.Sprintf("%012d", binary.BigEndian.Uint64(sum[:8])%1e12)
		dir := filepath.Join(home, "tmp", "claude-"+strconv.Itoa(os.Getuid()), "s", name)
		pad := filepath.Join(dir, "scratchpad")
		out := filepath.Join(pad, "target")
		if err := os.MkdirAll(out, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, "CACHEDIR.TAG"),
			[]byte("Signature: 8a477f597d28d172789f06886806bc55\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if workdir != "" {
			slug := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(workdir, "-")
			tr := filepath.Join(home, ".claude", "projects", slug, session+".jsonl")
			if err := os.MkdirAll(filepath.Dir(tr), 0o755); err != nil {
				t.Fatal(err)
			}
			rec := fmt.Sprintf(`{"type":"attachment","cwd":%q,"attachment":{"type":"environment","snapshot":{"scratchpadDirectory":%q}}}`+"\n", workdir, pad)
			if err := os.WriteFile(tr, []byte(rec), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	polecats, err := gitgc.DefaultPolecatsDir()
	if err != nil {
		t.Fatal(err)
	}
	finished := folder("s1", filepath.Join(polecats, "ab12"))
	crew := folder("s2", filepath.Join(agent.PromptDir(), "pm-cafe"))
	unknown := folder("s3", "")

	orig := loadTicketIndexFn
	t.Cleanup(func() { loadTicketIndexFn = orig })
	loadTicketIndexFn = func() (gitgc.TicketIndex, error) {
		return gitgc.TicketIndex{"mg-ab12": gitgc.TicketArchived, "mg-cafe": gitgc.TicketArchived}, nil
	}
	reg, err := agent.NewRegistry(shortSocketDir(t))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.StopAll(2 * time.Second)

	runGitGCSweep(reg, config.GitGCConfig{Enabled: true}, "")

	if _, err := os.Stat(finished); !os.IsNotExist(err) {
		t.Errorf("the finished worker's folder is still there (stat err = %v); log:\n%s", err, logged())
	}
	for _, dir := range []string{crew, unknown} {
		if _, err := os.Stat(filepath.Join(dir, "scratchpad", "target", "CACHEDIR.TAG")); err != nil {
			t.Errorf("%s was cleaned: %v; log:\n%s", dir, err, logged())
		}
	}
	if line := findLogLine(logged(), "kept session scratch folder "+unknown); line == "" {
		t.Errorf("the folder with no known owner is not reported; log:\n%s", logged())
	}
}
