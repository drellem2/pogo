package pi_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/drellem2/pogo/internal/pi"
)

func TestProviderDeclaresArgvReceiptHook(t *testing.T) {
	if pi.Provider.SubmitReceiptArgs == nil {
		t.Fatal("pi.Provider must declare SubmitReceiptArgs (drellem2/pogo#294)")
	}
	if pi.Provider.SubmitReceiptHook != nil {
		t.Fatal("pi must not install a hook into the agent's working directory")
	}
}

func TestRenderExtensionBakesTheHookArgv(t *testing.T) {
	argv := []string{"/opt/pogo dir/pogo", "hook", "prompt-submit"}
	src, err := pi.RenderExtension(argv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(src, "__POGO_HOOK_ARGV__") {
		t.Fatal("placeholder left in the rendered extension")
	}
	enc, _ := json.Marshal(argv)
	if !strings.Contains(src, "const HOOK_ARGV: string[] = "+string(enc)+";") {
		t.Fatalf("rendered extension does not carry the hook argv %s", enc)
	}
	for _, want := range []string{`pi.on("input"`, `pi.on("session_start"`, `".loaded"`, "POGO_SUBMIT_RECEIPT"} {
		if !strings.Contains(src, want) {
			t.Errorf("rendered extension lacks %s", want)
		}
	}
	if _, err := pi.RenderExtension(nil); err == nil {
		t.Error("an empty hook argv must be refused")
	}
}

func TestSubmitReceiptArgsWritesUnderPogoHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("POGO_HOME", home)
	pi.SetSubmitReceiptEnabled(true)

	args, err := pi.SubmitReceiptArgs([]string{"/bin/pogo", "hook", "prompt-submit"})
	if err != nil {
		t.Fatal(err)
	}
	path := pi.ExtensionPath()
	if len(args) != 2 || args[0] != "-e" || args[1] != path {
		t.Fatalf("args = %q, want [-e %s]", args, path)
	}
	if !strings.HasPrefix(path, home+string(filepath.Separator)) {
		t.Fatalf("extension %s is not under POGO_HOME %s", path, home)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `["/bin/pogo","hook","prompt-submit"]`) {
		t.Fatal("written extension does not carry the hook argv")
	}
	// Rewriting is safe and leaves no temp files behind.
	if _, err := pi.SubmitReceiptArgs([]string{"/new/pogo", "hook", "prompt-submit"}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(pi.ExtensionDir())
	if len(entries) != 1 {
		t.Fatalf("extension dir holds %d entries, want 1", len(entries))
	}
}

func TestSubmitReceiptArgsHonoursTheConfigSwitch(t *testing.T) {
	t.Setenv("POGO_HOME", t.TempDir())
	pi.SetSubmitReceiptEnabled(false)
	defer pi.SetSubmitReceiptEnabled(true)
	if _, err := pi.SubmitReceiptArgs([]string{"/bin/pogo"}); !errors.Is(err, pi.ErrReceiptHookDisabled) {
		t.Fatalf("disabled hook: got %v, want ErrReceiptHookDisabled", err)
	}
	if _, err := os.Stat(pi.ExtensionPath()); !os.IsNotExist(err) {
		t.Fatal("a disabled hook still wrote the extension")
	}
}
