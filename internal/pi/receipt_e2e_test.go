package pi_test

// Live calibration of the pi submission-receipt extension (drellem2/pogo#294).
//
// TestPiSubmitReceiptLive drives a real `pi` through agent.Registry with the
// real pi.Provider, so the -e extension is written under POGO_HOME, loaded by
// pi, and fires `pogo hook prompt-submit` from this tree's own pogo binary. It
// answers the questions the GO set as acceptance:
//
//   - does the extension load, and does pogod see it load (the marker)?
//   - does an idle-time nudge produce a receipt, so confirm mode is confirmed?
//   - does a MID-TURN submission (Enter = steer, Alt+Enter = followUp) fire
//     `input` at submit time, or only when pi later drains its queue?
//
// The model is a local mock (no API key, no tokens) that can hold a turn open
// by streaming slowly, which is what makes "mid-turn" observable. The measured
// result is recorded in docs/investigations/pi-submit-receipt-2026-12-02.md.
//
// Same gate as the other pi e2e tests:
//
//	POGO_PI_E2E=1 go test ./internal/pi/ -run TestPiSubmitReceiptLive -v

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/agenttest"
	"github.com/drellem2/pogo/internal/pi"
	"github.com/drellem2/pogo/internal/providers"
)

// slowMock is an OpenAI-compatible completion endpoint whose reply can be
// stretched over a configurable duration, holding pi mid-turn.
type slowMock struct {
	mu        sync.Mutex
	reqs      []string
	slow      atomic.Int64 // nanoseconds to stream the next reply over
	streaming atomic.Bool  // a stretched reply is being streamed right now
	start     chan struct{}
}

func (m *slowMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buf := new(strings.Builder)
	b := make([]byte, 4096)
	for {
		n, err := r.Body.Read(b)
		buf.Write(b[:n])
		if err != nil {
			break
		}
	}
	m.mu.Lock()
	m.reqs = append(m.reqs, buf.String())
	m.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	fl, _ := w.(http.Flusher)
	chunk := func(s string) {
		fmt.Fprintf(w, "data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"mock-1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q},\"finish_reason\":null}]}\n\n", s)
		if fl != nil {
			fl.Flush()
		}
	}
	if d := time.Duration(m.slow.Swap(0)); d > 0 {
		select {
		case m.start <- struct{}{}:
		default:
		}
		m.streaming.Store(true)
		end := time.Now().Add(d)
		for i := 0; time.Now().Before(end); i++ {
			chunk(fmt.Sprintf("working %d ", i))
			time.Sleep(200 * time.Millisecond)
		}
		m.streaming.Store(false)
	}
	chunk("PONG")
	fmt.Fprint(w, "data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"mock-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":1,\"total_tokens\":11}}\n\ndata: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
}

func (m *slowMock) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.reqs)
}

// buildPogoNextToTestBinary builds this tree's pogo where the receipt
// installer looks first (the sibling of the running executable), so the hook
// the extension runs is the one under test, never an older install on PATH.
func buildPogoNextToTestBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("os.Executable: %v", err)
	}
	out := filepath.Join(filepath.Dir(exe), "pogo")
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	cmd := exec.Command("go", "build", "-o", out, "./cmd/pogo")
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build pogo: %v\n%s", err, b)
	}
	t.Cleanup(func() { os.Remove(out) })
	return out
}

func receipts(t *testing.T, a *agent.Agent) int {
	t.Helper()
	n, err := agent.CountSubmits(a.ReceiptFile())
	if err != nil {
		t.Fatalf("CountSubmits: %v", err)
	}
	return n
}

// awaitReceipt polls until the receipt count exceeds before, returning how
// long it took, or -1 on timeout.
func awaitReceipt(t *testing.T, a *agent.Agent, before int, timeout time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < timeout {
		if receipts(t, a) > before {
			return time.Since(start)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return -1
}

func TestPiSubmitReceiptLive(t *testing.T) {
	if os.Getenv("POGO_PI_E2E") != "1" {
		t.Skip("set POGO_PI_E2E=1 to run the live pi receipt calibration")
	}
	if _, err := exec.LookPath("pi"); err != nil {
		t.Skip("pi binary not on PATH")
	}
	buildPogoNextToTestBinary(t)
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)

	mock := &slowMock{start: make(chan struct{}, 1)}
	srv := httptest.NewServer(mock)
	defer srv.Close()

	base := t.TempDir()
	workDir := filepath.Join(base, "worktree")
	agentDir := filepath.Join(base, "pi-agent")
	for _, d := range []string{workDir, agentDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	models := fmt.Sprintf(`{"providers":{"mock":{"baseUrl":%q,"api":"openai-completions","apiKey":"mock","models":[{"id":"mock-1","name":"Mock 1","contextWindow":128000,"maxTokens":16000}]}}}`,
		srv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	promptFile := filepath.Join(base, "prompt.md")
	if err := os.WriteFile(promptFile, []byte("You are a test agent. Reply briefly.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	provider, ok := providers.Resolve("pi")
	if !ok {
		t.Fatal("providers.Resolve(pi) failed")
	}
	reg, err := agent.NewRegistry(agenttest.SocketDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range providers.All() {
		reg.RegisterProvider(p)
	}
	reg.SetCommandConfig(polecatPiConfig{})
	reg.SetDefaultProvider("claude")
	defer reg.StopAll(5 * time.Second)

	cmd, err := agent.ExpandCommand(provider.CommandTemplate, agent.CommandTemplateVars{
		PromptFile: promptFile, AgentName: "rcpt", AgentType: string(agent.TypePolecat), WorkDir: workDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd = append(cmd, "--provider", "mock", "--model", "mock-1", "--no-session")

	const task = "Reply with exactly the word PONG"
	a, err := reg.Spawn(agent.SpawnRequest{
		Name: "rcpt", Type: agent.TypePolecat, Command: cmd, PromptFile: promptFile,
		Dir: workDir, Env: []string{"PI_CODING_AGENT_DIR=" + agentDir}, InitialNudge: task,
	})
	if err != nil {
		t.Fatal(err)
	}

	// The -e flag rides right after the binary, pointing into POGO_HOME.
	if len(a.Command) < 3 || a.Command[1] != pi.ExtensionFlag || a.Command[2] != pi.ExtensionPath() {
		t.Fatalf("command does not load the receipt extension: %q", a.Command)
	}
	if !strings.HasPrefix(pi.ExtensionPath(), os.Getenv("POGO_HOME")) {
		t.Fatalf("extension %s is not under POGO_HOME", pi.ExtensionPath())
	}
	if _, err := os.Stat(filepath.Join(workDir, ".pi")); err == nil {
		t.Fatal("pogod wrote a .pi directory into the agent's working directory")
	}
	if a.ReceiptFile() == "" {
		t.Fatal("no receipt file for a pi spawn")
	}

	// Startup check: the marker appears, and only then is there a signal.
	if !waitCond(60*time.Second, a.HasReceiptSignal) {
		t.Fatalf("extension never reported loading (no %s):\n%s",
			agent.SubmitReceiptLoadedPath("rcpt"), outputTail(a, 2000))
	}
	t.Logf("CALIBRATION: extension loaded; marker present")

	// The argv-delivered initial task: does it pass through `input`?
	if !waitFor(t, a, 30*time.Second, "PONG") {
		t.Fatalf("initial turn never completed:\n%s", outputTail(a, 2000))
	}
	time.Sleep(time.Second)
	t.Logf("CALIBRATION: argv initial prompt produced %d receipt(s)", receipts(t, a))

	// Idle-time confirm: the whole point of the hook.
	waitSettled(a)
	before := receipts(t, a)
	if err := a.NudgeWithMode("Reply with exactly the word PONG again", agent.NudgeConfirm, 30*time.Second); err != nil {
		t.Fatalf("confirm nudge to an idle pi: %v\n%s", err, outputTail(a, 2000))
	}
	if got := receipts(t, a); got != before+1 {
		t.Fatalf("idle confirm: receipts %d -> %d, want exactly +1", before, got)
	}
	recs, _ := agent.ReadSubmits(a.ReceiptFile())
	if last := recs[len(recs)-1]; !last.HasContent || !strings.Contains(last.Head, "PONG again") {
		t.Fatalf("idle receipt does not carry the submitted text: %+v", last)
	}
	t.Logf("CALIBRATION: idle-time confirm nudge confirmed by receipt (%d -> %d)", before, before+1)

	// Mid-turn: hold a turn open, then submit with Enter (steer) and with
	// Alt+Enter (followUp), and time the receipt against the submit.
	for _, tc := range []struct{ name, submit string }{
		{"steer (Enter)", "\r"},
		{"followUp (Alt+Enter)", "\x1b\r"},
	} {
		waitSettled(a)
		mock.slow.Store(int64(12 * time.Second))
		if err := a.Nudge("Start a long reply"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-mock.start:
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: the long turn never reached the model", tc.name)
		}
		time.Sleep(1500 * time.Millisecond)
		if !a.MidTurn() {
			t.Logf("%s: warning: MidTurn() false while the mock is streaming", tc.name)
		}
		before := receipts(t, a)
		probe := "MIDTURNPROBE " + tc.name
		if err := a.SendRaw(probe); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		submitted := time.Now()
		if err := a.SendRaw(tc.submit); err != nil {
			t.Fatal(err)
		}
		reqsAtSubmit := mock.count()
		lat := awaitReceipt(t, a, before, 5*time.Second)
		stillStreaming, reqsAtReceipt := mock.streaming.Load(), mock.count()
		if lat >= 0 {
			// The receipt is a submit-time one only if the turn was still open
			// and pi had not yet sent the queued message to the model.
			if !stillStreaming || reqsAtReceipt != reqsAtSubmit {
				t.Fatalf("%s: receipt after %s but the turn was not provably open "+
					"(streaming=%v, model requests %d -> %d)", tc.name, lat, stillStreaming,
					reqsAtSubmit, reqsAtReceipt)
			}
			t.Logf("CALIBRATION: mid-turn %s fired `input` at submit time: receipt after %s, model still streaming the open turn, queued message not yet sent to the model",
				tc.name, lat.Round(time.Millisecond))
		} else {
			later := awaitReceipt(t, a, before, 40*time.Second)
			if later >= 0 {
				t.Logf("CALIBRATION: mid-turn %s did NOT fire `input` at submit time; receipt only %s after submit (when pi drained its queue)",
					tc.name, (time.Since(submitted)).Round(time.Millisecond))
			} else {
				t.Logf("CALIBRATION: mid-turn %s produced no receipt at all within 45s", tc.name)
			}
		}
		// Let the turn and any queued message finish before the next case.
		if !waitCond(60*time.Second, func() bool { return !a.MidTurn() }) {
			t.Fatalf("%s: pi never settled", tc.name)
		}
	}

	// The pogod path end to end: a confirm-mode nudge into a working pi. Before
	// the hook this degraded to wait-idle, which refuses a busy agent outright.
	waitSettled(a)
	mock.slow.Store(int64(12 * time.Second))
	if err := a.Nudge("Start a long reply"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-mock.start:
	case <-time.After(30 * time.Second):
		t.Fatal("confirm case: the long turn never reached the model")
	}
	time.Sleep(1500 * time.Millisecond)
	before = receipts(t, a)
	if err := a.NudgeWithMode("MIDTURNPROBE confirm", agent.NudgeConfirm, 30*time.Second); err != nil {
		t.Fatalf("confirm nudge to a working pi: %v", err)
	}
	if !mock.streaming.Load() {
		t.Fatal("confirm case: the turn ended before the nudge was confirmed; the case proves nothing")
	}
	t.Logf("CALIBRATION: confirm-mode nudge into a working pi confirmed mid-turn (receipts %d -> %d)",
		before, receipts(t, a))
}

func waitCond(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// waitSettled waits for a quiet PTY so the next nudge starts from idle.
func waitSettled(a *agent.Agent) {
	waitCond(30*time.Second, func() bool { return a.IsIdle(2500 * time.Millisecond) })
}

// livePi is the shared setup for the live fallback tests: a mock model, an
// isolated pi agent dir, and a registry wired as pogod wires it.
type livePi struct {
	reg        *agent.Registry
	cmd        []string
	env        []string
	workDir    string
	promptFile string
	agentDir   string
	mock       *slowMock
}

func newLivePi(t *testing.T) *livePi {
	t.Helper()
	if os.Getenv("POGO_PI_E2E") != "1" {
		t.Skip("set POGO_PI_E2E=1 to run the live pi receipt tests")
	}
	if _, err := exec.LookPath("pi"); err != nil {
		t.Skip("pi binary not on PATH")
	}
	buildPogoNextToTestBinary(t)
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()

	mock := &slowMock{start: make(chan struct{}, 1)}
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)

	base := t.TempDir()
	l := &livePi{mock: mock, workDir: filepath.Join(base, "worktree"), agentDir: filepath.Join(base, "pi-agent")}
	for _, d := range []string{l.workDir, l.agentDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	models := fmt.Sprintf(`{"providers":{"mock":{"baseUrl":%q,"api":"openai-completions","apiKey":"mock","models":[{"id":"mock-1","name":"Mock 1","contextWindow":128000,"maxTokens":16000}]}}}`,
		srv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(l.agentDir, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	l.promptFile = filepath.Join(base, "prompt.md")
	if err := os.WriteFile(l.promptFile, []byte("You are a test agent. Reply briefly.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l.env = []string{"PI_CODING_AGENT_DIR=" + l.agentDir}

	reg, err := agent.NewRegistry(agenttest.SocketDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range providers.All() {
		reg.RegisterProvider(p)
	}
	reg.SetCommandConfig(polecatPiConfig{})
	reg.SetDefaultProvider("claude")
	t.Cleanup(func() { reg.StopAll(5 * time.Second) })
	l.reg = reg

	provider, _ := providers.Resolve("pi")
	cmd, err := agent.ExpandCommand(provider.CommandTemplate, agent.CommandTemplateVars{
		PromptFile: l.promptFile, AgentName: "fb", AgentType: string(agent.TypePolecat), WorkDir: l.workDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	l.cmd = append(cmd, "--provider", "mock", "--model", "mock-1", "--no-session")
	return l
}

// startsAndStays runs a bare pi with the given -e file under a PTY (through
// the registry, as a plain command with no provider hooks) and reports whether
// it is still running after d.
func (l *livePi) startsAndStays(t *testing.T, name, ext string, d time.Duration) bool {
	t.Helper()
	cmd := append([]string{"pi", "-e", ext}, l.cmd[1:]...)
	a, err := l.reg.Spawn(agent.SpawnRequest{
		Name: name, Type: agent.TypePolecat, Command: append([]string{"env"}, cmd...),
		PromptFile: l.promptFile, Dir: l.workDir, Env: l.env,
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(d)
	alive := syscallAlive(a.PID)
	if !alive {
		t.Logf("%s exited; output tail:\n%s", name, outputTail(a, 800))
	}
	return alive
}

func syscallAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscallZero) == nil
}

// TestPiExtensionGuardLive: the shipped extension, handed a drifted pi API by a
// real pi, does not throw, so pi starts. The control (an unguarded throw) shows
// the instrument can tell: pi 0.80.3 exits when an extension factory throws.
func TestPiExtensionGuardLive(t *testing.T) {
	l := newLivePi(t)
	dir := t.TempDir()
	src, err := pi.RenderExtension([]string{"/nonexistent/pogo", "hook", "prompt-submit"})
	if err != nil {
		t.Fatal(err)
	}
	shipped := filepath.Join(dir, "shipped.ts")
	if err := os.WriteFile(shipped, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// Three kinds of drift: no on(), on() not a function, and an API object
	// whose every property access throws.
	drifted := filepath.Join(dir, "drifted.ts")
	if err := os.WriteFile(drifted, []byte(`import ext from "./shipped.ts";
export default function (_pi: any) {
	ext({});
	ext({ on: 42 });
	ext(new Proxy({}, { get() { throw new Error("drifted API"); } }));
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(dir, "control.ts")
	if err := os.WriteFile(control, []byte(`export default function (pi: any) { pi.nonexistent_on("input", () => {}); }
`), 0o644); err != nil {
		t.Fatal(err)
	}

	if l.startsAndStays(t, "control", control, 8*time.Second) {
		t.Fatal("control: pi kept running with an extension that throws on load; " +
			"this pi no longer exits on a failed extension, so this test proves nothing")
	}
	t.Log("CALIBRATION: control — an unguarded throwing extension makes pi exit at startup")
	if !l.startsAndStays(t, "drifted", drifted, 8*time.Second) {
		t.Fatal("pi exited when the shipped extension was given a drifted API")
	}
	t.Log("CALIBRATION: the shipped extension, given three drifted APIs, did not throw; pi is running at 8s")
}

// TestPiBrokenExtensionFallsBackLive is the fallback the GO terms describe,
// against a real pi: the extension pogod would load is broken (here, a factory
// that throws, as an unguarded drifted extension would). The preflight catches
// it, the spawn leaves -e off, pi starts, and nudges use wait-idle.
func TestPiBrokenExtensionFallsBackLive(t *testing.T) {
	l := newLivePi(t)
	restore := pi.SetExtensionSourceForTest("const HOOK_ARGV: string[] = __POGO_HOOK_ARGV__;\n" +
		"export default function (pi: any) { pi.nonexistent_on(\"input\", () => {}); }\n")
	defer restore()

	a, err := l.reg.Spawn(agent.SpawnRequest{
		Name: "broken", Type: agent.TypePolecat, Command: l.cmd, PromptFile: l.promptFile,
		Dir: l.workDir, Env: l.env,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range a.Command {
		if arg == pi.ExtensionFlag {
			t.Fatalf("a broken extension was still put on the command: %q", a.Command)
		}
	}
	if a.ReceiptFile() != "" {
		t.Fatalf("a spawn whose extension failed its preflight has a receipt file %q", a.ReceiptFile())
	}
	time.Sleep(8 * time.Second)
	if !syscallAlive(a.PID) {
		t.Fatalf("pi exited with a broken receipt extension:\n%s", outputTail(a, 1500))
	}
	if a.HasReceiptSignal() {
		t.Fatal("receipt signal on for an agent with no extension")
	}
	waitSettled(a)
	before := l.mock.count()
	if err := a.NudgeWithMode("Reply with exactly the word PONG", agent.NudgeConfirm, 30*time.Second); err != nil {
		t.Fatalf("confirm nudge should degrade to wait-idle and deliver: %v\n%s", err, outputTail(a, 1500))
	}
	if !waitCond(30*time.Second, func() bool { return l.mock.count() > before }) {
		t.Fatalf("the wait-idle nudge never reached the model:\n%s", outputTail(a, 1500))
	}
	t.Log("CALIBRATION: broken extension -> preflight refused -e, pi started, confirm nudge delivered via wait-idle")
}
