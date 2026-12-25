package claude

// Live acceptance for the trust hook (mg-acd33, mg-b8180): which trust dialogs
// Claude Code draws, and that a spawn gets past exactly the approved ones. The
// titles and rows are 2.1.358's.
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
	"fmt"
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

	// answered: pogo accepts the row. The others are held: nobody has approved
	// those rows (trustAcceptLabels), and the home folder is refused whatever its
	// row says (holdsHome).
	for _, tt := range []struct {
		name, title, row string
		answered         bool
		mkDir            func(home string) string
	}{
		{"plain repository", "Trust this folder?", labelYes, true,
			func(home string) string { return untrustedRepo(t, home, false) }},
		{"folder with no repository", "Trust this folder?", labelYes, true,
			func(home string) string {
				dir := filepath.Join(home, "plain")
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				return dir
			}},
		{"the home folder", "Trust this folder?", labelYes, false,
			func(home string) string { return home }},
		{"linked worktree", "Trust this repository?", "Yes, I trust this repository", false,
			func(home string) string { return untrustedRepo(t, home, true) }},
		{"worktree of the home folder", "Trust this repository and your home folder?",
			"Yes, I trust this repository and my home folder", false,
			func(home string) string { return repoWorktree(t, home, filepath.Join(filepath.Dir(home), "wt")) }},
	} {
		t.Run(tt.name+": positive control, the dialog renders", func(t *testing.T) {
			p := Provider
			p.PostSpawnHook = nil
			_, screen := spawnTokenOnlyIn(t, bin, &p, token, tt.mkDir, footer)
			if !matchesTrustDialog([]byte(screen)) || containsSpaceless(screen, composerFooterMarker) {
				t.Fatalf("want the trust dialog and no composer. Screen tail:\n%s", screenTail(screen))
			}
			// The footer follows the row, so a longer label does not pass.
			if !containsSpaceless(screen, tt.title) || !containsSpaceless(screen, tt.row+" enter to confirm") {
				t.Fatalf("want title %q and accept row %q. Screen tail:\n%s", tt.title, tt.row, screenTail(screen))
			}
			t.Logf("screen tail:\n%s", screenTail(screen))
		})

		t.Run(fmt.Sprintf("%s: answered=%v", tt.name, tt.answered), func(t *testing.T) {
			p := Provider
			// No screen says this, so only the composer or an exit ends the wait early.
			_, screen := spawnTokenOnlyIn(t, bin, &p, token, tt.mkDir, "POGO-NEVER-ON-SCREEN")
			if !matchesTrustDialog([]byte(screen)) {
				t.Errorf("the dialog never rendered. Screen tail:\n%s", screenTail(screen))
			}
			if got := containsSpaceless(screen, composerFooterMarker); got != tt.answered {
				t.Fatalf("composer reached = %v within %s, want %v. Screen tail:\n%s",
					got, bypassScreenBudget, tt.answered, screenTail(screen))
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
