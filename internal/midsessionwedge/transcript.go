package midsessionwedge

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/drellem2/pogo/internal/agent"
)

// A prompt taken in the middle of a turn leaves no receipt, but it does leave
// the transcript: Claude Code 2.1.358 writes a queue-operation row holding the
// text the moment it accepts one. That is what separates a nudge that arrived
// unreceipted from one a dialog swallowed, which leaves nothing.

// transcriptTail bounds how much of one transcript is read. They grow to
// hundreds of megabytes, and the rows wanted are minutes old.
const transcriptTail = 16 << 20

// transcriptSlack is how long before the recorded delivery a row may be dated.
// The delivery is recorded after the wait for its receipt, not when it is typed.
const transcriptSlack = 2 * time.Minute

// RegistryTranscript looks for a text in the named agent's session transcripts
// under home.
func RegistryTranscript(reg *agent.Registry, home string) TranscriptFunc {
	return func(name, text string, since time.Time) (found, ok bool) {
		if reg == nil || home == "" {
			return false, false
		}
		a := reg.Get(name)
		if a == nil {
			return false, false
		}
		glob := a.TranscriptGlob()
		if glob == "" {
			return false, false
		}
		paths, err := filepath.Glob(filepath.Join(home, glob))
		if err != nil {
			return false, false
		}
		return transcriptsHold(paths, text, since.Add(-transcriptSlack))
	}
}

// transcriptsHold reports whether any transcript took text as a prompt at or
// after since. ok is false when none could be read.
func transcriptsHold(paths []string, text string, since time.Time) (found, ok bool) {
	want := squash(text)
	if want == "" {
		return false, false
	}
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil || st.ModTime().Before(since) {
			continue
		}
		hit, err := transcriptHolds(p, st.Size(), want, since)
		if hit {
			return true, true
		}
		if err == nil {
			ok = true
		}
	}
	return false, ok
}

func transcriptHolds(path string, size int64, want string, since time.Time) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if size > transcriptTail {
		if _, err := f.Seek(size-transcriptTail, io.SeekStart); err != nil {
			return false, err
		}
	}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if promptRowHolds(line, want, since) {
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// promptRowHolds reports whether one transcript row is a prompt holding want.
// Tool results are user rows too, and may quote anything, so they are skipped.
func promptRowHolds(line []byte, want string, since time.Time) bool {
	var row struct {
		Type      string    `json:"type"`
		Timestamp time.Time `json:"timestamp"`
		Content   any       `json:"content"`
		Message   struct {
			Content any `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &row) != nil || row.Timestamp.Before(since) {
		return false
	}
	var content any
	switch row.Type {
	case "queue-operation":
		content = row.Content
	case "user":
		content = row.Message.Content
	default:
		return false
	}
	switch c := content.(type) {
	case string:
		return strings.Contains(squash(c), want)
	case []any:
		for _, block := range c {
			m, _ := block.(map[string]any)
			if s, _ := m["text"].(string); m["type"] == "text" && strings.Contains(squash(s), want) {
				return true
			}
		}
	}
	return false
}

// squash drops all whitespace: the harness may rewrap or trim a prompt.
func squash(s string) string { return strings.Join(strings.Fields(s), "") }
