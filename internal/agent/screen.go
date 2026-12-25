package agent

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
)

// What is on the harness's screen right now, and the rule every keystroke pogo
// sends by itself obeys: look first.
//
// A bare Enter was long called harmless because it "carries no content". That
// holds for a composer. On a confirmation dialog Enter is the answer, and the
// highlighted row is usually the approving one. Measured on Claude Code 2.1.358,
// spawned with --dangerously-skip-permissions: a shell command it cannot parse
// still raises "Do you want to proceed? ❯ 1. Yes / 2. No", and a bare Enter ran
// the command 7ms later.
//
// Text is not safe there either. A multi-line nudge typed at that dialog was
// swallowed without a trace, and it also cancelled the countdown after which
// the harness would have refused the command by itself, leaving "Yes"
// highlighted for whoever pressed Enter next.
//
// So the two kinds of keystroke have different rules:
//
//   - a bare Enter goes only to a screen that positively shows a composer;
//   - text goes anywhere but a screen that positively shows a dialog. An
//     unreadable screen does not stop it: a long-running turn can scroll the
//     composer out of the output ring, and withholding there would make a busy
//     agent unreachable.
//
// The screen is read from output pogod has already received, so a dialog drawn
// in the instant before the write can still be missed. That window is
// milliseconds; it used to be as long as the dialog was up.

// ScreenKind is what a harness's screen shows.
type ScreenKind int

const (
	// ScreenUnknown: neither shape was recognised, or the provider has no
	// reader. It is never evidence of a composer.
	ScreenUnknown ScreenKind = iota
	// ScreenComposer: the input box is on screen and takes the next Enter.
	ScreenComposer
	// ScreenDialog: something is asking for an answer, and Enter may give it.
	ScreenDialog
)

func (k ScreenKind) String() string {
	switch k {
	case ScreenComposer:
		return "composer"
	case ScreenDialog:
		return "dialog"
	}
	return "unknown"
}

// Screen is one reading of a harness's screen.
type Screen struct {
	Kind ScreenKind
	// Loaded is the unsubmitted text in the composer, "" when it is empty. A
	// placeholder or a suggested prompt is not loaded text.
	Loaded string
	// Text is the plain text of the last rows on screen.
	Text string
}

// UnansweredDialogGateName names a dialog pogo sees but has no specific name for.
const UnansweredDialogGateName = "confirmation dialog"

// ErrNotAtComposer means a bare Enter was withheld: the screen did not
// positively show a composer.
var ErrNotAtComposer = errors.New("bare return withheld: the screen does not show a composer")

// Screen reads the agent's current screen. A provider without a ReadScreen
// always reads ScreenUnknown.
func (a *Agent) Screen() Screen {
	if !a.canReadScreen() {
		return Screen{Text: a.GateScreen()}
	}
	return a.provider.ReadScreen(a.outputBuf.Last(a.outputBuf.Len()))
}

func (a *Agent) canReadScreen() bool {
	return a.provider != nil && a.provider.ReadScreen != nil
}

// PressEnter sends a bare Enter, and only to a screen that positively shows a
// composer. Otherwise it types nothing and returns ErrNotAtComposer.
func (a *Agent) PressEnter() error {
	if k := a.Screen().Kind; k != ScreenComposer {
		return fmt.Errorf("agent %q shows %s: %w", a.Name, k, ErrNotAtComposer)
	}
	return a.Nudge("")
}

// enterWithheld reports whether a bare Enter must not be sent, and logs why.
//
// A provider with no screen reader is let through, as before: it declares no
// dialog a mid-session Enter could answer, and its callers have just typed the
// text the Enter is for. The mid-session wedge detector, which acts long after
// anything was typed, does not get that allowance; see PressEnter.
func (a *Agent) enterWithheld(what string) bool {
	if a.heldAtGate(what) {
		return true
	}
	if !a.canReadScreen() {
		return false
	}
	if k := a.Screen().Kind; k != ScreenComposer {
		log.Printf("agent %s: %s withheld: the screen shows %s, not a composer", a.Name, what, k)
		return true
	}
	return false
}

// BlockingScreen names the screen a typed message would land on instead of the
// composer: a pre-composer gate, or a dialog that is up now. "" means none.
func (a *Agent) BlockingScreen() string {
	if gate := a.HeldGate(); gate != "" {
		return gate
	}
	if a.Screen().Kind == ScreenDialog {
		return UnansweredDialogGateName
	}
	return ""
}

// TranscriptGlob is the home-relative glob of this agent's session transcripts,
// or "" when its provider declares none.
func (a *Agent) TranscriptGlob() string {
	if a.provider == nil || a.provider.SessionTranscriptGlob == nil {
		return ""
	}
	return a.provider.SessionTranscriptGlob(a.Dir)
}

// screenSecret matches credential-shaped text: the value after a name that says
// it is one, and tokens recognisable by their own prefix.
var screenSecret = regexp.MustCompile(`(?i)((?:bearer|basic)\s+|[\w-]*(?:token|secret|passw(?:or)?d|api[_-]?key|credential)[\w-]*["']?\s*[=:]\s*["']?(?:bearer\s+)?)[^\s"']+` +
	`|\b(?:gh[pousr]_|github_pat_|sk-|xox[a-z]-|AKIA|eyJ)[\w.\-]{8,}`)

// RedactScreen makes screen text fit for a mail: a dialog quotes the command it
// asks about, and a command can carry a credential.
func RedactScreen(s string) string {
	return strings.TrimSpace(screenSecret.ReplaceAllString(s, "${1}[redacted]"))
}
