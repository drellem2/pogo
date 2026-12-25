package gitgc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// knownToolDirs are dot directories that commonly sit at the top of a source
// tree and are no version control system's. A plain leftover holds them because
// its repository tracked them, or because a tool cached something there. The
// list errs short: a missing entry keeps a folder that could have gone, a wrong
// one deletes work.
var knownToolDirs = map[string]bool{
	".cache":        true,
	".circleci":     true,
	".claude":       true,
	".codex":        true,
	".config":       true,
	".cursor":       true,
	".devcontainer": true,
	".gemini":       true,
	".githooks":     true,
	".github":       true,
	".gitlab":       true,
	".gradle":       true,
	".husky":        true,
	".idea":         true,
	".lake":         true,
	".mypy_cache":   true,
	".next":         true,
	".pogo":         true,
	".pytest_cache": true,
	".ruff_cache":   true,
	".terraform":    true,
	".tox":          true,
	".venv":         true,
	".vscode":       true,
	".yarn":         true,
}

// orphanDirWork says why dir, a finished polecat's folder with no .git, may
// still be a checkout holding work, or "" when nothing at its top level suggests
// so. pogo cannot ask another tool what was committed, so the marker alone is
// the reason, and a folder that cannot be listed is one too.
func orphanDirWork(dir string) string {
	marker, err := otherCheckoutMarker(dir)
	if err != nil {
		return fmt.Sprintf("it could not be read (%v)", err)
	}
	if marker != "" {
		return fmt.Sprintf("it is a checkout pogo cannot read (%s is not git's)", marker)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Sprintf("it could not be read (%v)", err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, ".") || knownToolDirs[name] {
			continue
		}
		if !e.IsDir() {
			// A tool's directory may be linked in from elsewhere.
			if fi, err := os.Stat(filepath.Join(dir, name)); err != nil || !fi.IsDir() {
				continue
			}
		}
		return fmt.Sprintf("it may be a checkout pogo cannot read (%s is not a tool folder it knows)", name)
	}
	return ""
}
