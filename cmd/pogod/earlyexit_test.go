package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/claude"
)

func TestEarlyExitNoticeNamesTheOrphanedItem(t *testing.T) {
	e := agent.EarlyExit{ExitCode: 1, After: 2800 * time.Millisecond, Window: time.Minute, LastOutput: "❯ No, exit\n"}
	subject, body := earlyExitNotice("f394", "mg-f394", e)

	for _, want := range []string{"f394", "2.8s", "mg-f394"} {
		if !strings.Contains(subject, want) {
			t.Errorf("subject %q does not name %q", subject, want)
		}
	}
	for _, want := range []string{"exit status 1", "still reads claimed", "Treat the dispatch as failed", "#177", "No, exit"} {
		if !strings.Contains(body, want) {
			t.Errorf("body does not say %q:\n%s", want, body)
		}
	}

	// A harness that DID reach its composer and then died is not the trust
	// dialog, and the notice must not point there.
	e.ComposerSeen = true
	if _, body := earlyExitNotice("f394", "mg-f394", e); strings.Contains(body, "#177") {
		t.Errorf("notice blames the trust dialog for a harness that reached its composer:\n%s", body)
	}
}

func TestNotifyEarlyExitMailsTheCoordinator(t *testing.T) {
	var to, from string
	mail := func(t, f, _, _ string) error { to, from = t, f; return nil }
	notifyEarlyExit("f394", "mg-f394", "mayor", agent.EarlyExit{ExitCode: 1, After: time.Second, Window: time.Minute}, mail)
	if to != "mayor" || from != "pogod" {
		t.Errorf("mailed to=%q from=%q, want mayor from pogod", to, from)
	}

	// A failing transport must not panic the exit handler it runs in.
	notifyEarlyExit("f394", "mg-f394", "mayor", agent.EarlyExit{}, func(_, _, _, _ string) error {
		return errors.New("mg down")
	})
	// No coordinator configured: nothing to mail, and no call.
	called := false
	notifyEarlyExit("f394", "mg-f394", "", agent.EarlyExit{}, func(_, _, _, _ string) error { called = true; return nil })
	if called {
		t.Error("mailed with no coordinator configured")
	}
}

// Polecat 823d5's death (mg-6afd8): the notice must name the dialog and say what
// to do about it.
func TestEarlyExitNoticeAtAGateNamesTheRemedy(t *testing.T) {
	_, body := earlyExitNotice("823d5", "mg-823d5", agent.EarlyExit{
		ExitCode: 1, After: 61 * time.Second, Window: time.Minute, Gate: claude.TrustDialogGateName})
	for _, want := range []string{claude.TrustDialogGateName, claude.TrustDialogRemedy} {
		if !strings.Contains(body, want) {
			t.Errorf("body does not say %q:\n%s", want, body)
		}
	}
}

func TestGateHeldNotice(t *testing.T) {
	if _, body := gateHeldNotice("a", "", claude.HomeFolderGateName, "/", ""); !strings.Contains(body, claude.HomeFolderRemedy) {
		t.Errorf("the home folder notice does not carry its remedy:\n%s", body)
	}
	subject, body := gateHeldNotice("823d5", "mg-823d5", claude.TrustDialogGateName, "/src/repo", "❯ No, exit")
	if !strings.Contains(subject, "823d5") || !strings.Contains(subject, claude.TrustDialogGateName) {
		t.Errorf("subject %q does not name the agent and the dialog", subject)
	}
	for _, want := range []string{"mg-823d5 reads claimed", claude.TrustDialogRemedy, "/src/repo", "pogo agent stop 823d5", "No, exit"} {
		if !strings.Contains(body, want) {
			t.Errorf("body does not say %q:\n%s", want, body)
		}
	}
	if _, body := gateHeldNotice("x", "", claude.APIKeyGateName, "/d", ""); !strings.Contains(body, claude.APIKeyApprovalRemedy) {
		t.Errorf("the API-key gate got the wrong remedy:\n%s", body)
	}
}
