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
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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

// extensionSource is the extension text pogod renders. A variable so the live
// fallback test can substitute a drifted extension (export_test.go).
var extensionSource = submitReceiptSource

// RenderExtension returns submitreceipt.ts with the hook argv filled in.
func RenderExtension(hookArgv []string) (string, error) {
	if len(hookArgv) == 0 {
		return "", errors.New("no hook command for the pi receipt extension")
	}
	enc, err := json.Marshal(hookArgv)
	if err != nil {
		return "", fmt.Errorf("encode hook argv: %w", err)
	}
	if strings.Count(extensionSource, hookArgvPlaceholder) != 1 {
		return "", errors.New("embedded pi receipt extension has no single hook placeholder")
	}
	return strings.Replace(extensionSource, hookArgvPlaceholder, string(enc), 1), nil
}

// SubmitReceiptArgs writes the receipt extension under $POGO_HOME, checks that
// binary loads it (preflight, below), and returns the argv that loads it:
// `-e <path>`. It is pi.Provider.SubmitReceiptArgs.
//
// The file is written to a temp name and renamed into place, so a pi starting
// at the same moment as another spawn never reads a half-written file. Every
// spawn rewrites it, which also refreshes the baked-in pogo path after pogod
// moves.
func SubmitReceiptArgs(binary string, hookArgv []string) ([]string, error) {
	if receiptHookDisabled.Load() {
		return nil, ErrReceiptHookDisabled
	}
	src, err := RenderExtension(hookArgv)
	if err != nil {
		return nil, err
	}
	if err := writeExtension(src); err != nil {
		return nil, err
	}
	if err := preflight(binary, src); err != nil {
		return nil, err
	}
	return []string{ExtensionFlag, ExtensionPath()}, nil
}

func writeExtension(src string) error {
	dir := ExtensionDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ExtensionFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("write pi receipt extension: %w", err)
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write pi receipt extension: %w", err)
	}
	if _, err := tmp.WriteString(src); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmpName, ExtensionPath()); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("install pi receipt extension: %w", err)
	}
	return nil
}

// Preflight.
//
// pi EXITS at startup when an -e extension fails to load: a factory that
// throws, a file its loader cannot parse, a missing path (measured on pi
// 0.80.3: exit 1 in ~0.5s, review of PR #311). The extension guards its own
// factory, but it cannot guard against a loader change or a pi too old to
// know -e, and a pi agent that will not start is far worse than one on
// wait-idle. So before -e goes on any command, pogod runs
//
//	<binary> -e <extension> --list-models
//
// with POGO_PI_RECEIPT_PROBE set. --list-models loads extensions, prints, and
// exits in under half a second without starting a session or a model request.
// pi exits 0 there whether or not the extension loaded, so the verdict is the
// probe file the extension writes after registering its handlers, never the
// exit status. No probe file means no -e, and the agent runs on wait-idle.
//
// The verdict is cached per (resolved binary, its size and mtime, extension
// text), so a fleet pays the half-second once per pi install, and upgrading pi
// re-runs it. A verdict reached by TIMEOUT is cached only for
// preflightTimeoutTTL: a slow run under host load says nothing about the
// extension, and caching it for good would leave pi agents on wait-idle until
// pogod restarts.
//
// The preflight runs inside Registry.Spawn, which holds the registry lock, so
// its bound is also how long one slow first pi spawn can hold up other spawns
// and registry reads. That is why the bound is short: a measured run takes
// ~0.4s.

// preflightTimeout bounds one preflight run.
var preflightTimeout = 5 * time.Second

// preflightTimeoutTTL is how long a timed-out verdict is remembered.
var preflightTimeoutTTL = 5 * time.Minute

// preflightRuns counts preflight executions (cache misses). Read by tests.
var preflightRuns atomic.Int64

type preflightVerdict struct {
	err     error
	expires time.Time // zero: never
}

// ProbeEnv is the variable that puts the extension in preflight mode.
const ProbeEnv = "POGO_PI_RECEIPT_PROBE"

var (
	preflightMu    sync.Mutex
	preflightCache = map[string]preflightVerdict{}
)

func preflight(binary, src string) error {
	resolved, key, err := preflightKey(binary, src)
	if err != nil {
		return fmt.Errorf("pi receipt extension preflight: %w", err)
	}
	preflightMu.Lock()
	defer preflightMu.Unlock()
	if v, ok := preflightCache[key]; ok && (v.expires.IsZero() || time.Now().Before(v.expires)) {
		return v.err
	}
	preflightRuns.Add(1)
	err, timedOut := runPreflight(resolved)
	v := preflightVerdict{err: err}
	if timedOut {
		v.expires = time.Now().Add(preflightTimeoutTTL)
	}
	preflightCache[key] = v
	return err
}

func preflightKey(binary, src string) (string, string, error) {
	if binary == "" {
		return "", "", errors.New("no pi binary")
	}
	path := binary
	if !strings.ContainsRune(binary, filepath.Separator) {
		p, err := exec.LookPath(binary)
		if err != nil {
			return "", "", fmt.Errorf("resolve %s: %w", binary, err)
		}
		path = p
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", fmt.Errorf("resolve %s: %w", path, err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(src))
	return path, fmt.Sprintf("%s|%d|%d|%x", real, fi.Size(), fi.ModTime().UnixNano(), sum), nil
}

// runPreflight runs one preflight. timedOut reports that it was cut off by
// preflightTimeout rather than answered.
func runPreflight(binary string) (err error, timedOut bool) {
	probe, err := os.CreateTemp(ExtensionDir(), "preflight-*.ok")
	if err != nil {
		return fmt.Errorf("pi receipt extension preflight: %w", err), false
	}
	probePath := probe.Name()
	probe.Close()
	os.Remove(probePath)
	defer os.Remove(probePath)

	ctx, cancel := context.WithTimeout(context.Background(), preflightTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, ExtensionFlag, ExtensionPath(), "--list-models")
	// A pogo-owned cwd: pi must not pick up a repository's project-local .pi.
	cmd.Dir = ExtensionDir()
	// Rooted in os.Environ() so the git ceiling is inherited (gitceiling).
	// Later entries win in os/exec, so this blanks any inherited receipt path
	// (the probe must record nothing) and sets the probe file.
	cmd.Env = append(os.Environ(), "POGO_SUBMIT_RECEIPT=", ProbeEnv+"="+probePath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()

	if _, err := os.Stat(probePath); err == nil {
		return nil, false
	}
	timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
	msg := strings.TrimSpace(stderr.String())
	if len(msg) > 300 {
		msg = msg[len(msg)-300:]
	}
	return fmt.Errorf("%s did not load the pi receipt extension in its preflight "+
		"(%s %s %s --list-models: err=%v, stderr=%q); starting pi WITHOUT -e so the "+
		"agent starts at all (timed out: %v)", binary, binary, ExtensionFlag, ExtensionPath(), runErr, msg, timedOut), timedOut
}
