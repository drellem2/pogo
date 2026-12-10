package pi_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/pi"
)

func TestProviderDeclaresArgvReceiptHook(t *testing.T) {
	if pi.Provider.SubmitReceiptArgs == nil {
		t.Fatal("pi.Provider must declare SubmitReceiptArgs (drellem2/pogo#294)")
	}
	if pi.Provider.SubmitReceiptHook != nil {
		t.Fatal("pi must not install a hook into the agent's working directory")
	}
}

func TestRenderExtensionBakesTheHookArgv(t *testing.T) {
	argv := []string{"/opt/pogo dir/pogo", "hook", "prompt-submit"}
	src, err := pi.RenderExtension(argv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(src, "__POGO_HOOK_ARGV__") {
		t.Fatal("placeholder left in the rendered extension")
	}
	enc, _ := json.Marshal(argv)
	if !strings.Contains(src, "const HOOK_ARGV: string[] = "+string(enc)+";") {
		t.Fatalf("rendered extension does not carry the hook argv %s", enc)
	}
	for _, want := range []string{`pi.on("input"`, `pi.on("session_start"`, `".loaded"`, "POGO_SUBMIT_RECEIPT"} {
		if !strings.Contains(src, want) {
			t.Errorf("rendered extension lacks %s", want)
		}
	}
	if _, err := pi.RenderExtension(nil); err == nil {
		t.Error("an empty hook argv must be refused")
	}
}

// fakePi writes a stand-in pi that appends one line to a counter file per run
// and then either writes the preflight probe (loads=true, as a pi that loaded
// the extension would) or fails the way pi 0.80.3 does on a broken extension.
func fakePi(t *testing.T, loads bool) (bin, counter string) {
	t.Helper()
	dir := t.TempDir()
	bin, counter = filepath.Join(dir, "pi"), filepath.Join(dir, "runs")
	body := "#!/bin/sh\necho run >> " + counter + "\n"
	if loads {
		body += "[ -n \"$" + pi.ProbeEnv + "\" ] && echo ok > \"$" + pi.ProbeEnv + "\"\nexit 0\n"
	} else {
		body += "echo 'Error: Failed to load extension' >&2\nexit 1\n"
	}
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, counter
}

// generousPreflightBound lifts the preflight bound for a test that is not
// about the bound (mg-a7ca9). The production 5s bound is a wall-clock limit on
// a forked shell script; under a cold full ./build.sh (load ~4.5, a fresh
// script's first exec assessed by the OS) the stand-ins below were killed by
// it, and the tests failed with "timed out: true" on a correct tree. Only
// TestPreflightTimeoutIsNotCachedForGood exercises the bound, and it sets its
// own.
func generousPreflightBound(t *testing.T) {
	t.Helper()
	t.Cleanup(pi.SetPreflightTimeoutsForTest(2*time.Minute, time.Hour))
}

func runs(t *testing.T, counter string) int {
	t.Helper()
	data, err := os.ReadFile(counter)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "run")
}

func TestSubmitReceiptArgsWritesUnderPogoHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("POGO_HOME", home)
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()
	generousPreflightBound(t)
	bin, _ := fakePi(t, true)

	args, err := pi.SubmitReceiptArgs(bin, []string{"/bin/pogo", "hook", "prompt-submit"})
	if err != nil {
		t.Fatal(err)
	}
	path := pi.ExtensionPath()
	if len(args) != 2 || args[0] != "-e" || args[1] != path {
		t.Fatalf("args = %q, want [-e %s]", args, path)
	}
	if !strings.HasPrefix(path, home+string(filepath.Separator)) {
		t.Fatalf("extension %s is not under POGO_HOME %s", path, home)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `["/bin/pogo","hook","prompt-submit"]`) {
		t.Fatal("written extension does not carry the hook argv")
	}
	// Rewriting is safe and leaves no temp or probe files behind.
	if _, err := pi.SubmitReceiptArgs(bin, []string{"/new/pogo", "hook", "prompt-submit"}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(pi.ExtensionDir())
	if len(entries) != 1 {
		t.Fatalf("extension dir holds %d entries, want 1", len(entries))
	}
}

// TestPreflightFailureLeavesOffTheFlag: a pi that does not load the extension
// gets an error (so no -e, so it starts), and the error carries pi's stderr.
func TestPreflightFailureLeavesOffTheFlag(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()
	generousPreflightBound(t)
	bin, _ := fakePi(t, false)
	args, err := pi.SubmitReceiptArgs(bin, []string{"/bin/pogo", "hook", "prompt-submit"})
	if err == nil {
		t.Fatalf("a failed preflight returned args %q", args)
	}
	if !strings.Contains(err.Error(), "Failed to load extension") || !strings.Contains(err.Error(), "WITHOUT -e") {
		t.Fatalf("preflight error does not say what happened: %v", err)
	}
}

// TestPreflightIsCachedPerBinary: one run per (binary, extension) pair, and a
// changed binary (a pi upgrade) runs it again.
func TestPreflightIsCachedPerBinary(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()
	generousPreflightBound(t)
	bin, counter := fakePi(t, true)
	hook := []string{"/bin/pogo", "hook", "prompt-submit"}
	for i := 0; i < 3; i++ {
		if _, err := pi.SubmitReceiptArgs(bin, hook); err != nil {
			t.Fatal(err)
		}
	}
	if n := runs(t, counter); n != 1 {
		t.Fatalf("preflight ran %d times for one binary, want 1", n)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(bin, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := pi.SubmitReceiptArgs(bin, hook); err != nil {
		t.Fatal(err)
	}
	if n := runs(t, counter); n != 2 {
		t.Fatalf("a changed binary did not re-run the preflight (runs=%d)", n)
	}
}

func TestSubmitReceiptArgsHonoursTheConfigSwitch(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(false)
	defer pi.SetSubmitReceiptEnabled(true)
	if _, err := pi.SubmitReceiptArgs("pi", []string{"/bin/pogo"}); !errors.Is(err, pi.ErrReceiptHookDisabled) {
		t.Fatalf("disabled hook: got %v, want ErrReceiptHookDisabled", err)
	}
	if _, err := os.Stat(pi.ExtensionPath()); !os.IsNotExist(err) {
		t.Fatal("a disabled hook still wrote the extension")
	}
}

// TestExtensionGuardsItsFactory pins the guards that keep a drifted extension
// API from making pi exit at startup (PR #311 review round 1).
func TestExtensionGuardsItsFactory(t *testing.T) {
	src, err := pi.RenderExtension([]string{"/bin/pogo"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`typeof pi.on !== "function"`, "detached: true", "child.unref()", pi.ProbeEnv} {
		if !strings.Contains(src, want) {
			t.Errorf("extension lacks %s", want)
		}
	}
}

// TestPreflightTimeoutIsNotCachedForGood: a preflight cut off by its bound
// (a slow host, not a broken extension) is retried once its TTL passes, while
// within the TTL it is not re-run.
//
// Deterministic on a loaded host (the refinery gate failed an earlier version
// at load 6.5): runs are counted in-process rather than by the stand-in
// writing a file it may be killed before reaching, and expiry is forced
// through a seam rather than raced against a wall-clock TTL. The only real
// timing left is the bound firing, and the stand-in sleeps far past it.
func TestPreflightTimeoutIsNotCachedForGood(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()
	defer pi.SetPreflightTimeoutsForTest(300*time.Millisecond, time.Hour)()
	bin := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hook := []string{"/bin/pogo", "hook", "prompt-submit"}
	start := pi.PreflightRunsForTest()

	if _, err := pi.SubmitReceiptArgs(bin, hook); err == nil || !strings.Contains(err.Error(), "timed out: true") {
		t.Fatalf("a hung preflight: got %v, want a timed-out refusal", err)
	}
	if _, err := pi.SubmitReceiptArgs(bin, hook); err == nil {
		t.Fatal("within the TTL the timed-out verdict should still refuse")
	}
	if n := pi.PreflightRunsForTest() - start; n != 1 {
		t.Fatalf("within the TTL the preflight ran %d times, want 1", n)
	}
	pi.ExpireTimedOutPreflightsForTest()
	_, _ = pi.SubmitReceiptArgs(bin, hook)
	if n := pi.PreflightRunsForTest() - start; n != 2 {
		t.Fatalf("after the TTL the preflight was not retried (runs=%d)", n)
	}
}

// gatedPi writes a stand-in pi that announces it started (by creating
// started), waits until the test creates release, and then loads the
// extension. The test, not a sleep, decides how long the run lasts, so "the
// run is still in progress" is a fact rather than a race against the clock
// (mg-a7ca9). If the test dies before releasing it, the preflight bound kills
// it.
func gatedPi(t *testing.T) (bin, started, release, counter string) {
	t.Helper()
	dir := t.TempDir()
	bin, started, release, counter = filepath.Join(dir, "pi"), filepath.Join(dir, "started"),
		filepath.Join(dir, "release"), filepath.Join(dir, "runs")
	body := "#!/bin/sh\necho run >> " + counter + "\ntouch " + started + "\n" +
		"while [ ! -e " + release + " ]; do sleep 0.05; done\n" +
		"[ -n \"$" + pi.ProbeEnv + "\" ] && echo ok > \"$" + pi.ProbeEnv + "\"\nexit 0\n"
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, started, release, counter
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPreflightRunDoesNotBlockOtherKeys (mg-c8aa0): a preflight in progress
// must not hold up a caller whose verdict is already cached. The registry
// warms the cache outside its lock and then calls again UNDER the lock; if a
// run for some other pi binary held the cache lock for its duration, that
// locked call would wait on it and the registry would stall exactly as before.
func TestPreflightRunDoesNotBlockOtherKeys(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()
	generousPreflightBound(t)
	hook := []string{"/bin/pogo", "hook", "prompt-submit"}

	fast, _ := fakePi(t, true)
	if _, err := pi.SubmitReceiptArgs(fast, hook); err != nil {
		t.Fatal(err)
	}

	// The slow run cannot finish until release exists, and release is created
	// only after the cached call has returned. So a cached call that waited on
	// it would wait forever, and the 30s watchdog below is a failure bound,
	// not a timing assumption.
	slow, started, release, _ := gatedPi(t)
	slowDone := make(chan error, 1)
	go func() { _, err := pi.SubmitReceiptArgs(slow, hook); slowDone <- err }()
	waitForFile(t, started)

	cached := make(chan error, 1)
	go func() { _, err := pi.SubmitReceiptArgs(fast, hook); cached <- err }()
	select {
	case err := <-cached:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-slowDone:
		t.Fatalf("the slow preflight finished before it was released (err=%v)", err)
	case <-time.After(30 * time.Second):
		touch(t, release)
		t.Fatal("the cached call waited on another binary's preflight run")
	}
	touch(t, release)
	if err := <-slowDone; err != nil {
		t.Fatal(err)
	}
}

// TestConcurrentPreflightsOfOneKeyRunOnce: callers racing on an uncached key
// share one run rather than each starting pi.
func TestConcurrentPreflightsOfOneKeyRunOnce(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()
	generousPreflightBound(t)
	hook := []string{"/bin/pogo", "hook", "prompt-submit"}
	bin, started, release, counter := gatedPi(t)

	// The run is held open until every caller has had time to join it. A
	// caller that arrives after it finishes reads the cached verdict, so the
	// count is 1 either way; the pause only makes the shared-run path the one
	// exercised, and no wall-clock bound can fail the test.
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() { _, err := pi.SubmitReceiptArgs(bin, hook); errs <- err }()
	}
	waitForFile(t, started)
	time.Sleep(200 * time.Millisecond)
	touch(t, release)
	for i := 0; i < 4; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if n := runs(t, counter); n != 1 {
		t.Fatalf("4 concurrent callers ran the preflight %d times, want 1", n)
	}
}

// TestPreflightLoadsTheTextItIsKeyedOn: the verdict is cached under the
// extension text's hash, so the run must load THAT text, not whatever the
// shared ExtensionPath() holds by the time pi reads it (concurrent warm-ups
// rewrite it). The stand-in loads only if the file it was handed carries this
// call's hook argv and is not the shared path.
func TestPreflightLoadsTheTextItIsKeyedOn(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(true)
	pi.ResetPreflightCacheForTest()
	generousPreflightBound(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "pi")
	body := "#!/bin/sh\n[ \"$2\" = \"" + pi.ExtensionPath() + "\" ] && exit 0\n" +
		"grep -q /marker/pogo \"$2\" || exit 0\n" +
		"echo ok > \"$" + pi.ProbeEnv + "\"\n"
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := pi.SubmitReceiptArgs(bin, []string{"/marker/pogo", "hook", "prompt-submit"}); err != nil {
		t.Fatalf("the preflight did not load a private copy of its own text: %v", err)
	}
	// Positive control: text without the marker is refused by the stand-in.
	if _, err := pi.SubmitReceiptArgs(bin, []string{"/other/pogo", "hook", "prompt-submit"}); err == nil {
		t.Fatal("control: the stand-in loaded text without the marker, so the test proves nothing")
	}
}
