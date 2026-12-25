package claude

import (
	"regexp"
	"strings"

	"github.com/drellem2/pogo/internal/agent"
)

// readScreen is the provider's ReadScreen: does Claude Code show its composer,
// or a dialog?
//
// The shapes are from Claude Code 2.1.358 (testdata/claude_v2_1_358_*.raw). The
// composer is the box between two rules, with the mode bar under it:
//
//	────────────────────
//	❯ text
//	────────────────────
//	  ⏵⏵ bypass permissions on (shift+tab to cycle)
//
// A dialog has rows to choose from and a key hint as the last line:
//
//	Do you want to proceed?
//	❯ 1. Yes
//	  2. No
//	tab to amend · esc to cancel
//
// A visible composer does not rule a dialog out: text typed at a dialog opens a
// composer under it, and the dialog is still waiting. The mode bar is there too,
// so neither the composer nor the prompt-ready sentinels are enough alone.
//
// Anything else reads ScreenUnknown. That is the answer a reworded screen gets,
// and callers treat it as "not a composer".
func readScreen(output []byte) agent.Screen {
	scr := &screen{rows: map[int][]rune{}}
	scr.replay(output)
	rows := scr.lines()
	end := len(rows)
	for end > 0 && strings.TrimSpace(rows[end-1]) == "" {
		end--
	}
	rows = rows[:end]
	out := agent.Screen{Text: screenText(rows)}

	top, bottom, ok := composerBox(rows)
	if !ok {
		if showsDialog(rows) {
			out.Kind = agent.ScreenDialog
		}
		return out
	}
	if dialogAwaitsComposer(rows[:top]) {
		out.Kind = agent.ScreenDialog
		return out
	}
	out.Kind = agent.ScreenComposer

	var typed []string
	for i, row := range rows[top+1 : bottom] {
		if i == 0 {
			row = strings.TrimPrefix(strings.TrimSpace(row), trustHighlight)
		}
		typed = append(typed, strings.TrimSpace(row))
	}
	// A placeholder ("Try …") and a suggested next prompt are drawn in the box
	// with the cursor left in front of them; typed text has the cursor after
	// it. Colour does not tell them apart: agents under pogod render without it.
	if scr.row-scr.minRow == top+1 && scr.col <= composerTextCol {
		return out
	}
	out.Loaded = strings.TrimSpace(strings.Join(typed, "\n"))
	return out
}

// composerTextCol is the column of the first character typed into the composer,
// after "❯ ".
const composerTextCol = 2

// maxComposerFooterRows bounds how many rows may sit under the composer (mode
// bar, background tasks) and still leave it the thing at the bottom.
const maxComposerFooterRows = 12

// screenTextRows is how much of the screen Screen.Text keeps. A permission
// dialog with a wrapped command fits.
const screenTextRows = 24

// composerBox finds the composer's two rules, reading up from the bottom.
func composerBox(rows []string) (top, bottom int, ok bool) {
	for bottom = len(rows) - 1; bottom >= 0 && len(rows)-1-bottom <= maxComposerFooterRows; bottom-- {
		if isRule(rows[bottom]) {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(rows[bottom]), trustHighlight) {
			return 0, 0, false // a selectable row, or a box with no lower rule
		}
	}
	if bottom < 0 || !isRule(rows[bottom]) {
		return 0, 0, false
	}
	for top = bottom - 1; top >= 0; top-- {
		if isRule(rows[top]) {
			break
		}
	}
	if top < 0 || top+1 >= bottom || !strings.HasPrefix(rows[top+1], trustHighlight) {
		return 0, 0, false
	}
	return top, bottom, true
}

// isRule reports a full-width horizontal rule. A session name may be drawn into
// one, so it need not be all dashes.
func isRule(row string) bool {
	row = strings.TrimSpace(row)
	n := strings.Count(row, "─")
	return strings.HasPrefix(row, "──") && n >= 20 && n*2 > len([]rune(row))
}

var (
	// dialogHint is the key hint a dialog ends with, whitespace removed.
	dialogHint = regexp.MustCompile(`(?i)(esctocancel|entertoconfirm|entertoselect)`)
	// numberedRow is a numbered choice, whitespace removed.
	numberedRow = regexp.MustCompile(`^(❯)?\d+\.\S`)
)

const (
	// dialogHintRows is how far from the bottom the key hint may be, and
	// dialogChoiceRows the choices. Further up is transcript.
	dialogHintRows   = 3
	dialogChoiceRows = 10
)

// dialogAwaitsComposer reports whether the rows above a composer are a dialog
// waiting for it: the dialog's hint then reads "Send or clear your message to
// answer", directly above the box, and no choice is highlighted. Only that line
// counts. Everything else above a composer is transcript, which may well quote
// a dialog.
func dialogAwaitsComposer(rows []string) bool {
	for i := len(rows) - 1; i >= 0; i-- {
		if c := strings.ToLower(collapse(rows[i])); c != "" {
			return strings.Contains(c, "messagetoanswer")
		}
	}
	return false
}

// showsDialog reports whether rows, which hold no composer, end in a dialog: a
// key hint in the last few rows, or a highlighted numbered choice next to
// another one. An echoed prompt also starts with ❯, so one such row is not
// enough.
func showsDialog(rows []string) bool {
	var last []string // non-blank rows, bottom up, down to the nearest rule
	for i := len(rows) - 1; i >= 0 && !isRule(rows[i]) && len(last) < dialogChoiceRows; i-- {
		if c := collapse(rows[i]); c != "" {
			last = append(last, c)
		}
	}
	for i, c := range last {
		if i < dialogHintRows && dialogHint.MatchString(c) && len(c) < 160 {
			return true
		}
		if strings.HasPrefix(c, trustHighlight) && numberedRow.MatchString(c) {
			if i > 0 && numberedRow.MatchString(last[i-1]) || i+1 < len(last) && numberedRow.MatchString(last[i+1]) {
				return true
			}
		}
	}
	return false
}

// screenText is the last rows as text, blank ones and rules dropped.
func screenText(rows []string) string {
	var out []string
	for i := len(rows) - 1; i >= 0 && len(out) < screenTextRows; i-- {
		row := strings.TrimRight(rows[i], " \u00a0")
		if strings.Trim(row, " ─╌") == "" {
			continue
		}
		out = append([]string{row}, out...)
	}
	return strings.Join(out, "\n")
}
