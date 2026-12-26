package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestUpgradeBoot_AutoStartsCoordinatorAsMayor boots the real pogod binary
// against a genuine v0.3.0-era config.toml — [agents] present, coordinator and
// worker keys absent, autostart on (the shipped default) — and asserts the FIRST
// boot of the flipped build auto-starts the coordinator as "mayor".
//
// This is the regression the unit tests could not see (mg-bc47). The migration
// guard was always correct in isolation; the bug was that both binaries pushed
// role names resolved from the live Default* consts into process-wide state
// before running it. On boot 1 pogod therefore auto-started an agent literally
// named "ringmaster", armed the stall watcher on "ringmaster", and addressed
// refinery coordinator mail to a "ringmaster" mailbox nobody read — while
// writing coordinator = "mayor" into config.toml in the same second. Boot 2
// self-healed off the pinned config, stranding boot 1's coordinator as a stray
// agent with an orphaned mailbox.
//
// It runs the binary rather than main()'s pieces because the defect lived purely
// in statement order inside main().
func TestUpgradeBoot_AutoStartsCoordinatorAsMayor(t *testing.T) {
	run := startUpgradeBoot(t, buildUpgradePogod(t))
	run.waitAutoStarted(t)
	run.stop()

	logPath, cfgPath := run.logPath, run.cfgPath
	logs := readFile(t, logPath)

	// Bare literals throughout: comparing against config.DefaultCoordinator
	// would make this test follow a future default flip instead of catching it.
	if strings.Contains(logs, "auto-started ringmaster") {
		t.Errorf("boot 1 auto-started a coordinator named 'ringmaster' on an install pinned to 'mayor'"+
			" — role names resolved before the pin\n--- log ---\n%s", logs)
	}
	if !strings.Contains(logs, "auto-started mayor") {
		t.Errorf("boot 1 did not auto-start the coordinator as 'mayor'\n--- log ---\n%s", logs)
	}
	if strings.Contains(logs, "stall watcher enabled (agent=ringmaster") {
		t.Errorf("boot 1 armed the stall watcher on 'ringmaster' while pinning 'mayor'\n--- log ---\n%s", logs)
	}

	pinned := readFile(t, cfgPath)
	if !strings.Contains(pinned, `coordinator = "mayor"`) {
		t.Errorf("boot 1 did not pin coordinator = \"mayor\":\n%s", pinned)
	}
	if !strings.Contains(pinned, `worker = "polecat"`) {
		t.Errorf("boot 1 did not pin worker = \"polecat\":\n%s", pinned)
	}
}

// TestUpgradeBoot_StopLeavesAnotherRunsAgents runs two copies of the boot above
// at once and stops one: the other's agent must live. The cleanup used to be a
// `pkill -f` on an agent command that was the same in every run, so two
// `go test ./...` on one machine stopped each other's agents (mg-9827d).
func TestUpgradeBoot_StopLeavesAnotherRunsAgents(t *testing.T) {
	bin := buildUpgradePogod(t)
	first, second := startUpgradeBoot(t, bin), startUpgradeBoot(t, bin)
	first.waitAutoStarted(t)
	second.waitAutoStarted(t)
	firstAgent, secondAgent := first.agentPid(t), second.agentPid(t)

	first.stop()

	if !pidGoneWithin(firstAgent, 5*time.Second) {
		t.Errorf("the stopped run left its own agent (pid %d) running", firstAgent)
	}
	// Signals are delivered asynchronously, so give a wrong one time to land.
	if pidGoneWithin(secondAgent, time.Second) {
		t.Errorf("stopping one run also stopped the other run's agent (pid %d)", secondAgent)
	}
}

// upgradeBoot is one sandboxed pogod booted on a v0.3.0-era config.
type upgradeBoot struct {
	home    string // the sandboxed $HOME
	cmd     *exec.Cmd
	logPath string
	cfgPath string
	// agentPids is where each agent this pogod starts notes its own pid
	// (scripts/lib/run-pids.sh). stop signals those pids and nothing else.
	agentPids string
	stopOnce  sync.Once
}

// runPidsScript is relative to this package, where `go test` runs.
const runPidsScript = "../../scripts/lib/run-pids.sh"

func buildUpgradePogod(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("boots a real pogod; skipped under -short")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "pogod-under-test")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("building pogod: %v\n%s", err, out)
	}
	return bin
}

// startUpgradeBoot boots bin in a fresh sandbox. Each prep runs just before the
// daemon starts, to change what it boots on.
func startUpgradeBoot(t *testing.T, bin string, prep ...func(b *upgradeBoot)) *upgradeBoot {
	t.Helper()
	sb := t.TempDir()
	state := filepath.Join(sb, "state")
	ws := filepath.Join(sb, "ws")
	for _, d := range []string{state, ws, filepath.Join(sb, ".config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runPids, err := filepath.Abs(runPidsScript)
	if err != nil {
		t.Fatal(err)
	}
	b := &upgradeBoot{
		home:      sb,
		logPath:   filepath.Join(sb, "pogod.log"),
		cfgPath:   filepath.Join(state, "config.toml"),
		agentPids: filepath.Join(sb, "agent.pids"),
	}

	// The config a v0.3.0 install carries: role keys never existed there.
	cfgBody := fmt.Sprintf("[agents]\nautostart = true\ncommand = %q\n",
		fmt.Sprintf("%s run %s sleep 3600", runPids, b.agentPids))
	if err := os.WriteFile(b.cfgPath, []byte(cfgBody), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, p := range prep {
		p(b)
	}

	logFile, err := os.Create(b.logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close() // the daemon holds its own copy

	// Sandbox every state path so the live daemon on :10000 is untouched: HOME,
	// XDG_CONFIG_HOME and POGO_HOME are redirected and the port is private.
	b.cmd = exec.Command(bin, "-port", strconv.Itoa(freePort(t)))
	b.cmd.Dir = ws
	b.cmd.Stdout = logFile
	b.cmd.Stderr = logFile
	b.cmd.Env = append(os.Environ(),
		"HOME="+sb,
		"XDG_CONFIG_HOME="+filepath.Join(sb, ".config"),
		"POGO_HOME="+state,
		"MG_ROOT="+filepath.Join(sb, ".macguffin"),
	)
	if err := b.cmd.Start(); err != nil {
		t.Fatalf("starting pogod: %v", err)
	}
	t.Cleanup(b.stop)
	return b
}

// stop ends this run's pogod, then any agent of this run it did not reap.
func (b *upgradeBoot) stop() {
	b.stopOnce.Do(func() {
		_ = b.cmd.Process.Signal(syscall.SIGTERM)
		_, _ = b.cmd.Process.Wait()
		_ = exec.Command("bash", runPidsScript, "stop", b.agentPids).Run()
	})
}

// waitAutoStarted waits for the auto-start sweep to report. Reading the log as
// it grows keeps the test bounded even if the sweep never runs.
func (b *upgradeBoot) waitAutoStarted(t *testing.T) {
	t.Helper()
	if !waitForLog(t, b.logPath, "pogod: auto-started ", 60*time.Second) {
		t.Fatalf("pogod never auto-started an agent within the timeout\n--- log ---\n%s", readFile(t, b.logPath))
	}
}

// agentPid returns the pid the run's first agent noted.
func (b *upgradeBoot) agentPid(t *testing.T) int {
	t.Helper()
	if !waitForLog(t, b.agentPids, "\n", 30*time.Second) {
		t.Fatalf("no agent noted its pid in %s\n--- log ---\n%s", b.agentPids, readFile(t, b.logPath))
	}
	pid, err := strconv.Atoi(strings.Fields(readFile(t, b.agentPids))[0])
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// pidGoneWithin reports whether pid stops existing before the timeout.
func pidGoneWithin(pid int, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return true
		}
	}
	return false
}

// freePort returns a port that was free a moment ago. The listener is closed
// before pogod binds, so this races in principle; in practice the window is a
// few microseconds and the alternative (passing a listener down) would mean
// reworking pogod's flag surface for a test.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// waitForLog polls path until it contains want, or the deadline passes.
func waitForLog(t *testing.T, path, want string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), want) {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}
