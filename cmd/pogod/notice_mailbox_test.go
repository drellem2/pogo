package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests boot the real pogod against the real mg, because the fault was in
// what the two do together: mg refuses a name it has never seen, and pogod
// registered no box for its own notices (mg-d2342). The boot notice they wait
// for is the scheduler-load condition. It is raised before any crew agent is
// started, and it goes to both the coordinator and the escalation box.

func requireMG(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("mg"); err != nil {
		t.Skip("mg not on PATH")
	}
}

// brokenScheduler makes the boot raise its scheduler-load notice, with no crew
// agent ever started.
func brokenScheduler(t *testing.T, agentsConfig string) func(*upgradeBoot) {
	return func(b *upgradeBoot) {
		writeTestFile(t, b.cfgPath, "[agents]\nautostart = false\ncommand = \"sleep 3600\"\n"+agentsConfig)
		writeTestFile(t, filepath.Join(filepath.Dir(b.cfgPath), "schedules.json"), "not json")
	}
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (b *upgradeBoot) mailbox(name string) string {
	return filepath.Join(b.home, ".macguffin", "mail", name)
}

// waitSchedulerNotice waits for the scheduler-load notice to reach box.
func (b *upgradeBoot) waitSchedulerNotice(t *testing.T, box string) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		files, _ := filepath.Glob(filepath.Join(b.mailbox(box), "new", "*"))
		for _, f := range files {
			if data, err := os.ReadFile(f); err == nil && strings.Contains(string(data), "SCHEDULER DID NOT LOAD") {
				return
			}
		}
		if data, _ := os.ReadFile(b.logPath); strings.Contains(string(data), "no mailbox named \""+box+"\"") {
			break
		}
	}
	t.Fatalf("the boot notice did not reach %q\n--- log ---\n%s", box, readFile(t, b.logPath))
}

// A fresh install has no mailboxes at all. pogod's own notice must still arrive,
// at the CONFIGURED names.
func TestFreshBoot_NoticeReachesCoordinatorAndEscalationBox(t *testing.T) {
	requireMG(t)
	bin := buildUpgradePogod(t)

	for _, tc := range []struct{ name, config, coordinator, escalation string }{
		{"defaults", "", "mayor", "human"},
		{"configured", "coordinator = \"lead\"\nescalation_box = \"operator\"\n", "lead", "operator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := startUpgradeBoot(t, bin, brokenScheduler(t, tc.config))
			run.waitSchedulerNotice(t, tc.coordinator)
			run.waitSchedulerNotice(t, tc.escalation)

			boxes, err := os.ReadDir(filepath.Join(run.home, ".macguffin", "mail"))
			if err != nil {
				t.Fatal(err)
			}
			if len(boxes) != 2 {
				t.Errorf("boot created %v, want only %s and %s", boxes, tc.coordinator, tc.escalation)
			}
		})
	}
}

// An install that already has the boxes keeps its mail, read and unread, byte
// for byte.
func TestBoot_ExistingMailboxesKeepTheirMail(t *testing.T) {
	requireMG(t)
	bin := buildUpgradePogod(t)

	mail := map[string]string{}
	run := startUpgradeBoot(t, bin, brokenScheduler(t, ""), func(b *upgradeBoot) {
		for _, box := range []string{"mayor", "human"} {
			for _, d := range []string{"new", "cur", "tmp"} {
				if err := os.MkdirAll(filepath.Join(b.mailbox(box), d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			mail[filepath.Join(b.mailbox(box), "new", "1.1.1")] = "From: x\nSubject: unread\n\nfor " + box + "\n"
			mail[filepath.Join(b.mailbox(box), "cur", "2.2.2:2,S")] = "From: x\nSubject: read\n\nfor " + box + "\n"
		}
		for path, body := range mail {
			writeTestFile(t, path, body)
		}
	})
	run.waitSchedulerNotice(t, "mayor")
	run.waitSchedulerNotice(t, "human")

	for path, body := range mail {
		if got := readFile(t, path); got != body {
			t.Errorf("%s = %q, want %q", path, got, body)
		}
	}
}

// With no mg on the host every registration fails. The daemon must come up
// anyway, start its coordinator, and say what failed.
func TestBoot_FailedRegistrationDoesNotStopTheStart(t *testing.T) {
	bin := buildUpgradePogod(t)
	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "mg"), []byte("#!/bin/sh\necho mg is broken >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("POGO_EXTRA_PATH", fakeBin) // ahead of any real mg

	run := startUpgradeBoot(t, bin)
	run.waitAutoStarted(t)

	logs := readFile(t, run.logPath)
	for _, want := range []string{
		`pogod: mailbox "mayor" registration failed: mg mail register failed: mg is broken`,
		`pogod: mailbox "human" registration failed: mg mail register failed: mg is broken`,
		`crew agent mayor: mailbox "mayor" registration failed: mg mail register failed: mg is broken`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("log lacks %q\n--- log ---\n%s", want, logs)
		}
	}
}
