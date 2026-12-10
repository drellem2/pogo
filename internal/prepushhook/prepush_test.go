package prepushhook

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/drellem2/pogo/internal/testsandbox"
)

var sandbox *testsandbox.Sandbox

func TestMain(m *testing.M) {
	sb, down := testsandbox.Main("prepushhook")
	sandbox = sb
	code := m.Run()
	down()
	os.Exit(code)
}

// TestFixturesAreSandboxed is the positive control for the isolation: the home
// this process resolves must be the throwaway one, so the hook under test can
// never find the developer's real scanner by falling back to $HOME/.pogo.
func TestFixturesAreSandboxed(t *testing.T) {
	testsandbox.Verify(t, sandbox)
	home, err := os.UserHomeDir()
	if err != nil || !sandbox.Contains(home) {
		t.Errorf("os.UserHomeDir() = %s (err %v), want a path under the sandbox root %s", home, err, sandbox.Root)
	}
}

// token is what the stub scanner flags. It is a test-only string; the real
// word list is box-local and never appears in this repository.
const token = "plantedpositivecontrol"

// stubScanner mimics the real scanner's interface: it reads POGO_GATE_BASE and
// POGO_GATE_HEAD, scans the added lines and the commit messages of base..head,
// and exits 0 clean / 1 hit / 2 setup error. It also appends the range it was
// handed to $STUB_LOG so tests can assert WHICH commits the hook scanned.
const stubScanner = `#!/bin/sh
echo "$POGO_GATE_BASE $POGO_GATE_HEAD" >> "$STUB_LOG"
[ -f "$STUB_SETUP_ERROR" ] && { echo "stub: REFUSING: setup error"; exit 2; }
[ -n "$POGO_GATE_BASE" ] && [ -n "$POGO_GATE_HEAD" ] || exit 2
mb=$(git merge-base "$POGO_GATE_BASE" "$POGO_GATE_HEAD") || exit 2
hits=$( { git diff -U0 "$mb" "$POGO_GATE_HEAD" | grep '^+' ; git log --format=%B "$POGO_GATE_BASE..$POGO_GATE_HEAD"; } | grep -c ` + token + `)
[ "$hits" -eq 0 ] && { echo "stub: clean"; exit 0; }
echo "stub: FAIL $hits hit(s)"; exit 1
`

type fixture struct {
	t        *testing.T
	work     string // the clone we push from
	bare     string // the "public" remote
	pogoHome string // POGO_HOME the hook sees
	home     string // HOME the hook sees
	log      string
	setupErr string
	hooks    string // this repository's tracked hooks/, used for pushes only
}

func hookDir(t *testing.T) string {
	// go test runs the binary in the package directory. runtime.Caller is no
	// use here: ./build.sh tests with -trimpath, which makes it module-relative.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(wd, "..", "..", "hooks")
	if _, err := os.Stat(filepath.Join(dir, "pre-push")); err != nil {
		t.Fatalf("hooks/pre-push not found: %v", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// newFixture builds a bare remote and a clone, with core.hooksPath pointing at
// this repository's tracked hooks/ directory for pushes (set per push with -c,
// so the tracked pre-commit hook does not run on fixture commits), and with
// main already pushed.
// withScanner controls whether the stub scanner is installed.
func newFixture(t *testing.T, withScanner bool) *fixture {
	root := t.TempDir()
	f := &fixture{
		t:        t,
		work:     filepath.Join(root, "work"),
		bare:     filepath.Join(root, "remote.git"),
		pogoHome: filepath.Join(root, "pogohome"),
		home:     filepath.Join(root, "home"),
		log:      filepath.Join(root, "scan.log"),
		setupErr: filepath.Join(root, "setup-error"),
	}
	for _, d := range []string{f.work, f.home, filepath.Join(f.pogoHome, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if withScanner {
		if err := os.WriteFile(filepath.Join(f.pogoHome, "bin", "public-mirror-scan"), []byte(stubScanner), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.git(root, "init", "-q", "--bare", "-b", "main", f.bare)
	f.git(f.work, "init", "-q", "-b", "main")
	f.git(f.work, "remote", "add", "origin", f.bare)
	f.commit("README", "hello\n", "initial")
	// Seed the remote without the hook so every fixture starts from a known
	// remote main, with refs/remotes/origin/main present.
	f.git(f.work, "push", "-q", "--no-verify", "origin", "main")
	f.hooks = hookDir(t)
	return f
}

func (f *fixture) env() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + f.home,
		"POGO_HOME=" + f.pogoHome,
		"STUB_LOG=" + f.log,
		"STUB_SETUP_ERROR=" + f.setupErr,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"TMPDIR=" + os.TempDir(),
	}
}

func (f *fixture) run(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = f.env()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	out, err := f.run(dir, args...)
	if err != nil {
		f.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out)
}

func (f *fixture) commit(name, content, msg string) string {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.work, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.git(f.work, "add", name)
	f.git(f.work, "commit", "-q", "-m", msg)
	return f.git(f.work, "rev-parse", "HEAD")
}

func (f *fixture) push(args ...string) (string, error) {
	return f.run(f.work, append([]string{"-c", "core.hooksPath=" + f.hooks, "push", "origin"}, args...)...)
}

// remoteHas reports whether the bare remote holds ref.
func (f *fixture) remoteHas(ref string) bool {
	_, err := f.run(f.bare, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

func (f *fixture) scanLog() string {
	b, _ := os.ReadFile(f.log)
	return string(b)
}

// TestRefusesAFlaggedCommitMessage is the positive control: a new branch whose
// commit message carries the flagged token must be refused, and the remote
// must not receive it.
func TestRefusesAFlaggedCommitMessage(t *testing.T) {
	f := newFixture(t, true)
	f.git(f.work, "checkout", "-q", "-b", "feature")
	f.commit("a.txt", "clean\n", "add a "+token)
	out, err := f.push("feature")
	if err == nil {
		t.Fatalf("push of a flagged commit message succeeded; want refused\n%s", out)
	}
	if !strings.Contains(out, "REFUSING") {
		t.Errorf("refusal output lacks REFUSING:\n%s", out)
	}
	if f.remoteHas("refs/heads/feature") {
		t.Fatal("remote received the refused branch")
	}
}

// TestRefusesAFlaggedAddedLine covers the other half of what the refinery
// scans: an added line in the diff.
func TestRefusesAFlaggedAddedLine(t *testing.T) {
	f := newFixture(t, true)
	f.git(f.work, "checkout", "-q", "-b", "feature")
	f.commit("a.txt", "x "+token+" y\n", "add a")
	if out, err := f.push("feature"); err == nil {
		t.Fatalf("push of a flagged added line succeeded; want refused\n%s", out)
	}
	if f.remoteHas("refs/heads/feature") {
		t.Fatal("remote received the refused branch")
	}
}

// TestCleanPushPasses is the negative half: the scanner ran (the log proves
// the hook reached it) and the push landed.
func TestCleanPushPasses(t *testing.T) {
	f := newFixture(t, true)
	base := f.git(f.work, "rev-parse", "origin/main")
	f.git(f.work, "checkout", "-q", "-b", "feature")
	head := f.commit("a.txt", "clean\n", "add a")
	if out, err := f.push("feature"); err != nil {
		t.Fatalf("clean push refused: %v\n%s", err, out)
	}
	if !f.remoteHas("refs/heads/feature") {
		t.Fatal("remote lacks the clean branch")
	}
	if got, want := strings.TrimSpace(f.scanLog()), base+" "+head; got != want {
		t.Errorf("new branch scanned range %q, want %q (origin/main..head)", got, want)
	}
}

// TestUpdateScansOnlyTheNewCommits: an update of an existing remote branch
// scans <remote sha>..<local sha>, so history the remote already holds does
// not re-trigger (it was pushed past the hook here, deliberately).
func TestUpdateScansOnlyTheNewCommits(t *testing.T) {
	f := newFixture(t, true)
	f.git(f.work, "checkout", "-q", "-b", "feature")
	old := f.commit("a.txt", "clean\n", "old "+token)
	f.git(f.work, "push", "-q", "--no-verify", "origin", "feature")
	head := f.commit("b.txt", "clean\n", "new clean")
	if out, err := f.push("feature"); err != nil {
		t.Fatalf("update with only clean new commits refused: %v\n%s", err, out)
	}
	if got, want := strings.TrimSpace(f.scanLog()), old+" "+head; got != want {
		t.Errorf("update scanned %q, want %q", got, want)
	}
}

// TestNoScannerIsASilentNoOp: on a machine without the box-local scanner the
// hook must not get in the way — even of a push the scanner would refuse.
func TestNoScannerIsASilentNoOp(t *testing.T) {
	f := newFixture(t, false)
	f.git(f.work, "checkout", "-q", "-b", "feature")
	f.commit("a.txt", "clean\n", "add a "+token)
	out, err := f.push("feature")
	if err != nil {
		t.Fatalf("push refused with no scanner installed: %v\n%s", err, out)
	}
	if strings.Contains(out, "pre-push") {
		t.Errorf("no-op hook was not silent:\n%s", out)
	}
}

// TestFallsBackToHomeDotPogo: with POGO_HOME pointing somewhere without the
// scanner, $HOME/.pogo/bin is still consulted (this box's POGO_HOME has been
// stale before).
func TestFallsBackToHomeDotPogo(t *testing.T) {
	f := newFixture(t, true)
	bin := filepath.Join(f.home, ".pogo", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.pogoHome, "bin", "public-mirror-scan"), filepath.Join(bin, "public-mirror-scan")); err != nil {
		t.Fatal(err)
	}
	f.git(f.work, "checkout", "-q", "-b", "feature")
	f.commit("a.txt", "clean\n", "add a "+token)
	if out, err := f.push("feature"); err == nil {
		t.Fatalf("push succeeded; want refused via $HOME/.pogo/bin\n%s", out)
	}
}

// TestScannerSetupErrorRefuses: exit 2 (word list unreadable, bad range) must
// refuse, not pass.
func TestScannerSetupErrorRefuses(t *testing.T) {
	f := newFixture(t, true)
	if err := os.WriteFile(f.setupErr, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.git(f.work, "checkout", "-q", "-b", "feature")
	f.commit("a.txt", "clean\n", "add a")
	if out, err := f.push("feature"); err == nil {
		t.Fatalf("push succeeded despite a scanner setup error\n%s", out)
	}
}

// TestNoBaseRefuses: a new branch to a remote we have never fetched has no
// base to scan from; the hook must refuse rather than scan nothing.
func TestNoBaseRefuses(t *testing.T) {
	f := newFixture(t, true)
	other := filepath.Join(filepath.Dir(f.bare), "other.git")
	f.git(f.work, "init", "-q", "--bare", other)
	f.git(f.work, "remote", "add", "other", other)
	out, err := f.run(f.work, "-c", "core.hooksPath="+f.hooks, "push", "other", "main")
	if err == nil {
		t.Fatalf("push with no base succeeded; want refused\n%s", out)
	}
	if !strings.Contains(out, "cannot find a base") {
		t.Errorf("refusal does not name the missing base:\n%s", out)
	}
}

// TestDeletionPasses: deleting a remote branch pushes no commits.
func TestDeletionPasses(t *testing.T) {
	f := newFixture(t, true)
	f.git(f.work, "checkout", "-q", "-b", "feature")
	f.commit("a.txt", "clean\n", "old "+token)
	f.git(f.work, "push", "-q", "--no-verify", "origin", "feature")
	if out, err := f.push(":feature"); err != nil {
		t.Fatalf("deletion refused: %v\n%s", err, out)
	}
	if f.remoteHas("refs/heads/feature") {
		t.Fatal("remote still has the deleted branch")
	}
}
