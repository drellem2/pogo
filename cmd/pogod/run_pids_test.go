package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestRunPidsStopsOnlyWhatItRecorded covers the cleanup that the upgrade boot
// test, scripts/upgrade-smoke.sh and scripts/test-e2e.sh share (mg-9827d), on
// processes with no daemon above them to stop them first.
func TestRunPidsStopsOnlyWhatItRecorded(t *testing.T) {
	dir := t.TempDir()
	mine, other := filepath.Join(dir, "mine.pids"), filepath.Join(dir, "other.pids")

	// Same command line in both "runs": that is what a name pattern confused.
	start := func(pidFile string) *exec.Cmd {
		cmd := exec.Command("bash", runPidsScript, "run", pidFile, "sleep", "300")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		if !waitForLog(t, pidFile, "\n", 30*time.Second) {
			t.Fatalf("nothing recorded in %s", pidFile)
		}
		return cmd
	}
	a, b := start(mine), start(other)

	// A pid whose start time differs now belongs to a process that is not ours.
	reused := fmt.Sprintf("%d Thu Jan  1 00:00:00 1970\n", b.Process.Pid)
	f, err := os.OpenFile(mine, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(reused); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	if out, err := exec.Command("bash", runPidsScript, "stop", mine).CombinedOutput(); err != nil {
		t.Fatalf("stop: %v\n%s", err, out)
	}

	exited := make(chan struct{})
	go func() { _ = a.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Errorf("recorded process %d still running after stop", a.Process.Pid)
	}
	if pidGoneWithin(b.Process.Pid, 300*time.Millisecond) || processExited(b) {
		t.Errorf("stop reached process %d, which this run did not start", b.Process.Pid)
	}
}

// processExited reports whether an unwaited child is a zombie, which kill(pid, 0)
// still reports as existing.
func processExited(cmd *exec.Cmd) bool {
	out, _ := exec.Command("ps", "-o", "stat=", "-p", fmt.Sprint(cmd.Process.Pid)).Output()
	return len(out) == 0 || out[0] == 'Z'
}
