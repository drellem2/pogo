package claude

// Live acceptance for drellem2/pogo#314 part 2 (mg-acd33): a spawn in an
// untrusted repository, and in a linked worktree of one, reaches the composer.
//
//	POGO_CLAUDE_TRUST_E2E=1 go test ./internal/claude/ \
//	    -run TestClaudeTrustDialogIsAnsweredLive -v
//
// It spawns the real `claude` on PATH through agent.Registry.Spawn with the real
// provider, in throwaway repositories under a sandbox HOME, with a dummy token.
// No real repository is trusted and no model turn is spent. Run it after
// upgrading Claude Code: a reworded row fails it.
//
// The control runs the same spawn without the trust hook and must stop at the
// dialog with the expected row. Without it, "composer reached" would also pass
// on a Claude that showed no dialog, or the other wording.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const trustE2EEnv = "POGO_CLAUDE_TRUST_E2E"

func TestClaudeTrustDialogIsAnsweredLive(t *testing.T) {
	if os.Getenv(trustE2EEnv) == "" {
		t.Skipf("live Claude Code tripwire; set %s=1 to run", trustE2EEnv)
	}
	bin, err := exec.LookPath(Provider.Binary)
	if err != nil {
		t.Skipf("%s not on PATH: %v", Provider.Binary, err)
	}
	if out, err := exec.Command(bin, "--version").Output(); err == nil {
		t.Logf("harness: %s", strings.TrimSpace(string(out)))
	}
	const token = "sk-ant-oat01-pogo-e2e-dummy-not-a-real-token"
	// The end of the dialog's footer, so the rows above it are already drawn.
	const footer = "to cancel"

	t.Run("worktree of the home folder: same row, wider grant, no keystroke", func(t *testing.T) {
		p := Provider
		_, screen := spawnTokenOnlyIn(t, bin, &p, token, func(home string) string {
			return repoWorktree(t, home, filepath.Join(filepath.Dir(home), "wt"))
		}, "POGO-NEVER-ON-SCREEN")
		if !containsSpaceless(screen, "holds your home folder") || !containsSpaceless(screen, labelYesRepo) {
			t.Fatalf("want the home-folder grant over the repository row. Screen tail:\n%s", screenTail(screen))
		}
		// The hook watched for the whole budget and left the dialog up.
		if containsSpaceless(screen, composerFooterMarker) {
			t.Fatalf("pogo trusted the whole home folder. Screen tail:\n%s", screenTail(screen))
		}
	})

	for _, tt := range []struct {
		name, row string
		worktree  bool
	}{
		{"plain repository", labelYes, false},
		{"linked worktree", labelYesRepo, true},
	} {
		mkDir := func(home string) string { return untrustedRepo(t, home, tt.worktree) }

		t.Run(tt.name+": positive control, the dialog renders", func(t *testing.T) {
			p := Provider
			p.PostSpawnHook = nil
			_, screen := spawnTokenOnlyIn(t, bin, &p, token, mkDir, footer)
			if !matchesTrustDialog([]byte(screen)) || containsSpaceless(screen, composerFooterMarker) {
				t.Fatalf("want the trust dialog and no composer. Screen tail:\n%s", screenTail(screen))
			}
			if got := containsSpaceless(screen, labelYesRepo); got != tt.worktree || !containsSpaceless(screen, tt.row) {
				t.Fatalf("the accept row is not %q. Screen tail:\n%s", tt.row, screenTail(screen))
			}
			t.Logf("screen tail:\n%s", screenTail(screen))
		})

		t.Run(tt.name+": the hook answers it and the composer comes up", func(t *testing.T) {
			p := Provider
			// No screen says this, so only the composer or an exit ends the wait early.
			_, screen := spawnTokenOnlyIn(t, bin, &p, token, mkDir, "POGO-NEVER-ON-SCREEN")
			if !matchesTrustDialog([]byte(screen)) {
				t.Errorf("the dialog never rendered, so nothing was answered. Screen tail:\n%s", screenTail(screen))
			}
			if !containsSpaceless(screen, composerFooterMarker) {
				t.Fatalf("the composer never rendered within %s. Screen tail:\n%s",
					bypassScreenBudget, screenTail(screen))
			}
		})
	}
}

// untrustedRepo makes a repository under home and returns it, or a linked
// worktree of it.
func untrustedRepo(t *testing.T, home string, worktree bool) string {
	t.Helper()
	base := filepath.Join(home, "base")
	if worktree {
		return repoWorktree(t, base, filepath.Join(home, "wt"))
	}
	if out, err := exec.Command("git", "init", "-q", base).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return base
}

// repoWorktree makes base a one-commit repository and returns wt, a linked
// worktree of it.
func repoWorktree(t *testing.T, base, wt string) string {
	t.Helper()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", base)
	git("-C", base, "-c", "user.name=pogo-e2e", "-c", "user.email=e2e@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init")
	git("-C", base, "worktree", "add", "-q", wt)
	return wt
}
