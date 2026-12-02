package pi

// The pi half of confirmed nudge delivery (drellem2/pogo#294).
//
// Claude Code reports its own submissions through a UserPromptSubmit hook that
// pogod registers in the agent's working directory. pi has no settings-file
// hook, but it loads TypeScript extensions, and an extension can listen to pi's
// `input` event. So pogod ships one: submitreceipt.ts, embedded in the binary.
//
// Where it lives is the point of the design. pi would also auto-discover an
// extension from .pi/extensions in the working directory, but that directory
// is the user's repository, and pi loads project-local extensions only from a
// trusted project. pogod therefore writes the file under $POGO_HOME, which pogo
// owns, and passes it with `-e <path>`. Nothing is written into the agent's
// working directory, and nothing is installed by the user.
//
// That is also why pi does not use Provider.SubmitReceiptHook. That contract
// installs a hook INTO a directory; this one installs a file pogo owns and
// returns the argv that loads it (Provider.SubmitReceiptArgs).

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/drellem2/pogo/internal/agent"
)

//go:embed submitreceipt.ts
var submitReceiptSource string

// hookArgvPlaceholder is the token in submitreceipt.ts that pogod replaces
// with the JSON-encoded hook argv.
const hookArgvPlaceholder = "__POGO_HOOK_ARGV__"

// ExtensionFileName is the name of the extension file pogod writes.
const ExtensionFileName = "pogo-submit-receipt.ts"

// ExtensionFlag is pi's flag for loading one extension file.
const ExtensionFlag = "-e"

// receiptHookDisabled is set by pogod from [agents] pi_receipt_hook = false.
var receiptHookDisabled atomic.Bool

// ErrReceiptHookDisabled is returned by SubmitReceiptArgs when configuration
// has turned the pi receipt hook off.
var ErrReceiptHookDisabled = errors.New("pi submission-receipt hook disabled by [agents] pi_receipt_hook = false")

// SetSubmitReceiptEnabled turns the pi submission-receipt hook on or off for
// every later pi spawn. pogod calls it once at startup from
// [agents] pi_receipt_hook. Off means pi agents are nudged with wait-idle, as
// they were before the hook existed.
func SetSubmitReceiptEnabled(on bool) { receiptHookDisabled.Store(!on) }

// ExtensionDir returns where pogod writes pi extensions:
// $POGO_HOME/agents/pi-extensions. It is under POGO_HOME so an isolated
// daemon never writes into the real user's state (mg-3dc3).
func ExtensionDir() string {
	return filepath.Join(agent.PromptDir(), "pi-extensions")
}

// ExtensionPath returns the full path of the receipt extension file.
func ExtensionPath() string {
	return filepath.Join(ExtensionDir(), ExtensionFileName)
}

// RenderExtension returns submitreceipt.ts with the hook argv filled in.
func RenderExtension(hookArgv []string) (string, error) {
	if len(hookArgv) == 0 {
		return "", errors.New("no hook command for the pi receipt extension")
	}
	enc, err := json.Marshal(hookArgv)
	if err != nil {
		return "", fmt.Errorf("encode hook argv: %w", err)
	}
	if strings.Count(submitReceiptSource, hookArgvPlaceholder) != 1 {
		return "", errors.New("embedded pi receipt extension has no single hook placeholder")
	}
	return strings.Replace(submitReceiptSource, hookArgvPlaceholder, string(enc), 1), nil
}

// SubmitReceiptArgs writes the receipt extension under $POGO_HOME and returns
// the argv that loads it: `-e <path>`. It is pi.Provider.SubmitReceiptArgs.
//
// The file is written to a temp name and renamed into place, so a pi starting
// at the same moment as another spawn never reads a half-written file. Every
// spawn rewrites it, which also refreshes the baked-in pogo path after pogod
// moves.
func SubmitReceiptArgs(hookArgv []string) ([]string, error) {
	if receiptHookDisabled.Load() {
		return nil, ErrReceiptHookDisabled
	}
	src, err := RenderExtension(hookArgv)
	if err != nil {
		return nil, err
	}
	dir := ExtensionDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ExtensionFileName+".tmp-*")
	if err != nil {
		return nil, fmt.Errorf("write pi receipt extension: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(src); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, fmt.Errorf("write pi receipt extension: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return nil, fmt.Errorf("write pi receipt extension: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		os.Remove(tmpName)
		return nil, fmt.Errorf("write pi receipt extension: %w", err)
	}
	path := ExtensionPath()
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return nil, fmt.Errorf("install pi receipt extension: %w", err)
	}
	return []string{ExtensionFlag, path}, nil
}
