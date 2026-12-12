package alerts

import (
	"os/exec"
	"testing"

	"github.com/drellem2/pogo/internal/mgcontract"
)

func mg(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("mg", args...).CombinedOutput(); err != nil {
		t.Fatalf("mg %v: %v\n%s", args, err, out)
	}
}

// TestMGBoxExistsAgainstRealMg runs the REAL mg on a scratch store. Every other
// test here stubs the probe or execCommand, and that is how a probe that
// answered false for every box shipped (mg-54f99).
func TestMGBoxExistsAgainstRealMg(t *testing.T) {
	mgcontract.Require(t, mgcontract.MailListBoxJSONSplitsItsStreams)
	t.Setenv("MG_ROOT", t.TempDir())
	want := func(state, box string, exists bool) {
		t.Helper()
		if got := MGBoxExists(box); got != exists {
			t.Errorf("%s: MGBoxExists(%q) = %v, want %v", state, box, got, exists)
		}
	}

	want("empty store", "boxa", false)
	mg(t, "mail", "register", "boxa")
	want("registered, empty", "boxa", true)
	for _, state := range []string{"1 unread", "2 unread", "3 unread"} {
		mg(t, "mail", "send", "boxa", "--from=tester", "--subject="+state, "--body=b")
		want(state, "boxa", true)
	}
	want("unknown box beside a full one", "zzz-nope", false)
	want("empty name", "", false)

	// End to end through the seam: the route is taken, nothing falls back.
	evs := withRoutes(t, map[Name]Route{
		RefineryMerged: {To: "boxa", Match: "human", Fallback: "human", Source: "k"},
	}, MGBoxExists)
	via, log := recorder(nil)
	_ = Mail(RefineryMerged, via, "human", "refinery", "s", "b")
	if len(*log) != 1 || (*log)[0].to != "boxa" || len(*evs) != 0 {
		t.Errorf("sent %+v events %+v, want one send to boxa and no event", *log, *evs)
	}
}

// Every failure answers false, whatever it printed before failing.
func TestMGBoxExistsIsFalseOnFailure(t *testing.T) {
	old := execCommand
	t.Cleanup(func() { execCommand = old })
	for name, script := range map[string]string{
		"non-zero exit":             `echo '{"mailbox":"b","exists":true}' >&2; echo '{"id":"1"}'; exit 1`,
		"no output":                 `true`,
		"prose on stderr":           `echo 'mailbox b exists' >&2`,
		"unparseable stdout":        `echo garbage`,
		"garbage stdout, a summary": `echo garbage; echo '{"mailbox":"b","exists":true}' >&2`,
	} {
		execCommand = func(string, ...string) *exec.Cmd { return exec.Command("sh", "-c", script) }
		if MGBoxExists("b") {
			t.Errorf("%s: MGBoxExists = true, want false", name)
		}
	}
	execCommand = func(string, ...string) *exec.Cmd { return exec.Command("/nonexistent/mg") }
	if MGBoxExists("b") {
		t.Error("mg absent: MGBoxExists = true, want false")
	}
	// Positive control: the same stub, succeeding, with prose beside the summary.
	execCommand = func(string, ...string) *exec.Cmd {
		return exec.Command("sh", "-c", `echo 'note: hi' >&2; echo '{"mailbox":"b","unread":0,"exists":true}' >&2`)
	}
	if !MGBoxExists("b") {
		t.Error("control: MGBoxExists = false for a summary on stderr")
	}
}
