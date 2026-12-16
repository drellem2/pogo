package claude

import (
	"bytes"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/agenttest"
)

// drellem2/pogo#314 part 1 (mg-6afd8). In a linked worktree Claude Code 2.1.348
// labels the trusting row "Yes, I trust this folder and its repository". The
// hook did not recognise it, said nothing, and at the end of its 60s budget the
// initial nudge typed the kickoff into the dialog; the Enter confirmed the
// highlighted "No, exit". These tests drive the REAL spawn path — hook, initial
// nudge and start-verify renudge together — against a dialog that counts keys.
//
// That label is accepted now (mg-acd33), so the fail-closed tests use a made-up
// one, which extends a known label the way the real reword did.

const (
	labelYesRepo    = "Yes, I trust this folder and its repository"
	labelYesUnknown = "Yes, I trust this folder and its moons"
	kickoff         = "kickoff-prompt-314"
)

// liveWorktreeDialog is 2.1.348's dialog in a `git worktree add` directory, from
// its PTY (mg-6afd8), with the paths shortened.
const liveWorktreeDialog = "\x1b[2GQuick\x1b[8Gsafety\x1b[15Gcheck:\x1b[22GIs\x1b[25Gthis\x1b[30Ga\x1b[32Gproject\x1b[40Gyou\x1b[44Gcreated\x1b[52Gor\x1b[55Gone\x1b[59Gyou\x1b[63Gtrust?\r\r\n\r\r\n" +
	"\x1b[2GThis\x1b[7Gfolder\x1b[14Gis\x1b[17Gpart\x1b[22Gof\x1b[25Gthe\x1b[29Grepository\x1b[40Gat:\r\r\n\x1b[2G\x1b[1m/tmp/base\x1b[22m\r\r\n" +
	"\x1b[2GSaying\x1b[9Gyes\x1b[13Gtrusts\x1b[20Gthat\x1b[25Gwhole\x1b[31Grepository,\x1b[43Gincluding\x1b[53Ganything\x1b[62Gadded\x1b[68Gthere\x1b[74Glater,\x1b[81Gand\x1b[85Gits\x1b[89Gsettings\x1b[98Gcan\x1b[102Grun\x1b[106Gcommands.\r\r\n\r\r\n" +
	"\x1b[2G\x1b[38;5;153m\xe2\x9d\xaf\x1b[4GNo,\x1b[8Gexit\x1b[39m\r\r\n\x1b[4GYes,\x1b[9GI\x1b[11Gtrust\x1b[17Gthis\x1b[22Gfolder\x1b[29Gand\x1b[33Gits\x1b[37Grepository\r\r\n\r\r\n" +
	"\x1b[2G\x1b[38;5;248menter\x1b[8Gto\x1b[11Gconfirm\x1b[19G\xc2\xb7\x1b[21Gesc\x1b[25Gto\x1b[28Gcancel\x1b[39m\r\r\n\x1b[1C\x1b[4A\x1b[>0q\x1b[?u\x1b]7501;?\x07\x1b[c"

// syncBuffer is a log sink safe to read while the agent's goroutines write.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prev := log.Writer()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return buf
}

// spawnWithKickoff spawns script as a polecat that gets an initial nudge, on a
// short cold-start budget shared by hook and nudge (as in production) and a
// 300ms start-verify window with two attempts. hook false spawns without the
// trust hook, as Respawn does. held receives each gate pogod would be told of.
func spawnWithKickoff(t *testing.T, name, script string, budget time.Duration, hook bool) (a *agent.Agent, held chan string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("no sh to script a PTY with: %v", err)
	}
	p := Provider
	p.SessionHook = nil
	p.PostSpawnHook = nil
	if hook {
		p.PostSpawnHook = func(a *agent.Agent) { watchForTrustDialog(a, budget, 50*time.Millisecond) }
	}
	p.Nudge.InitialNudgeTimeout = budget
	p.Nudge.IdleThreshold = 200 * time.Millisecond

	dir := t.TempDir()
	prompt := filepath.Join(dir, "prompt.md")
	if err := os.WriteFile(prompt, []byte("# persona\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := agent.NewRegistry(agenttest.SocketDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.StopAll(5 * time.Second) })
	reg.RegisterProvider(&p)
	reg.SetStartVerifier(func(string) (bool, error) { return false, nil })
	reg.SetStartVerifyTimingForTesting(300*time.Millisecond, 2)
	held = make(chan string, 8)
	reg.SetOnGateHeld(func(_ *agent.Agent, gate string) { held <- gate })

	a, err = reg.Spawn(agent.SpawnRequest{
		Name: name, Type: agent.TypePolecat, Command: []string{sh, "-c", script},
		PromptFile: prompt, Dir: dir, Provider: &p, WorkItemID: "mg-test", InitialNudge: kickoff,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	return a, held
}

// assertUntouched waits past the nudge budget and both renudge attempts, then
// requires a live dialog that read no key and an agent reported as held.
func assertUntouched(t *testing.T, a *agent.Agent, held chan string, budget time.Duration) {
	t.Helper()
	waitForDialogRows(t, a)
	time.Sleep(budget + 1500*time.Millisecond)

	out := ptyText(a)
	if n := strings.Count(out, fixtureGotKey); n != 0 {
		t.Errorf("the unanswered trust dialog read %d keys, want 0; PTY:\n%s", n, out)
	}
	select {
	case <-a.Done():
		t.Fatalf("the harness exited: something answered the dialog; PTY:\n%s", out)
	default:
	}
	if g := a.HeldGate(); g != TrustDialogGateName {
		t.Errorf("HeldGate = %q, want %q", g, TrustDialogGateName)
	}
	select {
	case g := <-held:
		if g != TrustDialogGateName {
			t.Errorf("reported gate %q, want %q", g, TrustDialogGateName)
		}
	default:
		t.Error("an agent parked at the dialog was reported to nobody")
	}
	if len(held) != 0 {
		t.Error("the parked agent was reported more than once")
	}
}

// TestNothingIsTypedIntoAnUnrecognisedTrustDialog is the defect itself.
func TestNothingIsTypedIntoAnUnrecognisedTrustDialog(t *testing.T) {
	logs := captureLogs(t)
	const budget = 2 * time.Second
	a, held := spawnWithKickoff(t, "withhold", twoRowDialogScript(labelNo, labelYesUnknown, 2, 1, false), budget, true)
	assertUntouched(t, a, held, budget)

	got := logs.String()
	if n := strings.Count(got, `unrecognised row "`+labelYesUnknown+`"`); n != 1 {
		t.Errorf("the partner row was logged %d times, want once; log:\n%s", n, got)
	}
	if !strings.Contains(got, TrustDialogRemedy) {
		t.Errorf("the log does not name the remedy:\n%s", got)
	}
}

// TestNothingIsTypedWhenNoHookWatched: the screen is also checked at delivery
// time. It covers a dialog drawn between the hook's last poll and the nudge's
// deadline, or after the hook gave up, and Respawn, which runs no hook.
func TestNothingIsTypedWhenNoHookWatched(t *testing.T) {
	const budget = time.Second
	a, held := spawnWithKickoff(t, "withhold-nohook", noFirst(1, false), budget, false)
	assertUntouched(t, a, held, budget)
}

// TestKickoffIsDeliveredAfterAKnownDialogIsAccepted is the positive control: the
// same spawn path, a known label, and the hold must be gone by the time the
// composer is up.
func TestKickoffIsDeliveredAfterAKnownDialogIsAccepted(t *testing.T) {
	script := strings.Replace(noFirst(1, false), "sleep 30; exit 0", "cat", 1)
	a, held := spawnWithKickoff(t, "accept-then-kickoff", script, 10*time.Second, true)
	if !sawWithin(a, kickoff, 15*time.Second) {
		t.Fatalf("the kickoff never arrived; PTY:\n%s", ptyText(a))
	}
	if !strings.Contains(ptyText(a), fixtureAccepted) || strings.Contains(ptyText(a), fixtureRefused) {
		t.Errorf("want accepted and not refused; PTY:\n%s", ptyText(a))
	}
	if g := a.HeldGate(); g != "" {
		t.Errorf("still held at %q after the dialog was accepted", g)
	}
	if len(held) != 0 {
		t.Error("a healthy spawn was reported as held")
	}
}

// TestAnsweredDialogNoLongerHolds: once the hook has pressed Enter on the
// trusting row, the dialog's text stays in the output ring. It must not hold
// back best-effort delivery to a harness that is slow to draw its composer.
func TestAnsweredDialogNoLongerHolds(t *testing.T) {
	script := strings.Replace(noFirst(1, false), `? for shortcuts\r\n`, "", 1)
	a := spawnScripted(t, "answered", script)
	waitForDialogRows(t, a)
	runWatch(t, a, 3*time.Second)
	if !strings.Contains(ptyText(a), fixtureAccepted) {
		t.Fatalf("premise broken: the hook never answered; PTY:\n%s", ptyText(a))
	}
	if g := a.HeldGate(); g != "" {
		t.Errorf("held at %q after the hook answered it", g)
	}
}

// TestLatePartnerRowIsToleratedSilently: the refusing row alone, its partner
// drawn a moment later, is an ordinary slow render, not new wording.
func TestLatePartnerRowIsToleratedSilently(t *testing.T) {
	logs := captureLogs(t)
	script := strings.Replace(noFirst(1, false), "printf ' %s "+labelYes, "sleep 1; printf ' %s "+labelYes, 1)
	if !strings.Contains(script, "sleep 1; ") {
		t.Fatal("premise broken: the fixture's second row was not delayed")
	}
	a := spawnScripted(t, "late-partner", script)
	if o := runWatch(t, a, 15*time.Second); o != trustWatchConfirmed {
		t.Errorf("outcome = %v, want %v", o, trustWatchConfirmed)
	}
	if strings.Contains(logs.String(), "unrecognised row") {
		t.Errorf("a late row was reported as new wording:\n%s", logs.String())
	}
}

func TestUnknownTrustPartner(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"2.1.348 live worktree render", liveWorktreeDialog, ""},
		{"2.1.348 live worktree render, reworded", strings.Replace(liveWorktreeDialog, "\x1b[37Grepository", "\x1b[37Gmoons", 1), labelYesUnknown},
		{"known partner", liveDialog, ""},
		{"partner not drawn yet", "\n❯ No, exit\n", ""},
		{"partner not drawn yet, body directly above", "one you trust?\n❯ No, exit\n", ""},
		{"partner above", "  " + labelYesUnknown + "\n❯ No, exit\n\n enter to confirm\n", labelYesUnknown},
		{"nothing highlighted", "  No, exit\n  " + labelYesUnknown + "\n", ""},
	} {
		if got := unknownTrustPartner([]byte(tt.in)); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
	if g := preComposerGate([]byte(liveWorktreeDialog)); g != TrustDialogGateName {
		t.Errorf("preComposerGate on the live render = %q, want %q", g, TrustDialogGateName)
	}
}
