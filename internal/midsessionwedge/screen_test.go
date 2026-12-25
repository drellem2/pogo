package midsessionwedge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
)

func screenWatcher(h *harness, mutate func(*Options)) *Watcher {
	o := h.opts()
	o.Interval = time.Second
	o.Quiescence = time.Minute
	if mutate != nil {
		mutate(&o)
	}
	return New(o)
}

var dialog = agent.Screen{Kind: agent.ScreenDialog,
	Text: "curl -H 'Authorization: Bearer abc.def' --token=hunter2 x\nDo you want to proceed?\n❯ 1. Yes"}

// TestAStillDialogIsReportedWhateverIsOwed: pogo withholds text from a dialog,
// so an agent stopped at one stops owing submits. It must not become invisible.
func TestAStillDialogIsReportedWhateverIsOwed(t *testing.T) {
	start := base(t)
	plain := Reading{Name: "a", Kind: "crew", Digest: "d", HasReceipt: true, Screen: dialog}
	stale := owed("a", "d", start)
	stale.Submits, stale.Screen = 8, dialog // discharged, record still there
	hookless := plain
	hookless.HasReceipt = false
	held := plain
	held.HeldAtGate = true // already reported as agent_held_at_gate
	for _, tc := range []struct {
		name string
		r    Reading
		want int
	}{{"nothing owed", plain, 1}, {"stale record", stale, 1}, {"no receipts", hookless, 1}, {"held at gate", held, 0}} {
		h := newHarness()
		h.set(tc.r)
		run(screenWatcher(h, nil), start, time.Minute, 60, nil)
		if len(h.mails) != tc.want || len(h.events(EventWithheld)) != tc.want {
			t.Errorf("%s: %d mails, %d withheld events over an hour, want %d of each", tc.name,
				len(h.mails), len(h.events(EventWithheld)), tc.want)
		}
		if h.nRecovered() != 0 {
			t.Errorf("%s: typed at a dialog", tc.name)
		}
		for _, m := range h.mails {
			if strings.Contains(m, "hunter2") || strings.Contains(m, "abc.def") {
				t.Errorf("%s: the mail carries a credential:\n%s", tc.name, m)
			}
			if strings.Contains(m, "never confirmed") {
				t.Errorf("%s: the mail claims an owed nudge:\n%s", tc.name, m)
			}
		}
	}
}

// TestADialogAfterASettledSubmitIsReported: the owed record outlives a loss and
// a spent budget, and must not hide what comes next.
func TestADialogAfterASettledSubmitIsReported(t *testing.T) {
	for name, first := range map[string]agent.Screen{
		"lost":         {Kind: agent.ScreenComposer},
		"budget spent": loaded,
	} {
		h := newHarness()
		w := screenWatcher(h, nil)
		r := owed("a", "d1", base(t))
		r.Screen = first
		h.set(r)
		next := run(w, base(t), time.Minute, 10, nil)
		h.reset()
		r.Digest, r.Screen = "d2", dialog
		h.set(r)
		run(w, next, time.Minute, 10, nil)
		if len(h.mails) != 1 || h.nRecovered() != 0 {
			t.Errorf("%s: mails = %q, keystrokes = %d; want one mail, none typed", name, h.mails, h.nRecovered())
		}
	}
}

// TestADifferentDialogIsMailedInsideTheFloor: the floor is per finding.
func TestADifferentDialogIsMailedInsideTheFloor(t *testing.T) {
	h := newHarness()
	w := screenWatcher(h, nil)
	run(w, base(t), time.Minute, 30, func(i int, _ time.Time) {
		s := dialog
		s.Text = fmt.Sprintf("question %d", i/10%2)
		h.set(Reading{Name: "a", Digest: fmt.Sprint(i / 10), HasReceipt: true, Screen: s})
	})
	if len(h.mails) != 2 {
		t.Errorf("%d mails for dialogs A, B, A, want 2", len(h.mails))
	}
}

func TestAnUnrecognisedScreenGetsNoKeystroke(t *testing.T) {
	h := newHarness()
	r := owed("a", "d", base(t))
	r.Screen = agent.Screen{Text: "something new"}
	h.set(r)
	run(screenWatcher(h, nil), base(t), time.Minute, 30, nil)
	if h.nRecovered() != 0 {
		t.Error("typed at a screen that was not recognised")
	}
	if len(h.mails) != 1 || !strings.Contains(h.mails[0], "something new") || !strings.Contains(h.mails[0], "read your mail") {
		t.Errorf("mails = %q, want one with the screen and the owed text", h.mails)
	}
}

// TestTextThatLeftTheComposerIsARecovery: no receipt, but the Enter worked. Not
// "unrecovered", and no second Enter.
func TestTextThatLeftTheComposerIsARecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		after   agent.Screen
		presses int
	}{
		{"composer emptied", agent.Screen{Kind: agent.ScreenComposer}, 1},
		{"a dialog followed", dialog, 1},
		{"text still there", loaded, DefaultMaxAttempts},
		{"Enter became a newline", agent.Screen{Kind: agent.ScreenComposer, Loaded: loaded.Loaded + "\n"}, DefaultMaxAttempts},
	} {
		h := newHarness()
		h.set(owed("a", "d", base(t)))
		w := screenWatcher(h, func(o *Options) {
			o.Screen = func(string) (agent.Screen, error) { return tc.after, nil }
		})
		run(w, base(t), time.Minute, 30, nil)
		if h.nRecovered() != tc.presses {
			t.Errorf("%s: pressed Enter %d times, want %d", tc.name, h.nRecovered(), tc.presses)
		}
		worked := tc.presses == 1
		if got := len(h.events(EventRecovered)) == 1; got != worked {
			t.Errorf("%s: recovered = %v, want %v", tc.name, got, worked)
		}
		if got := len(h.events(EventUnrecovered)) == 0; got != worked {
			t.Errorf("%s: logged unrecovered = %v, want %v", tc.name, !got, !worked)
		}
	}
}

// TestAScreenThatChangedBeforeTheKeystroke spends no attempt.
func TestAScreenThatChangedBeforeTheKeystroke(t *testing.T) {
	h := newHarness()
	h.recoverErr = fmt.Errorf("raced: %w", agent.ErrNotAtComposer)
	h.set(owed("a", "d", base(t)))
	w := screenWatcher(h, nil)
	run(w, base(t), time.Minute, 10, nil)
	if n := len(h.events(EventUnrecovered)); n != 0 || len(h.mails) != 0 {
		t.Errorf("%d unrecovered events and mails %q for keystrokes that were never sent", n, h.mails)
	}
	if a := w.tracks["a"].attempts; a != 0 {
		t.Errorf("attempts = %d, want 0", a)
	}
}

func TestAnEmptyComposerAndTheTranscript(t *testing.T) {
	for _, tc := range []struct {
		name      string
		found, ok bool
		mails     int
		says      string
	}{
		{"arrived", true, true, 0, ""},
		{"absent", false, true, 1, "not in the\nsession transcript"},
		{"unreadable", false, false, 1, "could not be checked"},
	} {
		h := newHarness()
		r := owed("a", "d", base(t))
		r.Screen = agent.Screen{Kind: agent.ScreenComposer}
		r.OwedTexts = []string{"first text", "second text"}
		h.set(r)
		w := screenWatcher(h, func(o *Options) {
			o.Transcript = func(_, text string, _ time.Time) (bool, bool) {
				return tc.found || text == "first text", tc.ok
			}
		})
		run(w, base(t), time.Minute, 30, nil)
		if h.nRecovered() != 0 {
			t.Errorf("%s: typed into an empty composer", tc.name)
		}
		if len(h.mails) != tc.mails {
			t.Fatalf("%s: mails = %q, want %d", tc.name, h.mails, tc.mails)
		}
		if tc.mails == 0 {
			continue
		}
		m := h.mails[0]
		if !strings.Contains(m, tc.says) || !strings.Contains(m, "second text") {
			t.Errorf("%s: mail lacks %q or the lost text:\n%s", tc.name, tc.says, m)
		}
		if tc.ok && strings.Contains(m, "first text") {
			t.Errorf("%s: mail names a text that arrived:\n%s", tc.name, m)
		}
	}
}

// TestTranscriptsHold uses the rows Claude Code 2.1.358 writes.
func TestTranscriptsHold(t *testing.T) {
	const text = "sweep\n\n[id=x ack=1]"
	at := time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC)
	row := func(typ, rest string, ts time.Time) string {
		return fmt.Sprintf(`{"type":%q,"timestamp":%q,%s}`, typ, ts.Format(time.RFC3339Nano), rest)
	}
	for _, tc := range []struct {
		name, row string
		found     bool
	}{
		{"queued", row("queue-operation", `"operation":"enqueue","content":"sweep\n\n[id=x ack=1]"`, at), true},
		{"prompt", row("user", `"message":{"content":"<p>sweep [id=x ack=1]</p>"}`, at), true},
		{"prompt blocks", row("user", `"message":{"content":[{"type":"text","text":"sweep\n[id=x ack=1]"}]}`, at), true},
		{"quoted by a tool", row("user", `"message":{"content":[{"type":"tool_result","content":"sweep [id=x ack=1]"}]}`, at), false},
		{"too old", row("queue-operation", `"content":"sweep [id=x ack=1]"`, at.Add(-time.Hour)), false},
		{"other text", row("queue-operation", `"content":"sweep [id=x ack=2]"`, at), false},
		{"no timestamp", `{"type":"queue-operation","timestamp":null,"content":"sweep [id=x ack=1]"}`, false},
	} {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(p, []byte("not json\n"+tc.row+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if found, ok := transcriptsHold([]string{p}, text, at.Add(-time.Minute)); found != tc.found || !ok {
			t.Errorf("%s: found=%v ok=%v, want %v true", tc.name, found, ok, tc.found)
		}
	}
	if _, ok := transcriptsHold(nil, text, at); ok {
		t.Error("no transcript to read was reported as a reading")
	}
}
