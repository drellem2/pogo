package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/config"
	"github.com/drellem2/pogo/internal/gitgc"
)

// TestRunGitGCSweepReclaimsNoWorktreeFolders drives pogod's own sweep over
// $POGO_HOME/agents (drellem2/pogo#315), with no repository to sweep: a machine
// whose workers are all --no-worktree has none. A crew agent whose name reads as
// an archived item shows that the installed prompts reach the sweep.
func TestRunGitGCSweepReclaimsNoWorktreeFolders(t *testing.T) {
	sandboxPogoHome(t)
	logged := captureLog(t)
	writeCrewPrompt(t, "pm-cafe", false)

	folder := func(name string) string {
		dir := filepath.Join(agent.PromptDir(), name)
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.local.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	finished, crew, open := folder("pab12"), folder("pm-cafe"), folder("pcd34")

	orig := loadTicketIndexFn
	t.Cleanup(func() { loadTicketIndexFn = orig })
	loadTicketIndexFn = func() (gitgc.TicketIndex, error) {
		return gitgc.TicketIndex{
			"mg-ab12": gitgc.TicketArchived, "mg-cafe": gitgc.TicketArchived, "mg-cd34": gitgc.TicketClaimed,
		}, nil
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
	if line := findLogLine(logged(), "removed agent folder"); !strings.Contains(line, finished) {
		t.Errorf("no log line names the removed folder; log:\n%s", logged())
	}
	for _, dir := range []string{crew, open, agent.CrewPromptDir(), agent.TemplateDir()} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s was removed: %v", dir, err)
		}
	}
}
