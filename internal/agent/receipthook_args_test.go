package agent

// Tests for the argv-carried receipt hook (Provider.SubmitReceiptArgs), the
// shape pi's -e extension uses (drellem2/pogo#294). The real pi is exercised in
// internal/pi/receipt_e2e_test.go; these pin pogod's side against a stand-in
// harness, including the fallback when the hook never reports loading.

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// argsProvider is a provider whose "harness" is sh: the hook argv it returns,
// inserted after the binary, turns `sh` into `sh -c "echo ready; cat"`, an input loop that
// echoes what it reads and never writes a receipt or a loaded marker.
func argsProvider(installed *[]string) *Provider {
	return &Provider{
		ID:     "argsfake",
		Binary: "sh",
		Nudge:  DefaultNudgeProfile,
		SubmitReceiptArgs: func(binary string, hookArgv []string) ([]string, error) {
			if installed != nil {
				*installed = hookArgv
			}
			return []string{"-c", "echo ready; cat"}, nil
		},
	}
}

func spawnArgs(t *testing.T, p *Provider, name string, command []string) *Agent {
	t.Helper()
	reg, err := NewRegistry(shortSocketDir(t))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { reg.StopAll(2 * time.Second) })
	reg.RegisterProvider(p)
	reg.SetDefaultProvider(p.ID)
	a, err := reg.Spawn(SpawnRequest{Name: name, Type: TypePolecat, Command: command, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	return a
}

// TestSpawnInsertsArgvHookAfterTheBinary: the hook's argv goes directly after
// the harness binary, the hook command is the resolved pogo binary, and the
// receipt has NO signal until the loaded marker exists.
func TestSpawnInsertsArgvHookAfterTheBinary(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	bin := fakePogoBinary(t)

	var hookArgv []string
	a := spawnArgs(t, argsProvider(&hookArgv), "argv", []string{"sh"})

	if want := []string{bin, "hook", "prompt-submit"}; !reflect.DeepEqual(hookArgv, want) {
		t.Errorf("hook argv = %q, want %q", hookArgv, want)
	}
	if want := []string{"sh", "-c", "echo ready; cat"}; !reflect.DeepEqual(a.Command, want) {
		t.Errorf("command = %q, want %q", a.Command, want)
	}
	if a.ReceiptFile() != SubmitReceiptPath("argv") {
		t.Errorf("receipt file = %q, want %q", a.ReceiptFile(), SubmitReceiptPath("argv"))
	}
	if a.HasReceiptSignal() {
		t.Fatal("an argv-carried hook must have no receipt signal before it reports loading")
	}

	// The harness proves the hook loaded; now the receipt counts.
	if err := os.WriteFile(SubmitReceiptLoadedPath("argv"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !a.HasReceiptSignal() {
		t.Fatal("receipt signal still off after the loaded marker appeared")
	}
	// Latched: removing the marker later does not switch confirm mode off
	// mid-session.
	os.Remove(SubmitReceiptLoadedPath("argv"))
	if !a.HasReceiptSignal() {
		t.Fatal("receipt signal must stay on once the hook was seen to load")
	}
}

// TestArgvHookNotLoadedFallsBackToWaitIdle is the fallback the GO requires: the
// extension never loads (old pi, API drift), so a confirm-mode nudge is
// delivered with wait-idle, exactly as before the hook existed, and is not
// escalated (no bare return, no resend) against a receipt that cannot move.
func TestArgvHookNotLoadedFallsBackToWaitIdle(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	fakePogoBinary(t)
	a := spawnArgs(t, argsProvider(nil), "unloaded", []string{"sh"})

	if err := a.NudgeWithMode("hello-fallback", NudgeConfirm, 10*time.Second); err != nil {
		t.Fatalf("confirm nudge with an unloaded hook should fall back to wait-idle and succeed: %v", err)
	}
	// cat echoes each line it reads; a single delivery shows the message once
	// as typed and once echoed. An escalation would add a resend.
	time.Sleep(3 * time.Second)
	out := string(StripANSI(a.RecentOutput(64 * 1024)))
	if n := strings.Count(out, "hello-fallback"); n > 2 {
		t.Fatalf("message appeared %d times; the fallback escalated:\n%s", n, out)
	}
}

// TestArgvHookLoadedEscalatesWithoutReceipt is the control for the fallback
// test: with the marker present the same agent IS judged by its receipt, and
// since cat writes none the confirm path refuses. Without this, the fallback
// test would pass even if the receipt signal were never consulted.
func TestArgvHookLoadedEscalatesWithoutReceipt(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	fakePogoBinary(t)
	a := spawnArgs(t, argsProvider(nil), "loaded", []string{"sh"})
	if err := os.WriteFile(SubmitReceiptLoadedPath("loaded"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitIdleFor(a, 3*time.Second)
	err := a.NudgeWithMode("hello-loaded", NudgeConfirm, 5*time.Second)
	if !errors.Is(err, ErrNudgeUnconfirmed) {
		t.Fatalf("confirm nudge with a loaded hook and no receipt: got %v, want ErrNudgeUnconfirmed", err)
	}
}

func waitIdleFor(a *Agent, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) && !a.IsIdle(a.nudge.IdleThreshold) {
		time.Sleep(50 * time.Millisecond)
	}
}

// TestArgvHookRefusedForAWrapperCommand: a command that does not run the
// harness binary directly has nowhere to put the flag. No guess, no receipt,
// the command untouched.
func TestArgvHookRefusedForAWrapperCommand(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	fakePogoBinary(t)
	called := false
	p := argsProvider(nil)
	p.SubmitReceiptArgs = func(string, []string) ([]string, error) { called = true; return []string{"-c", "echo ready; cat"}, nil }

	got := installReceiptHook(p, "wrapped", t.TempDir(), []string{"env", "sh"})
	if got.file != "" || got.loaded != "" {
		t.Fatalf("wrapper command got a receipt: %+v", got)
	}
	if called {
		t.Fatal("the provider was asked to install a hook the command cannot carry")
	}
	if want := []string{"env", "sh"}; !reflect.DeepEqual(got.command, want) {
		t.Fatalf("command changed to %q", got.command)
	}
}

// TestArgvHookInstallErrorYieldsNoSignal: the config switch (and any other
// install failure) surfaces as an error, which must mean "no receipt", with
// the command left without the flag.
func TestArgvHookInstallErrorYieldsNoSignal(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	fakePogoBinary(t)
	p := argsProvider(nil)
	p.SubmitReceiptArgs = func(string, []string) ([]string, error) { return nil, errors.New("disabled") }
	got := installReceiptHook(p, "off", t.TempDir(), []string{"sh"})
	if got.file != "" || !reflect.DeepEqual(got.command, []string{"sh"}) {
		t.Fatalf("failed install: %+v", got)
	}
}

// TestSettingsHookWinsOverArgs: when a provider declares both, the
// working-directory hook is used and the command is not touched.
func TestSettingsHookWinsOverArgs(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	fakePogoBinary(t)
	p := argsProvider(nil)
	p.SubmitReceiptHook = func(dir, cmd string) error { return nil }
	got := installReceiptHook(p, "both", t.TempDir(), []string{"sh"})
	if got.file == "" || got.loaded != "" || !reflect.DeepEqual(got.command, []string{"sh"}) {
		t.Fatalf("both hooks: %+v", got)
	}
}

func TestInsertHookArgsIsIdempotent(t *testing.T) {
	args := []string{"-e", "/x/ext.ts"}
	once := insertHookArgs([]string{"pi", "--approve"}, args)
	if want := []string{"pi", "-e", "/x/ext.ts", "--approve"}; !reflect.DeepEqual(once, want) {
		t.Fatalf("insert = %q, want %q", once, want)
	}
	// A restart re-execs the command its spawn built; the flag is not doubled.
	if twice := insertHookArgs(once, args); !reflect.DeepEqual(twice, once) {
		t.Fatalf("re-insert = %q, want unchanged %q", twice, once)
	}
	if got := insertHookArgs([]string{"pi", "-e", "/x/ext.ts"}, args); len(got) != 3 {
		t.Fatalf("exact-length command re-insert = %q", got)
	}
	in := []string{"pi"}
	_ = insertHookArgs(in, args)
	if len(in) != 1 {
		t.Fatal("insertHookArgs mutated its input")
	}
}

// TestResetReceiptRemovesTheLoadedMarker: a marker from the previous process
// must not vouch for a hook the new process may never load.
func TestResetReceiptRemovesTheLoadedMarker(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	path := SubmitReceiptPath("reset")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, SubmitReceiptLoadedPath("reset")} {
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := ResetReceipt(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(SubmitReceiptLoadedPath("reset")); !os.IsNotExist(err) {
		t.Fatalf("loaded marker survived reset: %v", err)
	}
}
