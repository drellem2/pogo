package midsessionwedge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
	"github.com/drellem2/pogo/internal/agenttest"
	"github.com/drellem2/pogo/internal/claude"
	"github.com/drellem2/pogo/internal/events"
)

// These drive the whole detector — registry, PTY, Claude's screen reader, the
// keystroke — over screens captured from Claude Code 2.1.358. The fake harness
// draws a captured screen and records every byte typed at it.

// screenHarness animates (so a nudge to it is a mid-turn delivery) until the
// file "go" appears, then draws the captured screen and holds still.
const screenHarness = `#!/bin/sh
stty raw -echo
exec 3<&0
cat <&3 >"$1/typed" &
while [ ! -e "$1/go" ]; do printf '\033[?25h'; sleep 0.05; done
cat "$2"
wait
`

type screenRun struct {
	a      *agent.Agent
	dir    string
	w      *Watcher
	mails  []string
	events []events.Event
}

func (s *screenRun) typed(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, "typed"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (s *screenRun) saw(typ string) bool {
	for _, e := range s.events {
		if e.EventType == typ {
			return true
		}
	}
	return false
}

const owedText = "sweep\n\n[scheduler id=sweep-evening ack=abc123]\nread your mail"

// runOnScreen leaves an agent owing a submit, puts the captured screen up, and
// samples it across several quiescence windows. It returns what was typed after
// the screen appeared.
func runOnScreen(t *testing.T, fixture string) (*screenRun, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("spawns a real PTY")
	}
	raw, err := filepath.Abs(filepath.Join("..", "claude", "testdata", "claude_v2_1_358_"+fixture+".raw"))
	if err != nil {
		t.Fatal(err)
	}
	// An agent gets a receipt signal only when a pogo binary can be found. Bring
	// one, so the test does not depend on what this machine has installed.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pogo"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	reg, err := agent.NewRegistry(agenttest.SocketDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.StopAll(2 * time.Second) })

	p := claude.Provider
	p.PostSpawnHook, p.SessionHook, p.MailRecipientHook, p.ProfileSeedHook = nil, nil, nil, nil
	p.SubmitReceiptHook = func(string, string) error { return nil }

	s := &screenRun{dir: t.TempDir()}
	script := filepath.Join(s.dir, "harness.sh")
	if err := os.WriteFile(script, []byte(screenHarness), 0o755); err != nil {
		t.Fatal(err)
	}
	s.a, err = reg.Spawn(agent.SpawnRequest{
		Name: "onscreen", Type: agent.TypeCrew, Dir: t.TempDir(), Provider: &p,
		Command: []string{"sh", script, s.dir, raw},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !s.a.HasReceiptSignal() {
		t.Fatal("fixture: no receipt signal, so no submit can be owed")
	}
	waitFor(t, "the harness to animate", func() bool { return s.a.MidTurn() })

	// A mid-turn delivery with no receipt: pogod now owes a submit.
	if err := s.a.NudgeWithMode(owedText, agent.NudgeConfirm, time.Second); err == nil {
		t.Fatal("fixture: the mid-turn nudge was confirmed; no submit is owed")
	}
	if s.a.QueuedNudge() == nil {
		t.Fatal("fixture: no queued nudge recorded")
	}

	if err := os.WriteFile(filepath.Join(s.dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	tail := string(want[len(want)-64:])
	waitFor(t, "the captured screen", func() bool {
		return strings.HasSuffix(string(s.a.RecentOutput(64)), tail)
	})
	before := s.typed(t)

	s.w = New(Options{
		Enabled:    true,
		Source:     RegistrySource(reg),
		Recover:    RegistryRecover(reg),
		Submits:    RegistrySubmits(reg),
		Interval:   time.Nanosecond,
		Quiescence: time.Minute,
		Settle:     50 * time.Millisecond,
		NotifyTo:   "coordinator",
		From:       "pogod",
		Mail: func(to, _, subject, body string) error {
			s.mails = append(s.mails, to+"|"+subject+"|"+body)
			return nil
		},
		Emit: func(e events.Event) { s.events = append(s.events, e) },
	})
	now := time.Now()
	for i := 0; i < 10; i++ {
		s.w.Check(now.Add(time.Duration(i) * time.Minute))
	}
	time.Sleep(200 * time.Millisecond) // let the harness record what was typed
	return s, strings.TrimPrefix(s.typed(t), before)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestNothingIsTypedAtADialog is the acceptance case. A confirmation dialog is
// up with "Yes" highlighted and a submit is owed: Enter would approve it.
func TestNothingIsTypedAtADialog(t *testing.T) {
	for _, fixture := range []string{
		"dialog_permission",     // the dialog as drawn
		"dialog_text_swallowed", // after a multi-line nudge was typed at it
		"dialog_typed_text",     // with a composer opened underneath by typed text
		"dialog_trust",
	} {
		t.Run(fixture, func(t *testing.T) {
			s, typed := runOnScreen(t, fixture)
			if typed != "" {
				t.Errorf("typed %q at a confirmation dialog", typed)
			}
			if len(s.mails) != 1 || !strings.HasPrefix(s.mails[0], "coordinator|") {
				t.Fatalf("mails = %q, want exactly one, to the coordinator", s.mails)
			}
			if !strings.Contains(s.mails[0], "Yes") {
				t.Errorf("the mail does not show the screen:\n%s", s.mails[0])
			}
			if strings.Contains(s.mails[0], "holding an unsubmitted instruction") {
				t.Errorf("the mail claims a loaded composer:\n%s", s.mails[0])
			}
		})
	}
}

// TestALoadedComposerIsStillSubmitted: the wedge this detector exists for.
func TestALoadedComposerIsStillSubmitted(t *testing.T) {
	s, typed := runOnScreen(t, "composer_loaded")
	if !strings.HasPrefix(typed, "\r") {
		t.Fatalf("typed %q, want a bare return into the loaded composer", typed)
	}
	if !s.saw(EventFired) {
		t.Error("no fired event")
	}
}

// TestAnEmptyComposerIsNotReportedAsHoldingText: nothing is loaded, so there is
// nothing to submit; what is owed was probably lost, and the mail must name it.
func TestAnEmptyComposerIsNotReportedAsHoldingText(t *testing.T) {
	s, typed := runOnScreen(t, "composer_empty")
	if typed != "" {
		t.Errorf("typed %q into an empty composer", typed)
	}
	if len(s.mails) != 1 {
		t.Fatalf("mails = %q, want exactly one", s.mails)
	}
	if strings.Contains(s.mails[0], "holding an unsubmitted instruction") {
		t.Errorf("the mail claims text that is not there:\n%s", s.mails[0])
	}
	if !strings.Contains(s.mails[0], "sweep-evening ack=abc123") || !strings.Contains(s.mails[0], "probably lost") {
		t.Errorf("the mail does not name the lost nudge:\n%s", s.mails[0])
	}
}
