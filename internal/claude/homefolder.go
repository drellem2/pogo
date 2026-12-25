package claude

import (
	"os"
	"path/filepath"
)

// HomeFolderGateName is the gate's name when the trust dialog is about the home
// folder or a folder that holds it. pogo never answers that one: Yes would let
// anything under the home folder run code, and the row does not say so. It is
// the ordinary "Yes, I trust this folder" (Claude Code 2.1.358, mg-b8180).
const HomeFolderGateName = "home folder trust dialog"

// HomeFolderRemedy is what to do about it. Answering by hand does not help: Yes
// there lasts for one session (2.1.358).
const HomeFolderRemedy = "start the agent in a folder of its own, not in the home folder or a folder that holds it"

// holdsHome reports whether dir is the home folder or a folder that holds it,
// however dir is spelled: folders are compared by identity, so symlinks and
// letter case do not matter. An empty dir is pogod's own working directory,
// which is where such an agent starts. If either folder cannot be read it
// reports true, because the caller must not press Enter on a guess.
func holdsHome(dir string) bool {
	if dir == "" {
		dir = "."
	}
	target, err := os.Stat(dir)
	if err != nil {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil {
		return true
	}
	// Both spellings of home: when home is itself a symlink, the folder the
	// link sits in holds it too.
	for _, p := range []string{home, resolved} {
		for {
			if fi, err := os.Stat(p); err == nil && os.SameFile(fi, target) {
				return true
			}
			parent := filepath.Dir(p)
			if parent == p {
				break
			}
			p = parent
		}
	}
	return false
}
