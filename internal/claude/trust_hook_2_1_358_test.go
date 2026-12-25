package claude

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/agent"
)

// Claude Code 2.1.358 reworded the trust dialog (mg-b8180). These tests put its
// captured bytes on a PTY and count the keys the hook sends.

// capturedDialogScript draws a captured dialog, "No, exit" on top and
// highlighted, then reads single keys as Claude Code does: Down moves the
// highlight with a glyph-only redraw, Enter on the other row accepts, and Enter
// on "No, exit" exits 1. The capture leaves the cursor on the "No, exit" row.
func capturedDialogScript(t *testing.T, raw []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dialog.raw")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return "stty raw -echo\n" +
		"cat '" + path + "'\n" +
		"h=1; esc=$(printf '\\033'); cr=$(printf '\\r')\n" +
		"while :; do\n" +
		"  c=$(dd bs=1 count=1 2>/dev/null)\n" +
		"  printf '\\0337\\033[20B\\r" + fixtureGotKey + "\\0338'\n" +
		"  if [ \"$c\" = \"$esc\" ]; then\n" +
		"    s=$(dd bs=1 count=2 2>/dev/null)\n" +
		"    if [ \"$s$h\" = '[B1' ]; then h=2; printf '\\r\\033[1C \\r\\033[1C\\033[1B" + trustHighlight + "'; fi\n" +
		"  elif [ \"$c\" = \"$cr\" ]; then\n" +
		"    if [ $h = 2 ]; then printf '" + fixtureAccepted + "\\r\\n? for shortcuts\\r\\n'; sleep 30; exit 0; fi\n" +
		"    printf '" + fixtureRefused + "\\r\\n'; exit 1\n" +
		"  fi\n" +
		"done\n"
}

func spawnCaptured(t *testing.T, name string, raw []byte) *agent.Agent {
	t.Helper()
	a := spawnScripted(t, name, capturedDialogScript(t, raw))
	// Spaceless: the captured footer is drawn with per-word column moves.
	for deadline := time.Now().Add(10 * time.Second); !containsSpaceless(ptyText(a), "esc to cancel"); {
		if time.Now().After(deadline) {
			t.Fatalf("the dialog was never drawn; PTY:\n%s", ptyText(a))
		}
		time.Sleep(20 * time.Millisecond)
	}
	return a
}

// reworded returns raw with old replaced, failing if it is not there.
func reworded(t *testing.T, raw []byte, old, new string) []byte {
	t.Helper()
	if !bytes.Contains(raw, []byte(old)) {
		t.Fatalf("premise broken: the capture does not say %q", old)
	}
	return bytes.Replace(raw, []byte(old), []byte(new), 1)
}

// TestCapturedDialogRefusesABareEnter is the positive control for the test
// below: the default really is "No, exit".
func TestCapturedDialogRefusesABareEnter(t *testing.T) {
	a := spawnCaptured(t, "v358-ctl", capture(t, "dialog_trust"))
	if err := a.SendRaw("\r"); err != nil {
		t.Fatal(err)
	}
	if !sawWithin(a, fixtureRefused, 5*time.Second) {
		t.Fatalf("a bare Enter did not refuse; PTY:\n%s", ptyText(a))
	}
}

func TestTrustThisFolderIsAnswered(t *testing.T) {
	a := spawnCaptured(t, "v358-folder", capture(t, "dialog_trust"))
	outcome := runWatch(t, a, 15*time.Second)

	out := ptyText(a)
	if !strings.Contains(out, fixtureAccepted) || strings.Contains(out, fixtureRefused) {
		t.Fatalf("want accepted and not refused; PTY:\n%s", out)
	}
	if n := strings.Count(out, fixtureGotKey); n != 2 {
		t.Errorf("the dialog read %d keys, want 2 (one Down, one Enter)", n)
	}
	if outcome != trustWatchConfirmed {
		t.Errorf("outcome = %v, want %v", outcome, trustWatchConfirmed)
	}
}

// TestUnapprovedDialogsGetNoKey: the hook knows the first two titles but nobody
// approved their accept rows, and it does not know the third title at all, though
// the rows under it are the approved ones.
func TestUnapprovedDialogsGetNoKey(t *testing.T) {
	for _, tt := range []struct {
		name string
		raw  []byte
		gate string
		want trustWatchOutcome
		row  string // logged once as unrecognised
	}{
		{"v358-worktree", capture(t, "dialog_trust_worktree"), TrustDialogGateName, trustWatchTrustGate,
			"Yes, I trust this repository"},
		{"v358-home-worktree", capture(t, "dialog_trust_home_worktree"), TrustDialogGateName, trustWatchTrustGate,
			"Yes, I trust this repository and my home folder"},
		{"v358-unknown-title", reworded(t, capture(t, "dialog_trust"), "Trust this folder?", "Open this folder?"),
			agent.UnansweredDialogGateName, trustWatchDrift, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			a := spawnCaptured(t, tt.name, tt.raw)
			if o := runWatch(t, a, 2*time.Second); o != tt.want {
				t.Errorf("outcome = %v, want %v", o, tt.want)
			}
			if out := ptyText(a); strings.Contains(out, fixtureGotKey) {
				t.Errorf("the hook sent a key; PTY:\n%s", out)
			}
			if g := preComposerGate(a.RecentOutput(composerScanBytes)); g != tt.gate {
				t.Errorf("gate = %q, want %q", g, tt.gate)
			}
			if tt.row != "" && strings.Count(logs.String(), `unrecognised row "`+tt.row+`"`) != 1 {
				t.Errorf("row %q was not logged exactly once:\n%s", tt.row, logs.String())
			}
		})
	}
}

// TestTrustTitleMatchesAWholeRow: a prompt or transcript may quote the title.
func TestTrustTitleMatchesAWholeRow(t *testing.T) {
	for in, want := range map[string]bool{
		"\x1b[2GTrust\x1b[8Gthis\x1b[13Gfolder?\r\n":                true, // per-word column moves
		" Trust this repository?\r\n":                               true,
		"the dialog titled \"Trust this folder?\" was reworded\r\n": false,
		"Do you trust this folder?\r\n":                             false,
	} {
		if got := matchesTrustDialog([]byte(in)); got != want {
			t.Errorf("matchesTrustDialog(%q) = %v, want %v", in, got, want)
		}
	}
	if g := preComposerGate(capture(t, "composer_empty")); g != "" {
		t.Errorf("gate over a composer = %q, want none", g)
	}
}
