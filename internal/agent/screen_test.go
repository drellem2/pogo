package agent

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func showing(k ScreenKind) *Provider {
	return &Provider{ID: "fake", ReadScreen: func([]byte) Screen { return Screen{Kind: k} }}
}

func TestPressEnterOnlyIntoAComposer(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    *Provider
		sent bool
	}{
		{"composer", showing(ScreenComposer), true},
		{"dialog", showing(ScreenDialog), false},
		{"unknown", showing(ScreenUnknown), false},
		{"no reader", &Provider{ID: "fake"}, false},
		{"no provider", nil, false},
	} {
		a, readAll, _ := newRenudgeTestAgent(t, "mg-test")
		a.provider = tc.p
		err := a.PressEnter()
		if got := readAll(); (got != "") != tc.sent {
			t.Errorf("%s: typed %q, want sent=%v", tc.name, got, tc.sent)
		}
		if errors.Is(err, ErrNotAtComposer) == tc.sent {
			t.Errorf("%s: err = %v, want sent=%v", tc.name, err, tc.sent)
		}
	}
}

// TestVerifyStartAndRenudge_LooksAtTheScreen: the claim says unstarted, which
// says nothing about what an Enter would hit.
func TestVerifyStartAndRenudge_LooksAtTheScreen(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    *Provider
		sent bool
	}{
		{"composer", showing(ScreenComposer), true},
		{"dialog", showing(ScreenDialog), false},
		{"unknown", showing(ScreenUnknown), false},
		{"no reader", &Provider{ID: "fake"}, true}, // as before
	} {
		a, readAll, _ := newRenudgeTestAgent(t, "mg-test")
		a.provider = tc.p
		verifier, _ := countingVerifier([]verifyCall{{started: false}})
		fastRenudgeRegistry(verifier, 2).verifyStartAndRenudge(a)
		if got := readAll(); (got != "") != tc.sent {
			t.Errorf("%s: typed %q, want sent=%v", tc.name, got, tc.sent)
		}
	}
}

// confirmAgainst nudges an idle agent that never writes a receipt.
func confirmAgainst(t *testing.T, name string, p *Provider) (error, string) {
	t.Helper()
	fakePogoBinary(t) // without a pogo there is no receipt signal
	reg, err := NewRegistry(shortSocketDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.StopAll(2 * time.Second) })
	p.SubmitReceiptHook = func(string, string) error { return nil }
	a, err := reg.Spawn(SpawnRequest{Name: name, Type: TypeCrew, Dir: t.TempDir(), Provider: p,
		Command: []string{"sh", "-c", "stty raw -echo; exec cat"}})
	if err != nil {
		t.Fatal(err)
	}
	if !a.HasReceiptSignal() {
		t.Fatal("fixture: no receipt signal")
	}
	time.Sleep(300 * time.Millisecond)
	nerr := a.NudgeWithMode("hello-nudge", NudgeConfirm, time.Second)
	time.Sleep(200 * time.Millisecond)
	return nerr, string(a.RecentOutput(4096))
}

// TestConfirmedNudgeNeverTypesAtADialog: text does not reach a dialog, and an
// unreadable screen gets the message but no Enter on its own and no resend.
func TestConfirmedNudgeNeverTypesAtADialog(t *testing.T) {
	err, out := confirmAgainst(t, "at-dialog", showing(ScreenDialog))
	if !errors.Is(err, ErrNudgeNotWritten) || strings.Contains(out, "hello-nudge") {
		t.Errorf("dialog: err = %v, output %q; want ErrNudgeNotWritten and nothing typed", err, out)
	}
	err, out = confirmAgainst(t, "at-unknown", showing(ScreenUnknown))
	if !errors.Is(err, ErrNudgeUnconfirmed) || strings.Count(out, "hello-nudge") != 1 {
		t.Errorf("unknown: err = %v, output %q; want ErrNudgeUnconfirmed and one copy", err, out)
	}
	err, out = confirmAgainst(t, "at-composer", showing(ScreenComposer))
	if !errors.Is(err, ErrNudgeUnconfirmed) || strings.Count(out, "hello-nudge") != 2 {
		t.Errorf("composer: err = %v, output %q; want the full escalation, two copies", err, out)
	}
}

func TestQueuedNudgeKeepsEveryOwedText(t *testing.T) {
	a := &Agent{}
	a.noteQueuedNudge(1, "one")
	a.noteQueuedNudge(1, "two")
	if got := strings.Join(a.QueuedNudge().Texts, ","); got != "one,two" {
		t.Errorf("texts = %q, want both: neither was submitted", got)
	}
	a.noteQueuedNudge(2, "three") // a submit happened in between
	if got := strings.Join(a.QueuedNudge().Texts, ","); got != "three" {
		t.Errorf("texts = %q, want only the one after the receipt", got)
	}
	for i := 0; i < 9; i++ {
		a.noteQueuedNudge(2, "more")
	}
	if n := len(a.QueuedNudge().Texts); n != maxQueuedTexts {
		t.Errorf("kept %d texts, want %d", n, maxQueuedTexts)
	}
}

func TestRedactScreen(t *testing.T) {
	in := `curl -H "Authorization: Bearer abc.def-1" --token=t0psecret GH_TOKEN=ghp_abcdefgh12345 X=sk-abcdefghijk
the token count is fine; proceed?`
	got := RedactScreen(in)
	for _, s := range []string{"abc.def-1", "t0psecret", "ghp_abcdefgh12345", "sk-abcdefghijk"} {
		if strings.Contains(got, s) {
			t.Errorf("%q survived in %q", s, got)
		}
	}
	for _, s := range []string{"curl -H", "the token count is fine; proceed?"} {
		if !strings.Contains(got, s) {
			t.Errorf("%q was lost from %q", s, got)
		}
	}
}
