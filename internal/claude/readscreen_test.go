package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/drellem2/pogo/internal/agent"
)

func capture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "claude_v2_1_358_"+name+".raw"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestReadScreenOnCapturedScreens: raw PTY output of Claude Code 2.1.358.
func TestReadScreenOnCapturedScreens(t *testing.T) {
	for _, tc := range []struct {
		name   string
		want   agent.ScreenKind
		loaded string // prefix; "" means nothing loaded
	}{
		{"composer_empty", agent.ScreenComposer, ""}, // shows a `Try "…"` placeholder
		{"composer_loaded", agent.ScreenComposer, "Use the Bash tool once"},
		{"working", agent.ScreenComposer, ""},
		{"dialog_permission", agent.ScreenDialog, ""},
		{"dialog_text_swallowed", agent.ScreenDialog, ""},
		{"dialog_typed_text", agent.ScreenDialog, ""}, // has a composer under the dialog
		{"dialog_trust", agent.ScreenDialog, ""},
	} {
		got := readScreen(capture(t, tc.name))
		if got.Kind != tc.want {
			t.Errorf("%s: read %s, want %s; screen:\n%s", tc.name, got.Kind, tc.want, got.Text)
		}
		if (tc.loaded == "") != (got.Loaded == "") || !strings.HasPrefix(got.Loaded, tc.loaded) {
			t.Errorf("%s: loaded = %q, want prefix %q", tc.name, got.Loaded, tc.loaded)
		}
	}
}

const rule = "────────────────────────────────────────"

func TestReadScreenShapes(t *testing.T) {
	box := func(text string) string { return rule + "\r\n❯ " + text + "\r\n" + rule + "\r\n  mode bar" }
	cursorHome := "\x1b[2A\x1b[3G"
	for _, tc := range []struct {
		name, out string
		want      agent.ScreenKind
		loaded    string
	}{
		{"nothing drawn", "", agent.ScreenUnknown, ""},
		{"plain output", "building…\r\ndone", agent.ScreenUnknown, ""},
		{"echoed prompt is not a dialog", "❯ 1. do this first\r\n\r\nworking", agent.ScreenUnknown, ""},
		{"suggested prompt", box("run the tests") + cursorHome, agent.ScreenComposer, ""},
		{"typed text", box("run the tests"), agent.ScreenComposer, "run the tests"},
		{"numbered list in the transcript", "Plan:\r\n  1. build\r\n  2. test\r\n" + box("") + cursorHome, agent.ScreenComposer, ""},
		{"transcript mentions the hint", "press esc to cancel it\r\n1\r\n2\r\n3\r\n" + box("") + cursorHome, agent.ScreenComposer, ""},
		{"transcript quotes a dialog", "Proceed?\r\n❯ 1. Yes\r\n  2. No\r\nesc to cancel\r\n" + box("") + cursorHome, agent.ScreenComposer, ""},
		{"choice with no hint", "Pick one\r\n❯ 1. A\r\n  2. B", agent.ScreenDialog, ""},
		{"redraw after a resize", "❯ 1. Yes\r\n  2. No\x1b[2J\x1b[3J\x1b[H" + box("") + cursorHome, agent.ScreenComposer, ""},
	} {
		got := readScreen([]byte(tc.out))
		if got.Kind != tc.want || got.Loaded != tc.loaded {
			t.Errorf("%s: read %s loaded %q, want %s loaded %q", tc.name, got.Kind, got.Loaded, tc.want, tc.loaded)
		}
	}
}

// TestPreComposerGateNamesAnUnknownDialog: the reworded trust dialog matches
// neither marker, and used to get the kickoff's Enter on "No, exit".
func TestPreComposerGateNamesAnUnknownDialog(t *testing.T) {
	out := capture(t, "dialog_trust")
	if matchesTrustDialog(out) {
		t.Fatal("fixture: the known marker matches; this no longer tests the fallback")
	}
	if got := preComposerGate(out); got != agent.UnansweredDialogGateName {
		t.Errorf("gate = %q, want %q", got, agent.UnansweredDialogGateName)
	}
	if got := preComposerGate(capture(t, "composer_empty")); got != "" {
		t.Errorf("gate over a composer = %q, want none", got)
	}
}
