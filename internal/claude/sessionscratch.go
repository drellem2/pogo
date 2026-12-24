package claude

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// SessionScratchDirs lists the per-SESSION scratch folders Claude Code keeps
// beside the per-workdir ones SessionTempDir names, each mapped to the working
// directories of the sessions it was made for. An empty value means the owner
// could not be established.
//
// The folder is <temp root>/s/<12 digits>, and the digits do not spell a
// workdir. Checked on 2026-12-24 against 940 recorded sessions, Claude Code
// 2.1.331 to 2.1.358, without an exception: they are the first 8 bytes of
// sha256(session id), big-endian, mod 10^12. The session id is the basename of
// the session's transcript, ~/.claude/projects/<slug of start cwd>/<id>.jsonl.
//
// The derivation alone names no owner. The transcript must also carry the
// harness's own environment record naming the same folder, and the cwd it
// starts with must encode to the directory it is filed under. So a harness that
// changes any of this yields unknown owners, not wrong ones.
func SessionScratchDirs() (map[string][]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return sessionScratchDirs(sessionTempRoot(os.Getenv("CLAUDE_CODE_TMPDIR"), os.Getuid()),
		filepath.Join(home, ".claude", "projects"))
}

func sessionScratchDirs(tempRoot, projects string) (map[string][]string, error) {
	root := filepath.Join(tempRoot, "s")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	dirs := map[string][]string{}
	for _, e := range entries {
		if e.IsDir() {
			dirs[filepath.Join(root, e.Name())] = nil
		}
	}
	if len(dirs) == 0 {
		return dirs, nil
	}
	transcripts, err := filepath.Glob(filepath.Join(projects, "*", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	for _, tr := range transcripts {
		name := scratchName(strings.TrimSuffix(filepath.Base(tr), ".jsonl"))
		dir := filepath.Join(root, name)
		if _, ok := dirs[dir]; !ok {
			continue
		}
		workdir, err := scratchWorkdir(tr, name)
		if err != nil {
			return nil, fmt.Errorf("read session transcript %s: %w", tr, err)
		}
		if workdir != "" {
			dirs[dir] = append(dirs[dir], workdir)
		}
	}
	return dirs, nil
}

// scratchName is Claude Code's scratch folder name for a session id.
func scratchName(sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return fmt.Sprintf("%012d", binary.BigEndian.Uint64(sum[:8])%1_000_000_000_000)
}

// scratchWorkdir returns the directory the session recorded in transcript was
// started in, or "" unless the transcript confirms that the session's scratch
// folder is called name. Only the harness's structured environment record
// confirms it: transcripts also quote other sessions' folders, in prompts and
// in command output.
func scratchWorkdir(transcript, name string) (string, error) {
	f, err := os.Open(transcript)
	if err != nil {
		return "", err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	start := ""
	for {
		line, err := r.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if (start == "" && bytes.Contains(line, []byte(`"cwd"`))) || bytes.Contains(line, []byte(`"scratchpadDirectory"`)) {
			var rec struct {
				Type       string `json:"type"`
				Cwd        string `json:"cwd"`
				Attachment struct {
					Type     string `json:"type"`
					Snapshot struct {
						ScratchpadDirectory string `json:"scratchpadDirectory"`
					} `json:"snapshot"`
				} `json:"attachment"`
			}
			// A line of another shape is not the record looked for.
			if json.Unmarshal(line, &rec) == nil {
				if start == "" {
					start = rec.Cwd
				}
				pad := rec.Attachment.Snapshot.ScratchpadDirectory
				if rec.Type == "attachment" && rec.Attachment.Type == "environment" && pad != "" &&
					filepath.Base(filepath.Dir(pad)) == name {
					if start == "" || projectSlug(start) != filepath.Base(filepath.Dir(transcript)) {
						return "", nil
					}
					return start, nil
				}
			}
		}
		if err != nil {
			return "", nil
		}
	}
}
