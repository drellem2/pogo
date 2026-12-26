package agent

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/drellem2/pogo/internal/gitgc"
	"github.com/drellem2/pogo/internal/testsandbox"
	"github.com/drellem2/pogo/internal/turnlog"
)

func TestExpandTemplate(t *testing.T) {
	// Create a temp template file
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "polecat.md")
	content := `You are a polecat. Your task: {{.Task}}

Work item ID: {{.Id}}
Repository: {{.Repo}}

## Details

{{.Body}}
`
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	vars := TemplateVars{
		Task: "Fix the auth bug",
		Body: "The OAuth tokens expire too early.\nSee issue #42.",
		Id:   "gt-a3f",
		Repo: "/home/user/projects/myapp",
	}

	result, err := ExpandTemplate(tmplPath, vars)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(result, "Fix the auth bug") {
		t.Errorf("expected task in output, got: %s", result)
	}
	if !strings.Contains(result, "gt-a3f") {
		t.Errorf("expected id in output, got: %s", result)
	}
	if !strings.Contains(result, "/home/user/projects/myapp") {
		t.Errorf("expected repo in output, got: %s", result)
	}
	if !strings.Contains(result, "OAuth tokens expire too early") {
		t.Errorf("expected body in output, got: %s", result)
	}
}

func TestExpandTemplateBranch(t *testing.T) {
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "polecat.md")
	content := `pogo refinery submit polecat-{{.Id}} --target={{if .Branch}}{{.Branch}}{{else}}main{{end}}`
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	// With branch specified
	vars := TemplateVars{Id: "gt-a3f", Branch: "feature/foo"}
	result, err := ExpandTemplate(tmplPath, vars)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result, "--target=feature/foo") {
		t.Errorf("expected --target=feature/foo, got: %s", result)
	}

	// Without branch — should default to main
	vars2 := TemplateVars{Id: "gt-a3f"}
	result2, err := ExpandTemplate(tmplPath, vars2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result2, "--target=main") {
		t.Errorf("expected --target=main, got: %s", result2)
	}
}

func TestExpandTemplateEmptyVars(t *testing.T) {
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "minimal.md")
	content := `You are a polecat. Task: {{.Task}}`
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ExpandTemplate(tmplPath, TemplateVars{})
	if err != nil {
		t.Fatal(err)
	}

	expected := "You are a polecat. Task: "
	if result != expected {
		t.Errorf("expected %q, got %q", expected, result)
	}
}

func TestExpandTemplatePlainMarkdown(t *testing.T) {
	// A prompt file with no template variables should pass through unchanged
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "crew.md")
	content := "You are arch, the co-architect.\n\nYour job is to review designs.\n"
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	result, err := ExpandTemplate(tmplPath, TemplateVars{})
	if err != nil {
		t.Fatal(err)
	}

	if result != content {
		t.Errorf("plain markdown should pass through unchanged\ngot: %q\nwant: %q", result, content)
	}
}

func TestExpandTemplateToFile(t *testing.T) {
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "polecat.md")
	content := `Task: {{.Task}} ({{.Id}})`
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	vars := TemplateVars{Task: "Deploy hotfix", Id: "gt-x1"}
	path, err := ExpandTemplateToFile(tmplPath, "expandfixture", vars)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	expected := "Task: Deploy hotfix (gt-x1)"
	if string(data) != expected {
		t.Errorf("expected %q in file, got %q", expected, string(data))
	}
}

// TestShippedTemplatesOmitRecentActivity pins the removal of the
// recent-activity context block (gh #157, mg-08ff3; it was added by mg-b372).
// Spawn no longer captures git log for the prompt — an agent that wants it
// runs git — so a template that re-gains the section would render nothing
// but its gate. Re-adding it is a deliberate decision, not a stray edit.
func TestShippedTemplatesOmitRecentActivity(t *testing.T) {
	for _, name := range []string{"prompts/templates/polecat.md", "prompts/templates/polecat-qa.md", "prompts/templates/polecat-build-pr.md", "prompts/templates/polecat-triage.md", "prompts/templates/polecat-review.md", "prompts/templates/polecat-architect.md"} {
		data, err := defaultPrompts.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		body := string(data)
		for _, banned := range []string{
			".RecentCommits",
			".RecentFiles",
			"## Recent activity",
		} {
			if strings.Contains(body, banned) {
				t.Errorf("%s: %q must not appear in template body", name, banned)
			}
		}
	}
}

// killRule returns the kill-by-PID bullet of a prompt: from its headline to the
// next top-level bullet. Empty when the prompt has none.
func killRule(body string) string {
	const head = "- **Kill by PID only, never by a pattern.**"
	i := strings.Index(body, head)
	if i < 0 {
		return ""
	}
	rule := body[i:]
	if j := strings.Index(rule, "\n- "); j >= 0 {
		rule = rule[:j]
	}
	return rule
}

// TestShippedPromptsTeachKillByPIDOnly guards the kill rule in every prompt that
// drives a shell (mg-8c9c, mg-4d242). Four polecat sessions once ran a
// machine-wide `pkill -f "sleep N"`; every pogo poller idles in `sleep
// $INTERVAL` under `set -euo pipefail`, so the pollers, the watchdog among them,
// died with it. The first fix still allowed a pattern anchored to a path. That
// is not safe either: a path does not say who started a process. So the rule is
// now a pid the agent noted itself, checked against its start time because pids
// are reused.
//
// The rule must be the same text in all eight prompts.
func TestShippedPromptsTeachKillByPIDOnly(t *testing.T) {
	names := []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-triage.md",
		"prompts/templates/polecat-review.md",
		"prompts/templates/polecat-architect.md",
		"prompts/mayor.md",
		"prompts/crew/doctor.md",
	}
	var first string
	for _, name := range names {
		data, err := defaultPrompts.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		rule := killRule(string(data))
		if rule == "" {
			t.Errorf("%s: the kill-by-PID rule is missing", name)
			continue
		}
		if first == "" {
			first = rule
		} else if rule != first {
			t.Errorf("%s: the kill rule differs from the one in %s; it must be the same in all of them", name, names[0])
		}
		for _, want := range []string{
			// The prohibition, and its one-line why: agents obey rules they
			// understand.
			"No `pkill`, and no `pgrep` or `ps | grep` whose output goes to `kill`",
			"does not say who started a process",
			// The replacements, without which the rule gets ignored.
			"pogo agent stop <name>",
			"note its pid and start time",
			`ps -o lstart= -p "$PID"`,
			`kill "$PID"`,
			"if it differs or the process is gone, kill nothing",
			"walking down from that pid",
			"No pid noted: stop nothing, and report what is running",
		} {
			if !strings.Contains(rule, want) {
				t.Errorf("%s: expected %q in the kill rule", name, want)
			}
		}
	}

	// doctor acts on what check-orphans reports: pids it did not note itself.
	// Its exception sits beside the shared rule, so the rule stays identical.
	doctor, err := defaultPrompts.ReadFile("prompts/crew/doctor.md")
	if err != nil {
		t.Fatalf("read embedded doctor.md: %v", err)
	}
	const exception = "- **The one exception to that rule is a pid that `pogo check-orphans` names.** Re-check that its owner is gone"
	if !strings.Contains(string(doctor), killRule(string(doctor))+"\n"+exception) {
		t.Errorf("crew/doctor.md: the check-orphans exception must follow the kill rule directly; without it the rule forbids the job check-orphans gives doctor")
	}
}

// TestShippedTemplatesRequireTrappedCleanup guards the rule that background work
// arms its cleanup from a `trap` rather than leaving it as a trailing statement
// (mg-c675). A {{.Worker}} generating synthetic load to reproduce a
// load-sensitive flake wrote `jobs -p | xargs kill` as the last line of the
// command; it was stopped before reaching it, 20 busy-loops reparented to
// launchd, and they held ~87% of the host for 41 minutes — failing an unrelated
// branch's merge gate and corrupting the load thresholds two open investigations
// had recorded.
//
// As with the pkill ban, a bare prohibition is not enough: each prompt must
// carry the REPLACEMENT (the trap, armed first) and the reason a trailing line
// is not equivalent (stop does not kill descendants; they reparent and keep
// running).
//
// It must also carry the two measured corrections to the OBVIOUS remedy, which
// is why they are pinned individually. `trap 'jobs -p | xargs kill' EXIT` — the
// form the ticket recommended — cleans up nothing on this fleet, twice over:
// `jobs -p` is empty in a non-interactive shell because job control is off under
// `zsh -c`, and a bare EXIT trap does not run on SIGTERM (measured: with no
// signal list every child survived every SIGTERM; with `EXIT INT TERM HUP` none
// did). A prompt that keeps the rule but loses either correction hands the
// {{.Worker}} a cleanup that looks armed and is not, which is strictly worse
// than the trailing line it replaced.
func TestShippedTemplatesRequireTrappedCleanup(t *testing.T) {
	names := []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-triage.md",
		"prompts/templates/polecat-review.md",
		"prompts/templates/polecat-architect.md",
	}
	for _, name := range names {
		data, err := defaultPrompts.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		body := string(data)
		for _, want := range []string{
			// The replacement, in a form that can be pasted. The signal list is
			// part of it: EXIT alone was measured NOT firing on SIGTERM.
			`trap 'kill "${PIDS[@]}" 2>/dev/null; exit' EXIT INT TERM HUP`,
			// Armed BEFORE the work starts — a trap set afterwards has the same
			// hole as the trailing line it replaces.
			"**before** you start the work",
			// The two ways the obvious version fails, both measured. Without
			// these the reader writes the version from the ticket, which cleans
			// up nothing: `jobs -p` is empty under `zsh -c`, and a bare EXIT
			// trap does not run on SIGTERM.
			"`jobs -p` is **empty** in a non-interactive shell",
			"**alone does not fire on SIGTERM**",
			// What the fleet does NOT do for you, which is the whole reason the
			// polecat has to.
			"reparent to launchd",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: expected %q in template body (mg-c675)", name, want)
			}
		}
	}
}

// TestShippedTemplatesRequireCoreBudget guards the core-budget clause in every
// shipped {{.Worker}} template (mg-8128). Of the three load-bearing prompt
// hazards this file pins, this was the only one with no corpus assertion —
// `grep POGO_WORKER_CORES internal/agent/prompt_test.go` returned nothing —
// and it is the one where the prose IS the mechanism. The clause says so in
// its own text: nothing enforces the budget, because both dispatch gates count
// WORKERS, not cores. The pkill ban and the trapped cleanup are guarded
// hazards with narrower blast radii; this one is unenforced by construction,
// so its continued presence in all six templates is the only guard there is.
//
// Two measured incidents sit behind it and recur if it is dropped:
//   - mg-eb47 (2026-08-12): one Lean build held 9.0 of 10 cores across 11+
//     processes while the per-repo cap read one-of-three; fourteen queued items
//     were undispatchable for 22 minutes.
//   - mg-6476 (2026-08-14, measured by pdd84): a pre-submit gate's numpy step
//     self-parallelised to ~4.4 cores against a budget of 3 and drove
//     `pogo host load` to HOLD — while every `-j` in that gate was correct.
//
// BOTH HALVES are pinned, and that is the point of the test rather than a
// thoroughness flourish. The original mg-1d05 defect was not a missing bullet:
// the bullet existed and enumerated too narrowly, covering only the commands a
// worker TYPES. An assertion on the bullet's existence alone would pass against
// the pre-4dd1b9d text and would not have caught it. So the shell-flag
// enumeration and the self-parallelising-library enumeration are each anchored
// on their own tokens, and a future narrowing of either fails here.
//
// The templates are EXPANDED rather than read raw, for two reasons. The clause
// sits inside `{{if .WorkerCores}}`, so a raw read cannot tell a clause that
// renders from one stranded behind a gate that never fires. And the direction
// of the in-code claim — that these APIs report the HOST's cores, not the
// worker's share — is carried by two template actions whose values must land
// the right way round; deliberately unlike numbers (7 of 64) make that
// checkable instead of coincidental.
func TestShippedTemplatesRequireCoreBudget(t *testing.T) {
	const (
		workerCores = 7
		hostCores   = 64
	)
	// The six shipped worker templates, DISCOVERED rather than listed. The
	// defect this test exists to close is a hazard clause that is present in
	// the corpus and unasserted for one member of it; a hardcoded list is the
	// same defect one template later, and it fails silently — a seventh
	// template would ship unguarded and every assertion here would still be
	// green. So the directory is walked and the result is checked against what
	// is expected: a template that appears or disappears fails here, and
	// covering it becomes a decision somebody makes rather than one nobody
	// notices.
	const dir = "prompts/templates"
	entries, err := fs.ReadDir(defaultPrompts, dir)
	if err != nil {
		t.Fatalf("read embedded %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".md" {
			continue
		}
		names = append(names, path.Join(dir, e.Name()))
	}
	sort.Strings(names)
	expected := []string{
		"prompts/templates/polecat-architect.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-review.md",
		"prompts/templates/polecat-triage.md",
		"prompts/templates/polecat.md",
	}
	if !slices.Equal(names, expected) {
		t.Fatalf("the shipped worker templates have changed:\n got %v\nwant %v\n"+
			"Cover the new template with the core-budget assertions below and add "+
			"it here, or remove it from both. Leaving this list stale is the exact "+
			"failure this test was written for: a clause asserted everywhere except "+
			"the one template that lost it.", names, expected)
	}

	wants := []struct{ what, want string }{
		// The rule, and the two env vars that carry it. WorkerCoresEnv and
		// HostCoresEnv are referenced through their constants so a rename of
		// either fails here rather than leaving the prompt naming a variable
		// nothing sets.
		{"the rule itself", "**You have a CORE BUDGET"},
		{"the budget variable", "`$" + WorkerCoresEnv + "`"},
		{"the denominator variable", "`$" + HostCoresEnv + "` is the denominator"},
		{"the worker's share and the host's size, interpolated",
			fmt.Sprintf("is %d of this host's %d cores", workerCores, hostCores)},

		// HALF ONE: the commands a worker types. Pinned per-toolchain, because
		// the failure this half has already had was a too-narrow enumeration.
		{"the make flag", "`make -j\"$" + WorkerCoresEnv + "\"`"},
		{"the go test flag", "`go test -p \"$" + WorkerCoresEnv + "\"`"},
		{"the cargo flag", "`cargo build -j`"},
		{"the lake flag", "`lake build -j`"},
		{"the ninja flag", "`ninja -j`"},
		{"the pytest flag", "`pytest -n`"},

		// HALF TWO: the code the worker writes and runs (4dd1b9d, mg-1d05).
		// This is the half whose absence was the original defect — every `-j`
		// in mg-6476's gate was correct and the budget was blown anyway.
		{"the scope widening to code, not just commands",
			"not only to commands you type"},
		{"the reason a library gets it wrong", "reads the MACHINE, not your share"},
		{"the Python core count", "`os.cpu_count()`"},
		{"the multiprocessing pool", "`multiprocessing.Pool()`"},
		{"the futures pool", "`ProcessPoolExecutor()`"},
		{"the BLAS/OpenMP thread defaults", "numpy/OpenBLAS and OpenMP thread defaults"},
		{"the Rust data-parallel library", "rayon"},
		{"the Go core count", "`runtime.NumCPU()`/`GOMAXPROCS`"},
		// The direction of the claim, with the two numbers the right way
		// round: these APIs report the HOST, which is why they overshoot.
		{"which number those APIs actually report",
			fmt.Sprintf("all report %d here, not %d", hostCores, workerCores)},

		// The pass-the-budget forms. A hazard named without a replacement gets
		// ignored under time pressure — the same reason the pkill ban pins
		// `kill "$PID"` and the cleanup rule pins the trap line.
		{"the Python pass-through form",
			"`Pool(int(os.environ[\"" + WorkerCoresEnv + "\"]))`"},
		{"the OpenMP pass-through form",
			"`OMP_NUM_THREADS=\"$" + WorkerCoresEnv + "\"`"},
		{"the Go pass-through form", "`runtime.GOMAXPROCS`"},

		// Why the second half exists at all: correct `-j` flags did not save
		// mg-6476. Without this sentence the half reads as belt-and-braces.
		{"the mg-6476 incident", "~4.4 cores against a budget of 3"},
		{"that correct -j flags did not prevent it",
			"while every `-j` in that gate was correct (mg-6476"},

		// Non-enforcement, which is what makes this clause the mechanism and
		// this test the guard.
		{"that nothing enforces the budget", "**Nothing enforces this.**"},
		{"why the dispatch gates do not catch it", "both dispatch gates count WORKERS"},
		{"the mg-eb47 incident", "9.0 of 10 cores across 11+ processes"},
		{"that the host is shared with the gate", "the refinery gate share this host with you"},
		// The escape hatch. Without it the honest response to a real need to
		// exceed the budget is to exceed it silently.
		{"where to declare a measured overrun", "say so in your verdict's `unverified` list"},
	}
	for _, name := range names {
		data, err := defaultPrompts.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		_, body, err := parsePromptFrontmatterBytes(data)
		if err != nil {
			t.Fatalf("parse frontmatter in %s: %v", name, err)
		}
		tmpl, err := template.New(name).Parse(body)
		if err != nil {
			t.Fatalf("parse template %s: %v", name, err)
		}
		var buf bytes.Buffer
		vars := withDefaults(TemplateVars{
			Id:          "mg-0000",
			Repo:        "/repo",
			WorktreeDir: "/wt",
			WorkerCores: workerCores,
			HostCores:   hostCores,
		})
		if err := tmpl.Execute(&buf, vars); err != nil {
			t.Fatalf("execute template %s: %v", name, err)
		}
		out := buf.String()
		for _, w := range wants {
			if !strings.Contains(out, w.want) {
				t.Errorf("%s: the core-budget clause no longer states %s (want %q).\n"+
					"Nothing enforces the core budget — the prompt IS the mechanism, "+
					"and both dispatch gates count workers rather than cores (mg-eb47, mg-6476). "+
					"If the wording moved on purpose, update this test deliberately; "+
					"do not delete the assertion.", name, w.what, w.want)
			}
		}
	}
}

// TestShippedTemplatesProviderGating expands the embedded polecat templates
// under each provider and asserts the Claude-Code-specific guidance
// (CronCreate naming, the rating-modal dismissal bullet) appears only when
// Provider is "claude" (mg-e310 / gh #32). The templates are executed
// directly rather than through ExpandTemplate so the test doesn't pick up
// drop-ins from the developer's real ~/.pogo/agents/.
func TestShippedTemplatesProviderGating(t *testing.T) {
	claudeIsms := []string{"Claude Code", "CronCreate", "rating dialog"}
	expand := func(t *testing.T, name, provider string) string {
		t.Helper()
		data, err := defaultPrompts.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		_, body, err := parsePromptFrontmatterBytes(data)
		if err != nil {
			t.Fatalf("parse frontmatter in %s: %v", name, err)
		}
		tmpl, err := template.New(name).Parse(body)
		if err != nil {
			t.Fatalf("parse template %s: %v", name, err)
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, withDefaults(TemplateVars{Provider: provider})); err != nil {
			t.Fatalf("execute template %s: %v", name, err)
		}
		return buf.String()
	}

	for _, name := range []string{"prompts/templates/polecat.md", "prompts/templates/polecat-qa.md", "prompts/templates/polecat-build-pr.md", "prompts/templates/polecat-triage.md", "prompts/templates/polecat-review.md", "prompts/templates/polecat-architect.md"} {
		for _, provider := range []string{"pi", "codex", "cursor"} {
			out := expand(t, name, provider)
			for _, ism := range claudeIsms {
				if strings.Contains(out, ism) {
					t.Errorf("%s under provider %q: expected no %q in expanded prompt", name, provider, ism)
				}
			}
			// The provider-neutral scheduler policy must survive the gating.
			if !strings.Contains(out, "in-process scheduler") {
				t.Errorf("%s under provider %q: neutral in-process-scheduler guidance missing", name, provider)
			}
		}
		out := expand(t, name, "claude")
		for _, ism := range claudeIsms {
			if !strings.Contains(out, ism) {
				t.Errorf("%s under provider \"claude\": expected %q in expanded prompt", name, ism)
			}
		}
	}
}

// TestShippedBuildPRTemplateProtocol pins the protocol contract of the
// issue-track build template (mg-9675, gh-issue-workflow design §3/§6): the
// builder opens a PR linking the GH issue and triage recommendation, works
// the modify↔review loop via mail + gh pr comment, and NEVER self-submits to
// the refinery — the coordinator submits after the review loop passes.
func TestShippedBuildPRTemplateProtocol(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat-build-pr.md")
	if err != nil {
		t.Fatalf("read embedded polecat-build-pr.md: %v", err)
	}
	_, body, err := parsePromptFrontmatterBytes(data)
	if err != nil {
		t.Fatalf("parse frontmatter: %v", err)
	}
	tmpl, err := template.New("polecat-build-pr").Parse(body)
	if err != nil {
		t.Fatalf("parse template: %v", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, withDefaults(TemplateVars{Id: "mg-test", Provider: "claude"})); err != nil {
		t.Fatalf("execute template: %v", err)
	}
	out := buf.String()

	for _, want := range []string{
		// PR creation replaces refinery submission, body links issue + triage rec.
		"gh pr create",
		// The default citation is NEUTRAL. A closing keyword in a PR body
		// closes the WHOLE issue on merge, and splitting an issue into a
		// landed part and a deferred part is routine on this track — so the
		// template's default must be the form that closes nothing (mg-f9e0).
		"Refs <owner>/<repo>#<n>",
		// Deliberate closure stays available, but as an acknowledged choice.
		"Closing-ref-ack: <owner>/<repo>#<n>",
		"triage recommendation",
		// Review loop: PR comments plus direct mail to the reviewer.
		"gh pr comment",
		// The no-self-submit rule must be stated explicitly.
		"Never run `pogo refinery submit` yourself",
		"Refinery submission happens later, by the " + DefaultCoordinatorName,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expanded polecat-build-pr.md: expected %q", want)
		}
	}

	// The internal-track self-submit command must not appear as an
	// instruction (polecat.md's step-5 form is "pogo refinery submit
	// polecat-<id> ..."). Mentions of the command inside the "never run"
	// prose don't carry the branch argument, so this catches a copy-paste
	// of the submit step without false-positives on the prohibition text.
	if strings.Contains(out, "pogo refinery submit polecat-") {
		t.Errorf("expanded polecat-build-pr.md: contains internal-track self-submit command")
	}

	// The PRESCRIBED body — the heredoc a builder copies — must carry no
	// closing keyword. "Resolves" appears later in the template, deliberately,
	// in the acknowledged-closure escape; asserting on the whole document
	// cannot tell the default from the escape, so this narrows to the block
	// between `gh pr create` and its heredoc terminator (mg-f9e0).
	start := strings.Index(out, "gh pr create")
	if start < 0 {
		t.Fatal("expanded polecat-build-pr.md: no gh pr create block to inspect")
	}
	end := strings.Index(out[start:], "\n   EOF")
	if end < 0 {
		t.Fatal("expanded polecat-build-pr.md: gh pr create heredoc is unterminated")
	}
	prescribed := out[start : start+end]
	for _, keyword := range []string{"Resolves", "Closes", "Fixes"} {
		if strings.Contains(prescribed, keyword) {
			t.Errorf("expanded polecat-build-pr.md: the prescribed PR body contains the closing keyword %q — "+
				"it closes the WHOLE issue on merge, and a PR that lands part of an issue is routine here:\n%s",
				keyword, prescribed)
		}
	}
}

// TestShippedBuildPRTemplateDoesNotContradictItselfOnMGDone guards the defect
// behind drellem2/pogo#131 (mg-e7cb): the template's closing FAILURE MODE
// paragraph used to say BOTH "if you ... skip `mg done`, the work is lost ...
// only you can close the item" AND, three sentences later in the same
// paragraph, "Calling `mg done` before the {{.Coordinator}} confirms the merge
// is also a failure."
//
// A builder could cite that paragraph whichever way it went, and the half that
// is false on this track was the LAST thing it read. The consequence is not
// bookkeeping: a self-closed item makes the builder reapable
// (cmd/pogod/donereap.go stops any polecat whose item is terminal after 2m of
// PTY quiet), so the reviewer loses its counterparty mid-loop.
//
// Both arms below fail against the pre-change text — the false claim was
// present, and the PR-open step said nothing about `mg done` — so this is not a
// test that could only ever pass.
func TestShippedBuildPRTemplateDoesNotContradictItselfOnMGDone(t *testing.T) {
	out := expandShippedTemplate(t, "prompts/templates/polecat-build-pr.md")

	// Arm 1: the inherited non-PR-track claim must be gone. These are the
	// sentence fragments that told the builder to self-close.
	for _, banned := range []string{
		"skip `mg done`, the work is lost",
		"only you can close the item",
	} {
		if strings.Contains(out, banned) {
			t.Errorf("expanded polecat-build-pr.md: still contains %q — that is false on the PR track, "+
				"where the item stays claimed through review and is closed at merge (drellem2/pogo#131)", banned)
		}
	}

	// Arm 2: the prohibition must be stated where the builder is standing when
	// it makes the call — the PR-open step, not only the closing paragraph.
	start := strings.Index(out, "5. **Open a pull request")
	end := strings.Index(out, "6. **Announce the PR.**")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("expanded polecat-build-pr.md: cannot locate the PR-open step (5) — has the protocol been renumbered?")
	}
	prOpen := out[start:end]
	if !strings.Contains(prOpen, "mg done") {
		t.Error("expanded polecat-build-pr.md: the PR-open step never mentions `mg done`. " +
			"PR-open is the moment the builder is tempted to close its item, so the invariant has to be " +
			"readable there and not only in the closing FAILURE MODE paragraph (mg-e7cb)")
	}

	// Arm 3: the correct prohibition and its one exception both survive. The
	// rewrite must not swing the other way and delete the escape hatch that
	// lets a coordinator-confirmed merge be closed out.
	for _, want := range []string{
		"stays claimed through review",
		"The only exception is the " + DefaultCoordinatorName,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expanded polecat-build-pr.md: expected %q to survive the rewrite", want)
		}
	}
}

// TestShippedReviewTemplateChecksCounterpartyBeforeWaiting guards part 2 of
// drellem2/pogo#131 (mg-e7cb). The between-rounds wait is untimed: if the
// builder is gone, nothing ends it and the round stalls in a silence
// indistinguishable from a builder taking its time. The reporting reviewer ran
// this check on its own initiative, which is the only reason its round did not
// stall — an agent inventing the behaviour its prompt lacks is evidence about
// the prompt.
//
// Fails against the pre-change text, whose fail-path said only "Wait for the
// builder's fixed-and-pushed mail".
func TestShippedReviewTemplateChecksCounterpartyBeforeWaiting(t *testing.T) {
	out := expandShippedTemplate(t, "prompts/templates/polecat-review.md")

	start := strings.Index(out, "**If fail, rounds 1 or 2:**")
	end := strings.Index(out, "**If pass (any round):**")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("expanded polecat-review.md: cannot locate the fail-rounds-1-or-2 branch")
	}
	failPath := out[start:end]

	// Both probes must be prescribed: the item's status answers "is the work
	// item terminal", the registry answers "is a process actually running
	// against it". Neither implies the other — an item can read `claimed` by a
	// polecat that has already died.
	for _, want := range []string{
		"mg show <build-ticket-id> --json",
		"pogo agent list",
	} {
		if !strings.Contains(failPath, want) {
			t.Errorf("polecat-review.md fail path: expected the counterparty check to run %q (mg-e7cb)", want)
		}
	}

	// Ordering is the whole point: a liveness check AFTER the wait begins is
	// not a liveness check. The probes must precede the instruction to wait.
	// Case-folded: whether the wait sentence starts a sentence or continues one
	// is a wording choice, not the property under test.
	lowered := strings.ToLower(failPath)
	probe := strings.Index(lowered, "mg show <build-ticket-id> --json")
	wait := strings.Index(lowered, "wait for the builder's fixed-and-pushed mail")
	if wait < 0 {
		t.Fatal("polecat-review.md fail path: lost the instruction to wait for the builder's mail")
	}
	if probe > wait {
		t.Error("polecat-review.md fail path: the counterparty check comes AFTER the instruction to wait. " +
			"Checking once already blocked is not checking — the probes must precede the wait (mg-e7cb)")
	}

	// The escalation must name a destination. "Something is wrong" with no
	// recipient is how the original round stalled.
	if !strings.Contains(failPath, "Mail the "+DefaultCoordinatorName) {
		t.Errorf("polecat-review.md fail path: a failed counterparty check must route to the %s, "+
			"not leave the reviewer to decide (mg-e7cb)", DefaultCoordinatorName)
	}
}

// TestShippedReviewTemplateNamesAvailableAsACounterpartyState guards mg-431b.
// The counterparty bullets enumerate the states a build item can be in, and the
// enumeration omitted `available` — which is exactly what the item reads after
// `pogo agent stop` releases a mid-flight polecat's claim
// (internal/agent/claimrelease.go, mg-fb13). A reader reasoning from the bullets
// alone would conclude the state cannot occur.
//
// This is a completeness property, not a correctness one: the `pogo agent list`
// probe already catches a stopped builder whatever its item says, which is why
// the enumeration naming the state is the fix and the probe stays the authority.
//
// Fails against the pre-change text, which named only `done`/`archived`, empty
// output, and a missing registry line.
func TestShippedReviewTemplateNamesAvailableAsACounterpartyState(t *testing.T) {
	out := expandShippedTemplate(t, "prompts/templates/polecat-review.md")

	start := strings.Index(out, "**If fail, rounds 1 or 2:**")
	end := strings.Index(out, "**If pass (any round):**")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("expanded polecat-review.md: cannot locate the fail-rounds-1-or-2 branch")
	}
	failPath := out[start:end]

	// The state has to be named as a bullet of the enumeration, not merely
	// appear somewhere in the branch — the whole defect was a reachable state
	// the list did not mention.
	if !strings.Contains(failPath, "- **`available`**") {
		t.Error("polecat-review.md fail path: the counterparty enumeration does not name `available`, " +
			"the state a build item reads after `pogo agent stop` releases its claim (mg-431b)")
	}

	// Naming the state is only half of it: a reviewer that reads `available`
	// without knowing what produced it cannot tell "builder gone" from
	// "builder restarting". Stop's teardown path unclaims; the respawn path
	// deliberately keeps the claim (internal/agent/agent.go).
	if !strings.Contains(failPath, "claim released") {
		t.Error("polecat-review.md fail path: `available` is named but not explained — " +
			"it must say the builder was stopped and its claim released (mg-431b)")
	}

	// The enumeration is still not exhaustive (the store also has pending/ and
	// shelved/), so the text must not read as a closed list. `claimed` being
	// the only status consistent with a live builder is what makes an
	// unlisted status safe to hit.
	if !strings.Contains(failPath, "including a status not named below") {
		t.Error("polecat-review.md fail path: the enumeration reads as exhaustive when it is not — " +
			"an unnamed status must be covered by the same rule (mg-431b)")
	}

	// The probe stays the authority. If the item state were promoted to the
	// signal, a released claim would read as a reason to stop checking the
	// registry — the one probe that catches a dead builder regardless.
	if !strings.Contains(failPath, "`pogo agent list` is the authority") {
		t.Error("polecat-review.md fail path: the item status must corroborate `pogo agent list`, " +
			"not replace it as the liveness signal (mg-431b)")
	}
}

// expandShippedTemplate reads an embedded prompt template, strips its
// frontmatter, and expands it with the default template vars — the same
// sequence TestShippedBuildPRTemplateProtocol does inline. Assertions run
// against the EXPANDED text so they read what a polecat is actually handed
// rather than the `{{.Coordinator}}` placeholders.
func expandShippedTemplate(t *testing.T, path string) string {
	t.Helper()
	data, err := defaultPrompts.ReadFile(path)
	if err != nil {
		t.Fatalf("read embedded %s: %v", path, err)
	}
	_, body, err := parsePromptFrontmatterBytes(data)
	if err != nil {
		t.Fatalf("parse frontmatter of %s: %v", path, err)
	}
	tmpl, err := template.New(filepath.Base(path)).Parse(body)
	if err != nil {
		t.Fatalf("parse template %s: %v", path, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, withDefaults(TemplateVars{Id: "mg-test", Provider: "claude"})); err != nil {
		t.Fatalf("execute template %s: %v", path, err)
	}
	return buf.String()
}

// TestMayorGHIssueTriageRetirement pins the retirement step for the gh-issue
// triage ticket (mg-7c95). The playbook used to close its GO branch with "The
// triage ticket is complete — archive it on your normal sweep", which is not a
// followable instruction: a body leading with `stage: triage` is filed carrying
// a `declares-remainder` tag on ANY type, `mg archive` refuses an item that is
// not done, and `mg done` refuses a declared item that names no successor. So
// both halves refuse and the sweep never retires the ticket. The `mg done
// --successor` line is the only form that works, and it must keep naming the
// build ticket — which is also what promotes that ticket out of pending/.
func TestMayorGHIssueTriageRetirement(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read embedded mayor.md: %v", err)
	}
	body := string(data)

	for _, want := range []string{
		// The command, with the successor named.
		"mg done <triage ticket id> --successor=<build ticket id>",
		// The why, without which the flag reads as optional ceremony.
		"declares-remainder",
		// Which gate actually bites, so nobody re-derives it from `mg archive`.
		"`mg done` is where it bites",
		// The dependency mechanism the build ticket relies on.
		"done/ OR\n   # archive/ (both are scanned)",
		// The observable confirmation that the gate opened.
		"(pending → available)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: expected %q", want)
		}
	}

	// The bare-archive instruction must not come back. It is not merely
	// incomplete — followed literally it refuses twice and retires nothing.
	if strings.Contains(body, "The triage ticket is complete — archive it on your normal sweep") {
		t.Errorf("mayor.md: the bare-archive triage retirement instruction is back; " +
			"`mg archive` refuses an item that is not done, and `mg done` refuses " +
			"a declares-remainder item with no --successor")
	}
}

// TestExpandTemplateProviderDefault pins the fail-safe: an empty Provider
// defaults to "claude" at expansion time, so Claude-gated blocks stay visible
// for callers that predate the field (never silently hidden by an
// empty-string comparison).
func TestExpandTemplateProviderDefault(t *testing.T) {
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "provider-gate.md")
	content := `Rule.{{if eq .Provider "claude"}} CLAUDE-ONLY.{{end}}`
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := ExpandTemplate(tmplPath, TemplateVars{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "CLAUDE-ONLY") {
		t.Errorf("empty Provider should default to claude and keep gated block, got: %q", out)
	}

	out, err = ExpandTemplate(tmplPath, TemplateVars{Provider: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "CLAUDE-ONLY") {
		t.Errorf("Provider=pi should drop gated block, got: %q", out)
	}

	if got := PreviewTemplateVars().Provider; got != DefaultProviderID {
		t.Errorf("PreviewTemplateVars().Provider = %q, want %q", got, DefaultProviderID)
	}
}

// TestExpandTemplateLegacyRecentActivity pins the compatibility contract for
// templates written before the recent-activity section was removed (mg-08ff3):
// a deployed or user-overridden copy that still carries the old gated block
// must keep executing — text/template refuses an unknown field — and, because
// spawn leaves RecentCommits/RecentFiles empty, render the block as nothing.
func TestExpandTemplateLegacyRecentActivity(t *testing.T) {
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "polecat.md")
	// The block exactly as the shipped templates carried it before mg-08ff3.
	content := `Task: {{.Task}}
{{if .RecentCommits}}
## Recent activity in ` + "`{{.Repo}}`" + `

` + "```" + `
{{.RecentCommits}}
` + "```" + `
{{if .RecentFiles}}
Files:

` + "```" + `
{{.RecentFiles}}
` + "```" + `
{{end}}{{end}}
done.`
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	for name, vars := range map[string]TemplateVars{
		"spawn shape":   {Task: "T", Repo: "/r"},
		"preview shape": PreviewTemplateVars(),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ExpandTemplate(tmplPath, vars)
			if err != nil {
				t.Fatalf("legacy template must still execute: %v", err)
			}
			if strings.Contains(got, "Recent activity") || strings.Contains(got, "Files:") {
				t.Errorf("legacy section must render as nothing:\n%s", got)
			}
			if !strings.Contains(got, "done.") {
				t.Errorf("text after the legacy block must survive:\n%s", got)
			}
		})
	}
}

func TestExpandTemplateNotFound(t *testing.T) {
	_, err := ExpandTemplate("/nonexistent/path.md", TemplateVars{})
	if err == nil {
		t.Error("expected error for missing template")
	}
}

func TestExpandTemplateInvalidSyntax(t *testing.T) {
	dir := t.TempDir()
	tmplPath := filepath.Join(dir, "bad.md")
	content := `{{.Undefined | badFunc}}`
	if err := os.WriteFile(tmplPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := ExpandTemplate(tmplPath, TemplateVars{})
	if err == nil {
		t.Error("expected error for invalid template")
	}
}

func TestListPrompts(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	// Create the directory structure
	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	crewDir := filepath.Join(agentsDir, "crew")
	tmplDir := filepath.Join(agentsDir, "templates")
	os.MkdirAll(crewDir, 0755)
	os.MkdirAll(tmplDir, 0755)

	// Create some prompt files
	os.WriteFile(filepath.Join(agentsDir, "mayor.md"), []byte("mayor prompt"), 0644)
	os.WriteFile(filepath.Join(crewDir, "arch.md"), []byte("arch prompt"), 0644)
	os.WriteFile(filepath.Join(crewDir, "ops.md"), []byte("ops prompt"), 0644)
	os.WriteFile(filepath.Join(tmplDir, "polecat.md"), []byte("polecat template"), 0644)

	prompts, err := ListPrompts()
	if err != nil {
		t.Fatal(err)
	}

	if len(prompts) != 4 {
		t.Fatalf("expected 4 prompts, got %d: %+v", len(prompts), prompts)
	}

	// Check categories
	categories := map[string]int{}
	for _, p := range prompts {
		categories[p.Category]++
	}
	if categories["mayor"] != 1 {
		t.Errorf("expected 1 mayor prompt, got %d", categories["mayor"])
	}
	if categories["crew"] != 2 {
		t.Errorf("expected 2 crew prompts, got %d", categories["crew"])
	}
	if categories["templates"] != 1 {
		t.Errorf("expected 1 template, got %d", categories["templates"])
	}
}

func TestResolveCrewPrompt(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	crewDir := filepath.Join(tmpHome, ".pogo", "agents", "crew")
	os.MkdirAll(crewDir, 0755)
	os.WriteFile(filepath.Join(crewDir, "arch.md"), []byte("prompt"), 0644)

	path, err := ResolveCrewPrompt("arch")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, "arch.md") {
		t.Errorf("unexpected path: %s", path)
	}

	_, err = ResolveCrewPrompt("nonexistent")
	if err == nil {
		t.Error("expected error for missing crew prompt")
	}
}

func TestResolveTemplate(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	tmplDir := filepath.Join(tmpHome, ".pogo", "agents", "templates")
	os.MkdirAll(tmplDir, 0755)
	os.WriteFile(filepath.Join(tmplDir, "polecat.md"), []byte("template"), 0644)

	path, err := ResolveTemplate("polecat")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, "polecat.md") {
		t.Errorf("unexpected path: %s", path)
	}

	_, err = ResolveTemplate("nonexistent")
	if err == nil {
		t.Error("expected error for missing template")
	}
}

func TestContentHash(t *testing.T) {
	data := []byte("hello world")
	h := contentHash(data)
	if len(h) != 64 { // SHA-256 hex = 64 chars
		t.Errorf("expected 64 char hash, got %d: %s", len(h), h)
	}
	// Same input should produce same hash
	if contentHash(data) != h {
		t.Error("hash not deterministic")
	}
	// Different input should produce different hash
	if contentHash([]byte("different")) == h {
		t.Error("different content produced same hash")
	}
}

func TestStampedContent(t *testing.T) {
	data := []byte("# My Prompt\nDo stuff.\n")
	stamped := stampedContent("crew/foo.md", data)

	s := string(stamped)
	hash := contentHash(data)
	wantStamp := "<!-- pogo-prompt: embed=sha256:" + hash + " body=sha256:" + hash + " -->\n"
	if !strings.HasPrefix(s, wantStamp) {
		t.Errorf("stamped content should start with v1 HTML stamp\ngot:  %q\nwant: %q", s[:len(wantStamp)+1], wantStamp)
	}
	if !strings.Contains(s, "# My Prompt\nDo stuff.\n") {
		t.Error("stamped content should contain original content")
	}
}

func TestStampedContentTOML(t *testing.T) {
	// TOML files must use a TOML-style comment so the stamp doesn't break parsing.
	data := []byte("name = \"pm-foo\"\nrepos = [\"foo\"]\n")
	stamped := stampedContent("pm/foo.toml", data)

	s := string(stamped)
	hash := contentHash(data)
	wantStamp := "# pogo-prompt: embed=sha256:" + hash + " body=sha256:" + hash + "\n"
	if !strings.HasPrefix(s, wantStamp) {
		t.Errorf("stamped content for .toml should start with v1 TOML stamp\ngot:  %q\nwant: %q", s[:len(wantStamp)+1], wantStamp)
	}
	if strings.HasPrefix(s, "<!--") {
		t.Error("stamped .toml file must not start with HTML comment — would break TOML parsing")
	}
	if !strings.Contains(s, "name = \"pm-foo\"") {
		t.Error("stamped content should contain original content")
	}
}

// TestStampedContentV1RoundTrip verifies that stampedContent + readInstalledPromptStamp
// round-trips both hashes, and that at install time embed_hash == body_hash ==
// contentHash(data) for both .md and .toml flavors.
func TestStampedContentV1RoundTrip(t *testing.T) {
	cases := map[string]struct {
		path string
		data []byte
	}{
		"markdown": {"crew/foo.md", []byte("# My Prompt\nDo stuff.\n")},
		"toml":     {"pm/foo.toml", []byte("name = \"pm-foo\"\n")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, filepath.Base(tc.path))
			if err := os.WriteFile(path, stampedContent(tc.path, tc.data), 0644); err != nil {
				t.Fatal(err)
			}
			stamp := readInstalledPromptStamp(path)
			want := contentHash(tc.data)
			if stamp.EmbedHash != want {
				t.Errorf("EmbedHash=%q want %q", stamp.EmbedHash, want)
			}
			if stamp.BodyHash != want {
				t.Errorf("BodyHash=%q want %q", stamp.BodyHash, want)
			}
			// At install time the two hashes are equal — the v1 stamp records
			// them separately so future installs can tell embed-changed apart
			// from user-edited.
			if stamp.EmbedHash != stamp.BodyHash {
				t.Errorf("at install time EmbedHash should equal BodyHash, got %q vs %q",
					stamp.EmbedHash, stamp.BodyHash)
			}
		})
	}
}

// TestReadInstalledPromptStampV0BackwardsCompat verifies that a v0 single-hash
// stamp is read as EmbedHash == BodyHash, so files installed by older pogo
// binaries don't all spuriously read as "user-edited" on the v1 upgrade.
func TestReadInstalledPromptStampV0BackwardsCompat(t *testing.T) {
	cases := map[string]struct {
		filename string
		content  string
	}{
		"v0 markdown": {
			"test.md",
			"<!-- pogo-prompt-hash: deadbeef -->\n# Body\n",
		},
		"v0 toml": {
			"test.toml",
			"# pogo-prompt-hash: deadbeef\nname = \"x\"\n",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.filename)
			if err := os.WriteFile(path, []byte(tc.content), 0644); err != nil {
				t.Fatal(err)
			}
			stamp := readInstalledPromptStamp(path)
			if stamp.EmbedHash != "deadbeef" {
				t.Errorf("EmbedHash=%q want %q", stamp.EmbedHash, "deadbeef")
			}
			if stamp.BodyHash != "deadbeef" {
				t.Errorf("BodyHash=%q want %q (v0 must read as EmbedHash==BodyHash)",
					stamp.BodyHash, "deadbeef")
			}
		})
	}
}

// TestReadInstalledPromptStampUnrecognized verifies that unstamped files and
// stamps with unknown shapes return the zero value (no spurious matches).
func TestReadInstalledPromptStampUnrecognized(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"plain content":     "# No stamp here\n",
		"unrelated comment": "<!-- something else -->\n# Body\n",
		"empty":             "",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name+".md")
			if err := os.WriteFile(path, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
			stamp := readInstalledPromptStamp(path)
			if stamp.EmbedHash != "" || stamp.BodyHash != "" {
				t.Errorf("expected zero stamp for %q, got %+v", content, stamp)
			}
		})
	}
}

func TestInstalledPromptHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.md")

	// File with valid hash stamp
	data := []byte("original content")
	os.WriteFile(path, stampedContent("test.md", data), 0644)

	h := installedPromptHash(path)
	if h != contentHash(data) {
		t.Errorf("expected hash %s, got %s", contentHash(data), h)
	}

	// File without hash stamp
	os.WriteFile(path, []byte("# No hash here\n"), 0644)
	if installedPromptHash(path) != "" {
		t.Error("expected empty hash for unstamped file")
	}

	// Nonexistent file
	if installedPromptHash(filepath.Join(dir, "nope.md")) != "" {
		t.Error("expected empty hash for missing file")
	}
}

func TestInstalledPromptHashTOML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.toml")

	data := []byte("name = \"pm-foo\"\n")
	os.WriteFile(path, stampedContent("test.toml", data), 0644)

	h := installedPromptHash(path)
	if h != contentHash(data) {
		t.Errorf("expected hash %s, got %s", contentHash(data), h)
	}
}

func TestInstallPromptsUpdatesStaleFiles(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	// First install — should install files
	result, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Installed) == 0 {
		t.Fatal("expected files to be installed on first run")
	}
	if len(result.Updated) != 0 {
		t.Errorf("expected no updates on first run, got %v", result.Updated)
	}

	// Second install — same binary, should skip all
	result2, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result2.Installed) != 0 {
		t.Errorf("expected no new installs, got %v", result2.Installed)
	}
	if len(result2.Updated) != 0 {
		t.Errorf("expected no updates, got %v", result2.Updated)
	}
	if len(result2.Skipped) != len(result.Installed) {
		t.Errorf("expected %d skipped, got %d", len(result.Installed), len(result2.Skipped))
	}

	// Simulate stale file: a v0 stamp whose hash matches the on-disk body
	// (so the install matrix reads it as "not user-edited") but differs
	// from the current binary's embedded mayor.md (so the embed has
	// "changed" from the perspective of this file). Writing the stamp's
	// hash with a value that matches the body keeps the v0-compat path
	// honest — v0 stamps record only one hash and the install code treats
	// it as both EmbedHash and BodyHash.
	mayorPath := filepath.Join(tmpHome, ".pogo", "agents", "mayor.md")
	oldBody := []byte("# Old mayor prompt\n")
	oldHash := contentHash(oldBody)
	stale := append([]byte("<!-- pogo-prompt-hash: "+oldHash+" -->\n"), oldBody...)
	os.WriteFile(mayorPath, stale, 0644)

	result3, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result3.Updated) == 0 {
		t.Error("expected stale file to be updated")
	}
	found := false
	for _, f := range result3.Updated {
		if f == "mayor.md" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected mayor.md in updated list, got %v", result3.Updated)
	}
}

func TestInstallPromptsUpdatesUnstampedFiles(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	// Create pre-existing files without hash stamps (simulates old install).
	// Pre-create one file from each shipped subdirectory so the "stale →
	// updated" path is exercised; new shipped files (e.g. pm/) will appear
	// as fresh installs and that's fine — the assertion below targets the
	// stale path specifically.
	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	crewDir := filepath.Join(agentsDir, "crew")
	tmplDir := filepath.Join(agentsDir, "templates")
	os.MkdirAll(crewDir, 0755)
	os.MkdirAll(tmplDir, 0755)
	os.WriteFile(filepath.Join(agentsDir, "mayor.md"), []byte("# Old mayor\n"), 0644)
	os.WriteFile(filepath.Join(crewDir, "doctor.md"), []byte("# Old doctor\n"), 0644)
	os.WriteFile(filepath.Join(tmplDir, "polecat.md"), []byte("# Old polecat\n"), 0644)
	os.WriteFile(filepath.Join(tmplDir, "polecat-qa.md"), []byte("# Old polecat-qa\n"), 0644)
	os.WriteFile(filepath.Join(tmplDir, "polecat-build-pr.md"), []byte("# Old polecat-build-pr\n"), 0644)
	os.WriteFile(filepath.Join(tmplDir, "polecat-triage.md"), []byte("# Old polecat-triage\n"), 0644)

	result, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatal(err)
	}
	// Files without hash stamps should be treated as stale and updated.
	if len(result.Updated) == 0 {
		t.Error("expected unstamped files to be updated")
	}
	for _, rel := range []string{"mayor.md", "crew/doctor.md", "templates/polecat.md", "templates/polecat-qa.md", "templates/polecat-build-pr.md", "templates/polecat-triage.md"} {
		found := false
		for _, u := range result.Updated {
			if u == rel {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected %s in Updated list, got Updated=%v", rel, result.Updated)
		}
	}
}

func TestInstallPromptsCrewWithExistingTemplatesDir(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	// Simulate user who already has templates/ dir but no crew/ dir
	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	tmplDir := filepath.Join(agentsDir, "templates")
	os.MkdirAll(tmplDir, 0755)
	os.WriteFile(filepath.Join(tmplDir, "custom.md"), []byte("# Custom template\n"), 0644)

	result, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatal(err)
	}

	// Should install crew/doctor.md even though templates/ existed
	doctorInstalled := false
	for _, f := range result.Installed {
		if f == filepath.Join("crew", "doctor.md") {
			doctorInstalled = true
		}
	}
	if !doctorInstalled {
		t.Errorf("expected crew/doctor.md to be installed, installed=%v skipped=%v", result.Installed, result.Skipped)
	}

	// Verify file exists on disk
	doctorPath := filepath.Join(agentsDir, "crew", "doctor.md")
	if _, err := os.Stat(doctorPath); os.IsNotExist(err) {
		t.Error("crew/doctor.md not found on disk after install")
	}
}

// TestInstallPromptsConflictMatrixSkipsWhenEmbedUnchanged covers cell (b)
// of the matrix in docs/design/prompt-customization-design.md §B: the user has
// edited the canonical file in place, but the embedded prompt has not
// changed since install. The install must skip (the embed hasn't moved,
// so there is nothing new to write) and must not produce a .dist sidecar.
func TestInstallPromptsConflictMatrixSkipsWhenEmbedUnchanged(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("first InstallPrompts: %v", err)
	}

	// User edits mayor.md in place: preserve the stamp line, append a
	// custom rule to the body. This makes currentBodyHash != stamp.BodyHash
	// without changing the recorded embed_hash.
	mayorPath := filepath.Join(tmpHome, ".pogo", "agents", "mayor.md")
	original, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	nl := strings.IndexByte(string(original), '\n')
	if nl == -1 {
		t.Fatalf("expected stamped mayor.md to contain a newline, got %q", original)
	}
	edited := append([]byte{}, original[:nl+1]...)
	edited = append(edited, original[nl+1:]...)
	edited = append(edited, []byte("\n## My house rules\nKeep PRs small.\n")...)
	if err := os.WriteFile(mayorPath, edited, 0644); err != nil {
		t.Fatalf("rewrite mayor.md: %v", err)
	}
	preBody := append([]byte{}, edited...)

	result, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatalf("second InstallPrompts: %v", err)
	}
	if len(result.Conflicts) != 0 {
		t.Errorf("expected no conflicts when embed unchanged, got %+v", result.Conflicts)
	}
	for _, u := range result.Updated {
		if u == "mayor.md" {
			t.Errorf("expected mayor.md NOT to be updated when embed unchanged, got Updated=%v", result.Updated)
		}
	}
	skipped := false
	for _, s := range result.Skipped {
		if s == "mayor.md" {
			skipped = true
			break
		}
	}
	if !skipped {
		t.Errorf("expected mayor.md in Skipped when embed unchanged, got Skipped=%v Updated=%v Installed=%v",
			result.Skipped, result.Updated, result.Installed)
	}
	// Canonical file must be byte-identical to what the user wrote.
	post, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatalf("read mayor.md after install: %v", err)
	}
	if string(post) != string(preBody) {
		t.Errorf("install touched user-edited mayor.md when embed was unchanged")
	}
	// And no .dist must have been written.
	if _, err := os.Stat(mayorPath + ".dist"); err == nil {
		t.Errorf("unexpected mayor.md.dist on no-conflict path")
	}
}

// TestInstallPromptsConflictMatrixWritesDistOnUserEditAndEmbedChange covers
// cell (d) — the new behavior. Setup mimics "older pogo install + user
// edit + binary upgrade": a v1 stamp whose embed_hash is *not* the current
// binary's embed (so the embed has effectively changed) and whose
// body_hash is the hash of the body the older install wrote, paired with
// an on-disk body that differs from that hash (so the user has edited).
// Expectation: canonical file is preserved untouched, the new embed is
// written to <name>.dist, and the conflict is reported in the result.
func TestInstallPromptsConflictMatrixWritesDistOnUserEditAndEmbedChange(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Synthesize an "older install" of mayor.md that the user has since
	// edited. The body_hash slot of the stamp records what the older
	// install wrote (oldPristineHash); the actual body is something else.
	oldPristineBody := []byte("# Mayor (older shipped version)\n")
	oldPristineHash := contentHash(oldPristineBody)
	userBody := []byte("# Mayor (older shipped version)\n\n## My house rules\nNo amend commits.\n")
	stampLine := "<!-- pogo-prompt: embed=sha256:" + oldPristineHash + " body=sha256:" + oldPristineHash + " -->\n"
	mayorPath := filepath.Join(agentsDir, "mayor.md")
	canonicalContent := append([]byte(stampLine), userBody...)
	if err := os.WriteFile(mayorPath, canonicalContent, 0644); err != nil {
		t.Fatal(err)
	}

	result, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatalf("InstallPrompts: %v", err)
	}

	// Conflict must be reported for mayor.md.
	var conflict *PromptConflict
	for i, c := range result.Conflicts {
		if c.Path == "mayor.md" {
			conflict = &result.Conflicts[i]
			break
		}
	}
	if conflict == nil {
		t.Fatalf("expected mayor.md in Conflicts, got Conflicts=%+v Updated=%v Installed=%v",
			result.Conflicts, result.Updated, result.Installed)
	}
	if conflict.DistPath != "mayor.md.dist" {
		t.Errorf("expected DistPath=mayor.md.dist, got %q", conflict.DistPath)
	}

	// Canonical mayor.md must be untouched.
	post, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatalf("read mayor.md after install: %v", err)
	}
	if string(post) != string(canonicalContent) {
		t.Errorf("install modified user-edited canonical file:\n got:  %q\n want: %q", post, canonicalContent)
	}

	// .dist must exist, carry a stamp, and have an embed_hash matching
	// the current binary (so a future install reads it as up-to-date if
	// the user accepts it by renaming over the canonical).
	distPath := mayorPath + ".dist"
	distData, err := os.ReadFile(distPath)
	if err != nil {
		t.Fatalf("read mayor.md.dist: %v", err)
	}
	distStamp := readInstalledPromptStamp(distPath)
	if distStamp.EmbedHash == "" {
		t.Errorf("expected mayor.md.dist to carry a stamp, got %q", distData)
	}
	if distStamp.EmbedHash == oldPristineHash {
		t.Errorf("dist file's stamp records old embed hash; expected current binary's embed hash")
	}

	// Canonical must NOT be in Updated or Installed.
	for _, u := range result.Updated {
		if u == "mayor.md" {
			t.Errorf("mayor.md must not be Updated on conflict, got Updated=%v", result.Updated)
		}
	}
	for _, i := range result.Installed {
		if i == "mayor.md" {
			t.Errorf("mayor.md must not be Installed on conflict, got Installed=%v", result.Installed)
		}
	}
}

// withFixedNow pins nowFn to a fixed time for the duration of the test so the
// .bak.<timestamp> suffix is deterministic and the format can be asserted
// exactly. Returns the suffix the install run will use.
func withFixedNow(t *testing.T) string {
	t.Helper()
	fixed := time.Date(2026, 5, 9, 10, 30, 45, 0, time.UTC)
	orig := nowFn
	nowFn = func() time.Time { return fixed }
	t.Cleanup(func() { nowFn = orig })
	return ".bak." + fixed.Format(backupTimeLayout)
}

// installFreshThenEditMayor seeds a tmpHome, runs the matrix install once so
// mayor.md gets a v1 stamp matching the current binary's embed, then writes a
// user edit on top of it. Returns the on-disk mayor.md path and the byte
// contents the user wrote (which the test will compare against the .bak file).
func installFreshThenEditMayor(t *testing.T, tmpHome string) (string, []byte) {
	t.Helper()
	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("seed InstallPrompts: %v", err)
	}
	mayorPath := filepath.Join(tmpHome, ".pogo", "agents", "mayor.md")
	original, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	// Preserve the stamp line, append a user-style customization to the
	// body so currentBodyHash diverges from the recorded body_hash.
	edited := append([]byte{}, original...)
	if !strings.HasSuffix(string(edited), "\n") {
		edited = append(edited, '\n')
	}
	edited = append(edited, []byte("\n## My house rules\nKeep PRs small.\n")...)
	if err := os.WriteFile(mayorPath, edited, 0644); err != nil {
		t.Fatalf("rewrite mayor.md: %v", err)
	}
	return mayorPath, edited
}

// TestInstallPromptsForceBackupOnUserEdit verifies that --force without
// --no-backup copies a user-edited canonical to <name>.bak.<ts> *before*
// overwriting it, names the backup with the deterministic compact-ISO-8601
// suffix from backupTimeLayout, records the (Path, BackupPath) pair in
// result.Backups, and writes pre-overwrite content to the backup so users
// can recover their edits.
func TestInstallPromptsForceBackupOnUserEdit(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	suffix := withFixedNow(t)

	mayorPath, userBody := installFreshThenEditMayor(t, tmpHome)

	result, err := InstallPrompts(InstallOpts{Force: true})
	if err != nil {
		t.Fatalf("InstallPrompts force: %v", err)
	}

	// Backups slice must record mayor.md.
	var backup *PromptBackup
	for i, b := range result.Backups {
		if b.Path == "mayor.md" {
			backup = &result.Backups[i]
			break
		}
	}
	if backup == nil {
		t.Fatalf("expected mayor.md in Backups, got Backups=%+v", result.Backups)
	}
	wantBackupRel := "mayor.md" + suffix
	if backup.BackupPath != wantBackupRel {
		t.Errorf("BackupPath = %q, want %q", backup.BackupPath, wantBackupRel)
	}

	// Backup file must exist on disk and carry the user's pre-overwrite content.
	backupAbs := mayorPath + suffix
	got, err := os.ReadFile(backupAbs)
	if err != nil {
		t.Fatalf("read backup file %s: %v", backupAbs, err)
	}
	if string(got) != string(userBody) {
		t.Errorf("backup contents do not match pre-overwrite body:\n got  %q\n want %q", got, userBody)
	}

	// Canonical mayor.md must now hold the freshly stamped embed (--force
	// overwrote it). The backup is the only copy of the user's edits.
	post, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatalf("read mayor.md after force: %v", err)
	}
	if string(post) == string(userBody) {
		t.Errorf("expected canonical mayor.md to be overwritten by --force, but it still equals user body")
	}
	if readInstalledPromptStamp(mayorPath).EmbedHash == "" {
		t.Errorf("post-force mayor.md missing v1 stamp; --force should rewrite stamped content")
	}
}

// TestInstallPromptsForceNoBackupSkipsBackup verifies that --force --no-backup
// suppresses the backup write entirely: no .bak.<ts> file lands on disk and
// result.Backups is empty even though the canonical was user-edited (the same
// fixture that produces a backup in TestInstallPromptsForceBackupOnUserEdit).
func TestInstallPromptsForceNoBackupSkipsBackup(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	suffix := withFixedNow(t)

	mayorPath, userBody := installFreshThenEditMayor(t, tmpHome)

	result, err := InstallPrompts(InstallOpts{Force: true, NoBackup: true})
	if err != nil {
		t.Fatalf("InstallPrompts force --no-backup: %v", err)
	}

	if len(result.Backups) != 0 {
		t.Errorf("expected empty Backups with --no-backup, got %+v", result.Backups)
	}
	backupAbs := mayorPath + suffix
	if _, err := os.Stat(backupAbs); err == nil {
		t.Errorf("expected no backup file on --no-backup, but %s exists", backupAbs)
	}

	// Sanity: --force still overwrote — the user's body is gone from the
	// canonical, which is exactly the silent stomping --no-backup opts into.
	post, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatalf("read mayor.md after force: %v", err)
	}
	if string(post) == string(userBody) {
		t.Errorf("expected --force to overwrite mayor.md even with --no-backup, but it kept user body")
	}
}

// TestInstallPromptsForceSkipsBackupForPristine verifies that --force does
// not generate spurious .bak files for canonical files the user has not
// touched. Backup only triggers when stamp.BodyHash and current body diverge —
// for a fresh install + immediate --force run, every file is pristine, so
// Backups must be empty.
func TestInstallPromptsForceSkipsBackupForPristine(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	withFixedNow(t)

	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("seed InstallPrompts: %v", err)
	}

	result, err := InstallPrompts(InstallOpts{Force: true})
	if err != nil {
		t.Fatalf("InstallPrompts force: %v", err)
	}

	if len(result.Backups) != 0 {
		t.Errorf("expected no backups for pristine files, got %+v", result.Backups)
	}

	// And no .bak.* file should exist anywhere under the agents tree.
	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	err = filepath.Walk(agentsDir, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		if strings.Contains(info.Name(), ".bak.") {
			t.Errorf("unexpected backup file on pristine --force: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk agents dir: %v", err)
	}
}

// TestCheckPromptDriftCleanInstall verifies that immediately after
// InstallPrompts, no prompt is reported as drifted.
func TestCheckPromptDriftCleanInstall(t *testing.T) {
	testsandbox.Isolate(t)

	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("InstallPrompts: %v", err)
	}

	drift, err := CheckPromptDrift()
	if err != nil {
		t.Fatalf("CheckPromptDrift: %v", err)
	}
	if len(drift) != 0 {
		t.Errorf("expected no drift after fresh install, got %+v", drift)
	}
}

// TestCheckPromptDriftDetectsStale simulates the mg-ec77 failure mode:
// the live prompt file carries an out-of-date hash stamp because the
// embedded version has advanced. Drift must be reported as "stale".
func TestCheckPromptDriftDetectsStale(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("InstallPrompts: %v", err)
	}

	// Overwrite an arbitrary installed prompt with an out-of-date but
	// otherwise well-formed stamp: the recorded hash matches the on-disk
	// body (the file was NOT hand-edited) and simply predates the current
	// embed. This is the mg-ec77 shape — a stale shipped template — and it
	// must classify as "stale" (install-fixable), not "edited". A v0 stamp
	// records one hash for both embed and body, so the recorded hash must
	// equal contentHash(body) for the body to read as untouched; an
	// all-zeros hash would instead look hand-edited (mg-04ab).
	mayorPath := filepath.Join(tmpHome, ".pogo", "agents", "mayor.md")
	oldBody := "# Old mayor prompt\n"
	oldHash := contentHash([]byte(oldBody))
	stale := "<!-- pogo-prompt-hash: " + oldHash + " -->\n" + oldBody
	if err := os.WriteFile(mayorPath, []byte(stale), 0644); err != nil {
		t.Fatal(err)
	}

	drift, err := CheckPromptDrift()
	if err != nil {
		t.Fatalf("CheckPromptDrift: %v", err)
	}
	found := false
	for _, d := range drift {
		if d.Path == "mayor.md" {
			found = true
			if d.Reason != "stale" {
				t.Errorf("mayor.md drift reason = %q, want %q", d.Reason, "stale")
			}
		}
	}
	if !found {
		t.Errorf("expected mayor.md in drift list, got %+v", drift)
	}
}

// TestCheckPromptDriftDetectsMissingAndUnstamped covers the two non-stale
// drift reasons: the live file simply isn't there yet, or it exists but has
// no hash stamp (e.g. user hand-edited and stripped it).
func TestCheckPromptDriftDetectsMissingAndUnstamped(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("InstallPrompts: %v", err)
	}

	mayorPath := filepath.Join(tmpHome, ".pogo", "agents", "mayor.md")
	if err := os.Remove(mayorPath); err != nil {
		t.Fatalf("remove mayor.md: %v", err)
	}
	pmTmplPath := filepath.Join(tmpHome, ".pogo", "agents", "pm", "pm-template.md")
	if err := os.WriteFile(pmTmplPath, []byte("# Hand-edited, no hash stamp\n"), 0644); err != nil {
		t.Fatalf("rewrite pm-template.md: %v", err)
	}

	drift, err := CheckPromptDrift()
	if err != nil {
		t.Fatalf("CheckPromptDrift: %v", err)
	}
	reasons := map[string]string{}
	for _, d := range drift {
		reasons[d.Path] = d.Reason
	}
	if reasons["mayor.md"] != "missing" {
		t.Errorf("mayor.md reason=%q, want %q", reasons["mayor.md"], "missing")
	}
	if reasons[filepath.Join("pm", "pm-template.md")] != "unstamped" {
		t.Errorf("pm/pm-template.md reason=%q, want %q",
			reasons[filepath.Join("pm", "pm-template.md")], "unstamped")
	}
}

// TestCheckPromptDriftHashesBodyUnderMatchingEmbed is drellem2/pogo#125's
// doctor half. The installed file keeps the stamp the installer wrote — so its
// embed hash MATCHES this binary — but its body has been rewritten (an org
// template's copy, or a hand-edit). The check used to stop at the stamp and
// call it up-to-date while `pogo check-staleness`, hashing the body, called the
// same file different. It must now report "edited", flagged EmbedCurrent so
// doctor does not send the reader after a .dist install will never write.
func TestCheckPromptDriftHashesBodyUnderMatchingEmbed(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("InstallPrompts: %v", err)
	}
	// Control: a fresh install with its stamp intact is not drifted.
	if got := driftReasonFor(t, "mayor.md"); got != "" {
		t.Fatalf("fresh install reported mayor.md as %q — the control is broken", got)
	}

	mayorPath := filepath.Join(tmpHome, ".pogo", "agents", "mayor.md")
	data, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatal(err)
	}
	stampLine, _, ok := strings.Cut(string(data), "\n")
	if !ok || !strings.Contains(stampLine, "embed=sha256:") {
		t.Fatalf("installed mayor.md has no v1 stamp line: %q", stampLine)
	}
	if err := os.WriteFile(mayorPath, []byte(stampLine+"\n# An org's own mayor prompt, 220 lines longer\n"), 0644); err != nil {
		t.Fatal(err)
	}

	drift, err := CheckPromptDrift()
	if err != nil {
		t.Fatalf("CheckPromptDrift: %v", err)
	}
	var got *PromptDrift
	for i := range drift {
		if drift[i].Path == "mayor.md" {
			got = &drift[i]
		}
	}
	if got == nil {
		t.Fatalf("a rewritten body under a matching embed stamp was not reported: %+v", drift)
	}
	if got.Reason != "edited" || !got.EmbedCurrent {
		t.Errorf("mayor.md drift = %+v, want Reason=edited EmbedCurrent=true", *got)
	}
	if DriftInstallFixable(got.Reason) {
		t.Error("an edited body was classed install-fixable; install skips a matching-embed file")
	}

	// And install really does skip it — the reason doctor must not advise it.
	res, err := InstallPrompts(InstallOpts{})
	if err != nil {
		t.Fatalf("InstallPrompts: %v", err)
	}
	skipped := false
	for _, s := range res.Skipped {
		if s == "mayor.md" {
			skipped = true
		}
	}
	if !skipped {
		t.Errorf("install did not skip mayor.md (%+v) — the EmbedCurrent remedy text is wrong", res)
	}
}

// driftReasonFor returns the Reason CheckPromptDrift reports for rel, or ""
// if rel is not in the drift set.
func driftReasonFor(t *testing.T, rel string) string {
	t.Helper()
	drift, err := CheckPromptDrift()
	if err != nil {
		t.Fatalf("CheckPromptDrift: %v", err)
	}
	for _, d := range drift {
		if d.Path == rel {
			return d.Reason
		}
	}
	return ""
}

// TestCheckPromptDriftEditedVsStaleRemediesWork is the mg-04ab acceptance test.
// It constructs BOTH drift states an advanced embed can produce, asserts they
// classify apart, and — the actual bar — RUNS the advised remedy for each and
// proves the file is no longer stale afterward. The pre-fix code labelled both
// "stale" and advised 'pogo agent prompt install' for both; for the hand-edited
// canonical that advice is a silent no-op (install declines, writes .dist), so a
// label-only test would reproduce the bug exactly.
func TestCheckPromptDriftEditedVsStaleRemediesWork(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("InstallPrompts: %v", err)
	}
	// A healthy install must not report stale — the check must be able to
	// fail, not just always pass.
	if drift := driftReasonFor(t, "mayor.md"); drift != "" {
		t.Fatalf("healthy install reported mayor.md as %q, want no drift", drift)
	}

	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	wrongEmbed := strings.Repeat("0", 64)

	// --- State (a): shipped template moved, canonical NOT hand-edited. ---
	// On-disk stamp records an old embed hash but a body hash that still
	// matches the on-disk body, i.e. the file was not touched by a human.
	stalePath := filepath.Join(agentsDir, "mayor.md")
	staleBody := "# Old shipped mayor prompt\n"
	staleBodyHash := contentHash([]byte(staleBody))
	staleStamp := "<!-- pogo-prompt: embed=sha256:" + wrongEmbed + " body=sha256:" + staleBodyHash + " -->\n"
	if err := os.WriteFile(stalePath, []byte(staleStamp+staleBody), 0644); err != nil {
		t.Fatal(err)
	}

	// --- State (b): canonical hand-edited AND embed moved. ---
	// Old embed hash, recorded body hash that no longer matches the (edited)
	// on-disk body. This is the state where 'install' declines.
	editedRel := filepath.Join("pm", "pm-template.md")
	editedPath := filepath.Join(agentsDir, editedRel)
	recordedBody := "# original shipped pm template\n"
	recordedBodyHash := contentHash([]byte(recordedBody))
	editedBody := "# original shipped pm template\nDaniel's local customization line.\n"
	editedStamp := "<!-- pogo-prompt: embed=sha256:" + wrongEmbed + " body=sha256:" + recordedBodyHash + " -->\n"
	if err := os.WriteFile(editedPath, []byte(editedStamp+editedBody), 0644); err != nil {
		t.Fatal(err)
	}

	// Both classify apart under the same check.
	if got := driftReasonFor(t, "mayor.md"); got != "stale" {
		t.Errorf("template-moved canonical: reason=%q, want %q", got, "stale")
	}
	if got := driftReasonFor(t, editedRel); got != "edited" {
		t.Errorf("hand-edited canonical: reason=%q, want %q", got, "edited")
	}
	if DriftInstallFixable("stale") != true || DriftInstallFixable("edited") != false {
		t.Fatalf("DriftInstallFixable mapping wrong: stale=%v edited=%v",
			DriftInstallFixable("stale"), DriftInstallFixable("edited"))
	}

	// --- Remedy for (a): 'pogo agent prompt install'. Must actually fix it. ---
	if _, err := InstallPrompts(InstallOpts{}); err != nil {
		t.Fatalf("remedy install: %v", err)
	}
	if got := driftReasonFor(t, "mayor.md"); got != "" {
		t.Errorf("after 'pogo agent prompt install', mayor.md still drifted as %q; the remedy must clear it", got)
	}

	// The SAME install run must NOT have cleared the edited canonical — it
	// declines and writes the sidecar instead. This is the trap the old code
	// walked into: install exits 0, and the edited file is still stale.
	if got := driftReasonFor(t, editedRel); got != "edited" {
		t.Fatalf("install unexpectedly changed edited canonical drift to %q; expected it to still be %q", got, "edited")
	}
	distPath := editedPath + ".dist"
	if _, err := os.Stat(distPath); err != nil {
		t.Fatalf("install should have written the .dist sidecar for the edited canonical: %v", err)
	}

	// --- Remedy for (b): reconcile <name> against <name>.dist. ---
	// The doctor advice names the .dist sidecar; adopting it (one valid
	// reconciliation) is a runnable stand-in for the human merge. After it,
	// the canonical carries the current embed stamp and is no longer stale.
	distData, err := os.ReadFile(distPath)
	if err != nil {
		t.Fatalf("read .dist: %v", err)
	}
	if err := os.WriteFile(editedPath, distData, 0644); err != nil {
		t.Fatalf("reconcile (adopt .dist): %v", err)
	}
	_ = os.Remove(distPath)
	if got := driftReasonFor(t, editedRel); got != "" {
		t.Errorf("after reconciling %s against its .dist, it still drifted as %q; the advised remedy must clear it", editedRel, got)
	}
}

func TestParsePromptFrontmatterWellFormed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mayor.md")
	content := `+++
restart_on_crash = true
auto_start = true
nudge_on_start = "Begin your coordination loop."
worktree = false
+++
# Mayor

You are the mayor.
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.RestartOnCrash {
		t.Error("expected RestartOnCrash=true")
	}
	if !meta.AutoStart {
		t.Error("expected AutoStart=true")
	}
	if meta.Worktree {
		t.Error("expected Worktree=false")
	}
	if meta.NudgeOnStart != "Begin your coordination loop." {
		t.Errorf("NudgeOnStart=%q", meta.NudgeOnStart)
	}
	wantBody := "# Mayor\n\nYou are the mayor.\n"
	if body != wantBody {
		t.Errorf("body=%q want %q", body, wantBody)
	}
}

// TestParsePromptFrontmatterProvider verifies the provider: frontmatter key
// parses into AgentMeta.Provider and registers in the explicit bitmask — the
// tier-2 input to per-spawn provider resolution (mg-b31b).
func TestParsePromptFrontmatterProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "polecat.md")
	content := "+++\nprovider = \"codex\"\nworktree = true\n+++\n# Polecat\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Provider != "codex" {
		t.Errorf("Provider = %q, want codex", meta.Provider)
	}
	if !meta.HasField("provider") {
		t.Error("expected HasField(provider) = true")
	}
	if body != "# Polecat\n" {
		t.Errorf("body = %q, want %q", body, "# Polecat\n")
	}
}

// TestParsePromptFrontmatterNoProvider verifies a prompt without a provider:
// key leaves AgentMeta.Provider empty and HasField(provider) false, so
// resolution falls through to the config tiers.
func TestParsePromptFrontmatterNoProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "polecat.md")
	if err := os.WriteFile(path, []byte("+++\nworktree = true\n+++\n# Polecat\n"), 0644); err != nil {
		t.Fatal(err)
	}

	meta, _, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Provider != "" {
		t.Errorf("Provider = %q, want empty", meta.Provider)
	}
	if meta.HasField("provider") {
		t.Error("expected HasField(provider) = false when key absent")
	}
}

// TestParsePromptFrontmatterModel verifies the model: frontmatter key parses
// into AgentMeta.Model and registers in the explicit bitmask — the tier-2 input
// to per-spawn model resolution (mg-e7f5). It also pins the orthogonality:
// provider and model are separate keys on separate axes, and setting one must
// not disturb the other.
func TestParsePromptFrontmatterModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "polecat-architect.md")
	content := "+++\nprovider = \"claude\"\nmodel = \"fable\"\nworktree = true\n+++\n# Architect\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Model != "fable" {
		t.Errorf("Model = %q, want fable", meta.Model)
	}
	if !meta.HasField("model") {
		t.Error("expected HasField(model) = true")
	}
	if meta.Provider != "claude" {
		t.Errorf("Provider = %q, want claude — model must not disturb provider", meta.Provider)
	}
	if body != "# Architect\n" {
		t.Errorf("body = %q, want %q", body, "# Architect\n")
	}
}

// TestParsePromptFrontmatterNoModel verifies a prompt without a model: key
// leaves AgentMeta.Model empty and HasField(model) false. That is the state
// EVERY shipped prompt is in, and it must keep meaning "pass no model argument"
// rather than "use some default" — see internal/agent/model.go.
func TestParsePromptFrontmatterNoModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "polecat.md")
	if err := os.WriteFile(path, []byte("+++\nworktree = true\n+++\n# Polecat\n"), 0644); err != nil {
		t.Fatal(err)
	}

	meta, _, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Model != "" {
		t.Errorf("Model = %q, want empty", meta.Model)
	}
	if meta.HasField("model") {
		t.Error("expected HasField(model) = false when key absent")
	}
}

// TestParsePromptFrontmatterKeepsBadModelOutOfTheParse pins a deliberate
// non-behaviour: a malformed model: value PARSES, and is refused later at
// resolution instead.
//
// The tempting design is to validate at the parse — it is the earliest reader
// and it could name the line. It is wrong here because a parse error invalidates
// the whole frontmatter block, and StartCrewAgent discards parse errors by
// design (a bad line leaves a zero-value AgentMeta and the type defaults apply).
// So parse-time validation would make one mistyped model silently take
// auto_start, restart_on_crash and nudge_on_start down with it, on the path
// where nobody is told. Refusal belongs where the blast radius is one field:
// ResolveModel, which both spawn paths call and both treat as fatal.
func TestParsePromptFrontmatterKeepsBadModelOutOfTheParse(t *testing.T) {
	for _, bad := range []string{`"-p"`, `"claude opus"`, `"$(whoami)"`} {
		dir := t.TempDir()
		path := filepath.Join(dir, "polecat.md")
		content := "+++\nauto_start = true\nmodel = " + bad + "\nnudge_on_start = \"go\"\n+++\n# Polecat\n"
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		meta, _, err := ParsePromptFrontmatter(path)
		if err != nil {
			t.Fatalf("model = %s must not fail the parse (it would take the whole "+
				"frontmatter block with it): %v", bad, err)
		}
		// The neighbouring keys survive — that is the property being defended.
		if !meta.AutoStart || meta.NudgeOnStart != "go" {
			t.Errorf("model = %s discarded neighbouring keys: AutoStart=%v NudgeOnStart=%q",
				bad, meta.AutoStart, meta.NudgeOnStart)
		}
		// And the bad value is still refused, one layer down, naming its tier.
		if _, _, err := ResolveModel("", meta.Model); err == nil {
			t.Errorf("model = %s parsed but was not refused at resolution", bad)
		}
	}
}

// TestParsePromptFrontmatterAfterHashComment verifies that the parser
// recognizes frontmatter on installed prompt files, which carry a leading
// "<!-- pogo-prompt-hash: ... -->" stamp inserted by InstallPrompts.
func TestParsePromptFrontmatterAfterHashComment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mayor.md")
	content := "<!-- pogo-prompt-hash: deadbeef -->\n" +
		"+++\n" +
		"auto_start = true\n" +
		"nudge_on_start = \"go\"\n" +
		"+++\n" +
		"# Mayor\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.AutoStart {
		t.Error("expected AutoStart=true on installed file with hash stamp")
	}
	if meta.NudgeOnStart != "go" {
		t.Errorf("NudgeOnStart=%q want %q", meta.NudgeOnStart, "go")
	}
	if body != "# Mayor\n" {
		t.Errorf("body=%q want %q", body, "# Mayor\n")
	}
}

func TestParsePromptFrontmatterNoFrontmatter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.md")
	content := "# Plain Prompt\n\nNo frontmatter here.\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta == nil {
		t.Fatal("meta should be non-nil zero value, not nil")
	}
	if !reflect.DeepEqual(*meta, AgentMeta{}) {
		t.Errorf("expected zero-value meta, got %+v", *meta)
	}
	if body != content {
		t.Errorf("body should equal full file content\ngot:  %q\nwant: %q", body, content)
	}
}

func TestParsePromptFrontmatterEmptyBody(t *testing.T) {
	// Frontmatter present but no body after the closing fence.
	cases := map[string]string{
		"trailing newline":    "+++\nauto_start = true\n+++\n",
		"no trailing newline": "+++\nauto_start = true\n+++",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "x.md")
			if err := os.WriteFile(path, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
			meta, body, err := ParsePromptFrontmatter(path)
			if err != nil {
				t.Fatal(err)
			}
			if !meta.AutoStart {
				t.Error("expected AutoStart=true")
			}
			if body != "" {
				t.Errorf("expected empty body, got %q", body)
			}
		})
	}
}

func TestParsePromptFrontmatterMalformed(t *testing.T) {
	cases := map[string]string{
		"missing closing fence":    "+++\nauto_start = true\n# no fence below\n",
		"unterminated opening":     "+++",
		"junk after opening fence": "+++ stuff\nauto_start = true\n+++\n",
		"line missing equals":      "+++\nauto_start true\n+++\n",
		"empty key":                "+++\n = true\n+++\n",
		"bad bool":                 "+++\nauto_start = yes\n+++\n",
		"unquoted string":          "+++\nnudge_on_start = hi\n+++\n",
		"single-quoted string":     "+++\nnudge_on_start = 'hi'\n+++\n",
		"unterminated escape":      "+++\nnudge_on_start = \"hi\\\"\n+++\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "bad.md")
			if err := os.WriteFile(path, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
			_, _, err := ParsePromptFrontmatter(path)
			if err == nil {
				t.Errorf("expected error for malformed frontmatter, got nil")
			}
		})
	}
}

func TestParsePromptFrontmatterUnknownFieldIgnored(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.md")
	content := `+++
auto_start = true
future_field = "ignored"
# this is a comment

restart_on_crash = true
+++
body
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatalf("unknown fields and comments should be tolerated: %v", err)
	}
	if !meta.AutoStart || !meta.RestartOnCrash {
		t.Errorf("known fields not parsed: %+v", meta)
	}
	if body != "body\n" {
		t.Errorf("body=%q", body)
	}
}

func TestParsePromptFrontmatterEscapes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.md")
	content := "+++\nnudge_on_start = \"line1\\nline2\\t\\\"quoted\\\"\"\n+++\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, _, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "line1\nline2\t\"quoted\""
	if meta.NudgeOnStart != want {
		t.Errorf("NudgeOnStart=%q want %q", meta.NudgeOnStart, want)
	}
}

func TestParsePromptFrontmatterFileNotFound(t *testing.T) {
	_, _, err := ParsePromptFrontmatter("/nonexistent/prompt.md")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

// TestParsePromptFrontmatterBodyOnly covers a prompt that is pure markdown
// with no frontmatter fences anywhere — the common case for legacy prompts.
// Body must be returned verbatim and meta must be a non-nil zero value.
func TestParsePromptFrontmatterBodyOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.md")
	content := "# Legacy Agent\n\nDo work.\n\n## Section\n\n- bullet\n- bullet\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta == nil || !reflect.DeepEqual(*meta, AgentMeta{}) {
		t.Errorf("expected zero-value meta, got %+v", meta)
	}
	if body != content {
		t.Errorf("body should be returned verbatim\ngot:  %q\nwant: %q", body, content)
	}
}

// TestParsePromptFrontmatterCRLF covers Windows-style line endings throughout
// the file. The parser must accept '\r\n' on the fences and inside the
// frontmatter body, and the returned body should be unchanged from input.
func TestParsePromptFrontmatterCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crlf.md")
	content := "+++\r\nauto_start = true\r\nrestart_on_crash = true\r\nnudge_on_start = \"hello\"\r\n+++\r\n# Body\r\n\r\nLine.\r\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatalf("CRLF input should parse: %v", err)
	}
	if !meta.AutoStart {
		t.Error("expected AutoStart=true")
	}
	if !meta.RestartOnCrash {
		t.Error("expected RestartOnCrash=true")
	}
	if meta.NudgeOnStart != "hello" {
		t.Errorf("NudgeOnStart=%q want %q", meta.NudgeOnStart, "hello")
	}
	wantBody := "# Body\r\n\r\nLine.\r\n"
	if body != wantBody {
		t.Errorf("body=%q want %q", body, wantBody)
	}
}

// TestParsePromptFrontmatterBOM documents how a UTF-8 BOM at the start of a
// file is handled. The parser only recognizes frontmatter that begins at byte
// offset 0 with the '+++' fence, so a BOM-prefixed file is treated as having
// no frontmatter and the full content (including BOM) is returned as body.
func TestParsePromptFrontmatterBOM(t *testing.T) {
	dir := t.TempDir()

	bom := "\xef\xbb\xbf"

	t.Run("BOM before frontmatter is treated as plain body", func(t *testing.T) {
		path := filepath.Join(dir, "bom-fm.md")
		content := bom + "+++\nauto_start = true\n+++\n# Body\n"
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		meta, body, err := ParsePromptFrontmatter(path)
		if err != nil {
			t.Fatalf("BOM-prefixed input should not error: %v", err)
		}
		if !reflect.DeepEqual(*meta, AgentMeta{}) {
			t.Errorf("expected zero-value meta (BOM hides frontmatter), got %+v", *meta)
		}
		if body != content {
			t.Errorf("body should equal full content including BOM\ngot:  %q\nwant: %q", body, content)
		}
	})

	t.Run("BOM before plain body returns content verbatim", func(t *testing.T) {
		path := filepath.Join(dir, "bom-plain.md")
		content := bom + "# Plain\n\nbody\n"
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		meta, body, err := ParsePromptFrontmatter(path)
		if err != nil {
			t.Fatalf("BOM-prefixed plain markdown should not error: %v", err)
		}
		if !reflect.DeepEqual(*meta, AgentMeta{}) {
			t.Errorf("expected zero-value meta, got %+v", *meta)
		}
		if body != content {
			t.Errorf("body should be returned verbatim\ngot:  %q\nwant: %q", body, content)
		}
	})
}

// TestParsePromptFrontmatterExtraWhitespace covers tolerated whitespace
// variants: extra spacing around '=', tabs, trailing whitespace on fence
// lines, and blank lines within the frontmatter block.
func TestParsePromptFrontmatterExtraWhitespace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ws.md")
	content := "+++   \n" +
		"\n" +
		"  auto_start   =   true   \n" +
		"\trestart_on_crash\t=\ttrue\t\n" +
		"   nudge_on_start =     \"go\"   \n" +
		"\n" +
		"+++  \n" +
		"body\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatalf("extra whitespace should be tolerated: %v", err)
	}
	if !meta.AutoStart {
		t.Error("expected AutoStart=true")
	}
	if !meta.RestartOnCrash {
		t.Error("expected RestartOnCrash=true")
	}
	if meta.NudgeOnStart != "go" {
		t.Errorf("NudgeOnStart=%q want %q", meta.NudgeOnStart, "go")
	}
	if body != "body\n" {
		t.Errorf("body=%q want %q", body, "body\n")
	}
}

// TestParsePromptFrontmatterEmptyFrontmatter covers a frontmatter block with
// no key=value lines at all — open fence followed immediately by close fence.
// This must produce a zero-value meta and an unmodified body.
func TestParsePromptFrontmatterEmptyFrontmatter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty-fm.md")
	content := "+++\n+++\nbody only\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*meta, AgentMeta{}) {
		t.Errorf("expected zero-value meta, got %+v", *meta)
	}
	if body != "body only\n" {
		t.Errorf("body=%q want %q", body, "body only\n")
	}
}

// TestParsePromptFrontmatterFenceInBody verifies the parser closes on the
// FIRST '+++' line after the open fence and preserves any later '+++' lines
// inside the body verbatim — important when prompts demonstrate frontmatter
// syntax in their own content.
func TestParsePromptFrontmatterFenceInBody(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fence-body.md")
	content := "+++\nauto_start = true\n+++\n# Example\n\n+++\nlooks like frontmatter\n+++\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, body, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.AutoStart {
		t.Error("expected AutoStart=true")
	}
	wantBody := "# Example\n\n+++\nlooks like frontmatter\n+++\n"
	if body != wantBody {
		t.Errorf("body should preserve later fences verbatim\ngot:  %q\nwant: %q", body, wantBody)
	}
}

func TestAgentMetaHasField(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.md")
	content := "+++\nrestart_on_crash = false\n+++\nbody\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	meta, _, err := ParsePromptFrontmatter(path)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.HasField("restart_on_crash") {
		t.Error("expected HasField(restart_on_crash) = true after explicit set to false")
	}
	if meta.HasField("auto_start") {
		t.Error("expected HasField(auto_start) = false (not declared)")
	}
	if meta.HasField("unknown") {
		t.Error("expected HasField(unknown) = false")
	}

	// Nil receiver tolerated.
	var nilMeta *AgentMeta
	if nilMeta.HasField("restart_on_crash") {
		t.Error("nil meta should report no fields set")
	}

	// File without frontmatter: nothing set.
	noFm := filepath.Join(dir, "plain.md")
	if err := os.WriteFile(noFm, []byte("# Plain\n"), 0644); err != nil {
		t.Fatal(err)
	}
	meta2, _, err := ParsePromptFrontmatter(noFm)
	if err != nil {
		t.Fatal(err)
	}
	if meta2.HasField("restart_on_crash") {
		t.Error("file without frontmatter should report no fields set")
	}
}

func TestRestartOnCrashDefault(t *testing.T) {
	if !RestartOnCrashDefault(TypeCrew) {
		t.Error("crew default should be true")
	}
	if RestartOnCrashDefault(TypePolecat) {
		t.Error("polecat default should be false")
	}
}

func TestResolveRestartOnCrash(t *testing.T) {
	dir := t.TempDir()

	writePrompt := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	noFm := writePrompt("plain.md", "# Plain\n")
	crewOptOut := writePrompt("crew-off.md", "+++\nrestart_on_crash = false\n+++\nbody\n")
	polecatOptIn := writePrompt("polecat-on.md", "+++\nrestart_on_crash = true\n+++\nbody\n")
	otherKey := writePrompt("other.md", "+++\nauto_start = true\n+++\nbody\n")

	cases := []struct {
		name       string
		promptFile string
		typ        AgentType
		want       bool
	}{
		{"crew default with no prompt", "", TypeCrew, true},
		{"polecat default with no prompt", "", TypePolecat, false},
		{"crew default without frontmatter", noFm, TypeCrew, true},
		{"polecat default without frontmatter", noFm, TypePolecat, false},
		{"crew opt-out via frontmatter", crewOptOut, TypeCrew, false},
		{"polecat opt-in via frontmatter", polecatOptIn, TypePolecat, true},
		{"unrelated frontmatter key keeps default (crew)", otherKey, TypeCrew, true},
		{"unrelated frontmatter key keeps default (polecat)", otherKey, TypePolecat, false},
		{"missing file falls back to default (crew)", filepath.Join(dir, "missing.md"), TypeCrew, true},
		{"missing file falls back to default (polecat)", filepath.Join(dir, "missing.md"), TypePolecat, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveRestartOnCrash(tc.promptFile, tc.typ)
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestEmbeddedDoctorOnDemand verifies the shipped crew/doctor.md prompt
// declares on-demand semantics (auto_start = false, restart_on_crash = false)
// so a fresh install can stop the doctor on demand instead of pogod
// auto-restarting it (gh #18). Mayor/PM keep their always-on default and are
// asserted to still opt in.
func TestEmbeddedDoctorOnDemand(t *testing.T) {
	writeEmbedded := func(embedPath string) string {
		data, err := defaultPrompts.ReadFile(embedPath)
		if err != nil {
			t.Fatalf("read embedded %s: %v", embedPath, err)
		}
		path := filepath.Join(t.TempDir(), filepath.Base(embedPath))
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	doctorPath := writeEmbedded("prompts/crew/doctor.md")
	meta, _, err := ParsePromptFrontmatter(doctorPath)
	if err != nil {
		t.Fatalf("parse embedded doctor frontmatter: %v", err)
	}
	if !meta.HasField("auto_start") || meta.AutoStart {
		t.Errorf("embedded doctor should declare auto_start = false, got HasField=%v AutoStart=%v",
			meta.HasField("auto_start"), meta.AutoStart)
	}
	if !meta.HasField("restart_on_crash") || meta.RestartOnCrash {
		t.Errorf("embedded doctor should declare restart_on_crash = false, got HasField=%v RestartOnCrash=%v",
			meta.HasField("restart_on_crash"), meta.RestartOnCrash)
	}
	// The on-demand frontmatter must override the crew always-on default.
	if ResolveRestartOnCrash(doctorPath, TypeCrew) {
		t.Error("embedded doctor should resolve restart_on_crash = false for a crew agent")
	}

	// Mayor stays always-on by default.
	mayorPath := writeEmbedded("prompts/mayor.md")
	mayorMeta, _, err := ParsePromptFrontmatter(mayorPath)
	if err != nil {
		t.Fatalf("parse embedded mayor frontmatter: %v", err)
	}
	if !mayorMeta.AutoStart || !mayorMeta.RestartOnCrash {
		t.Errorf("embedded mayor should stay always-on, got AutoStart=%v RestartOnCrash=%v",
			mayorMeta.AutoStart, mayorMeta.RestartOnCrash)
	}
}

func TestInitPromptsDefault(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	result, err := InitPrompts(false, false)
	if err != nil {
		t.Fatalf("InitPrompts failed on clean dir: %v", err)
	}
	if result.Mode != "default" {
		t.Errorf("expected mode=default, got %q", result.Mode)
	}
	if len(result.Created) == 0 {
		t.Fatal("expected files to be created")
	}

	// Verify the shipped coding profile is present on disk.
	for _, rel := range []string{
		"mayor.md",
		filepath.Join("crew", "doctor.md"),
		filepath.Join("templates", "polecat.md"),
		filepath.Join("templates", "polecat-qa.md"),
		filepath.Join("templates", "polecat-triage.md"),
		filepath.Join("templates", "polecat-review.md"),
		filepath.Join("templates", "polecat-architect.md"),
		filepath.Join("pm", "pm-template.md"),
	} {
		path := filepath.Join(tmpHome, ".pogo", "agents", rel)
		if _, err := os.Stat(path); err != nil {
			t.Errorf("expected %s to exist: %v", rel, err)
		}
	}

	// Each file should be hash-stamped so it interoperates with InstallPrompts.
	mayorPath := filepath.Join(tmpHome, ".pogo", "agents", "mayor.md")
	data, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), promptStampPrefix) {
		t.Errorf("expected mayor.md to be hash-stamped, got first line: %q", strings.SplitN(string(data), "\n", 2)[0])
	}
}

func TestInitPromptsRefusesExistingFiles(t *testing.T) {
	testsandbox.Isolate(t)

	// First init succeeds.
	if _, err := InitPrompts(false, false); err != nil {
		t.Fatalf("first init failed: %v", err)
	}

	// Second init must refuse and not error halfway through.
	_, err := InitPrompts(false, false)
	if err == nil {
		t.Fatal("expected second init to refuse existing files")
	}
	if !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Errorf("expected 'refusing to overwrite' in error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Errorf("expected error to mention --force, got: %v", err)
	}
}

func TestInitPromptsForceOverwrites(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	// Pre-populate with a customized mayor.
	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	os.MkdirAll(agentsDir, 0755)
	customMayor := []byte("# my customized mayor\n")
	mayorPath := filepath.Join(agentsDir, "mayor.md")
	if err := os.WriteFile(mayorPath, customMayor, 0644); err != nil {
		t.Fatal(err)
	}

	// Without --force: refuse.
	if _, err := InitPrompts(false, false); err == nil {
		t.Fatal("expected refusal when mayor.md exists")
	}

	// Verify the user file was untouched.
	got, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(customMayor) {
		t.Errorf("user mayor.md was modified despite refusal: %q", got)
	}

	// With --force: overwrite.
	result, err := InitPrompts(true, false)
	if err != nil {
		t.Fatalf("force init failed: %v", err)
	}
	if len(result.Created) == 0 {
		t.Error("expected files in Created with force=true")
	}

	got2, err := os.ReadFile(mayorPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got2) == string(customMayor) {
		t.Error("--force did not overwrite mayor.md")
	}
}

func TestInitPromptsMinimal(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	result, err := InitPrompts(false, true)
	if err != nil {
		t.Fatalf("InitPrompts(minimal) failed: %v", err)
	}
	if result.Mode != "minimal" {
		t.Errorf("expected mode=minimal, got %q", result.Mode)
	}
	if len(result.Created) != 2 {
		t.Errorf("minimal should create exactly 2 files, got %d: %v", len(result.Created), result.Created)
	}

	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")

	// Mayor and polecat must exist.
	for _, rel := range []string{"mayor.md", filepath.Join("templates", "polecat.md")} {
		if _, err := os.Stat(filepath.Join(agentsDir, rel)); err != nil {
			t.Errorf("expected minimal scaffold to include %s: %v", rel, err)
		}
	}

	// Coding-profile-only files must NOT be present.
	for _, rel := range []string{
		filepath.Join("crew", "doctor.md"),
		filepath.Join("templates", "polecat-qa.md"),
	} {
		if _, err := os.Stat(filepath.Join(agentsDir, rel)); err == nil {
			t.Errorf("minimal scaffold should NOT include %s", rel)
		}
	}

	// Minimal mayor must contain the {{.Id}} placeholder in the polecat skeleton
	// so template expansion still works.
	polecatData, err := os.ReadFile(filepath.Join(agentsDir, "templates", "polecat.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(polecatData), "{{.Id}}") {
		t.Error("minimal polecat template should expose {{.Id}} for template expansion")
	}
}

func TestInitPromptsRefusalIsAtomic(t *testing.T) {
	// If only one of the planned files exists, the whole operation should still
	tmpHome := testsandbox.Isolate(t).Home

	agentsDir := filepath.Join(tmpHome, ".pogo", "agents")
	os.MkdirAll(filepath.Join(agentsDir, "templates"), 0755)
	// Pre-populate one file only.
	preExisting := []byte("# user-managed polecat template\n")
	polecatPath := filepath.Join(agentsDir, "templates", "polecat.md")
	if err := os.WriteFile(polecatPath, preExisting, 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := InitPrompts(false, false); err == nil {
		t.Fatal("expected refusal when any planned file exists")
	}

	// Mayor must NOT have been written, since the operation aborted.
	if _, err := os.Stat(filepath.Join(agentsDir, "mayor.md")); err == nil {
		t.Error("mayor.md should not have been written during a refused init")
	}
	// And the user's polecat template must be untouched.
	got, err := os.ReadFile(polecatPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(preExisting) {
		t.Errorf("user polecat.md was modified: %q", got)
	}
}

// polecatMailCheckTemplates is every polecat template — every one that tells
// its agent where its mail is and how it learns that mail arrived. Kept as one
// list so a new polecat template cannot be added with a mailbox rule of its own.
var polecatMailCheckTemplates = []string{
	"prompts/templates/polecat.md",
	"prompts/templates/polecat-qa.md",
	"prompts/templates/polecat-triage.md",
	"prompts/templates/polecat-review.md",
	"prompts/templates/polecat-architect.md",
	"prompts/templates/polecat-build-pr.md",
}

// TestPolecatTemplatesRegisterNoMailCheck is mg-c1d3's test inverted by
// mg-aa74 (mg-5496 phase 2). It used to REQUIRE every polecat template to
// register a `*/10` mail-check, because without one a polecat never noticed mail
// mid-task. pogod's wakewatch now sends a pointer nudge when mail arrives, so
// the timer is spend with no work behind it — and a template that still told
// polecats to register one would quietly restore the whole cost, since pogod no
// longer registers it at spawn and nothing else would notice the template doing
// so.
//
// So the template must say how mail DOES arrive (a wakewatch pointer), must not
// carry a mail-check registration, and must still name `mg mail list`, which is
// what the pointer tells the polecat to run.
func TestPolecatTemplatesRegisterNoMailCheck(t *testing.T) {
	for _, path := range polecatMailCheckTemplates {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		s := string(data)
		for _, retired := range []string{
			"--id mail-check-",
			`--cron "*/10 * * * *"`,
			"## Reacting to scheduler fires",
			"pogo schedule ack",
			"One mail-check schedule only",
		} {
			if strings.Contains(s, retired) {
				t.Errorf("%s: still carries %q — polecats have no mail-check schedule since mg-aa74; "+
					"a template that registers one re-creates the timer pogod stopped registering", path, retired)
			}
		}
		for _, want := range []string{"wakewatch", "pointer nudge", "mg mail list"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: missing %q — the template must say how mail reaches the polecat now "+
					"that there is no timer (mg-aa74)", path, want)
			}
		}
	}
}

// TestPolecatTemplatesReadBothMailboxes is the regression guard for mg-aa96 as
// corrected by mg-4f8c. This assertion has now been inverted TWICE, and the
// reason is worth keeping:
//
//   - Originally it REQUIRED `mg mail list {{.Id}}` — the defect written down as
//     a contract. Mail is addressed to the agent name (correspondents reply to
//     `--from=$POGO_AGENT_NAME`), so on 2026-08-05 all eight running polecats
//     polled a box nobody wrote to; one sat on an unread mayor correction
//     retracting a false premise in its own brief.
//   - mg-aa96 then FORBADE `mg mail list {{.Id}}`, on the theory that the
//     mailbox is the agent name. That over-corrected. At the time mg had NO
//     mailbox registration — a box was created on FIRST DELIVERY — so an inbox
//     was whichever name its SENDERS used and was not a property of the agent at
//     all. Agent ba465's mail was in the work-item box because that is what its
//     correspondents typed, and forbidding that box did not stop the mail
//     arriving there — it only stopped anyone opening it.
//
// mg-d639 and mg-7dc1 changed the MECHANISM without changing this contract, and
// the distinction matters to anyone tempted to invert it a third time.
// Registration now exists, and pogod registers both boxes at spawn — so neither
// is a phantom any more. But which box a given message is in is still decided by
// the sender, so reading only one is still silent. BOTH remains the answer; only
// the reason it is not a property of the agent has changed.
//
// So the contract is BOTH, and the test asserts both halves. Neither name can be
// dropped: an agent that reads only $POGO_AGENT_NAME misses what work-item
// senders addressed, and one that reads only {{.Id}} is the original 2026-08-05
// failure. Nor is the miss detectable from inside the agent: `mg mail list`
// exits 0 for an empty box and for a box that never existed alike, so anything
// checking only the status still cannot tell "no mail" from "wrong box".
func TestPolecatTemplatesReadBothMailboxes(t *testing.T) {
	for _, path := range polecatMailCheckTemplates {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		s := string(data)
		if !strings.Contains(s, "mg mail list $POGO_AGENT_NAME") {
			t.Errorf("%s: expected the mail-check prompt to read `mg mail list $POGO_AGENT_NAME` — "+
				"the same source as the `--from=$POGO_AGENT_NAME` replies come back on, so the two cannot disagree (mg-aa96)", path)
		}
		if !strings.Contains(s, "mg mail list {{.Id}}") {
			t.Errorf("%s: expected the mail-check prompt to ALSO read `mg mail list {{.Id}}` — "+
				"which box holds a message is decided by the sender, so mail from anyone who addressed "+
				"the work item is sitting in that box and nothing else will ever open it (mg-4f8c)", path)
		}
		// The two traps that make every other failure here read as something
		// else. Without the --force note a polecat meeting the cross-box
		// refusal on its OWN work-item box concludes it is not allowed to read
		// its own mail; without the send-side note it invents recipient names
		// that silently succeed.
		if !strings.Contains(s, "--force") {
			t.Errorf("%s: the mail-check section must say that a refused cross-box read on the polecat's own "+
				"work-item box is not a permissions error and that --force is correct (mg-4f8c)", path)
		}
		if !strings.Contains(s, "pogo agent list") {
			t.Errorf("%s: the mail-check section must tell the polecat to take a recipient name from the mail's "+
				"From: or `pogo agent list` — an inferred name is now REFUSED rather than silently "+
				"delivered, and the fix is the right name (mg-4f8c, mg-d639)", path)
		}
	}
}

// TestPolecatTemplatesDoNotTeachThePhantomMailbox guards the templates against
// the claim mg-d639 made false, and against the workaround that would undo it.
//
// Six templates told every polecat that `mg mail send` to an unused name
// "creates a brand-new empty box and reports success — there is no such thing as
// a bad address", and that mailboxes have no registration. Both were true when
// written and neither is true now: an unregistered recipient is refused
// (no_such_mailbox, exit 3), and mg-7dc1 registers a polecat's boxes at spawn.
// A prompt is not documentation a reader can discount — it is the operating
// instructions the agent acts on — so a prompt that describes removed behaviour
// as live is a live defect. This is the same class as the stale comment mg-7dc1
// found in the deploy runner, which stated the dependency outright.
//
// The `--create` half is the one that matters most. A polecat that meets a
// refusal and reaches for --create makes its own send succeed and restores the
// phantom mailbox for everyone — the refusal stops catching typos the moment it
// becomes something you routinely wave past. The templates must say so.
func TestPolecatTemplatesDoNotTeachThePhantomMailbox(t *testing.T) {
	// Claims that were true before mg-d639 and are false after it. Substrings,
	// not whole sentences, so a light reword does not slip past.
	stale := []string{
		"there is no such thing as a bad address",
		"creates a brand-new empty box and reports success",
		"created on FIRST DELIVERY",
		"no mailbox registration",
		// mg-d639 also gave `--json` an `exists` field, so the two states are
		// no longer indistinguishable to tooling.
		"both emit nothing at all",
	}
	for _, path := range polecatMailCheckTemplates {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		s := string(data)
		for _, claim := range stale {
			if strings.Contains(s, claim) {
				t.Errorf("%s: still teaches %q, which mg-d639 made false — a polecat acting on it will "+
					"expect a misaddressed send to succeed (mg-7dc1)", path, claim)
			}
		}
		// And the positive half: having removed the old warning, the templates
		// must carry the new one. Deleting the stale text without replacing it
		// would pass the loop above while leaving polecats with no guidance at
		// the exact moment they hit a refusal — which is when they reach for
		// --create.
		if !strings.Contains(s, "--create") {
			t.Errorf("%s: says nothing about `--create`; a polecat meeting a no_such_mailbox refusal will "+
				"reach for it, and --create used to wave past a refusal restores the phantom mailbox "+
				"under a new name (mg-7dc1)", path)
		}
		if !strings.Contains(s, "no_such_mailbox") {
			t.Errorf("%s: never names the `no_such_mailbox` refusal a polecat will actually meet (mg-d639)", path)
		}
	}
}

// TestPolecatTemplateIncludesNotImplementedVerification locks in the
// "verify before treating a design as not-implemented" pre-flight rule.
// Origin: mg-a374's cleanup-pass polecat marked a shipped feature
// (`mg spend`) as "not implemented" because it never ran the CLI or grepped
// for the symbol. Without this rule a future cleanup-pass polecat could
// delete the rationale doc for a shipped feature on the same false premise.
// See mg-f1de.
func TestPolecatTemplateIncludesNotImplementedVerification(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat.md")
	if err != nil {
		t.Fatalf("read polecat.md: %v", err)
	}
	s := string(data)

	// The sub-step header phrase — pinned so the rule can't silently move
	// out of the protocol checklist into a less-prominent location.
	if !strings.Contains(s, `Verify "not implemented" claims before acting on them`) {
		t.Error(`polecat.md: expected the "Verify 'not implemented' claims before acting on them" sub-step in step 3`)
	}
	// The three concrete verification probes from the rule. Each must be
	// nameable so a polecat reading the template knows what action to take.
	if !strings.Contains(s, "canonical CLI") {
		t.Error("polecat.md: expected the canonical-CLI verification probe")
	}
	if !strings.Contains(s, "grep") {
		t.Error("polecat.md: expected the grep-the-named-symbol verification probe")
	}
	if !strings.Contains(s, "on-disk artifact") {
		t.Error("polecat.md: expected the on-disk-artifact verification probe")
	}
	// The framing that a positive check means "archeology, not plan" —
	// this is the load-bearing conclusion of the rule, not just the probes.
	if !strings.Contains(s, "archeology") {
		t.Error("polecat.md: expected the `archeology` framing for shipped-but-documented features")
	}
}

// TestTriageTemplateInvestigateAndRecommendOnly locks in the polecat-triage
// template's contract from the gh-issue workflow design (mg-be91,
// docs/design/gh-issue-workflow-design.md §5–6): triage polecats read the
// GitHub issue named in their work item, investigate the codebase, consult
// the product PM synchronously, and report a structured recommendation —
// they never implement, push, or submit to the refinery.
func TestTriageTemplateInvestigateAndRecommendOnly(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat-triage.md")
	if err != nil {
		t.Fatalf("read polecat-triage.md: %v", err)
	}
	s := string(data)

	// Read-only worktree posture: the frontmatter still requests a worktree
	// (an isolated, current checkout to investigate from), but the body must
	// carry the no-code rule — the defining difference from polecat.md.
	if !strings.Contains(s, "worktree = true") {
		t.Error("polecat-triage.md: expected `worktree = true` frontmatter")
	}
	if !strings.Contains(s, "You do not write code") {
		t.Error("polecat-triage.md: expected the `You do not write code` principle")
	}
	// The template must never instruct a refinery submission; the only
	// allowed mention is the prohibition itself.
	if strings.Contains(s, "pogo refinery submit polecat-") {
		t.Error("polecat-triage.md: must not contain a refinery submit command")
	}

	// Reads the GH issue referenced in the work item body, and acks it —
	// the one permitted issue-write during triage (pm-pogo consult,
	// 2026-07-05).
	if !strings.Contains(s, "gh issue view") {
		t.Error("polecat-triage.md: expected the `gh issue view` step")
	}
	if !strings.Contains(s, "gh: <owner>/<repo>#<n>") {
		t.Error("polecat-triage.md: expected the `gh: <owner>/<repo>#<n>` issue-reference convention")
	}
	if !strings.Contains(s, "gh issue comment") {
		t.Error("polecat-triage.md: expected the claim-time ack comment step")
	}

	// Synchronous SME consult before finalizing the recommendation — gated on
	// {{.SME}} being configured, and NOT on any particular agent name. The
	// literal it used to assert (`pm-pogo`) named one deployment's PM; see
	// TestShippedPromptsNameNoPersonalFleetAgent for the guard that keeps such
	// a name out of the corpus (mg-f04b).
	if !strings.Contains(s, "{{if .SME}}") {
		t.Error("polecat-triage.md: expected the SME consult step to be gated on {{if .SME}}")
	}
	if !strings.Contains(s, "mg mail send {{.SME}}") {
		t.Error("polecat-triage.md: expected the consult to be addressed to {{.SME}}")
	}
	if !strings.Contains(s, "{{else}}") {
		t.Error("polecat-triage.md: expected an else branch stating the consult was skipped, " +
			"so an unconfigured SME is a stated absence rather than a silent gap")
	}

	// Structured recommendation keys in the packet, per the SME-owned
	// authoritative format (owner of the quality bar). `remainder` is mg-1912's addition: it
	// is what the coordinator turns into the successor at the gate, so a packet
	// without it leaves the coordinator inventing one.
	for _, key := range []string{`"workflow"`, `"issue"`, `"kind"`, `"recommendation"`, `"proposed_approach"`, `"effort"`, `"open_questions"`, `"checked"`, `"reproduced"`, `"duplicates"`, `"remainder"`, `"proposed_public_reply"`} {
		if !strings.Contains(s, key) {
			t.Errorf("polecat-triage.md: expected %s key in the structured recommendation packet", key)
		}
	}
	// The full verdict vocabulary, including the polite already-works close.
	if !strings.Contains(s, "implement|wontfix|needs-info|duplicate|already-works") {
		t.Error("polecat-triage.md: expected the full recommendation vocabulary")
	}

	// mg-1912: the packet must NOT be recorded with `mg done --result` on the
	// triage ticket. That ticket carries `declares-remainder` (mg emits the tag
	// from a body leading `stage: triage`), and `mg done` refuses a declared
	// item that names no successor — the successor being the build ticket, filed
	// after the human gate. The guard runs before the sidecar is written, so the
	// refusal discarded the packet outright. The packet goes on the ticket body,
	// where there is no such precondition; the coordinator lifts it into
	// `--result` at transition 3, when a successor finally exists.
	//
	// Asserted end to end against a real store by
	// TestTriagePacketIsWrittenBeforeAnySuccessorExists; asserted here as text
	// so a reworded step 8 that drops the mechanism is caught by the fast suite
	// too.
	if strings.Contains(s, "mg done {{.Id}} --result") {
		t.Error("polecat-triage.md: step 8 must not record the packet with " +
			"`mg done {{.Id}} --result` — the triage ticket declares a remainder and " +
			"no successor exists before the gate, so that call is refused (exit 4) " +
			"BEFORE any sidecar is written and the packet is lost (mg-1912)")
	}
	if !strings.Contains(s, "```json triage-packet") {
		t.Error("polecat-triage.md: expected the packet to be appended to the work " +
			"item body in a fenced ```json triage-packet block — that is the marker " +
			"mayor.md's transition-3 extractor keys on (mg-1912)")
	}
	if !strings.Contains(s, "--append-body-file") {
		t.Error("polecat-triage.md: expected `mg edit --append-body-file` to write the " +
			"packet; it composes against the body on disk, so it cannot clobber the " +
			"coordinator's `stage:` edits (mg-1912)")
	}
	if !strings.Contains(s, "Never invent a successor id") {
		t.Error("polecat-triage.md: expected the anti-fabrication rule — mg refuses a " +
			"successor naming no item, but a real-but-wrong id is accepted silently " +
			"and gates a live item on a ticket that can never complete (mg-1912)")
	}
}

// TestMayorRetiresTheTriageTicketWithTheWorkersOwnPacket is the consumer half of
// mg-1912. The triage worker's packet now lands on the triage ticket body, so
// mayor.md must (a) point the build worker at that block rather than at a result
// sidecar that did not exist, and (b) lift the block into `--result` when it
// retires the ticket with `--successor` at transition 3 — the first moment a
// successor exists. Without (b) the relocation would cost the control-plane
// record; without (a) the packet is written and unfindable, which is the same
// defect wearing a different hat.
func TestMayorRetiresTheTriageTicketWithTheWorkersOwnPacket(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	s := string(data)

	if strings.Contains(s, "(see its result packet)") {
		t.Error("mayor.md: the build ticket body still points at the triage ticket's " +
			"`result packet`, which nothing wrote before the gate; point it at the " +
			"fenced json triage-packet block on the triage ticket body (mg-1912)")
	}
	if !strings.Contains(s, "json triage-packet") {
		t.Error("mayor.md: expected the json triage-packet marker — both the build " +
			"ticket's pointer and transition 3's extractor depend on it (mg-1912)")
	}
	if !strings.Contains(s, `--successor=<build ticket id> --result="$PACKET"`) {
		t.Error("mayor.md: transition 3 must retire the triage ticket with the " +
			"worker's own extracted packet (`--result=\"$PACKET\"`), so the sidecar " +
			"records what the worker wrote rather than a coordinator paraphrase — the " +
			"coordinator does not have the packet as JSON any other way (mg-1912)")
	}
	// The worker no longer attempts `mg done` on the triage ticket, so mayor.md
	// must not tell the coordinator it merely *failed*: it is never tried.
	if strings.Contains(s, "cannot have succeeded on a ticket carrying the tag") {
		t.Error("mayor.md: the retirement note still describes the triage worker's " +
			"own `mg done` as having been attempted and refused; it is no longer " +
			"attempted at all (mg-1912)")
	}
}

// TestReviewTemplateProtocol pins the load-bearing pieces of the reviewer
// polecat protocol (docs/design/gh-issue-workflow-design.md §6, mg-546c):
// the three review lenses in order, the dual-channel output (gh pr comment
// for humans, mg done verdict JSON as the record), the same-identity
// prohibition on `gh pr review`, and the 3-round modify↔review cap with
// coordinator escalation. A stray edit dropping any of these silently
// changes the gh-issue workflow's termination guarantees.
func TestReviewTemplateProtocol(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat-review.md")
	if err != nil {
		t.Fatalf("read polecat-review.md: %v", err)
	}
	s := string(data)

	// The three lenses, present and in order.
	qa := strings.Index(s, "QA — build and tests actually run")
	arch := strings.Index(s, "Architecture — fits the codebase")
	faith := strings.Index(s, "Design-faithfulness — the diff matches the approved recommendation")
	if qa < 0 || arch < 0 || faith < 0 {
		t.Fatalf("polecat-review.md: missing review lens heading(s): qa=%d arch=%d faith=%d", qa, arch, faith)
	}
	if !(qa < arch && arch < faith) {
		t.Errorf("polecat-review.md: lenses out of order: qa=%d arch=%d faith=%d (want QA < architecture < design-faithfulness)", qa, arch, faith)
	}

	// Design-faithfulness must name its two failure modes.
	for _, want := range []string{"scope creep", "silent omissions"} {
		if !strings.Contains(s, want) {
			t.Errorf("polecat-review.md: expected design-faithfulness lens to flag %q", want)
		}
	}

	// Dual-channel output: PR comment for visibility, mg verdict as the record.
	if !strings.Contains(s, "gh pr comment") {
		t.Error("polecat-review.md: expected `gh pr comment` as the PR-visible channel")
	}
	if !strings.Contains(s, "never `gh pr review`") {
		t.Error("polecat-review.md: expected the same-identity prohibition on `gh pr review`")
	}
	if !strings.Contains(s, `"verdict": "pass"`) || !strings.Contains(s, `"verdict": "fail"`) {
		t.Error("polecat-review.md: expected mg done verdict JSON for both pass and fail")
	}
	// Advisory findings must survive in the verdict of record, not just in
	// mail and PR comments (pm-pogo sign-off condition, mg-546c).
	if !strings.Contains(s, `"advisory":`) {
		t.Error("polecat-review.md: expected the pass verdict JSON to carry an `advisory` array")
	}

	// Loop protocol: findings mailed to the builder directly, round status and
	// verdict transitions to the coordinator, 3-round cap with escalation.
	if !strings.Contains(s, "mg mail send <build-ticket-id>") {
		t.Error("polecat-review.md: expected findings mailed directly to the builder polecat")
	}
	if !strings.Contains(s, "round 3 ends without a pass") {
		t.Error("polecat-review.md: expected the 3-round cap termination exit")
	}
	if !strings.Contains(s, `"rounds": 3`) {
		t.Error("polecat-review.md: expected the round-cap fail verdict to record rounds=3")
	}
	// mg done must be gated to terminal verdicts only.
	if !strings.Contains(s, "Do **not** call `mg done`") {
		t.Error("polecat-review.md: expected the mid-loop mg-done prohibition")
	}
}

// TestPMTemplateIncludesSweepCronEntries locks in the requirement that the
// PM template instructs each PM to register two sweep crons (09:03 and 17:03
// local) on startup. Without these, PMs have no twice-daily cadence — the
// pogod-internal cron was removed (mg-ddc1), so each PM self-schedules via
// `pogo schedule`, mirroring the polecat mail-check pattern. See work item
// mg-8e32.
//
// The minutes are `3`, not `0`: against a `*/10` mail-check a sweep on a
// multiple of 10 collides with it in one wake cycle twice a day on every
// install, and the sweep is the half that cannot absorb the suppressed fire
// (mg-956b). The mail-check is offset off the round minutes as well
// (mg-e137), which is what makes the property hold for daily schedules nobody
// has added yet rather than only for the two this template ships. Both are
// asserted here because both are cheap to "tidy" back, and the sentences
// explaining them are what stops that.
// TestPromptSchedulesDoNotCollide in internal/scheduler enforces the general
// rule for every prompt;
// TestPMMailCheckCannotCollideWithARoundHourDaily enforces the class-level one
// for the mail-check.
func TestPMTemplateIncludesSweepCronEntries(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/pm/pm-template.md")
	if err != nil {
		t.Fatalf("read pm-template.md: %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "CronCreate") {
		t.Error("pm-template.md: expected CronCreate instruction for sweep crons")
	}
	if !strings.Contains(s, "3 9 * * *") {
		t.Error("pm-template.md: expected morning sweep cron `3 9 * * *` (09:03 local)")
	}
	if !strings.Contains(s, "3 17 * * *") {
		t.Error("pm-template.md: expected evening sweep cron `3 17 * * *` (17:03 local)")
	}
	if strings.Contains(s, "0 9 * * *") || strings.Contains(s, "0 17 * * *") {
		t.Error("pm-template.md: sweep cron is back on a `*/10` mail-check boundary — it collides with the mail-check every day (mg-956b)")
	}
	if !strings.Contains(s, "a schedule that must not be dropped should not share a minute with one that can be") {
		t.Error("pm-template.md: expected the sentence explaining why the sweep minute is not zero — without it the offset reads as arbitrary and gets rounded back (mg-956b)")
	}
	// The mail-check is offset too (mg-e137). Moving the sweeps closed the two
	// collisions the template ships; moving the mail-check off the round
	// minutes is what stops the next daily job anyone adds at a round hour from
	// re-creating the defect.
	//
	// The cadence is a 30-minute backstop (drellem2/pogo#299): wakewatch
	// pointers are the primary wake channel for mail, so a ten-minute timer
	// was mostly empty turns. The off-round-minute rule still holds.
	if !strings.Contains(s, `"2,32 * * * *"`) {
		t.Error("pm-template.md: expected the mail-check cron `2,32 * * * *` — a 30-minute backstop off the round minutes; on `*/30` any daily schedule at a round hour collides with it (mg-e137)")
	}
	for _, round := range []string{`--cron "*/10 * * * *"`, `--cron "*/30 * * * *"`, `--cron "0,30 * * * *"`} {
		if strings.Contains(s, round) {
			t.Errorf("pm-template.md: the mail-check is registered on %s again — that re-opens every round hour to a collision (mg-e137)", round)
		}
	}
	if strings.Contains(s, `"2,12,22,32,42,52 * * * *"`) {
		t.Error("pm-template.md: the mail-check is back on a ten-minute cadence — it is a 30-minute backstop behind wakewatch pointers (drellem2/pogo#299)")
	}
	if !strings.Contains(s, "Keep both offsets.") {
		t.Error("pm-template.md: expected the note that BOTH offsets are load-bearing — moving either back reinstates a collision, the sweeps for PMs still on `*/10` and the mail-check for daily jobs added later (mg-e137)")
	}
	// Each cron's prompt body must be `sweep` so the PM recognizes the trigger.
	if !strings.Contains(s, "`sweep`") {
		t.Error("pm-template.md: expected the sweep cron prompt body to be `sweep`")
	}
}

// TestPMTemplateIncludesRoadmapRegen locks in the requirement that the PM
// template instructs each PM to regenerate <product-repo>/docs/roadmap.md on
// every sweep, with the standard skeleton, and to commit + push it as the
// narrow exception to the no-direct-push rule. Without these, sweeps stop
// producing the roadmap artifact end-to-end and PM digests have nothing to
// link to. Verified live in mg-00b7; pinned here so future edits to
// pm-template.md can't silently drop the regen step (the bug mg-ec77 fixed at
// the propagation layer would re-emerge if the source itself lost the
// instruction). See work item mg-a7b8 (regen feature) and mg-00b7 (gate).
func TestPMTemplateIncludesRoadmapRegen(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/pm/pm-template.md")
	if err != nil {
		t.Fatalf("read pm-template.md: %v", err)
	}
	s := string(data)

	// Section header that flags the regen step in the synthesized prompt.
	if !strings.Contains(s, "### Regenerate roadmap.md each sweep") {
		t.Error("pm-template.md: expected `### Regenerate roadmap.md each sweep` header")
	}
	// The artifact path is referenced through a placeholder so each PM
	// resolves it against its own product repo.
	if !strings.Contains(s, "<your-product-repo>/docs/roadmap.md") {
		t.Error("pm-template.md: expected `<your-product-repo>/docs/roadmap.md` artifact reference")
	}
	// The skeleton's required buckets — these are what the digest links into.
	for _, bucket := range []string{
		"## Now (in flight)",
		"## Next (queued, available)",
		"## Later (proposed)",
		"## Backlog (open but no near-term plan)",
		"## Recently shipped (last 7d)",
		"## Trajectory",
	} {
		if !strings.Contains(s, bucket) {
			t.Errorf("pm-template.md: expected roadmap skeleton bucket %q", bucket)
		}
	}
	// The narrow push exception — the only file a PM may push directly.
	if !strings.Contains(s, "git push origin main") {
		t.Error("pm-template.md: expected the regen recipe to push to `origin main`")
	}
	if !strings.Contains(s, "git commit -m \"<your-name>: ") {
		t.Error("pm-template.md: expected the regen recipe to commit with a `<your-name>:` message")
	}
}

// TestMayorPromptIncludesStallWatch locks in the requirement that the mayor
// prompt teaches the stall-watch loop introduced in mg-783f. Without these
// invariants, future edits could silently drop the wedged-session safety net
// that mg-60ca proved is necessary (a Claude session that hangs mid-conversation
// while its host process stays alive — restart-on-crash never fires).
func TestMayorPromptIncludesStallWatch(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	s := string(data)

	// The new section header.
	if !strings.Contains(s, "Stall-watch crew agents") {
		t.Error("mayor.md: expected `Stall-watch crew agents` step in the coordination loop")
	}
	// The heartbeat substrate — sweep.log mtime under the PM agent dir.
	if !strings.Contains(s, "~/.pogo/agents/pm/") || !strings.Contains(s, "sweep.log") {
		t.Error("mayor.md: expected sweep.log heartbeat reference (`~/.pogo/agents/pm/<name>/sweep.log`)")
	}
	// The thresholds — both nudge and restart bounds must be named so the
	// behavior is unambiguous. T_stall=90min and T_restart=120min are the
	// conservative defaults agreed in mg-783f.
	if !strings.Contains(s, "90 min") {
		t.Error("mayor.md: expected the `90 min` stall threshold")
	}
	if !strings.Contains(s, "120 min") {
		t.Error("mayor.md: expected the `120 min` restart threshold")
	}
	// Escalation path: nudge first, then stop+start.
	if !strings.Contains(s, "pogo agent stop") || !strings.Contains(s, "pogo agent start") {
		t.Error("mayor.md: expected restart escalation via `pogo agent stop` + `pogo agent start`")
	}
	// system_wake suppression — without it, every host wake triggers spurious
	// restarts before pogod's heartbeat can replay the agent's schedules.
	if !strings.Contains(s, "system_wake") {
		t.Error("mayor.md: expected `system_wake` suppression to prevent post-wake false positives")
	}
	if !strings.Contains(s, "pogo events list") {
		t.Error("mayor.md: expected `pogo events list` to query system_wake events")
	}
}

// TestMayorPromptHandlesAckWatchMail locks in the mayor's half of the
// completion-deficit detector (mg-1935). pogod mails the finding; if the mayor
// prompt does not say what to do with it, the alert reaches an inbox and stops
// there — which is the bug the detector was built to fix, reproduced one level
// up. The routing is only as good as the reader.
//
// Two specifics are load-bearing and easy to lose in an edit:
//
//   - `--immediate`. A default nudge waits for 2s of PTY silence, and the agent
//     this detector finds is spinning, so the silence never arrives. The default
//     nudge cannot reach exactly the agent that needs reaching.
//   - "health=healthy proves nothing here". The heartbeat check in §3a and
//     `pogo agent diagnose` both reported healthy throughout the observed
//     incident, because a working spinner is itself PTY output. A mayor that
//     closes the finding on a healthy diagnose has learnt the wrong lesson.
func TestMayorPromptHandlesAckWatchMail(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	s := string(data)

	if !strings.Contains(s, "ack-watch") {
		t.Error("mayor.md: expected guidance for `ack-watch` mail — an alert nobody reads is the bug one level up")
	}
	if !strings.Contains(s, "pogo check-acks") {
		t.Error("mayor.md: expected `pogo check-acks` to re-confirm a finding")
	}
	if !strings.Contains(s, "--immediate") {
		t.Error("mayor.md: expected `pogo nudge --immediate` — the default nudge cannot reach a spinning agent")
	}
	if !strings.Contains(s, "health=healthy") {
		t.Error("mayor.md: expected the warning that health=healthy proves nothing for this class")
	}
	if !strings.Contains(s, "COHORT DARK") {
		t.Error("mayor.md: expected the cohort-wide case to be distinguished from a per-agent fault, " +
			"under the string ack-watch actually renders")
	}
	// The remedy the mayor must NOT reach for. Re-registering with the same --id
	// zeroes the ack counters, so it silences the alarm by destroying its input —
	// and mg-c232's 61-hour escalation is exactly the pressure that makes that
	// look like a fix.
	if !strings.Contains(s, "re-register") {
		t.Error("mayor.md: expected the warning that re-registering the schedules hides the " +
			"signal rather than clearing it")
	}
}

// TestMayorPromptIncludesDispatchDontImplement locks in the requirement that
// the mayor prompt carries a standalone `## Dispatch, don't implement` callout
// near the top, restating that mayor coordinates and polecats execute. Daniel's
// 2026-05-07 non-programmer onboarding feedback (mg-5c5b) flagged that mayor
// occasionally drifts into doing local file edits itself; the rule was
// implicit before and easy to lose in the surrounding coordination detail.
// Without these invariants, future edits could silently weaken the
// dispatch-only contract.
func TestMayorPromptIncludesDispatchDontImplement(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	s := string(data)

	// Section header — pinning the literal so the section can't be renamed
	// without an explicit test update.
	if !strings.Contains(s, "## Dispatch, don't implement") {
		t.Error("mayor.md: expected `## Dispatch, don't implement` standalone callout")
	}
	// The core executor/dispatcher framing — the line mayor must internalize.
	if !strings.Contains(s, "{{.Worker}} is the executor") || !strings.Contains(s, "you are the dispatcher") {
		t.Error("mayor.md: expected `{{.Worker}} is the executor; you are the dispatcher` framing")
	}
	// Carve-outs must be preserved so mayor doesn't over-correct and refuse
	// to do its actual coordination work (ticket edits, mail, read-only
	// diagnostics, polecat lifecycle). All four belong in the prompt.
	for _, marker := range []string{
		"Editing `mg` ticket bodies",
		"Mail to other agents",
		"Read-only diagnostics",
		"Spawning, nudging, stopping {{.Worker}}s",
	} {
		if !strings.Contains(s, marker) {
			t.Errorf("mayor.md: expected dispatch-rule carve-out marker %q", marker)
		}
	}
	// The "just fix" anti-pattern is the specific failure mode Daniel
	// surfaced — mayor jumping in to make a quick local edit instead of
	// dispatching. Pin the literal so the warning can't quietly drop.
	if !strings.Contains(s, "just fix") {
		t.Error("mayor.md: expected `just fix` anti-pattern callout in the dispatch rule")
	}
	// The rule must precede the Coordination Loop so it frames every
	// subsequent step. If it slips below the loop, it loses its priming role.
	dispatchIdx := strings.Index(s, "## Dispatch, don't implement")
	loopIdx := strings.Index(s, "## Coordination Loop")
	if dispatchIdx < 0 || loopIdx < 0 || dispatchIdx >= loopIdx {
		t.Errorf("mayor.md: expected `## Dispatch, don't implement` to precede `## Coordination Loop` (dispatchIdx=%d, loopIdx=%d)", dispatchIdx, loopIdx)
	}
}

// TestMayorPromptIncludesUserConfigRule locks in the requirement that the
// mayor prompt carries a standalone `## User setup is configuration, not a
// platform change` callout. Daniel's 2026-05-07 non-programmer onboarding
// feedback (mg-5c5b) flagged that mayor was misrouting user-side workflow
// setup as platform feature requests against pogo / macguffin source. The
// carve-out for genuine platform bugs must be preserved so this rule doesn't
// over-correct and silence real defect reports.
func TestMayorPromptIncludesUserConfigRule(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	s := string(data)

	// Section header — pinning the literal so the section can't be renamed
	// without an explicit test update.
	if !strings.Contains(s, "## User setup is configuration, not a platform change") {
		t.Error("mayor.md: expected `## User setup is configuration, not a platform change` standalone callout")
	}
	// The user-config locations the rule applies to. Pin each so a partial
	// rewrite can't drop one and silently reintroduce the failure mode for
	// that path.
	for _, marker := range []string{
		"~/.pogo/",
		"~/.config/pogo/",
		"~/.claude/CLAUDE.md",
	} {
		if !strings.Contains(s, marker) {
			t.Errorf("mayor.md: expected user-config path marker %q", marker)
		}
	}
	// The platform-ticket threshold — explicit user signal that the default
	// behavior is wrong, not just "could be easier." Pin both phrasings since
	// each captures a distinct part of the contract.
	if !strings.Contains(s, "broken in the pogo defaults") {
		t.Error("mayor.md: expected `broken in the pogo defaults` threshold for platform tickets")
	}
	if !strings.Contains(s, "ship for everyone") {
		t.Error("mayor.md: expected `ship for everyone` threshold for platform tickets")
	}
	// The carve-out for genuine platform bugs surfaced via user setup must
	// stay — otherwise a strict reading of the rule silences real defect
	// reports (e.g., `pogo init` producing a broken prompt).
	if !strings.Contains(s, "exposed platform bugs") && !strings.Contains(s, "exposes a real platform") && !strings.Contains(s, "uncovers a real platform defect") {
		t.Error("mayor.md: expected carve-out for platform bugs exposed by user setup")
	}
	// The rule must precede the Coordination Loop so it frames how mayor
	// triages user requests before the dispatch steps.
	cfgIdx := strings.Index(s, "## User setup is configuration")
	loopIdx := strings.Index(s, "## Coordination Loop")
	if cfgIdx < 0 || loopIdx < 0 || cfgIdx >= loopIdx {
		t.Errorf("mayor.md: expected user-config rule to precede `## Coordination Loop` (cfgIdx=%d, loopIdx=%d)", cfgIdx, loopIdx)
	}
}

// TestPMTemplateIncludesHeartbeat locks in the requirement that the PM template
// (a) instructs the mail-check schedule to refresh sweep.log on every fire and
// (b) documents mayor's stall-watch contract so PMs know they will be restarted
// if their heartbeat goes stale. Without these, mayor's stall-watch loop has
// nothing fresh to read and would constantly false-positive on every PM. See
// mg-783f.
func TestPMTemplateIncludesHeartbeat(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/pm/pm-template.md")
	if err != nil {
		t.Fatalf("read pm-template.md: %v", err)
	}
	s := string(data)

	// Mail-check nudge must include the heartbeat append. The literal token
	// `heartbeat (mail-check)` is the contract between pm-template and mayor:
	// changing it on either side without the other breaks stall-watch silently.
	if !strings.Contains(s, "heartbeat (mail-check)") {
		t.Error("pm-template.md: expected the mail-check nudge to append a `heartbeat (mail-check)` line to sweep.log")
	}
	// Section header that documents the contract for human readers and PMs.
	if !strings.Contains(s, "## {{.CoordinatorTitle}}'s stall-watch") {
		t.Error("pm-template.md: expected `## {{.CoordinatorTitle}}'s stall-watch` section documenting the contract")
	}
	// Both thresholds must be named so PMs can reason about how much slack
	// they have between mail-checks before mayor escalates.
	if !strings.Contains(s, "T_stall = 90 min") {
		t.Error("pm-template.md: expected `T_stall = 90 min` threshold")
	}
	if !strings.Contains(s, "T_restart = 120 min") {
		t.Error("pm-template.md: expected `T_restart = 120 min` threshold")
	}
	// Polecat warning — accidental clobbering of sweep.log silently breaks
	// the heartbeat contract. The acceptance criteria in mg-783f calls this
	// out explicitly.
	if !strings.Contains(s, "clobber sweep.log") {
		t.Error("pm-template.md: expected the `Don't clobber sweep.log` warning so polecats don't break the heartbeat")
	}
}

// TestPMTemplateIncludesProactivity locks in the requirement that the PM
// template carries a `## Self-pacing and proactivity` section with the five
// concrete behaviors that distinguish proactivity-driven PMs from passive,
// sweep-only PMs. Daniel's 2026-05-04 feedback ("pms need more self-drive,
// they dont want to self-pace and keep waiting, ensure they have the
// proactivity principle etc") drove mg-2f76 to encode the principle
// in-template; mg-1345 renamed it from "propulsion" to "proactivity" per gh
// #14 (CloverRoss + Daniel). Without these invariants, future edits could
// silently drop the proactivity framing and PMs would regress to the passive
// default.
func TestPMTemplateIncludesProactivity(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/pm/pm-template.md")
	if err != nil {
		t.Fatalf("read pm-template.md: %v", err)
	}
	s := string(data)

	// Section header — pinning the literal so the section can't be renamed
	// without an explicit test update.
	if !strings.Contains(s, "## Self-pacing and proactivity") {
		t.Error("pm-template.md: expected `## Self-pacing and proactivity` section")
	}
	// The canonical proactivity-principle one-liner (gh #14) must be present
	// as the floor, named so other prompts can reference it.
	if !strings.Contains(s, "proactivity-principle:") {
		t.Error("pm-template.md: expected the named `proactivity-principle:` canonical one-liner")
	}
	// The core principle, lifted from mayor's "Proactivity Principle":
	// PMs act on signal, not on cron.
	if !strings.Contains(s, "When you see signal, you act") {
		t.Error("pm-template.md: expected `When you see signal, you act` proactivity tagline")
	}
	// "Floor not ceiling" is the framing that re-positions sweeps as the
	// minimum cadence, not the gate on between-sweep work.
	if !strings.Contains(s, "floor") || !strings.Contains(s, "ceiling") {
		t.Error("pm-template.md: expected sweeps-as-floor-not-ceiling framing")
	}
	// Each of the five concrete behaviors must be pinned. Checking for a
	// distinguishing token from each behavior keeps the test resilient to
	// minor wording changes while catching accidental drops.
	for _, marker := range []string{
		"act on signal as it arrives",                // behavior 1
		"Self-paced filing during active arcs",       // behavior 2
		"Proactive backlog mining when idle",         // behavior 3
		"{{.CoordinatorTitle}} will not babysit you", // behavior 4
		"Stop-loss is proactivity too",               // behavior 5
	} {
		if !strings.Contains(s, marker) {
			t.Errorf("pm-template.md: expected proactivity behavior marker %q", marker)
		}
	}
	// The proactivity section must precede the scheduler-reaction section,
	// per mg-2f76's composition rule: PMs read "act on signal" first, then
	// the scheduler reaction is positioned as the catch-all for events that
	// don't have a more specific proactivity trigger.
	propIdx := strings.Index(s, "## Self-pacing and proactivity")
	schedIdx := strings.Index(s, "## Reacting to scheduler fires")
	if propIdx < 0 || schedIdx < 0 || propIdx >= schedIdx {
		t.Errorf("pm-template.md: expected `## Self-pacing and proactivity` to precede `## Reacting to scheduler fires` (propIdx=%d, schedIdx=%d)", propIdx, schedIdx)
	}
	// The legacy "propulsion" framing must be fully gone — mg-1345 renamed it.
	if strings.Contains(s, "propulsion") || strings.Contains(s, "Propulsion") {
		t.Error("pm-template.md: legacy `propulsion` wording should be gone after the mg-1345 rename to `proactivity`")
	}
	// The Cadence section's "Between sweeps" framing must reflect proactivity
	// (active on signal), not the prior passive "stay idle" wording. This is
	// the line Daniel's feedback most directly targeted.
	if !strings.Contains(s, "active on signal") {
		t.Error("pm-template.md: expected Cadence's `Between sweeps` line to say PMs remain `active on signal` (not `stay idle`)")
	}
	if strings.Contains(s, "Between sweeps you stay idle") {
		t.Error("pm-template.md: legacy `Between sweeps you stay idle` wording should be replaced — it contradicts the proactivity section")
	}
}

// TestDefaultPromptsUseProactivityPrinciple locks in the mg-1345 rename
// (gh #14, CloverRoss + Daniel): the canonical principle is "proactivity",
// not the legacy "propulsion" framing, and the named one-liner ships in
// mayor.md plus the crew/polecat prompts so it is referenceable everywhere.
func TestDefaultPromptsUseProactivityPrinciple(t *testing.T) {
	// mayor.md is the canonical home of the principle.
	mayor, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	ms := string(mayor)
	if !strings.Contains(ms, "## The Proactivity Principle") {
		t.Error("mayor.md: expected `## The Proactivity Principle` heading")
	}
	if !strings.Contains(ms, "proactivity-principle:") {
		t.Error("mayor.md: expected the named `proactivity-principle:` canonical one-liner")
	}

	// No default-shipped prompt may retain the legacy "propulsion" framing,
	// and each must carry the named principle so it can be referenced.
	for _, rel := range []string{
		"prompts/mayor.md",
		"prompts/pm/pm-template.md",
		"prompts/crew/doctor.md",
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-triage.md",
		"prompts/templates/polecat-review.md", "prompts/templates/polecat-architect.md",
	} {
		data, err := defaultPrompts.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		s := string(data)
		if strings.Contains(s, "propulsion") || strings.Contains(s, "Propulsion") {
			t.Errorf("%s: legacy `propulsion` wording should be gone after the mg-1345 rename", rel)
		}
		if !strings.Contains(s, "proactivity-principle") {
			t.Errorf("%s: expected the named `proactivity-principle` so it is referenceable", rel)
		}
	}
}

// TestSynthesizeExtendsPrompt covers the PM crew-loader directive that lets a
// crew prompt redirect to a shared template plus a per-instance TOML config.
func TestSynthesizeExtendsPrompt(t *testing.T) {
	testsandbox.Isolate(t)

	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	pmDir := filepath.Join(PromptDir(), "pm")
	if err := os.MkdirAll(pmDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Template with frontmatter — the synthesized prompt should preserve it
	// so nudge_on_start / restart_on_crash flow through.
	tmplBody := "+++\nauto_start = true\nnudge_on_start = \"sweep ready\"\n+++\n# PM Template\n\nYou are a PM.\n"
	if err := os.WriteFile(filepath.Join(pmDir, "pm-template.md"), []byte(tmplBody), 0644); err != nil {
		t.Fatal(err)
	}
	cfgBody := "name = \"pm-pogo\"\nrepos = [\"pogo\"]\n"
	if err := os.WriteFile(filepath.Join(pmDir, "pogo.toml"), []byte(cfgBody), 0644); err != nil {
		t.Fatal(err)
	}

	crewPath := filepath.Join(CrewPromptDir(), "pm-pogo.md")
	if err := os.WriteFile(crewPath, []byte("extends pm-template with config pm/pogo.toml\n"), 0644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "synth.md")
	got, err := SynthesizeExtendsPrompt(crewPath, outPath)
	if err != nil {
		t.Fatalf("SynthesizeExtendsPrompt: %v", err)
	}
	if got != outPath {
		t.Errorf("returned path = %q, want %q", got, outPath)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)

	// Template body and frontmatter must be preserved.
	if !strings.Contains(out, "+++\nauto_start = true") {
		t.Errorf("merged prompt missing template frontmatter:\n%s", out)
	}
	if !strings.Contains(out, "# PM Template") {
		t.Errorf("merged prompt missing template body:\n%s", out)
	}
	// Config must be inlined as a TOML block under "Your configuration".
	if !strings.Contains(out, "## Your configuration") {
		t.Errorf("merged prompt missing config section:\n%s", out)
	}
	if !strings.Contains(out, "```toml\n"+cfgBody+"```") {
		t.Errorf("merged prompt missing inlined config:\n%s", out)
	}
	if !strings.Contains(out, "pm/pogo.toml") {
		t.Errorf("merged prompt missing config path reference:\n%s", out)
	}

	// Frontmatter on the merged prompt must be parseable by ParsePromptFrontmatter
	// — that is how StartCrewAgent finds nudge_on_start / restart_on_crash.
	meta, _, err := ParsePromptFrontmatter(outPath)
	if err != nil {
		t.Fatalf("merged prompt frontmatter unparseable: %v", err)
	}
	if !meta.AutoStart {
		t.Error("expected merged prompt to inherit auto_start=true from template")
	}
	if meta.NudgeOnStart != "sweep ready" {
		t.Errorf("merged prompt nudge_on_start = %q, want %q", meta.NudgeOnStart, "sweep ready")
	}
}

// TestSynthesizeExtendsPromptNoDirective verifies that a crew prompt without
// the directive still synthesizes — because of the turn-completion clause.
//
// This test used to pin the opposite: no directive meant "" and the caller
// spawned against the on-disk file verbatim. mg-a270 removed that fast path
// deliberately. A verbatim spawn is a crew agent carrying whatever its author
// wrote and nothing else, and for crew/architect.md and crew/pa.md — which no
// installer writes and none may touch — "whatever its author wrote" contained
// no turn-completion artifact at all. Those two agents were unverifiable by any
// liveness instrument for as long as they have existed, which is why a 22-hour
// fleet outage read green.
func TestSynthesizeExtendsPromptNoDirective(t *testing.T) {
	testsandbox.Isolate(t)

	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	crewPath := filepath.Join(CrewPromptDir(), "plain.md")
	body := "# Plain crew agent\n\nNo directive here.\n"
	if err := os.WriteFile(crewPath, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "synth.md")
	got, err := SynthesizeExtendsPrompt(crewPath, outPath)
	if err != nil {
		t.Fatalf("SynthesizeExtendsPrompt: %v", err)
	}
	if got != outPath {
		t.Fatalf("a crew prompt with no directive must still synthesize (it needs the turn-completion clause), got %q", got)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	if !strings.Contains(out, "No directive here.") {
		t.Errorf("author's body missing from synthesized output:\n%s", out)
	}
	if !strings.Contains(out, turnlog.ClauseMarker) {
		t.Errorf("turn-completion clause missing — this prompt's agent would write no liveness artifact:\n%s", out)
	}
	if !strings.Contains(out, "pogo turn-done") {
		t.Errorf("turn-completion clause must name the command that writes the artifact:\n%s", out)
	}
}

// TestSynthesizeExtendsPromptStripsHashStamps verifies that the pogo-prompt
// stamp added by InstallPrompts to the template (HTML-comment) and config
// (TOML-comment) does not leak into the synthesized prompt.
func TestSynthesizeExtendsPromptStripsHashStamps(t *testing.T) {
	testsandbox.Isolate(t)

	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	pmDir := filepath.Join(PromptDir(), "pm")
	if err := os.MkdirAll(pmDir, 0755); err != nil {
		t.Fatal(err)
	}
	tmplData := stampedContent("pm/pm-template.md", []byte("+++\nauto_start = true\n+++\n# PM Template\n"))
	if err := os.WriteFile(filepath.Join(pmDir, "pm-template.md"), tmplData, 0644); err != nil {
		t.Fatal(err)
	}
	cfgData := stampedContent("pm/pogo.toml", []byte("name = \"pm-pogo\"\n"))
	if err := os.WriteFile(filepath.Join(pmDir, "pogo.toml"), cfgData, 0644); err != nil {
		t.Fatal(err)
	}
	crewPath := filepath.Join(CrewPromptDir(), "pm-pogo.md")
	if err := os.WriteFile(crewPath, []byte("extends pm-template with config pm/pogo.toml\n"), 0644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "synth.md")
	if _, err := SynthesizeExtendsPrompt(crewPath, outPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	// Catches both v1 ("pogo-prompt: ") and legacy v0 ("pogo-prompt-hash: ")
	// shapes — the prefix below is contained in both.
	if strings.Contains(out, "pogo-prompt") {
		t.Errorf("synthesized prompt should not contain pogo-prompt stamps:\n%s", out)
	}
	// Frontmatter must still parse (i.e. starts with `+++` after stripping the stamp).
	if _, _, err := ParsePromptFrontmatter(outPath); err != nil {
		t.Errorf("synthesized prompt frontmatter unparseable: %v", err)
	}
}

// TestSynthesizeExtendsPromptMissingFiles verifies that referenced template or
// config files that don't exist surface as errors (not silent fallthrough).
func TestSynthesizeExtendsPromptMissingFiles(t *testing.T) {
	testsandbox.Isolate(t)

	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	crewPath := filepath.Join(CrewPromptDir(), "pm-ghost.md")
	if err := os.WriteFile(crewPath, []byte("extends pm-template with config pm/ghost.toml\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := SynthesizeExtendsPrompt(crewPath, filepath.Join(t.TempDir(), "synth.md")); err == nil {
		t.Error("expected error when referenced template/config is missing")
	}
}

// TestStartCrewAgentResolvesExtendsDirective verifies that StartCrewAgent
// honors the extends-with-config directive end-to-end: the spawned agent's
// PromptFile points at the synthesized merged prompt, the merged prompt
// contains both template + config, and the InitialNudge comes from the
// template's frontmatter (not the redirecting crew file).
func TestStartCrewAgentResolvesExtendsDirective(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	pmDir := filepath.Join(PromptDir(), "pm")
	if err := os.MkdirAll(pmDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(pmDir, "pm-template.md"),
		[]byte("+++\nauto_start = true\nnudge_on_start = \"sweep ready\"\n+++\n# PM Template\n"),
		0644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(pmDir, "pogo.toml"),
		[]byte("name = \"pm-pogo\"\nrepos = [\"pogo\"]\n"),
		0644,
	); err != nil {
		t.Fatal(err)
	}
	crewPath := filepath.Join(CrewPromptDir(), "pm-pogo.md")
	if err := os.WriteFile(crewPath, []byte("extends pm-template with config pm/pogo.toml\n"), 0644); err != nil {
		t.Fatal(err)
	}

	reg, err := NewRegistry(shortSocketDir(t))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.StopAll(2 * time.Second)
	reg.SetCommandConfig(catCommandConfig{})

	a := startAgentViaAPI(t, reg, "pm-pogo")

	// PromptFile must be the synthesized merged prompt under the agent dir,
	// not the original redirect file.
	wantPrefix := filepath.Join(tmpHome, ".pogo", "agents", "pm-pogo")
	if !strings.HasPrefix(a.PromptFile, wantPrefix) {
		t.Errorf("PromptFile = %q, expected synthesized prompt under %q", a.PromptFile, wantPrefix)
	}
	if a.PromptFile == crewPath {
		t.Errorf("PromptFile must not be the redirect crew file %q", crewPath)
	}

	data, err := os.ReadFile(a.PromptFile)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if !strings.Contains(body, "# PM Template") {
		t.Errorf("merged prompt missing template body:\n%s", body)
	}
	if !strings.Contains(body, "name = \"pm-pogo\"") {
		t.Errorf("merged prompt missing config:\n%s", body)
	}

	if a.InitialNudge != "sweep ready" {
		t.Errorf("InitialNudge = %q, want template's nudge_on_start %q", a.InitialNudge, "sweep ready")
	}
}

func TestInitPromptDirs(t *testing.T) {
	tmpHome := testsandbox.Isolate(t).Home

	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}

	// Verify directories exist
	crewDir := filepath.Join(tmpHome, ".pogo", "agents", "crew")
	tmplDir := filepath.Join(tmpHome, ".pogo", "agents", "templates")

	if _, err := os.Stat(crewDir); os.IsNotExist(err) {
		t.Error("crew dir not created")
	}
	if _, err := os.Stat(tmplDir); os.IsNotExist(err) {
		t.Error("templates dir not created")
	}
}

// TestLoadDropInsAbsentDir confirms that a missing drop-in directory is not
// an error — drop-ins are an opt-in customization slot.
func TestLoadDropInsAbsentDir(t *testing.T) {
	testsandbox.Isolate(t)
	got, err := LoadDropIns("mayor")
	if err != nil {
		t.Fatalf("LoadDropIns: %v", err)
	}
	if got != "" {
		t.Errorf("expected empty result for missing dir, got %q", got)
	}
}

// TestLoadDropInsLexicalOrder confirms that fragments are concatenated in
// lexical filename order (the systemd / cron.d convention) so users can use
// numeric prefixes to control composition.
func TestLoadDropInsLexicalOrder(t *testing.T) {
	testsandbox.Isolate(t)
	dir := DropInDir("mayor")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	// Write in non-lexical order; expect lexical concatenation regardless.
	for name, body := range map[string]string{
		"50-middle.md": "## middle\n",
		"10-first.md":  "## first\n",
		"90-last.md":   "## last\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	got, err := LoadDropIns("mayor")
	if err != nil {
		t.Fatalf("LoadDropIns: %v", err)
	}
	if !strings.Contains(got, "## first") {
		t.Errorf("output missing first fragment:\n%s", got)
	}
	firstIdx := strings.Index(got, "## first")
	middleIdx := strings.Index(got, "## middle")
	lastIdx := strings.Index(got, "## last")
	if !(firstIdx < middleIdx && middleIdx < lastIdx) {
		t.Errorf("fragments not in lexical order: first=%d middle=%d last=%d\n%s",
			firstIdx, middleIdx, lastIdx, got)
	}
}

// TestLoadDropInsIgnoresNonMarkdown confirms that non-.md files and
// subdirectories are skipped — keeps the directory safe to use as a notes
// area as long as customizations end in .md.
func TestLoadDropInsIgnoresNonMarkdown(t *testing.T) {
	testsandbox.Isolate(t)
	dir := DropInDir("mayor")
	if err := os.MkdirAll(filepath.Join(dir, "subdir"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignored\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real.md"), []byte("kept\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := LoadDropIns("mayor")
	if err != nil {
		t.Fatalf("LoadDropIns: %v", err)
	}
	if strings.Contains(got, "ignored") {
		t.Errorf("non-.md content should be skipped:\n%s", got)
	}
	if !strings.Contains(got, "kept") {
		t.Errorf("expected real.md content, got:\n%s", got)
	}
}

// TestSynthesizePromptMayorAppendsDropIns confirms that `pogo agent prompt
// show <coordinator>` (the show-side caller) renders the coordinator body plus
// any dropins/<coordinator>/*.md fragments, frontmatter stripped. The prompt
// file stays mayor.md, but it resolves under the coordinator's display name,
// and drop-ins are keyed by that name. The coordinator is pinned to a name
// that differs from the file stem so the test proves that, rather than passing
// on a coincidence when the shipped default happens to be "mayor".
func TestSynthesizePromptMayorAppendsDropIns(t *testing.T) {
	testsandbox.Isolate(t)
	setCoordinator(t, "ringmaster")
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	mayorBody := "+++\nauto_start = true\n+++\n# Mayor\n\nBase mayor body.\n"
	if err := os.WriteFile(filepath.Join(PromptDir(), "mayor.md"), []byte(mayorBody), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("ringmaster")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "10-house.md"), []byte("## House style\n\nAlways prefer X.\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := SynthesizePrompt("ringmaster", PreviewTemplateVars())
	if err != nil {
		t.Fatalf("SynthesizePrompt: %v", err)
	}
	if strings.Contains(got, "+++") {
		t.Errorf("frontmatter must be stripped from synthesized output:\n%s", got)
	}
	if !strings.Contains(got, "Base mayor body.") {
		t.Errorf("expected base body, got:\n%s", got)
	}
	if !strings.Contains(got, "House style") {
		t.Errorf("expected drop-in fragment appended, got:\n%s", got)
	}
	if strings.Index(got, "Base mayor body.") >= strings.Index(got, "House style") {
		t.Errorf("drop-in must come after base, got:\n%s", got)
	}
}

// TestSynthesizePromptCrewWithExtends covers the case where a crew prompt is
// an `extends ... with config ...` redirect. The synthesized output should
// inline the template + config, then append any drop-ins keyed by the crew
// agent name (the user-facing name, not the underlying template).
func TestSynthesizePromptCrewWithExtends(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	pmDir := filepath.Join(PromptDir(), "pm")
	if err := os.MkdirAll(pmDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pmDir, "pm-template.md"),
		[]byte("# PM Template\n\nYou are a PM.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pmDir, "pogo.toml"),
		[]byte("name = \"pm-pogo\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(CrewPromptDir(), "pm-pogo.md"),
		[]byte("extends pm-template with config pm/pogo.toml\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("pm-pogo")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "10-extra.md"),
		[]byte("## extra rule\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := SynthesizePrompt("pm-pogo", PreviewTemplateVars())
	if err != nil {
		t.Fatalf("SynthesizePrompt: %v", err)
	}
	for _, want := range []string{"PM Template", "You are a PM.", "Your configuration", "name = \"pm-pogo\"", "extra rule"} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in synthesized output:\n%s", want, got)
		}
	}
}

// TestSynthesizePromptTemplateExpandsStubs confirms that polecat templates
// are run through {{.Var}} substitution with the preview stubs and that
// drop-ins for templates land before expansion (so fragment text can also
// reference template vars if it wants to).
func TestSynthesizePromptTemplateExpandsStubs(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	tmplBody := "+++\nworktree = true\n+++\n" +
		"# Polecat\n\nWork item: {{.Id}}\nRepo: {{.Repo}}\n"
	if err := os.WriteFile(filepath.Join(TemplateDir(), "polecat.md"),
		[]byte(tmplBody), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("polecat")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "20-rules.md"),
		[]byte("## House polecat rules\n\nAdditional guidance for {{.Id}}.\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := SynthesizePrompt("polecat", PreviewTemplateVars())
	if err != nil {
		t.Fatalf("SynthesizePrompt: %v", err)
	}
	if strings.Contains(got, "{{.Id}}") {
		t.Errorf("template vars must be expanded, got:\n%s", got)
	}
	if !strings.Contains(got, "Work item: preview") {
		t.Errorf("expected stub Id in body:\n%s", got)
	}
	if !strings.Contains(got, "Repo: /path/to/repo") {
		t.Errorf("expected stub Repo in body:\n%s", got)
	}
	if !strings.Contains(got, "House polecat rules") {
		t.Errorf("expected drop-in appended:\n%s", got)
	}
	if !strings.Contains(got, "Additional guidance for preview.") {
		t.Errorf("drop-in template vars must also expand:\n%s", got)
	}
}

// TestSynthesizePromptUnknownName confirms that an unknown prompt name
// produces an error so `pogo agent prompt show <unknown>` exits non-zero.
func TestSynthesizePromptUnknownName(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	_, err := SynthesizePrompt("nope-not-here", PreviewTemplateVars())
	if err == nil {
		t.Error("expected error for unknown prompt name")
	}
}

// TestSynthesizePromptResolutionPriority confirms the documented mayor →
// crew → template precedence — a name that exists as both a crew prompt and
// a template resolves to the crew prompt first.
func TestSynthesizePromptResolutionPriority(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(CrewPromptDir(), "shared.md"),
		[]byte("# Crew shared\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(TemplateDir(), "shared.md"),
		[]byte("# Template shared\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := SynthesizePrompt("shared", PreviewTemplateVars())
	if err != nil {
		t.Fatalf("SynthesizePrompt: %v", err)
	}
	if !strings.Contains(got, "Crew shared") {
		t.Errorf("expected crew prompt to win when both exist:\n%s", got)
	}
	if strings.Contains(got, "Template shared") {
		t.Errorf("template body should not have leaked through:\n%s", got)
	}
}

// TestSynthesizeExtendsPromptDropInsOnly confirms the spawn-time crew loader
// (StartCrewAgent → SynthesizeExtendsPrompt) writes a synthesized file when
// the prompt has no `extends` directive but drop-ins exist. Without this
// wiring, mayor-side and crew-side drop-ins would only be visible via
// `pogo agent prompt show`, not at spawn.
func TestSynthesizeExtendsPromptDropInsOnly(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	mayorBody := "+++\nauto_start = true\nnudge_on_start = \"go\"\n+++\n# Mayor\n\nBase mayor body.\n"
	mayorPath := filepath.Join(PromptDir(), "mayor.md")
	if err := os.WriteFile(mayorPath, []byte(mayorBody), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("mayor")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "10-house.md"), []byte("## House style\n\nAlways prefer X.\n"), 0644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "synth.md")
	got, err := SynthesizeExtendsPrompt(mayorPath, outPath)
	if err != nil {
		t.Fatalf("SynthesizeExtendsPrompt: %v", err)
	}
	if got != outPath {
		t.Fatalf("expected synthesized path %q, got %q", outPath, got)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	if !strings.Contains(out, "Base mayor body.") {
		t.Errorf("base body missing from synthesized output:\n%s", out)
	}
	if !strings.Contains(out, "House style") {
		t.Errorf("drop-in fragment missing from synthesized output:\n%s", out)
	}
	if strings.Index(out, "Base mayor body.") >= strings.Index(out, "House style") {
		t.Errorf("drop-in must be appended after base, got:\n%s", out)
	}
	// Frontmatter must survive the merge — StartCrewAgent re-parses the
	// synthesized file to pick up nudge_on_start, restart_on_crash, etc.
	meta, _, err := ParsePromptFrontmatter(outPath)
	if err != nil {
		t.Fatalf("ParsePromptFrontmatter on synthesized file: %v", err)
	}
	if !meta.AutoStart {
		t.Errorf("synthesized file lost auto_start frontmatter")
	}
	if meta.NudgeOnStart != "go" {
		t.Errorf("synthesized file lost nudge_on_start, got %q", meta.NudgeOnStart)
	}
}

// TestSynthesizeExtendsPromptExtendsAndDropIns confirms that an `extends`
// crew prompt picks up drop-ins keyed on the crew agent's filename stem,
// applied after the template+config inline.
func TestSynthesizeExtendsPromptExtendsAndDropIns(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	pmDir := filepath.Join(PromptDir(), "pm")
	if err := os.MkdirAll(pmDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pmDir, "pm-template.md"),
		[]byte("# PM Template\n\nYou are a PM.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pmDir, "pogo.toml"),
		[]byte("name = \"pm-pogo\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	crewPath := filepath.Join(CrewPromptDir(), "pm-pogo.md")
	if err := os.WriteFile(crewPath,
		[]byte("extends pm-template with config pm/pogo.toml\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("pm-pogo")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "20-rule.md"),
		[]byte("## extra rule\n"), 0644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "synth.md")
	if _, err := SynthesizeExtendsPrompt(crewPath, outPath); err != nil {
		t.Fatalf("SynthesizeExtendsPrompt: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	for _, want := range []string{"PM Template", "You are a PM.", "Your configuration", "name = \"pm-pogo\"", "extra rule"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in synthesized output:\n%s", want, out)
		}
	}
	if strings.Index(out, "Your configuration") >= strings.Index(out, "extra rule") {
		t.Errorf("drop-in must be appended after extends merge, got:\n%s", out)
	}
}

// TestSynthesizeExtendsPromptDropInsLexicalOrder confirms the spawn-time
// loader honors lexical filename ordering (the systemd / cron.d convention)
// so users can sequence customizations with numeric prefixes.
func TestSynthesizeExtendsPromptDropInsLexicalOrder(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	mayorPath := filepath.Join(PromptDir(), "mayor.md")
	if err := os.WriteFile(mayorPath, []byte("# Mayor\n\nbase\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("mayor")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"50-middle.md": "## middle\n",
		"10-first.md":  "## first\n",
		"90-last.md":   "## last\n",
	} {
		if err := os.WriteFile(filepath.Join(dropDir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	outPath := filepath.Join(t.TempDir(), "synth.md")
	if _, err := SynthesizeExtendsPrompt(mayorPath, outPath); err != nil {
		t.Fatalf("SynthesizeExtendsPrompt: %v", err)
	}
	data, _ := os.ReadFile(outPath)
	out := string(data)
	first := strings.Index(out, "## first")
	middle := strings.Index(out, "## middle")
	last := strings.Index(out, "## last")
	if !(first >= 0 && middle > first && last > middle) {
		t.Errorf("drop-ins not in lexical order: first=%d middle=%d last=%d\n%s",
			first, middle, last, out)
	}
}

// TestSynthesizeExtendsPromptEmptyDropInDir confirms a created-but-empty
// drop-in directory is treated identically to an absent one — it contributes
// no fragment text to the synthesized prompt.
func TestSynthesizeExtendsPromptEmptyDropInDir(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	mayorPath := filepath.Join(PromptDir(), "mayor.md")
	if err := os.WriteFile(mayorPath, []byte("# Mayor\n\nbase\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(DropInDir("mayor"), 0755); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(t.TempDir(), "synth.md")
	got, err := SynthesizeExtendsPrompt(mayorPath, outPath)
	if err != nil {
		t.Fatalf("SynthesizeExtendsPrompt: %v", err)
	}
	// An empty drop-in dir contributes nothing, which is still the property
	// under test; what changed with mg-a270 is that contributing nothing no
	// longer means synthesizing nothing. Every crew render carries the
	// turn-completion clause, the coordinator's most of all — it is the agent
	// every other detector routes through, and it wrote no such artifact.
	if got != outPath {
		t.Fatalf("expected synthesized output at %q, got %q", outPath, got)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	if strings.Count(out, turnlog.ClauseMarker) != 1 {
		t.Errorf("want exactly one turn-completion clause, got %d:\n%s",
			strings.Count(out, turnlog.ClauseMarker), out)
	}
	if !strings.Contains(out, "base") {
		t.Errorf("base body missing from synthesized output:\n%s", out)
	}
}

// TestExpandTemplateAppliesDropIns confirms the spawn-time polecat loader
// (handleSpawnPolecat → ExpandTemplateToFile → ExpandTemplate) appends
// drop-ins from dropins/<basename>/*.md to the template body before
// {{.Var}} expansion, so fragment text can also reference template vars.
func TestExpandTemplateAppliesDropIns(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	tmplPath := filepath.Join(TemplateDir(), "polecat.md")
	tmplBody := "+++\nworktree = true\n+++\n# Polecat\n\nWork item: {{.Id}}\n"
	if err := os.WriteFile(tmplPath, []byte(tmplBody), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("polecat")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "20-rules.md"),
		[]byte("## House polecat rules\n\nAdditional guidance for {{.Id}}.\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := ExpandTemplate(tmplPath, TemplateVars{Id: "mg-1234"})
	if err != nil {
		t.Fatalf("ExpandTemplate: %v", err)
	}
	if !strings.Contains(got, "Work item: mg-1234") {
		t.Errorf("expected base template body with var expansion:\n%s", got)
	}
	if !strings.Contains(got, "House polecat rules") {
		t.Errorf("expected drop-in fragment appended:\n%s", got)
	}
	if !strings.Contains(got, "Additional guidance for mg-1234.") {
		t.Errorf("drop-in template vars must also expand:\n%s", got)
	}
	if strings.Index(got, "Work item:") >= strings.Index(got, "House polecat rules") {
		t.Errorf("drop-in must come after base body:\n%s", got)
	}
}

// TestExpandTemplateNoDropIns confirms ExpandTemplate is a no-op for the
// drop-in pathway when the directory is absent — preserves the legacy
// behavior for templates without customizations.
func TestExpandTemplateNoDropIns(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	tmplPath := filepath.Join(TemplateDir(), "polecat.md")
	if err := os.WriteFile(tmplPath, []byte("# Polecat\n\nTask: {{.Task}}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, err := ExpandTemplate(tmplPath, TemplateVars{Task: "do thing"})
	if err != nil {
		t.Fatalf("ExpandTemplate: %v", err)
	}
	want := "# Polecat\n\nTask: do thing\n"
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

// TestExpandTemplateMultipleDropIns confirms multiple drop-in fragments are
// concatenated in lexical order — the spawn-time mirror of
// TestLoadDropInsLexicalOrder for the polecat path.
func TestExpandTemplateMultipleDropIns(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	tmplPath := filepath.Join(TemplateDir(), "polecat.md")
	if err := os.WriteFile(tmplPath, []byte("# Polecat\n\nbase\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("polecat")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"30-second.md": "## second\n",
		"10-first.md":  "## first\n",
		"50-third.md":  "## third\n",
	} {
		if err := os.WriteFile(filepath.Join(dropDir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	got, err := ExpandTemplate(tmplPath, TemplateVars{})
	if err != nil {
		t.Fatalf("ExpandTemplate: %v", err)
	}
	first := strings.Index(got, "## first")
	second := strings.Index(got, "## second")
	third := strings.Index(got, "## third")
	if !(first >= 0 && second > first && third > second) {
		t.Errorf("drop-ins not in lexical order: first=%d second=%d third=%d\n%s",
			first, second, third, got)
	}
}

// TestInstallPromptsDoesNotTouchDropIns confirms `pogo agent prompt install`
// (and `--force`) leave the user-owned dropins/ tree alone. Locks in the
// design contract: drop-ins are wholly user-owned; install never reads or
// writes there.
func TestInstallPromptsDoesNotTouchDropIns(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("mayor")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	dropFile := filepath.Join(dropDir, "10-house.md")
	original := []byte("## user-owned\n\nDo not stomp.\n")
	if err := os.WriteFile(dropFile, original, 0644); err != nil {
		t.Fatal(err)
	}
	origModTime := mustStat(t, dropFile).ModTime()
	// Sleep so a hypothetical rewrite would produce a distinguishable mtime.
	time.Sleep(10 * time.Millisecond)

	for _, force := range []bool{false, true} {
		if _, err := InstallPrompts(InstallOpts{Force: force}); err != nil {
			t.Fatalf("InstallPrompts(force=%v): %v", force, err)
		}
		got, err := os.ReadFile(dropFile)
		if err != nil {
			t.Fatalf("drop-in vanished after InstallPrompts(force=%v): %v", force, err)
		}
		if string(got) != string(original) {
			t.Errorf("drop-in modified by InstallPrompts(force=%v): got %q want %q",
				force, string(got), string(original))
		}
		if got := mustStat(t, dropFile).ModTime(); !got.Equal(origModTime) {
			t.Errorf("drop-in mtime changed by InstallPrompts(force=%v): got %v want %v",
				force, got, origModTime)
		}
	}
}

// TestInitPromptsDoesNotTouchDropIns confirms `pogo init` (with --force) is
// strict-but-narrow — it scaffolds shipped templates without disturbing
// user-authored drop-ins.
func TestInitPromptsDoesNotTouchDropIns(t *testing.T) {
	testsandbox.Isolate(t)
	if err := InitPromptDirs(); err != nil {
		t.Fatal(err)
	}
	dropDir := DropInDir("polecat")
	if err := os.MkdirAll(dropDir, 0755); err != nil {
		t.Fatal(err)
	}
	dropFile := filepath.Join(dropDir, "20-rules.md")
	original := []byte("## drop-in\n")
	if err := os.WriteFile(dropFile, original, 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := InitPrompts(true, false); err != nil {
		t.Fatalf("InitPrompts: %v", err)
	}
	got, err := os.ReadFile(dropFile)
	if err != nil {
		t.Fatalf("drop-in vanished after InitPrompts: %v", err)
	}
	if string(got) != string(original) {
		t.Errorf("drop-in modified by InitPrompts: got %q want %q",
			string(got), string(original))
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return fi
}

// TestShippedTemplatesNeverNameTheBranch pins the fix for mg-d39e: no shipped
// polecat template may construct a branch name out of {{.Id}}.
//
// The branch pogod actually creates is gitgc.BranchPrefix + spawnReq.Name (see
// api.go's polecat spawn path), but the template is only handed Id. Every
// coordinator dispatch spawns with name=<short> --id=mg-<short>, so a rendered
// "polecat-{{.Id}}" named polecat-mg-<short> while the real branch was
// polecat-<short> — wrong on 100% of dispatches, and it cost three merge
// cycles before anyone noticed (the polecats that merged cleanly did so by
// reading their own worktree instead of trusting the doc).
//
// Name is deliberately NOT plumbed into TemplateVars as the fix. A branch name
// in a prompt is a claim that can rot; the worktree is the observation. The
// templates tell the polecat to read the branch instead — so this test asserts
// the absence of the fabricated name, not the presence of a corrected one.
func TestShippedTemplatesNeverNameTheBranch(t *testing.T) {
	// Mirror a real coordinator dispatch: `spawn-polecat abea --id=mg-abea`.
	//
	// The branch prefix comes from gitgc.BranchPrefix, NOT from the worker's
	// display name — they are independent, and on this fleet they differ
	// (DefaultWorkerName is "pogocat"; the prefix is "polecat-"). Deriving the
	// expectation from the real constant is what makes this test catch
	// "{{.Worker}}-{{.Id}}" and not just the literal "polecat-{{.Id}}": with
	// the default worker name, "{{.Worker}}-{{.Id}}" renders "pogocat-mg-abea"
	// and would slip past a hardcoded "polecat-" string while still rendering
	// the fabricated branch on any fleet whose worker IS named "polecat"
	// (mg-564c found this hole with a template that did exactly that).
	// setWorker pins the worker name to the value that makes the bug visible.
	setWorker(t, strings.TrimSuffix(gitgc.BranchPrefix, "-"))
	const name, id = "abea", "mg-abea"
	realBranch := gitgc.BranchPrefix + name // what pogod checks out
	fabricated := gitgc.BranchPrefix + id   // what "polecat-{{.Id}}" used to render

	for _, tmplName := range []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-triage.md",
		"prompts/templates/polecat-review.md", "prompts/templates/polecat-architect.md",
	} {
		data, err := defaultPrompts.ReadFile(tmplName)
		if err != nil {
			t.Fatalf("read embedded %s: %v", tmplName, err)
		}
		_, body, err := parsePromptFrontmatterBytes(data)
		if err != nil {
			t.Fatalf("parse frontmatter %s: %v", tmplName, err)
		}
		tmpl, err := template.New(tmplName).Parse(body)
		if err != nil {
			t.Fatalf("parse template %s: %v", tmplName, err)
		}
		var buf bytes.Buffer
		vars := withDefaults(TemplateVars{
			Id:          id,
			Repo:        "/path/to/repo",
			WorktreeDir: "/path/to/worktree",
			Provider:    "claude",
		})
		if err := tmpl.Execute(&buf, vars); err != nil {
			t.Fatalf("execute template %s: %v", tmplName, err)
		}
		out := buf.String()

		if strings.Contains(out, fabricated) {
			t.Errorf("%s: renders branch %q, but pogod creates %q — "+
				"the template must not name the branch; tell the polecat to read it "+
				"with `git rev-parse --abbrev-ref HEAD`", tmplName, fabricated, realBranch)
		}
	}
}

// TestShippedPolecatTemplatesTeachBranchObservation is the other half of
// mg-d39e: the branch-using templates must hand the polecat the way to observe
// its branch, not just stay silent about the name.
func TestShippedPolecatTemplatesTeachBranchObservation(t *testing.T) {
	// Only the templates whose protocol pushes a branch need this.
	for _, tmplName := range []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-architect.md",
	} {
		data, err := defaultPrompts.ReadFile(tmplName)
		if err != nil {
			t.Fatalf("read embedded %s: %v", tmplName, err)
		}
		_, body, err := parsePromptFrontmatterBytes(data)
		if err != nil {
			t.Fatalf("parse frontmatter %s: %v", tmplName, err)
		}
		tmpl, err := template.New(tmplName).Parse(body)
		if err != nil {
			t.Fatalf("parse template %s: %v", tmplName, err)
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, withDefaults(TemplateVars{
			Id: "mg-abea", Repo: "/path/to/repo", WorktreeDir: "/path/to/worktree", Provider: "claude",
		})); err != nil {
			t.Fatalf("execute template %s: %v", tmplName, err)
		}
		out := buf.String()

		if !strings.Contains(out, "git rev-parse --abbrev-ref HEAD") {
			t.Errorf("%s: must teach the polecat to read its branch with "+
				"`git rev-parse --abbrev-ref HEAD`", tmplName)
		}
	}
}

// renderShippedTemplate expands an embedded shipped template with the given
// vars, defaults applied, and returns the rendered prompt.
func renderShippedTemplate(t *testing.T, tmplName string, vars TemplateVars) string {
	t.Helper()
	data, err := defaultPrompts.ReadFile(tmplName)
	if err != nil {
		t.Fatalf("read embedded %s: %v", tmplName, err)
	}
	_, body, err := parsePromptFrontmatterBytes(data)
	if err != nil {
		t.Fatalf("parse frontmatter %s: %v", tmplName, err)
	}
	tmpl, err := template.New(tmplName).Parse(body)
	if err != nil {
		t.Fatalf("parse template %s: %v", tmplName, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, withDefaults(vars)); err != nil {
		t.Fatalf("execute template %s: %v", tmplName, err)
	}
	return buf.String()
}

// TestBranchPolecatTemplatesInstructPRCreate closes the gap mg-7746 opened
// (mg-78d2).
//
// mg-7746 taught the refinery that a merge onto an integration branch is a PR
// -flow STEP, not completion: pogod stops marking the work item done and stops
// stopping the polecat, because the deliverable is the pull request from that
// branch to the repo default and the polecat has not opened it. That made ROOM
// for the PR — it did not fill it. No shipped template told a `--branch`
// polecat to run `gh pr create`, and the base template's step-6 note still
// promised it would be stopped and completed at the merge, which is exactly
// false on that path. The observable outcome was a polecat that deferred,
// waited to be stopped, was reaped by the 15-minute backstop, and escalated to
// the mayor as a manual-recovery alert — the deferral alerted on rather than
// filled.
//
// `.Branch` is the only signal a template gets, and it is the right one: it is
// non-empty exactly when the spawner passed `--branch`, which is what makes the
// submit target something other than `main`. The assertion runs both ways
// deliberately — an unset `.Branch` must NOT grow PR instructions, because the
// overwhelming majority of dispatches merge to the default branch, where the
// merge IS completion and a PR step would be a fabricated obligation.
func TestBranchPolecatTemplatesInstructPRCreate(t *testing.T) {
	// Every shipped template whose protocol both submits to the refinery and
	// honours `--target={{if .Branch}}...`. polecat-build-pr.md is excluded on
	// purpose: that track never submits to the refinery, so its merge is never
	// the PR-flow merge — it opens its PR before the merge, not after.
	for _, tmplName := range []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-architect.md",
	} {
		base := TemplateVars{Id: "mg-abea", Repo: "/path/to/repo", WorktreeDir: "/path/to/worktree", Provider: "claude"}

		withBranch := base
		withBranch.Branch = "daed-101-integration"
		got := renderShippedTemplate(t, tmplName, withBranch)
		if !strings.Contains(got, "gh pr create") {
			t.Errorf("%s: rendered with --branch=%q but never says `gh pr create` — "+
				"a PR-flow polecat's completion is deferred for a PR nothing tells it to open (mg-78d2)",
				tmplName, withBranch.Branch)
		}
		// The head must be the integration branch the refinery merged into, not
		// the polecat's own already-merged feature branch.
		if !strings.Contains(got, "--head "+withBranch.Branch) {
			t.Errorf("%s: PR must be opened from the integration branch %q — "+
				"the polecat's own branch is already merged into it", tmplName, withBranch.Branch)
		}
		// The base must be OBSERVED. Naming it would be a claim that can rot,
		// the same defect mg-d39e fixed for the branch name.
		if !strings.Contains(got, `gh repo view "$ORIGIN_REPO" --json defaultBranchRef`) {
			t.Errorf("%s: must read the default branch with "+
				"`gh repo view \"$ORIGIN_REPO\" --json defaultBranchRef` (pinned to origin, mg-42fe8), not assume it", tmplName)
		}

		noBranch := renderShippedTemplate(t, tmplName, base)
		if strings.Contains(noBranch, "gh pr create") {
			t.Errorf("%s: rendered with no --branch (target is the default branch, so the "+
				"merge IS completion) but still instructs `gh pr create` — that is an "+
				"invented obligation on the common path", tmplName)
		}
	}
}

// TestBranchPolecatTemplatesAssignEveryShellVarTheyInterpolate is pm-pogo's
// blocking SME finding on mg-78d2, turned into a control.
//
// polecat-architect.md shipped its PR step as:
//
//	PR=$(gh pr list ... -q '.[0].url')     # set only when one already exists
//	[ -n "$PR" ] || gh pr create ...       # the CREATE path assigns nothing
//
// and then interpolated `$PR` into the result sidecar. So the sidecar recorded
// `"pr": ""` precisely when a PR had just been opened — the first polecat on any
// integration branch, i.e. the common case. That is the mg-c8d5 defect verbatim
// (a record claiming a field it never carries) reintroduced one file over, in the
// same diff that documents mg-c8d5.
//
// The generalized invariant is cheap and catches the whole class: a shipped
// template may not interpolate a shell variable it never assigns on any path.
// It is deliberately not scoped to `$PR` — the next one will have a different
// name, and the defect is the missing assignment, not the identifier.
func TestBranchPolecatTemplatesAssignEveryShellVarTheyInterpolate(t *testing.T) {
	// Vars whose value legitimately arrives from outside the template:
	// $POGO_AGENT_NAME is exported by pogod at spawn; $BRANCH is read via
	// `git rev-parse` in an earlier step (the mg-d39e observe-don't-name rule);
	// $PID in the kill rule is the pid the reader noted when it started the
	// process.
	//
	// The exemptions are named one at a time on purpose. The moment this list
	// grows a wildcard it stops being able to fail, and $PR — the var the SME
	// caught — has to keep failing when it is unassigned.
	suppliedByTheReader := map[string]bool{"BRANCH": true, "POGO_AGENT_NAME": true, "PID": true}

	// Bare $NAME and ${NAME}, uppercase only: lowercase would sweep in prose and
	// jq/shell idioms, and every var these templates teach is uppercase.
	ref := regexp.MustCompile(`\$\{?([A-Z][A-Z0-9_]*)\}?`)

	for _, tmplName := range []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-architect.md",
	} {
		got := renderShippedTemplate(t, tmplName, TemplateVars{
			Id: "mg-abea", Repo: "/path/to/repo", WorktreeDir: "/path/to/worktree",
			Provider: "claude", Branch: "daed-101-integration",
		})
		for _, m := range ref.FindAllStringSubmatch(got, -1) {
			name := m[1]
			if suppliedByTheReader[name] || name == "EOF" {
				continue
			}
			// An assignment is `NAME=` at a word boundary — covers `PR=$(...)`,
			// `PR=<the url ...>` and `BASE=$(...)` alike. The backtick is in the
			// class because an assignment the template teaches in PROSE (``set
			// `PR=<url>` before the mg done``) is still the template telling the
			// reader to assign it, which is what the check is asking about.
			if !regexp.MustCompile("(^|[\\s;(`])" + name + "=").MatchString(got) {
				t.Errorf("%s: interpolates $%s but never assigns it — an unset var "+
					"expands to the empty string, so whatever reads it records a value "+
					"it does not have (mg-78d2, the mg-c8d5 class)", tmplName, name)
			}
		}
	}
}

// TestBranchPolecatTemplateDropsTheAutoStopPromise is the other half of
// mg-78d2: it is not enough to ADD the PR step, the contradicting sentence has
// to go.
//
// polecat.md's step-6 note tells the polecat that pogod marks its item done and
// stops it the instant the merge lands. On the PR-flow path pogod does neither,
// by design (mg-7746) — so a `--branch` polecat that believed the note would
// read its own survival as a pogod malfunction and wait to be stopped, which is
// the precise behaviour that ends in the backstop escalation.
func TestBranchPolecatTemplateDropsTheAutoStopPromise(t *testing.T) {
	const tmplName = "prompts/templates/polecat.md"
	base := TemplateVars{Id: "mg-abea", Repo: "/path/to/repo", WorktreeDir: "/path/to/worktree", Provider: "claude"}
	// The load-bearing clause of the note, quoted from the default rendering so
	// this test fails if the note is reworded rather than silently passing.
	const autoStopPromise = "it marks your work item done on your behalf"

	if got := renderShippedTemplate(t, tmplName, base); !strings.Contains(got, autoStopPromise) {
		t.Fatalf("%s: default rendering no longer contains %q — this test is pinned to that "+
			"wording; update both halves together", tmplName, autoStopPromise)
	}

	withBranch := base
	withBranch.Branch = "daed-101-integration"
	got := renderShippedTemplate(t, tmplName, withBranch)
	if strings.Contains(got, autoStopPromise) {
		t.Errorf("%s: rendered with --branch=%q still promises pogod completes and stops it at "+
			"the merge — on the PR-flow path it does neither (mg-7746/mg-78d2)",
			tmplName, withBranch.Branch)
	}
}

// TestArchitectTemplateNoticesRatherThanRules pins the design constraint that
// is the entire reason polecat-architect.md ships in the shape it does
// (mg-564c, from the mg-945c design).
//
// The standing architect, asked to judge its own dispatchable twin, answered
// against its own interest: "a day-one architect isn't merely less useful —
// it's differently risky. It has authority without evidence. My rulings were
// good largely because I could check them against accumulated evidence, and
// the ones I got wrong were exactly the ones I ruled from priors instead of
// looking. A fresh architect has nothing BUT priors. It will be fluent,
// confident, and unable to check itself — and fluency is what makes that
// failure mode survive review."
//
// The mitigation is scope, not tone: a fresh instance's first job is NOTICING
// that a question exists, not RULING on it. A template that opens with
// confident rulings is the failure mode. These strings are load-bearing — if
// the wording changes, update this test deliberately rather than letting the
// constraint erode into generic review boilerplate.
func TestArchitectTemplateNoticesRatherThanRules(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat-architect.md")
	if err != nil {
		t.Fatalf("read polecat-architect.md: %v", err)
	}
	body := string(data)

	for _, want := range []string{
		// The one sentence that defines the role.
		"A reactive architect answers questions; a standing one notices that a question exists.",
		// The named risk, not a softened paraphrase of it.
		"authority but without evidence",
		"nothing but priors",
		// The permanent-condition framing. A polecat never accumulates
		// context, so day-one risk is not a transient the template grows out
		// of — it is the operating condition of every dispatch, forever. The
		// standing architect only saw this when asked to judge its own draft:
		// "a standing architect ramps; this one is day one every single time,
		// and my draft opens by telling that fresh context it is the
		// authority. That's the worst possible line in the worst possible
		// place." Softening this to "you may lack context" loses the point.
		"you never will",
		"day one, every time",
		// Fluency is what makes the failure mode survive review.
		"Fluency is not evidence",
		// The design constraint itself.
		"NOTICING, not RULING",
		// Noticing is a legitimate terminal output, not a failure to rule.
		"is a complete and valuable answer",
		// The anchoring rule that operationalizes it.
		"file:line",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("polecat-architect.md: missing honest-limit constraint %q", want)
		}
	}

	// The advisory verdict must carry an explicit place to record what the
	// architect did NOT check. Without it, "I couldn't verify this" has no
	// home in the output and silently becomes a confident claim.
	if !strings.Contains(body, `"unchecked"`) {
		t.Error("polecat-architect.md: advisory result JSON must carry an `unchecked` field")
	}
}

// TestArchitectTemplateRequiresMeasuringReusedPredicates pins the counting rule
// (mg-d6ec): a verdict that proposes REUSING or SCOPING BY an existing
// predicate must MEASURE it against the population it would govern, report the
// count, and state whether that population is stationary.
//
// The rule is not speculative. On 2026-07-17 four agents made the identical
// error inside one hour, each holding different advantages: a polecat-architect
// read every call site and was right about all of it, then recommended a
// predicate matching 0 of the 14 queued items; the mayor caught that, then
// wrote an acceptance bar already satisfied 9x that day; the standing architect
// scoped a fix "for the whole class at once" that covered 32 of 63 nested repos
// — a count that was 67 fifteen minutes later, because dispatching polecats is
// what grows it; and the PM who caught that miscount then scoped their own
// follow-up ticket to 35 of 67, in the correction to it, and caught it
// themselves. Two of the four were caught by their own authors, and three of
// the four counts happened only because someone had just been shown one.
//
// The architect's own conclusion, ruling on a failure it had just committed:
// "Fresh context wasn't the variable. The polecat and I failed the same way
// because reading is what produces the verdict and counting is a separate act
// that nothing forces." Hence the rule binds the VERDICT, not the author, and
// hence reading-every-call-site is named as the substitute rather than left to
// be inferred — it is the one the model reaches for.
//
// Both halves are load-bearing. "32 of 63" and "32 of 63, growing ~3 per
// dispatch" argue for DIFFERENT fixes: the second rules out scoping-by-
// enumeration entirely. A count without stationarity can still recommend the
// wrong fix confidently, so the template must ask for both.
//
// This lands on the template and not on crew/architect.md or mayor.md by
// deliberate ruling: a template binds because dispatch instantiates it, per
// verdict, fresh; a crew prompt is read once at boot and then competes with
// everything else in a multi-hour context. The polecat is the only one the
// template can reach — not the only one that NEEDS the rule. An earlier draft
// claimed a structural forcing function (mayor and architect "structurally
// forbidden from implementing their own verdicts, so a counter always stands
// downstream"); its author retracted that before merge as an uncounted claim
// about a control, the exact sin this template exists to stop. The four counts
// were a cascade, not a control, and no forcing function has been identified
// for anyone. What the polecat's position adds is real but narrower: it acts on
// its own ruling, and an act touches the population the verdict NAMED, never the
// one it should have — so its own act cannot audit its own scope (mg-b42f).
//
// If the wording changes, update this test deliberately. In particular do NOT
// let the rule acquire an escape hatch ("consider measuring", "where
// practical") — all three failures above were committed by agents who would
// each have said they were being careful, and a rule with an escape hatch is a
// rule that reports PASS.
func TestArchitectTemplateRequiresMeasuringReusedPredicates(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat-architect.md")
	if err != nil {
		t.Fatalf("read polecat-architect.md: %v", err)
	}
	body := string(data)

	for _, want := range []string{
		// The line that names why reading doesn't produce the count.
		"Looking finds a member. Only counting finds the population.",
		// The rule's two mandatory halves.
		"MEASURE it against the live population it would govern",
		"Whether that population is stationary",
		"name what moves it",
		// The substitute the model will reach for, named so it can't be
		// reached for silently.
		"Reading every call site is not a substitute",
		"Counting is a **separate act**",
		// The out, which must be explicit rather than silent.
		"mark the recommendation provisional",
		// No escape hatch.
		"a rule with an escape hatch is a rule that reports PASS",
		// Stationarity changes the recommendation rather than refining it.
		"argue for **different fixes**",
		"can still recommend the wrong fix",
		// Provenance: the rule arrives with its own falsification attached,
		// which is what makes it hard to wave through as boilerplate.
		"an architect who had just failed it",
		"0 of the 14 items",
		"already satisfied 9×",
		"63 nested repos, the fix covering 32",
		"67, not 63",
		// Why the verdict and not the author.
		"counting is a separate act that nothing forces",
		// Why the polecat and not the crew — the HONEST version (mg-b42f).
		// The earlier "judging doesn't touch the population; acting does" /
		// "a counter always stands downstream" mechanism was retracted by its
		// own author before merge: the four counts were a cascade, not a
		// control, and no forcing function stands downstream of anyone. The
		// polecat gets the rule because it is the only one the template can
		// reach, not the only one that needs it.
		"cascade, not a control",
		"No forcing function has been identified for anyone here",
		"you're the only one of us it can reach",
		"act on your own ruling",
		"Your own act cannot audit your own scope",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("polecat-architect.md: missing measure-the-population rule %q", want)
		}
	}

	// The retracted counter-downstream mechanism (mg-b42f). These phrases
	// asserted an uncounted claim about a control, in the very file that exists
	// to stop exactly that; the architect retracted them ~20 minutes after
	// writing them, but the retraction lost a race to a polecat's read and they
	// shipped anyway. A grep cannot tell the claim from a note retracting it —
	// so this guard pins their ABSENCE, not merely the presence of the fix.
	for _, retracted := range []string{
		"Judging doesn't touch the population; acting does.",
		"a counter always stands downstream",
		"none by its author",
		"you're the only one who needs it",
		"the only one who needs it",
	} {
		if strings.Contains(body, retracted) {
			t.Errorf("polecat-architect.md: retracted counter-downstream mechanism must not reappear: %q", retracted)
		}
	}

	// The rule needs somewhere to LAND in the machine-readable verdict, or it
	// stays prose the architect can agree with and not do. `measured` is to
	// this rule what `unchecked` is to the honest-limits rule.
	if !strings.Contains(body, `"measured"`) {
		t.Error("polecat-architect.md: advisory result JSON must carry a `measured` field for the count + stationarity")
	}

	// The escape hatches the ticket explicitly refused. These are the exact
	// softenings a well-meaning edit reaches for.
	for _, hatch := range []string{"consider measuring", "where practical"} {
		if strings.Contains(strings.ToLower(body), hatch) {
			t.Errorf("polecat-architect.md: the counting rule must not be weakened to %q", hatch)
		}
	}
}

// TestArchitectTemplateDefersPRReviewToReviewTemplate pins the non-duplication
// boundary that made this template shippable at all (mg-564c; the question
// mg-abea's evidence raised).
//
// polecat-review.md already reviews PRs through an explicit architecture lens,
// against the approved recommendation as its contract. The architect draft's
// original "shape C — design-correctness review gate" duplicated exactly that,
// and duplicated it worse: review checks a diff against a stated agreement
// (evidence), where a fresh architect would check it against priors. Shape C
// was cut. The architect's domain is the design question that exists BEFORE
// there is a diff; once code exists, polecat-review owns it.
//
// If this boundary blurs, the two templates drift into competing PR reviewers
// with different contracts — so assert both the deferral and the absence of a
// resurrected shape C.
func TestArchitectTemplateDefersPRReviewToReviewTemplate(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat-architect.md")
	if err != nil {
		t.Fatalf("read polecat-architect.md: %v", err)
	}
	body := string(data)

	for _, want := range []string{
		"You are not a PR reviewer",
		"polecat-review",
		"There is no shape C",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("polecat-architect.md: missing review-boundary marker %q", want)
		}
	}

	// The three surviving shapes are all pre-diff. A resurrected "shape C"
	// heading is the specific regression this guards.
	if strings.Contains(body, "**C.") {
		t.Error("polecat-architect.md: shape C was cut as duplicative of polecat-review; do not resurrect it")
	}
}

// TestMayorRoutesOnTypeMarkerNotInference pins the type->template routing rule
// (mg-7150) and, more importantly, the reason it dispatches on a marker rather
// than on meaning.
//
// mayor.md's only other template-routing rule keys on `workflow: gh-issue` — a
// structural marker the filer writes. The one place the system DOES classify
// semantically (polecat-triage's kind/recommendation/effort) feeds a HUMAN
// gate, never dispatch. The system's position is: markers route, semantics
// inform humans. An inferred design-detector would be the first crossing of
// that line.
//
// It must stay a marker because the two misroutes are asymmetric, and only one
// is silent: a design item sent to the build polecat gets implemented, PR'd,
// and MERGED — the design question answered by whatever got built. A build
// item sent to the architect wastes one loud, harmless cycle. A rule that
// guesses trades the cheap loud failure for the expensive silent one, so an
// unmapped type is REFUSED rather than defaulted and architect is strictly
// opt-in.
//
// These strings are load-bearing. If the wording changes, update this test
// deliberately — do not let the constraint erode into "detect design-shaped
// tickets", which is the exact thing it forbids.
func TestMayorRoutesOnTypeMarkerNotInference(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	body := string(data)

	// The rule itself: type selects the template for single-shot work.
	for _, want := range []string{
		"`design` | `--template=polecat-architect`",
		"`qa` | `--template=polecat-qa`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: missing type->template routing rule %q", want)
		}
	}

	// The prohibition on inferring, and the asymmetry that justifies it.
	for _, want := range []string{
		"Route on the `type` marker only — never on what the ticket looks like",
		"Silent, and it lands code",
		"Loud and harmless",
		"Markers route; semantics inform humans",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: missing marker-not-inference constraint %q", want)
		}
	}

	// There is no default, and the table must say so. mg-9a04 closed the map
	// in Go — an unmapped type selects NO template and the spawn is refused
	// with a 409 — but deliberately left this table promising the build
	// worker, on a premise (a Daniel gate on prompt edits) that turned out not
	// to exist. mg-159a is that repair. `task` is the default type and the
	// most common one, so the row this pins covers the ordinary dispatch, not
	// an edge case: a coordinator that follows the old prose gets a 409 on
	// nearly everything it sends.
	for _, want := range []string{
		"the spawn is refused with a 409 naming the type",
		"Pass `--template=polecat` explicitly",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: type table must state the closed-map behaviour, missing %q", want)
		}
	}
	if strings.Contains(body, "anything else (default `task`)") {
		t.Error("mayor.md: type table reverted to the pre-mg-9a04 claim that an unmapped type falls back to the build worker; the Go map refuses it (mg-159a)")
	}
}

// TestMayorReviewTicketHasNoBuildDependency pins a deadlock out of the gh-issue
// workflow (mg-4999): the review ticket must NOT be filed with
// --depends=<build ticket id>.
//
// The dependency cannot clear on this track. macguffin files an item whose
// dependencies are unmet into pending/, and Claim refuses any item whose status
// is not "available" — so a dependent review ticket is unclaimable until the
// build ticket is done. But the build ticket is not done until after review
// passes: transition 5 has the coordinator submit the builder's branch to the
// refinery itself, and the refinery archives the item on merge. So review waits
// on build, build waits on review, and the review worker can never claim its
// ticket.
//
// Nothing was relying on the flag for ordering. Step 3 holds the review ticket
// by hand and transition 4 dispatches it only once the PR exists — the ordering
// is explicit in the prose, not derived from the dependency graph.
//
// The --depends on the *build* ticket is a different case and must stay: triage
// genuinely completes and is marked done before build begins, so that one
// clears normally. This test pins the asymmetry, which is the part that looks
// like an inconsistency to a later reader and invites a "fix" that restores the
// deadlock.
func TestMayorReviewTicketHasNoBuildDependency(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	body := string(data)

	if strings.Contains(body, "--depends=<build ticket id>") {
		t.Error("mayor.md: gh-issue review ticket is filed with --depends=<build ticket id>; the build ticket stays claimed through review, so the dependency never clears and the review worker can never claim the ticket (mg-4999)")
	}

	// The build ticket's dependency on triage is correct and must not be
	// collaterally removed by a future sweep reading this test as "the
	// gh-issue track uses no dependencies".
	if !strings.Contains(body, "--depends=<triage ticket id>") {
		t.Error("mayor.md: gh-issue build ticket must keep --depends=<triage ticket id>; triage completes before build starts, so that dependency does clear")
	}

	// The reasoning travels with the prompt. Without it the flag reads as an
	// oversight and gets restored — which is how it survived only as an
	// out-of-tree edit to ~/.pogo/agents/mayor.md until mg-4999.
	for _, want := range []string{
		"No --depends on the build ticket",
		"the review ticket would sit in pending/",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: missing the rationale for omitting --depends on the review ticket, %q", want)
		}
	}
}

// TestMayorDispatchesQAItemsToQATemplate guards a live bug this rule fixed
// (mg-7150): mayor.md's step-4 QA prose used to say a `--type=qa` item "will be
// dispatched to a new polecat like any other work item" — i.e. the DEFAULT
// code-writing template. `--template=polecat-qa` appeared nowhere in this
// prompt tree outside the template's own self-description, so polecat-qa was
// dispatched by nobody: QA items got the build template and the QA template
// shipped dead. The step-4 prose must keep pointing at the type table.
func TestMayorDispatchesQAItemsToQATemplate(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	body := string(data)

	if !strings.Contains(body, "mg new --type=qa") {
		t.Fatal("mayor.md: expected step 4 to create QA items with --type=qa")
	}
	// "default" is deliberately absent: since mg-9a04 closed the routing map
	// there is no default template at all, and mg-159a struck the word from
	// mayor.md. The prohibition it guarded — a QA item must not land on the
	// build worker — is unchanged, so this pin stays, narrowed to the wording
	// that is actually true.
	if !strings.Contains(body, "never** get the build template") {
		t.Error("mayor.md: step-4 QA prose must forbid the build template for QA items")
	}
	// The regression: prose that hands QA off to the generic dispatch path
	// without naming the template it lands on.
	if strings.Contains(body, "dispatched to a new {{.Worker}} like any other work item") {
		t.Error("mayor.md: step-4 QA prose reverted to the generic-dispatch wording that routed QA items to the build template (mg-7150)")
	}
}

// The hold-instrument table (mg-61f4, from architect's mg-3ebe design).
//
// Three items (mg-78c0, mg-78d2, mg-a3d4) were held for a 03:00 restart with
// `--assignee=parked` plus an "unpark immediately after" note in the title.
// `parked` is `config.IsDispatchGated`, one predicate with two enforcement
// points, so it blocks WATCHING as well as dispatch: pogod cannot see a parked
// item at all and nothing scheduled can ever release a park. Two of the three
// were high priority. They were released only because crew agents
// independently boot-scanned `mg list` after the restart and one acted.
//
// The reframe that makes this a prompt change rather than a process reminder is
// a measurement: `snooze` appeared in ZERO shipped prompts, while `parked`
// appeared 7 times in mayor.md. So three agents did not weigh `snooze` against
// `parked` and choose wrong — nothing had ever told any of them `snooze`
// exists. The mechanism had shipped (`mg snooze`) and its driver was running
// (`mg-schedule-sweep`, */15); only the guidance was missing.
//
// These strings are load-bearing. In particular:
//   - `human` and `parked` must stay SEPARATE rows. Collapsing them is the
//     mg-4ad1 defect: an operational hold wearing `human` promotes itself into
//     a decision Daniel was never asked to make.
//   - "no driver" for the bottom three rows must read as CORRECT, not as a gap.
//     Giving pogod sight of parked items in order to release them would also
//     let it DISPATCH them — it is the same predicate.
//   - the rejected mechanisms (a park-sweeper, a keyword sniff on
//     "until"/"after" in a title) are named as rejected so they are not
//     re-proposed as improvements.
func TestPromptsTeachHoldInstrumentByReleaseCondition(t *testing.T) {
	// Every prompt whose agent can SET a hold. Measured, not assumed: the six
	// templates/ worker prompts mention neither `mg new` nor `mg edit` nor
	// `--assignee` as an affordance — a worker's protocol is claim -> work ->
	// `mg done`, so it has no hold to file and a table there would be noise
	// (the opposite error to mg-710c's under-scoping, which missed three
	// prompts that DID assert the thing).
	holdFilers := []string{
		// the coordinator files holds; all 7 `parked` mentions live here
		"prompts/mayor.md",
		// PMs park their own product's tickets, and this file previously had
		// zero mentions of `parked`, `snooze`, `blocked:` or `depends:` — no
		// hold guidance at all. Which AGENT parked a given item is deliberately
		// not claimed anywhere in this change: `creator` is the unix user and no
		// field records who set an assignee (mg-ddf4), so the justification is
		// the guidance gap plus the existence of parked PM-owned tickets.
		"prompts/pm/pm-template.md",
		// files sub-tickets and edits assignees, so it holds the affordance that
		// produced the failure; and a diagnostic hold is characteristically
		// temporal ("recheck after the next boot"), which is the misuse itself.
		"prompts/crew/doctor.md",
	}

	// The table itself, plus the sentence that decides which row to read.
	for _, path := range holdFilers {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)

		for _, want := range []string{
			// Choose by release condition, not by remembered flag.
			"pick the instrument from the RELEASE CONDITION",
			// All five rows. `human` and `parked` are distinct (mg-4ad1).
			"| a timestamp, or a duration from now | `mg snooze <id> --until <time>` / `--for <dur>` |",
			"| another work item completing | `mg edit <id> --add-depends=<id>`",
			"| a named agent must act, no deadline | `mg edit <id> --assignee=blocked:<agent>` |",
			"| a person must decide, no deadline | `mg edit <id> --assignee=human` |",
			"| not currently work, no deadline | `mg edit <id> --assignee=parked` |",
			// The driver, named — a snooze with nothing driving the sweep is
			// the failure the instrument itself refuses.
			"mg-schedule-sweep",
			// The load-bearing distinction between the top two rows and the
			// bottom three.
			"The top two rows are the only holds that anything will ever open for you.",
			// No driver is correct, not a gap.
			"and that is correct",
			// The three items, so the rule arrives with its own evidence.
			"03:00 restart",
			"unpark immediately after",
			// mg-3844: the third row's "what opens it" cell was
			// "nothing scheduled — but the field names who to chase", which stopped
			// being true when the blocked-reminder shipped. A table that describes a
			// mechanism it no longer has is the archeology trap — the reader stops
			// looking because the file already answered.
			"pogod reminds that agent",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing hold-instrument guidance %q", path, want)
			}
		}

		// The regression that produced the failure: a prompt that offers
		// `--assignee=parked` and never names the timed instrument.
		if !strings.Contains(body, "mg snooze") {
			t.Errorf("%s: names no timed hold instrument; `snooze` in zero shipped prompts is what mg-61f4 fixed", path)
		}
	}

	// mayor.md owns the doctrine half: why the bottom rows CANNOT have a
	// driver, and what happened to the undesigned boot-scan redundancy.
	mayor, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	body := string(mayor)

	for _, want := range []string{
		// The sentence that was already shipped and unread — the whole lesson
		// in one line. It predates the failure it describes.
		"parking buys silence, not disappearance",
		// Why pogod's blindness must stay: one predicate, two enforcement
		// points. This is the reason a park-sweeper is the wrong answer.
		"`config.IsDispatchGated` is one predicate with two enforcement points",
		"would also let it **dispatch** them",
		// Both rejected mechanisms, named as rejected.
		"do not file a park-sweeper",
		"rots on the next phrasing",
		// The row nearest the misuse.
		"This is the row nearest the misuse described above.",
		"mg-78d2",
		// The boot-scan call: ACCEPTED, scope narrowed to indefinite holds,
		// and the fix is removing the dependency rather than watching it.
		"it is ACCEPTED, with its scope narrowed to indefinite holds only",
		"nothing with a deadline depends on a boot-scan at all",
		"cannot make them late",
		"Do not build a better watcher for the boot-scan",
		"The fix was removing the dependency on it",
		// Why `snooze` beats a park for a timed hold, all three properties.
		"typed field, not prose",
		"does not discriminate",
		"refuses a hold that nothing will open",
		// mg-3844. These four sit immediately next to "do not file a
		// park-sweeper", and they are here because that sentence without them
		// reads as forbidding the reminder too. The boundary has to travel with
		// the rule or the next reader re-derives it — which is what mg-3844 was.
		"is NOT that sweeper",
		// The reminder does not release: it prompts the party the field already
		// names, which is the DESIGNED release path, not a bypass.
		"prompts the designed release path rather than bypassing it",
		// The property that makes it buildable where a sweeper is not.
		"carries a recipient",
		// The exclusion mayor asked for: an intentional silence must not become
		// noise. Without this a later reader "fixes" the asymmetry.
		"deliberately excluded from the reminder",
		// mg-f398. These sit immediately next to "do not file a park-sweeper"
		// for the same reason the mg-3844 strings above do: that sentence
		// without them reads as forbidding the reporter too, and the next reader
		// re-derives the boundary — which is what mg-f398 itself was.
		"is NOT that sweeper either",
		// The reporter's whole contract, and the thing a later edit is most
		// likely to break by "improving" it into something useful.
		"reads no item text",
		// The honest caveat on the mg-4798 premise. A reader told sight is safe
		// is owed the branch where the spawn gate does not refuse.
		"fails open",
		// The circular release condition, AND the reason it is not the repair.
		// The second half is load-bearing: a rule against self-referential
		// wording would have shipped, felt like a fix, and left the mechanism
		// untouched.
		"Do not write a release condition that names this item's own selection",
		"The circularity explained 21 cases and caused none of them.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: missing hold doctrine %q", want)
		}
	}

	// The claim the park row USED to make: "nothing ages a parked item back into
	// the alert channel". It was true when it was written and it is the archeology
	// trap the mg-3844 block below guards against, one row up — since mg-f398 a
	// daily indefinite-hold digest names every park older than a day. Its POINT
	// survives and is still in the file ("say why in the body"), because the
	// digest reports the fact and age of a hold and never its reason.
	if strings.Contains(body, "nothing ages a parked item back into the alert channel") {
		t.Error("mayor.md: still claims nothing ages a parked item into the alert channel; " +
			"mg-f398 shipped the indefinite-hold report")
	}

	// The reminder's operator-facing facts, which mayor.md owns because the
	// coordinator is who receives the unreachable-blocker notice. Each is a
	// thing an agent would otherwise get wrong: reading the notice as a dispatch
	// request, expecting the nag to continue forever, or front-loading the block
	// reason into a title that never reaches the blocker.
	for _, want := range []string{
		"Since mg-3844 the field also TELLS them.",
		"not as \"dispatch this\"",
		"stops after 4 notices whether or not the block clears",
		"Put the reason in the BODY, not the title.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: missing blocked-reminder guidance %q (mg-3844)", want)
		}
	}

	// The claim the table's third row USED to make. It is false since the
	// reminder shipped, and a stale cell here is exactly the archeology trap
	// mg-3844 itself had to dig through — a confident wrong answer stops the
	// reader looking.
	for _, path := range holdFilers {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if strings.Contains(string(data), "nothing scheduled — but the field names who to chase") {
			t.Errorf("%s: still claims the `blocked:` row notifies nobody; mg-3844 shipped the reminder", path)
		}
	}

	// The scope pin. A worker template gaining this table means someone
	// blanket-edited the corpus; a worker cannot file a hold, so the table
	// there is noise. If a worker prompt ever GAINS an `mg edit --assignee`
	// affordance, this assertion is the thing to revisit deliberately.
	for _, path := range []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-architect.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-review.md",
		"prompts/templates/polecat-triage.md",
	} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		w := string(data)
		if strings.Contains(w, "pick the instrument from the RELEASE CONDITION") {
			t.Errorf("%s: gained the hold-instrument table, but a worker files no holds — scope was mayor + PM + doctor (mg-61f4)", path)
		}
		if strings.Contains(w, "mg edit <id> --assignee=") {
			t.Errorf("%s: gained an assignee-editing affordance, which makes it a hold filer — the mg-61f4 table's scope needs revisiting", path)
		}
	}
}

// The `mg edit` body-write affordance (mg-4bb9).
//
// mayor.md, pm/pm-template.md and crew/doctor.md all carried, verbatim:
//
//	`mg edit <id> --body="<new body>"` replaces the body wholesale — there is
//	no append/comment subcommand. To leave a note for a future actor without
//	rewriting the body, mail them.
//
// Both halves were wrong, and each was wrong in a way that caused damage:
//
//   - `--append-body` and `--append-body-file` exist. `mg edit --help` opens
//     with a banner naming `--append-body-file` as the right instrument for
//     adding to a body. Because this file answered the question first,
//     nothing sent anyone to that banner — a confident false claim forecloses
//     the `--help` that would have corrected it, which silence would not.
//   - The recommended alternative — mail — IS the mail-vs-body failure.
//     mg-8a12's scope and mg-ddf4's strongest evidence both went by mail and
//     had to be appended to the bodies afterwards; mg-ddf4's own body carries
//     the diagnosis ("This was in mail and not in the ticket, which is the
//     same defect the ticket is about").
//
// So the prompts taught the more dangerous of two available operations on the
// grounds that the safer one did not exist. What makes the append safer is
// three properties, and the test pins all three because each is a distinct
// rewrite failure it does not have: it composes against the body on disk
// (mg-f326's lost update), it cannot author the leading `# ` heading that IS
// the title (mg-bac6's rename), and it is exempt from the workflow-tag
// refusal a full rewrite hits.
//
// The absence assertions are written against the ASSERTION form ("there is no
// append/comment subcommand"), not the phrase, because the fixed text quotes
// the old claim when explaining why it was replaced.
func TestPromptsTeachAppendBodyRatherThanWholesaleRewrite(t *testing.T) {
	// The three prompts whose agents edit a body they did not just author.
	// The six templates/ worker prompts are deliberately out of scope and
	// pinned as such below: none of them mentions `mg edit` at all.
	bodyEditors := []string{
		"prompts/mayor.md",
		"prompts/pm/pm-template.md",
		"prompts/crew/doctor.md",
	}

	for _, path := range bodyEditors {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)

		for _, want := range []string{
			// The affordance, in the form that is actually safe to run: a
			// quoted heredoc into `--append-body-file -`. The quoting is not
			// decoration — an unquoted <<EOF expands $VAR and backticks
			// before mg sees them, which is the `--body="..."` bug reintroduced.
			"mg edit <id> --append-body-file - <<'EOF'",
			"Quote the heredoc.",
			// Property 1: composes against the body on disk, so it cannot
			// lose a concurrent write. mg-f326 is the incident.
			"composes against the body on disk at write time",
			"mg-f326",
			// Property 2: an append lands below the prose, so it cannot
			// author the leading heading — and that heading is the title.
			"it can never author the body's leading `# ` heading",
			"that heading *is* the title",
			// Property 3: exempt from the workflow-tag refusal a full
			// rewrite hits on an item already carrying the tag.
			"exempt from the workflow-tag refusal",
			// Property 2 read the other way round (mg-36da). The append is
			// safe BECAUSE it cannot author the leading heading, so a
			// correction lands in the body and leaves the title asserting
			// the refuted claim — and `mg list` shows titles only, so a
			// `done` item's title is the whole of what the next reader
			// gets. Four items needed retitling on 2026-08-13 and one
			// propagated: mg-8074's worker repeated mg-b6bd's refuted
			// premise verbatim, citing mg-b6bd, hours after that body
			// refuted it. This is a prompt line and deliberately NOT a
			// detector — judging whether a title "still asserts" something
			// is the expensive half, and the cheap half is the person
			// already editing the body.
			"When you append a correction, read the title.",
			"retitle in the same edit",
			`mg edit <id> --title="<what is true now>" --append-body-file -`,
			// The rewrite is reserved, not forbidden — and when it is
			// genuinely the shape, it names the version it read.
			"Reserve `--body-file` for a genuine full rewrite",
			"mg show <id> --body-hash",
			"--if-unchanged=",
			// `mg show <id> --body` does not exist; mg-9fc8 is the incident
			// where its usage error became the stored body. A prompt that
			// sends agents to read a body owes them the flag that works.
			"mg show <id> --json | jq -r .body",
			"mg-9fc8",
			// Mail keeps its real job and loses the one it could not do.
			"a note the next actor must act on belongs in the ticket",
			"mg-8a12",
			"mg-ddf4",
			// Why the fix matters more than the flag list.
			"a confident false claim in a prompt is worse than silence",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing `mg edit` body-write guidance %q (mg-4bb9)", path, want)
			}
		}

		// The regression itself, in both halves. Either one returning means
		// an agent is being told the append does not exist.
		if strings.Contains(body, "there is no append/comment subcommand") {
			t.Errorf("%s: re-asserts that `mg edit` has no append subcommand; `--append-body-file` exists and is the documented instrument (mg-4bb9)", path)
		}
		if strings.Contains(body, "replaces the body wholesale") {
			t.Errorf("%s: describes the wholesale replace as the only body write (mg-4bb9)", path)
		}
		// Mail must not be offered as the way to avoid rewriting a body:
		// that is the mg-8a12 / mg-ddf4 failure, recommended.
		if strings.Contains(body, "without rewriting the body, mail them") {
			t.Errorf("%s: recommends mail as the alternative to rewriting a body — that is the mail-vs-body failure the append flag avoids (mg-4bb9)", path)
		}
	}

	// Scope pin, on the same boundary mg-61f4 measured: a worker's protocol is
	// claim -> work -> `mg done`, and no templates/ prompt mentions `mg edit`.
	// A worker prompt gaining this block means someone blanket-edited the
	// corpus; a worker prompt gaining `mg edit` at all means the scope of both
	// this change and mg-61f4's needs revisiting deliberately.
	//
	// polecat-triage.md is the one deliberate revision, made under mg-1912 and
	// listed separately below rather than dropped from the pin. Its protocol is
	// NOT claim -> work -> `mg done`: `mg done` is refused on a triage ticket
	// (it declares a remainder and the successor is filed after the human gate),
	// so the recommendation packet has nowhere to go but the item's own body.
	// One append, on its own item, is the whole affordance.
	for _, path := range []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-architect.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-review.md",
	} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		w := string(data)
		if strings.Contains(w, "mg edit <id> --append-body-file") {
			t.Errorf("%s: gained the body-write block, but a worker edits no bodies — scope was mayor + PM + doctor (mg-4bb9)", path)
		}
		if strings.Contains(w, "mg edit") {
			t.Errorf("%s: gained an `mg edit` affordance, so it now edits bodies — the mg-4bb9 scope needs revisiting", path)
		}
	}

	// The triage carve-out, pinned as narrowly as it was granted. The ratchet's
	// actual protection is what survives here: an append cannot destroy a
	// section it never saw, and `--body-file` on a live ticket can and has
	// (mg-f326). A triage worker that gained the wholesale rewrite would be
	// racing the coordinator's `stage:` edits on the same body.
	triage, err := defaultPrompts.ReadFile("prompts/templates/polecat-triage.md")
	if err != nil {
		t.Fatalf("read polecat-triage.md: %v", err)
	}
	tw := string(triage)
	if !strings.Contains(tw, "mg edit {{.Id}} --append-body-file") {
		t.Error("polecat-triage.md: lost the `mg edit {{.Id}} --append-body-file` packet " +
			"write; it is the only durable home for a triage recommendation, since " +
			"`mg done` is refused on the ticket before the gate (mg-1912)")
	}
	for _, banned := range []string{"mg edit {{.Id}} --body-file", "mg edit {{.Id}} --body="} {
		if strings.Contains(tw, banned) {
			t.Errorf("polecat-triage.md: gained %q — a wholesale body rewrite on a ticket "+
				"the coordinator is also editing (mg-f326, mg-4bb9). The append is the "+
				"only body write in scope for this worker", banned)
		}
	}
}

// The dispatch window on that same affordance (mg-9ccc).
//
// The block mg-4bb9 installed teaches the append and closes with "a note the
// next actor must act on belongs in the ticket, because a {{.Worker}} reads the
// ticket and not your outbox". That is true, and it expires at the spawn:
// `spawn-polecat` takes the body as a `--body-file` snapshot (cmd/pogo/main.go's
// spawnPolecatBodyFile, rendered into the worker's prompt file), so from that
// moment the worker holds a copy and never reads the item again.
//
// So the same edit is two different operations either side of one instant, and
// nothing distinguishes them at the call site: the edit exits 0, `mg show`
// renders the new text, and a dispatched worker proceeds on the old. pm-onethird
// found it on mg-409a — re-scoped at 14:05, dispatched moments earlier when its
// dependency cleared — and caught it only because it happened to notice the item
// was already claimed as it wrote. It mailed p409a directly, which was correct
// and required already believing the window exists.
//
// The remedy is documentary because the defect is a false belief rather than a
// missing mechanism: the mail channel works and is the intended path. What this
// test pins is that the belief is corrected where it is formed — in the three
// prompts whose agents edit bodies they did not just author — and that the
// correction names the dispatch tell (`claimed`, reliable since mg-7254's
// claim-at-spawn) and the way to get the agent name to mail.
//
// It also pins the direction the ticket ruled OUT, which is the half no prose
// protects: a worker must not re-read its own item body mid-task. That would
// make the body a live instruction channel and reintroduce the mid-flight scope
// change that stood a worker down. The pin is a rule rather than a spelling
// list — a `templates/` line that both names the worker's own id via `mg show`
// and reaches for a body flag or the `.body` field — so it survives rephrasing
// while leaving the legitimate uses alone (a status grep reads no body, and
// polecat-triage.md confirming its own append mentions no body flag).
func TestPromptsSayABodyEditAfterDispatchReachesNobody(t *testing.T) {
	// The same three files mg-4bb9 scoped: the agents that edit an item
	// somebody else's worker may already be holding.
	for _, path := range []string{
		"prompts/mayor.md",
		"prompts/pm/pm-template.md",
		"prompts/crew/doctor.md",
	} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)

		for _, want := range []string{
			// The window, and the mechanism that closes it. Without the
			// snapshot there is no window to describe.
			"true up to the spawn",
			"a `--body-file` **snapshot**",
			"never re-reads the item",
			// Why it needs saying at all: the failure looks like success.
			"indistinguishable from outside",
			// The instance, so the claim is not folklore.
			"mg-409a",
			// The dispatch tell, and why it can be trusted now.
			"mg-7254",
			// The name to mail. A correction that says "mail the worker"
			// without saying how to find it leaves the reader guessing at a
			// name, and `mg mail send` refuses an unknown one (mg-d639).
			"select(.work_item_id==",
			// And the same defect one level down, in the remedy's own
			// instruments: `mg show` errors to stderr and exits 3, so
			// `jq -r .status` prints nothing and exits 0; `pogo agent list
			// --json` errors to STDOUT, so the jq exits 5. Either way the
			// reader sees an empty line, and "nobody to tell" is the wrong
			// conclusion from one of the two.
			"An empty answer from either line is two answers",
			// Do BOTH: the body is the record the next human reader gets,
			// and the mail is the attempt at reaching the worker itself.
			// (How strong that attempt is, and what to do when it fails, is
			// mg-2726's correction — pinned separately below.)
			"append the change to the body **and** mail it to that name",
			// The ruled-out direction, stated where the editors will read it.
			"Do not ask for the {{.Worker}} to re-read its item mid-task",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing post-dispatch body-edit guidance %q (mg-9ccc)", path, want)
			}
		}
	}

	// Scope pin, in the direction the ticket ruled out. A worker reads its own
	// item for STATUS (step 1's `| grep '^Status:'`) and, in the triage case,
	// to confirm its own append. Neither reads the body as instructions, and
	// nothing else in a worker's protocol may start to.
	workers, err := defaultPrompts.ReadDir("prompts/templates")
	if err != nil {
		t.Fatalf("read prompts/templates: %v", err)
	}
	if len(workers) == 0 {
		t.Fatal("prompts/templates is empty — this pin would pass vacuously")
	}
	for _, e := range workers {
		path := "prompts/templates/" + e.Name()
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if !strings.Contains(line, "mg show {{.Id}}") {
				continue
			}
			if strings.Contains(line, ".body") || strings.Contains(line, "--body") {
				t.Errorf("%s:%d reads its OWN item's body (%q) — that makes the "+
					"work item a live instruction channel and reintroduces the "+
					"mid-flight scope change mg-9ccc ruled out. A worker's task is "+
					"the snapshot it was dispatched with; changes arrive by MAIL",
					path, i+1, strings.TrimSpace(line))
			}
		}
		// And the editors' block stays out of the worker prompts, on the same
		// boundary mg-4bb9 and mg-61f4 drew: a worker files no holds and edits
		// no bodies, so it has no use for the dispatch-window rule either.
		if strings.Contains(string(data), "true up to the spawn") {
			t.Errorf("%s: gained the post-dispatch body-edit block, but a worker "+
				"edits nobody's body — scope was mayor + PM + doctor (mg-9ccc)", path)
		}
	}
}

// The guarantee on that mail, which the same paragraph overstated (mg-2726).
//
// mg-9ccc's correction ended by sending the editor to mail, and the sentence it
// installed promised more than mail can do: "the mail is the only channel that
// reaches the worker". Mail reaches a {{.Worker}} only if the {{.Worker}}
// OUTLIVES the send and reads it before it finishes (then on a `*/10`
// mail-check fire; since mg-aa74 on a wakewatch pointer). A short item finishes
// first, routinely.
//
// doctor followed the prescribed procedure exactly and got a false assurance
// from it: it resolved pda12 from `pogo agent list` (running, 27m uptime),
// mailed it at 07:31Z, mailed a superseded-recipe correction at 07:50Z. mg-da12
// reached done at 07:32 and polecat-pda12 merged at 07:35, at which point pda12
// was reaped. Its maildir still reads new=2 cur=0 — it never read ANY mail.
//
// The reason this is a prompt defect rather than a procedure defect is that the
// liveness check the paragraph prescribes CANNOT close the gap: `pogo agent
// list` answers "was a worker alive a moment ago", and the question is "will a
// worker be alive when it next reads mail". No sequencing of check and send
// converts one into the other.
//
// What made it worth an edit rather than a note is the paragraph's own
// justification — "the mail is the only channel that reaches the worker" is
// precisely what makes a careful agent STOP after mailing. So a rewrite that
// only weakened "only" to "might" would not have fixed it; the reader would
// still have had nothing to do next. The pins below therefore require the
// FALLBACK to be named (finish on the old scope and reconcile, or stop the
// worker), not just the guarantee to be softened.
//
// Two more things the ticket's evidence establishes, both pinned because a
// reader of the source cannot recover them:
//
//   - Delivery was never the failure mode; LATENCY against the recipient's next
//     action was. pa9b3 was mailed a prohibition at 04:22:52Z, published the
//     migration at 04:24Z, and read the mail at 04:30Z on a healthy `*/10`
//     fire. So "polecats don't check mail" is the wrong diagnosis — mayor drew
//     it, and pm-pogo refuted it from pa9b3's own 4/5 schedule fires.
//   - When the sender will not outlive the window, the message has to go EARLY,
//     to someone who will. p476b sent the v0.10.0 tag handoff BEFORE submitting
//     ("after is the moment I no longer exist"), because pogod reaps a merging
//     worker seconds after merge success (mg-cef7). The shipped guidance's
//     model — mail the party who needs to know, when they need to know it —
//     would never have produced that message.
//
// And the remedy is an artifact of the same kind as the defect, so it gets the
// same scrutiny: the after-the-fact check it prescribes (`cur=0` proves the
// mail was never read) is only a proof once the reader has stopped. Read the
// counts while the worker still runs and it is another snapshot. The prompt
// therefore orders the commands liveness-first and says why, and that ordering
// is pinned — it is this bullet's own defect one level down.
func TestPromptsSayMailToADispatchedWorkerIsBestEffort(t *testing.T) {
	// The same three files that carry the paragraph.
	for _, path := range []string{
		"prompts/mayor.md",
		"prompts/pm/pm-template.md",
		"prompts/crew/doctor.md",
	} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)

		// The false guarantee itself, as an assertion. The corrected text
		// still quotes the clause (`the mail was "the only channel …"`) in
		// order to name what it is retracting, which is deliberate — a
		// prompt that silently swaps a claim teaches nothing about why. What
		// may not come back is the assertion.
		if strings.Contains(body, "the mail is the only channel that reaches the worker") {
			t.Errorf("%s: reasserts that mail is the only channel that reaches a "+
				"dispatched {{.Worker}} — it reaches one only if the {{.Worker}} "+
				"outlives the send AND reads before finishing; pda12 was mailed "+
				"twice while running and died with new=2 cur=0 (mg-2726)", path)
		}

		for _, want := range []string{
			// The corrected guarantee, and the condition it turns on.
			"outlives the send",
			"ATTEMPT, not a handoff",
			// Why the prescribed liveness check cannot repair it. Without
			// this the reader concludes "check harder before sending".
			"the check is itself a snapshot",
			// The instance and its proof, so this is not folklore.
			"pda12",
			"new=2 cur=0",
			// The fallback, which is the half that keeps the paragraph from
			// terminating the reader's thinking at the send. Both branches.
			"what happens if it does not land",
			"reconcile after the merge",
			"pogo agent stop <name>",
			// Alignment with mg-9ccc rather than contradiction of it: the
			// reliable channel is the pre-dispatch body, and this paragraph
			// used to promote the post-dispatch mail above it.
			"the body BEFORE dispatch is the only channel to a {{.Worker}} that is reliable at all",
			// Window, not channel — with the instance for each end of it.
			"What varies is the WINDOW, not the channel",
			"pa9b3",
			"p476b",
			// And the wrong diagnosis that this evidence rules out, kept
			// because it is the one a reader reaches for first.
			"{{.Worker}}s don't check mail",
			// Checkable afterwards, and the ordering that makes it a proof
			// rather than one more snapshot.
			"~/.macguffin/mail/<worker>/cur",
			"**Run them in that order.**",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing best-effort-mail guidance %q (mg-2726)", path, want)
			}
		}
	}

	// Scope pin, same boundary as mg-9ccc's: this block lives in the bullet
	// about editing an item somebody else's {{.Worker}} is holding, and a
	// {{.Worker}} edits nobody's body.
	workers, err := defaultPrompts.ReadDir("prompts/templates")
	if err != nil {
		t.Fatalf("read prompts/templates: %v", err)
	}
	if len(workers) == 0 {
		t.Fatal("prompts/templates is empty — this pin would pass vacuously")
	}
	for _, e := range workers {
		path := "prompts/templates/" + e.Name()
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if strings.Contains(string(data), "ATTEMPT, not a handoff") {
			t.Errorf("%s: gained the best-effort-mail block, but a {{.Worker}} edits "+
				"nobody's body — scope was mayor + PM + doctor (mg-2726)", path)
		}
	}
}

// The mg-2726 paragraph no longer teaches a polecat mail-check cadence
// (mg-aa74).
//
// The correction's mechanism is "mail lands only if the worker reads it before
// it finishes". Until mg-aa74 the read was a `*/10` mail-check fire that pogod
// registered at spawn, and the paragraph quoted that cadence so a reader could
// weigh it against the item's length. pogod no longer registers it: wakewatch
// points the polecat at mail on arrival, and a busy one reads the pointer at its
// turn boundary. A prompt still saying "gets a mail-check fire (`*/10`)" would
// have the reader budget ten minutes for something that now takes about one —
// or, worse, wait for a fire that will never come.
func TestPromptsDoNotQuoteARetiredPolecatMailCheckCadence(t *testing.T) {
	for _, path := range []string{
		"prompts/mayor.md",
		"prompts/pm/pm-template.md",
		"prompts/crew/doctor.md",
	} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		s := string(data)
		if strings.Contains(s, "mail-check fire (`*/10`)") {
			t.Errorf("%s: still tells the reader a {{.Worker}} reads mail on a `*/10` mail-check "+
				"fire; pogod stopped registering that schedule in mg-aa74", path)
		}
		if !strings.Contains(s, "wakewatch sends it a short pointer nudge") || !strings.Contains(s, "turn boundary") {
			t.Errorf("%s: the mg-2726 paragraph must say what the mail now has to beat — a wakewatch "+
				"pointer read at the {{.Worker}}'s next turn boundary (mg-aa74)", path)
		}
	}
}

// Log paths in a diagnostic section (mg-f766).
//
// mayor.md's "Refinery logs" section sent readers to
// `~/.local/share/pogo/logs/pogo.err.log`, and doctor.md's quick reference
// carried the same string. That directory does not exist on macOS: pogod's log
// dir is `logDir()` in internal/service, unconditionally
// `$HOME/Library/Logs/pogo`, with no GOOS switch. mg-9aa0 moved it and this
// paragraph was not moved with it — while `.dist:751` in the SAME file already
// referred to `~/Library/Logs/pogo/pogo-deploy.log`, so one file shipped two
// log roots, one of which resolves to nothing.
//
// What makes it worth a pin rather than a one-line correction is the failure
// SHAPE. The same section tells you to grep that file for an MR ID, so the
// symptom is not "no such file" — it is an empty grep, which is
// indistinguishable from "the refinery logged nothing about this MR". That is a
// false negative manufactured by the instrument, at the one moment it costs
// most: mid-diagnosis of a merge that appears stuck. It fired live on
// 2026-07-30 against mr-d9lc2natjv1tur4p9bb0 (two empty results; the real log
// was found by accident), and the next step from "the refinery is not logging"
// is plausibly a redundant re-submit — which has previously reopened an
// already-merged item.
//
// So the pins are:
//   - the dead path is absent from EVERY shipped prompt, not just the two that
//     carried it, so a copy-paste cannot reintroduce it;
//   - the replacement is DISCOVERABLE rather than asserted. A hard-coded path
//     in a prompt is the class of claim that rots silently, and this one
//     already did. `pogo service status` prints the plist/unit path on both
//     platforms (cmd/pogo/main.go and internal/service both print
//     "Service installed: %s"), so the plist can be read for the real value;
//   - Linux is answered too. The line was labelled "(launchd/systemd)", and
//     substituting the macOS path would be the same defect aimed at Linux
//     users. systemdUnitTemplate sets no StandardOutput/StandardError at all,
//     so on Linux there is no log FILE — output goes to the journal. A prompt
//     naming any file path for systemd would be wrong;
//   - the false-negative reasoning travels with the text. Without it the
//     correction is just a newer literal, and the next reader has no reason to
//     distrust an empty grep.
func TestPromptsDoNotAssertADeadLogPath(t *testing.T) {
	var entries []string
	if err := fs.WalkDir(defaultPrompts, "prompts", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			entries = append(entries, path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk prompts: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no shipped prompts found; the sweep below would pass vacuously")
	}

	// The dead path, struck from every shipped prompt. Both filenames it was
	// asserted with are included: the section named pogo.err.log for stderr and
	// pogo.log for stdout, and neither exists under any root — the launchd
	// plist points BOTH streams at one pogod.log.
	for _, path := range entries {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)
		for _, dead := range []string{
			".local/share/pogo/logs",
			"pogo.err.log",
		} {
			if strings.Contains(body, dead) {
				t.Errorf("%s: asserts the nonexistent log path %q; pogod's log dir is service.logDir() = $HOME/Library/Logs/pogo, and an empty grep against a missing file is indistinguishable from \"the refinery logged nothing\" (mg-f766)", path, dead)
			}
		}
	}

	// The replacement, in the two prompts that route an agent to pogod's log.
	for _, path := range []string{"prompts/mayor.md", "prompts/crew/doctor.md"} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)
		for _, want := range []string{
			// Discoverable, not asserted: ask the service manager.
			`pogo service status | sed -n 's/^Service installed: //p'`,
			"StandardOutPath",
			// Linux is a different instrument, not a different path.
			"journalctl --user -u pogo.service",
			// The macOS value is still named, as the "today" reading rather
			// than as the authority — an agent mid-diagnosis should not have
			// to run two commands before its first grep.
			"~/Library/Logs/pogo/pogod.log",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing log-location guidance %q (mg-f766)", path, want)
			}
		}
		// The reasoning, without which the fix is just a fresher literal.
		if !strings.Contains(body, "empty grep") {
			t.Errorf("%s: must say an empty grep is not evidence until the file is known to exist — that false negative is the whole defect (mg-f766)", path)
		}
		// Naming the ingredients is not the same as performing the
		// derivation. doctor.md carried every assertion above while its
		// command line still read `grep -A1 StandardOutPath "$plist"   #
		// today: <literal>` — the prose said derive, the command said
		// hardcode, and they only disagree once someone moves the log.
		// 7082121 (mg-f766) pinned the literal in BOTH prompts on 2026-07-30;
		// e846f2a (mg-7537) derived mayor.md's on 2026-08-13 and left
		// doctor.md behind the same day, with six further doctor.md edits
		// that day reading past the block. Pin the derivation itself, in both
		// prompts (mg-c18d, drellem2/pogo#145).
		const deriveLog = `log=$(grep -A1 StandardOutPath "$plist" | sed -n 's:.*<string>\(.*\)</string>.*:\1:p')`
		if !strings.Contains(body, deriveLog) {
			t.Errorf("%s: names StandardOutPath but never binds the result — the log path must be DERIVED (%s) and the grep must read $log, not a literal (mg-c18d)", path, deriveLog)
		}
		// Any RUNNABLE line naming the literal, not merely a grep of it: the
		// defect is "the command says hardcode", and `tail -f <literal>`
		// says it just as loudly. The literal survives as a trailing `#
		// today:` comment, which is what stripComment leaves behind.
		for _, cmd := range runnableLines(body) {
			if strings.Contains(stripComment(cmd), "~/Library/Logs/pogo/pogod.log") {
				t.Errorf("%s: runnable line names the literal log path: %q. The literal may be QUOTED as today's reading; the command must read the derived \"$log\" (mg-c18d)", path, cmd)
			}
		}
	}

	mayor, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read mayor.md: %v", err)
	}
	body := string(mayor)
	for _, want := range []string{
		// pogod rotates its log at startup past 10 MiB (internal/service/
		// logrotate.go), so "grepped pogod.log, found nothing" has a second
		// innocent explanation besides a wrong path.
		"pogod.log.1",
		// No CLI reports the log location — PogodLogPath() has no command
		// surface. Saying so is what stops the next reader hunting for one and
		// settling for a hard-coded path again.
		"No `pogo` subcommand prints the log location",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("mayor.md: missing %q from the refinery-logs section (mg-f766)", want)
		}
	}
}

// runnableLines returns the lines of a prompt that an agent would actually RUN:
// those inside a ``` fenced block, minus blanks and whole-line `#` comments.
//
// The distinction is the whole point of the two assertions that use it. A
// prompt may QUOTE a wrong path — to name today's reading, or to refuse a
// snippet — and both of this change's guards were first written against the
// whole body, where the prose that explains the defect is indistinguishable
// from the defect. One of them was thereby satisfied by the very line it
// existed to check (mg-c18d, drellem2/pogo#145 round-1 review).
func runnableLines(body string) []string {
	var out []string
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		cmd := strings.TrimSpace(line)
		if !inFence || cmd == "" || strings.HasPrefix(cmd, "#") {
			continue
		}
		out = append(out, cmd)
	}
	return out
}

// stripComment drops a trailing `#` comment from a shell line, so that a path
// named as a `# today:` reading is not read as a path being used.
func stripComment(cmd string) string {
	if i := strings.Index(cmd, "#"); i >= 0 {
		return cmd[:i]
	}
	return cmd
}

// A prompt that EMITS to the event log must also be routed back to READ it, and
// must be routed there through the CLI rather than through a path it spells out
// itself (mg-c18d, drellem2/pogo#145).
//
// doctor.md was 484 lines with `pogo events emit` in it twice and zero
// occurrences of `events.log`, `$POGO_HOME` or `pogo events list`: doctor wrote
// to the durable log every time it restarted an agent and had no route back to
// what it had written. That is not cosmetic — measured over 6h on the reporting
// host, pogod's stdout log held 0 occurrences of server_mode_boot /
// agent_stopped / wedge_watch_pending / work_item_stranded_push while the event
// log held 233, so the log doctor WAS pointed at cannot answer a lifecycle
// question at all.
//
// The reporter's own patch is pinned here as the wrong fix. Re-deriving the path
// in shell cannot reproduce config.PogoHome(), which normalizes POGO_HOME ==
// $HOME to $HOME/.pogo; on such a host `${POGO_HOME:-$HOME/.pogo}/events.log`
// names a different file that may exist and be stale, so the grep returns a
// well-formed wrong answer. `pogo events list` resolves the path via
// events.LogPath() and is the only reader that cannot get it wrong.
func TestPromptsThatEmitEventsAreRoutedBackToReadThem(t *testing.T) {
	for _, path := range []string{"prompts/crew/doctor.md", "prompts/mayor.md"} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)
		if !strings.Contains(body, "pogo events list") {
			t.Errorf("%s: never reads the event log. Route it at `pogo events list --since=... --type=...`, which resolves the path itself — an agent that emits lifecycle events and cannot read them back has no memory across sessions, and pogod's stdout log carries none of them (mg-c18d)", path)
		}
		// The shell re-derivation, refusable only where it would be RUN. An
		// earlier form of this check asked that any prose mentioning
		// POGO_HOME also mention config.PogoHome() — which this very fix
		// permanently satisfies, so it could never fire again while the
		// snippet it exists to reject could be pasted back in as a live
		// command. Scope it to runnable lines instead: the defect is a shell
		// expression, not a word.
		for _, cmd := range runnableLines(body) {
			if strings.Contains(cmd, "POGO_HOME") {
				t.Errorf("%s: runnable line re-derives a pogo path from POGO_HOME: %q. Shell cannot reproduce config.PogoHome(), which normalizes POGO_HOME == $HOME to $HOME/.pogo — the expression then names a DIFFERENT file that may exist and be stale, so the grep returns a well-formed wrong answer. Ask the CLI (mg-c18d, drellem2/pogo#145)", path, cmd)
			}
		}
	}

	doctor, err := defaultPrompts.ReadFile("prompts/crew/doctor.md")
	if err != nil {
		t.Fatalf("read doctor.md: %v", err)
	}
	body := string(doctor)
	// The INVOCATION, not the substring. Checking the body for
	// "--type=stall_restart" is satisfied by the `pogo events emit` line whose
	// read-back this is meant to require, so the whole block could be deleted
	// with the suite still green — which is how it was found.
	var readsBackRestarts bool
	for _, cmd := range runnableLines(body) {
		if strings.HasPrefix(cmd, "pogo events list") && strings.Contains(cmd, "--type=stall_restart") {
			readsBackRestarts = true
		}
	}
	if strings.Contains(body, "pogo events emit --type=stall_restart") && !readsBackRestarts {
		t.Error("doctor.md: emits stall_restart but never reads it back — no `pogo events list ... --type=stall_restart` line. A second restart of the same target inside a day is a finding, doctor is a fresh process on every wake, and that reading exists nowhere else (mg-c18d)")
	}
	// --type and --agent are exact matches (internal/events/reader.go
	// Filter.Match), so `--type=wedge_watch_` returns a clean empty that reads
	// like health. A prompt that hands an agent the flag must say so.
	if !strings.Contains(body, "EXACT") && !strings.Contains(body, "exact match") {
		t.Error("doctor.md: routes at `pogo events list` without saying --type/--agent are exact matches — a prefix like wedge_watch_ returns an empty result indistinguishable from a healthy fleet (mg-c18d)")
	}
}

// The roadmap-regeneration inputs must be invocations the CLI accepts (mg-d8ea).
//
// pm-template.md's "Regenerate roadmap.md each sweep" block is the shared role
// definition for EVERY PM — per-product config only supplies repos and tags —
// and it feeds the roadmap's Trajectory and Recently-shipped sections. Two of
// the four commands in it were refused by the CLI outright:
//
//	mg spend --by item --tag=<x> --since 7d --json   # exit 2: unknown flag: --tag
//	mg list --tag=<x> --status=closed --since 7d     # exit 1 / exit 2
//
// `mg spend` has no `--tag` flag at all; the one-tag-with-item-breakdown view
// is a SELECTOR on --by (`--by tag:<x>`), which is why a flag-shaped guess
// fails. `mg list` has neither a `--since` nor a `closed` status — the closed
// status is `done`, and there is no closed-at field, so the 7-day window has
// to be applied client-side.
//
// What makes this worth pinning rather than fixing once: the failure mode that
// actually occurred was the silent one. roadmap.md@7d07714 reported throughput
// ("28 merges, one release, five polecats still working") and carried no token
// totals and no tag-level bottleneck figures — the two things the skeleton at
// the bottom of this same section specifies. The section was produced without
// the per-item data and said nothing about the omission, and it read as an
// editorial choice because the prose that filled the space was good. Auditing
// this by reading roadmaps would conclude the section was fine.
//
// This is the third shipped prompt in one night instructing an invocation the
// CLI rejects (mg-159a: `--template` omitted where the daemon 409s; mg-4bb9:
// `mg edit` has no append subcommand). All three were found by someone running
// the command rather than reading the prompt. This test is the narrow control
// for one of them; the general one — extracting fenced `mg …` invocations from
// internal/agent/prompts/** and asserting each parses against the current CLI —
// is not filed and belongs to whoever owns prompt tooling.
func TestPMTemplateRoadmapInputsAreAcceptedInvocations(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/pm/pm-template.md")
	if err != nil {
		t.Fatalf("read pm-template.md: %v", err)
	}
	body := string(data)

	for _, want := range []string{
		// The two spend views, in the accepted form. Both are wanted: the
		// bare --by tag places the product against its siblings, --by tag:<x>
		// says which items inside it spent the budget.
		"mg spend --by tag            --since 7d --json",
		"mg spend --by tag:<your-tag> --since 7d --json",
		// Why the wrong shape is reachable from memory: it looks like a
		// filter flag, and it is a selector on --by.
		"selector on `--by`, not a filter flag",
		"There is no `--tag` flag on `mg spend` at all",
		"unknown flag: --tag",
		// The closed-work read, and both halves of what was wrong with it.
		// It reads `--archived` rather than `--status=done` since mg-e52c —
		// see TestPMTemplateShippedQueryCoversArchived for why that is the
		// whole population and not a refinement.
		"mg list --tag=<your-tag> --archived --json",
		"has no `--since`, and the closed status is `done` OR `archived`",
		// The client-side window, with the proxy named honestly rather than
		// presented as a closed-at timestamp.
		".mtime[:10] >= $cutoff",
		"`mtime` is normally the close, but it moves if anyone edits the item afterwards",
		// The instruction that closes the silent-degradation path. A PM that
		// hits a refusal must say so in the section, not paper over it.
		"do not improvise an invocation and do not drop the section silently",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pm-template.md: missing roadmap-input guidance %q (mg-d8ea)", want)
		}
	}

	// The regressions themselves — scoped to the COMMANDS in the fenced block,
	// not the whole document and not the fence's comments. Correct text has to
	// QUOTE each refused invocation in order to explain why it is refused, and
	// it does so at both levels: the prose beneath the fence says
	// "`--status=closed` exits 1", and mg-21b1's comment inside the fence says
	// "`--by item --tag=…` exits non-zero". A substring check against either
	// scores the correction as the defect — the same trap mg-4bb9 hit and
	// solved by asserting against the assertion form.
	//
	// The discriminator here is structural rather than phrasal, because
	// prescription and quotation live in syntactically different places: a
	// command a PM is told to RUN is a non-comment line inside the ```bash
	// fence. Everything else — prose, and `#` lines within the fence — is
	// commentary about commands. This is the same line `pogo check-prompts`
	// draws when it extracts invocations, which is why that gate and this test
	// agree on the fixed block instead of fighting over it.
	inputs := roadmapInputCommands(t, body)
	for _, bad := range []struct{ frag, why string }{
		{"--by item", "`mg spend --by item` cannot be narrowed to one tag; the per-item view within a tag is the `--by tag:<x>` selector"},
		{"--tag=<your-tag> --since", "`mg spend` has no --tag flag at all (exit 2: unknown flag: --tag)"},
		{"--status=closed", "`mg list` has no `closed` status; it is `done` (exit 1: invalid status)"},
	} {
		if strings.Contains(inputs, bad.frag) {
			t.Errorf("pm-template.md: roadmap input block runs a refused invocation containing %q — %s (mg-d8ea)", bad.frag, bad.why)
		}
	}

	// `mg list --since` in any spacing, on any line of the block. The flag does
	// not exist on that command (exit 2), and the 7-day window is the caller's
	// job — which is why the block must reach for `date`/`jq` instead.
	if regexp.MustCompile(`mg list[^\n]*--since`).MatchString(inputs) {
		t.Error("pm-template.md: roadmap input block passes --since to `mg list`, which has no such flag — window client-side on mtime (mg-d8ea)")
	}
	if !strings.Contains(inputs, "jq -c --arg cutoff") {
		t.Error("pm-template.md: roadmap input block no longer windows recently-shipped client-side; `mg list` cannot do it server-side (mg-d8ea)")
	}
}

// "Recently shipped" read `--status=done` and returned ZERO for every PM
// (mg-e52c).
//
// Measured 2026-08-19, same 7-day window, same jq cutoff:
//
//	tag riemann:  --status=done -> 0    done+archived -> 41
//	tag pogo:     --status=done -> 0    done+archived -> 125
//
// Zero, not a partial miss, and zero for every PM — which is the part that
// makes this a construction defect rather than a flake. The lifecycle is: the
// refinery mails the coordinator, pogod closes the item, the coordinator
// archives it. `done` is therefore a state an item occupies for the MINUTES
// between those two steps, so the probability that a twice-daily sweep's
// 7-day window catches one mid-transition is negligible.
//
// Two consequences worth pinning, because both are reachable by someone
// "fixing" this again from first principles:
//
//  1. Slowing the archiver would MASK this, not fix it. The close and the
//     archive are separate steps under any archiving cadence, so a 7-day
//     window over `done` alone is near-empty even if archiving ran daily.
//     That is why the template must name the coordinator's file as the
//     coupled one rather than treat the emptiness as a timing accident.
//  2. `--archived` alone is not the fix either. It ADDS archived rows to the
//     default active+done listing, so without the status filter every
//     `available` item with a recent mtime is reported as shipped — a wrong
//     answer in the same section, in the opposite direction.
//
// The failure mode is why this is pinned rather than patched once: an empty
// "Recently shipped" renders as a well-formed section stating, in the
// affirmative, that nothing shipped. It is indistinguishable from a stalled
// product and needs no explanation to be believed. On the day it was caught,
// riemann had shipped four items overnight.
func TestPMTemplateShippedQueryCoversArchived(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/pm/pm-template.md")
	if err != nil {
		t.Fatalf("read pm-template.md: %v", err)
	}
	body := string(data)

	// The regression, scoped to the COMMANDS — the prose has to quote
	// `--status=done` in order to explain why it is wrong, and a whole-document
	// substring check would score that correction as the defect. Same
	// discriminator, and same helper, as mg-d8ea's block above.
	inputs := roadmapInputCommands(t, body)
	if regexp.MustCompile(`mg list[^\n]*--status=done`).MatchString(inputs) {
		t.Error("pm-template.md: the roadmap input block reads shipped work with `--status=done`, which returns 0 for every PM — completed items are archived within minutes (mg-e52c)")
	}
	if !strings.Contains(inputs, "--archived") {
		t.Error("pm-template.md: the roadmap input block no longer passes --archived; without it the shipped listing cannot see the population it is counting (mg-e52c)")
	}
	// --archived without the status filter over-reports instead of
	// under-reporting: the default listing it adds to is active items + done.
	if !strings.Contains(inputs, `.status=="done" or .status=="archived"`) {
		t.Error("pm-template.md: the roadmap input block passes --archived without filtering status to done-or-archived — open items with a recent mtime would be reported as shipped (mg-e52c)")
	}

	for _, want := range []struct{ frag, why string }{
		// Acceptance criterion 2: the caveat sits next to the query, because
		// it changes what the section MEANS. mtime on an archived item is the
		// archive, which trails the close by the coordinator's poll interval.
		{"for an archived item mtime is the ARCHIVE, not the close",
			"the mtime-is-archive-time caveat must sit with the query itself"},
		{"fine for a 7-day bucket and would not be fine for anything finer",
			"the caveat has to bound where the proxy stops being good enough, or it reads as pedantry and gets dropped"},
		// The coupling. Fixing either file alone leaves the dependency
		// invisible to whoever edits the other next.
		// The filename is literal on purpose: the coordinator's NAME is
		// configurable and its prompt FILE is frozen at mayor.md (mg-04ce), so
		// `{{.Coordinator}}.md` would point the next editor at a path that does
		// not exist the moment the name changes — a pointer that misdirects
		// silently, which is the same failure shape this whole fix is about.
		{"The coupling is with `mayor.md`",
			"the query must name the file whose archiving step empties `done`, so the next editor cannot re-break this unknowingly"},
		{"NOT `{{.Coordinator}}.md`",
			"the literal filename needs its reason attached, or a later pass placeholder-ises it and breaks the pointer"},
		{"do not ask for the archiver to be slowed",
			"the near-miss repair — slow the archiver — masks the defect and has to be refused explicitly"},
		// Generalise: this is wrong for ANY completion question, not just the
		// roadmap's.
		{`ask it of ` + "`done` + `archived`",
			"the correction has to generalise past this one query, or the next completion query a PM writes repeats it"},
		// The second, smaller thing found in the same pass.
		{"never on the `HH:MM` part",
			"sorting shipped rows on the clock time alone conflates days and silently drops today's"},
		// The baseline gather is the OTHER place a PM reads closed work, and
		// its default listing hides archived entirely.
		{"This listing is NOT a read of what recently closed",
			"the sweep's baseline listing hides archived items, so it cannot answer what shipped"},
	} {
		if !strings.Contains(body, want.frag) {
			t.Errorf("pm-template.md: missing %q — %s (mg-e52c)", want.frag, want.why)
		}
	}
}

// roadmapInputCommands returns the non-comment lines of the first ```bash fence
// inside pm-template.md's "Regenerate roadmap.md each sweep" section — the
// commands a PM is instructed to RUN, with the `#` lines that merely discuss
// commands stripped out.
//
// Both exclusions are load-bearing. Dropping the prose keeps the paragraph that
// explains a refusal from reading as the refusal; dropping in-fence comments
// does the same for mg-21b1's note naming `--by item --tag=…` as non-zero,
// three lines above the corrected invocation.
//
// It fails the test rather than returning empty if the section, the fence, or
// the expected commands cannot be found: an absence assertion that passes
// because it was handed an empty string is worse than no assertion, since it
// reports the prompt clean having examined nothing.
func roadmapInputCommands(t *testing.T, body string) string {
	t.Helper()

	const heading = "### Regenerate roadmap.md each sweep"
	start := strings.Index(body, heading)
	if start < 0 {
		t.Fatalf("pm-template.md: section %q not found — the roadmap-input assertions examined nothing (mg-d8ea)", heading)
	}
	m := regexp.MustCompile("(?s)```bash\n(.*?)\n```").FindStringSubmatch(body[start:])
	if m == nil {
		t.Fatalf("pm-template.md: no ```bash fence under %q — the roadmap-input assertions examined nothing (mg-d8ea)", heading)
	}

	var cmds []string
	for _, line := range strings.Split(m[1], "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			cmds = append(cmds, line)
		}
	}
	out := strings.Join(cmds, "\n")
	if !strings.Contains(out, "mg spend") || !strings.Contains(out, "mg list") {
		t.Fatalf("pm-template.md: the fence under %q is not the input block (no mg spend / mg list command lines):\n%s", heading, m[1])
	}
	return out
}

// patternKills returns the commands in a prompt that kill by a pattern: a
// `pkill` or `killall` with an operand, or `pgrep` / `ps | grep` output that
// reaches `kill` through a pipe, a substitution or a variable (mg-4d242).
//
// It reads code only: fenced blocks, inline code spans, and bare lines that open
// with a pkill command. Prose that names the tools passes, and so does a bare
// `pkill -f`, which has no operand and cannot be run; that is how a prompt
// forbids it. A complete command is reported even inside a prohibition, because
// an agent can copy it from there.
func patternKills(body string) []string {
	var found []string
	for _, unit := range promptCodeUnits(body) {
		// Variables that hold matcher output, within this one unit.
		tainted := map[string]bool{}
		for _, line := range unit {
			if patternKillCmd.MatchString(line) || matcherPipedToKill.MatchString(line) ||
				matcherInsideKill.MatchString(line) {
				found = append(found, line)
				continue
			}
			// Assignments first: `for p in $(pgrep x); do kill $p; done` taints
			// and kills on one line.
			for _, m := range matcherIntoVar.FindAllStringSubmatch(line, -1) {
				tainted[m[1]+m[2]] = true
			}
			for _, k := range killArgs.FindAllStringSubmatch(line, -1) {
				for _, v := range shellVarRef.FindAllStringSubmatch(k[1], -1) {
					if tainted[v[1]] {
						found = append(found, line)
					}
				}
			}
		}
	}
	return found
}

const processMatcher = `(?:\bpgrep\b|\bps\b[^|;&]*\|\s*[ef]?grep\b)`

var (
	patternKillCmd     = regexp.MustCompile(`\b(?:pkill|killall)(?:\s+-\S+)*\s+[^\s\-|;&)#]`)
	matcherPipedToKill = regexp.MustCompile(processMatcher + `.*\|.*\bkill\b`)
	matcherInsideKill  = regexp.MustCompile("\\bkill\\b[^;&|]*(?:\\$\\(|`)[^)`]*" + processMatcher)
	matcherIntoVar     = regexp.MustCompile("(?:\\b(\\w+)=\\(?|\\bfor\\s+(\\w+)\\s+in\\s+)\"?(?:\\$\\(|`)[^)`]*" + processMatcher)
	killArgs           = regexp.MustCompile(`\bkill\b([^;&|]*)`)
	shellVarRef        = regexp.MustCompile(`\$\{?(\w+)`)
	barePkillLine      = regexp.MustCompile(`^\s*(?:\$ )?(?:sudo )?(?:pkill|killall)\s+-`)
	shellComment       = regexp.MustCompile(`(^|\s)#.*$`)
)

// promptCodeUnits splits a prompt's code into units a reader would run together:
// one per fenced block, and one per paragraph for its inline spans. Each unit is
// a list of logical lines, with comments removed and continuations joined.
func promptCodeUnits(body string) [][]string {
	var units [][]string
	var fence string // the opening marker while inside a fenced block
	var code, para []string

	flushPara := func() {
		var spans []string
		for _, l := range para {
			if barePkillLine.MatchString(l) {
				spans = append(spans, l)
			}
		}
		spans = append(spans, inlineCodeSpans(strings.Join(para, " "))...)
		if len(spans) > 0 {
			units = append(units, spans)
		}
		para = nil
	}
	flushCode := func() {
		var lines []string
		joined := ""
		for _, l := range code {
			l = strings.TrimSpace(shellComment.ReplaceAllString(l, ""))
			joined = strings.TrimSpace(joined + " " + strings.TrimSuffix(l, `\`))
			if strings.HasSuffix(l, `\`) || strings.HasSuffix(l, "|") {
				continue
			}
			lines, joined = append(lines, joined), ""
		}
		units = append(units, append(lines, joined))
		code = nil
	}

	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		marker := ""
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
		}
		switch {
		case fence != "" && strings.HasPrefix(marker, fence) && marker == trimmed:
			fence = ""
			flushCode()
		case fence != "":
			code = append(code, line)
		case marker != "":
			flushPara()
			fence = marker
		case trimmed == "":
			flushPara()
		default:
			para = append(para, line)
		}
	}
	flushPara()
	flushCode()
	return units
}

// inlineCodeSpans returns the code spans of one paragraph. A span closes at a
// run of backticks as long as the one that opened it.
func inlineCodeSpans(text string) []string {
	runs := regexp.MustCompile("`+").FindAllStringIndex(text, -1)
	var spans []string
	for i := 0; i < len(runs); i++ {
		for j := i + 1; j < len(runs); j++ {
			if runs[j][1]-runs[j][0] == runs[i][1]-runs[i][0] {
				spans = append(spans, text[runs[i][1]:runs[j][0]])
				i = j
				break
			}
		}
	}
	return spans
}

// TestShippedPromptsNeverKillByPattern sweeps every shipped prompt, not only the
// eight that carry the rule: the next prompt to teach a pattern kill will not be
// one of those.
//
// History: the prompts used to allow a pattern anchored to a path. mayor.md and
// crew/doctor.md first named a stale binary, so the kill matched nothing and
// read as success (mg-ce2c). The replacement read the program path of a live pid
// and ran pkill on it, which stops every process running that program.
func TestShippedPromptsNeverKillByPattern(t *testing.T) {
	swept := 0
	if err := fs.WalkDir(defaultPrompts, "prompts", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			return err
		}
		swept++
		for _, cmd := range patternKills(string(data)) {
			t.Errorf("%s: teaches a kill by pattern, which can stop another agent's processes; kill a noted PID instead (mg-4d242): %s", path, cmd)
		}
		// A stale build that still exists, so `ls` confirms it while the
		// daemon runs from elsewhere (mg-ce2c).
		if strings.Contains(string(data), "/usr/local/bin/pogod") {
			t.Errorf("%s: names /usr/local/bin/pogod, which is not the running daemon (mg-ce2c)", path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk prompts: %v", err)
	}
	if swept == 0 {
		t.Fatal("no shipped prompts found; the sweep passed vacuously")
	}
}

// TestPatternKillsDetector is the control for the sweep above: it must fire on
// the text the prompts used to ship, and stay quiet on text that forbids it.
func TestPatternKillsDetector(t *testing.T) {
	fenced := func(s string) string { return "- text:\n  ```bash\n  " + s + "\n  ```\n" }
	for name, body := range map[string]string{
		"old template text":     "Kill by PID (`kill \"$PID\"`), or anchor the pattern to a path inside your own worktree: `pkill -f \"^{{.WorktreeDir}}/bin/pogod\"`.",
		"old mayor/doctor text": fenced("BIN=$(ps -o comm= -p \"$PID\")\n  if [ -n \"$BIN\" ]; then\n    pkill -f \"^$BIN\" || echo \"matched nothing\"\n  fi"),
		"pkill without flags":   fenced("pkill pogod"),
		"killall":               fenced("killall -9 node"),
		"bare line":             "Run this:\n\n    pkill -f \"^/x/bin/y\"\n",
		"span across a wrap":    "run `pkill -f\n\"^/x/bin/y\"` now",
		"pgrep piped":           fenced("pgrep -f x | xargs kill"),
		"pgrep piped, wrapped":  fenced("pgrep -f x |\n    xargs kill -9"),
		"pgrep substituted":     "`kill $(pgrep -f x)`",
		"backtick substitution": fenced("kill `pgrep -f x`"),
		"ps grep piped":         fenced("ps aux | grep x | awk '{print $2}' | xargs kill"),
		"ps grep substituted":   fenced("kill -9 $(ps aux | grep x | awk '{print $2}')"),
		"through a variable":    fenced("PID=\"$(pgrep -f x | head -1)\"\n  [ -n \"$PID\" ] && kill \"$PID\""),
		"through a loop":        fenced("for p in $(pgrep -f x); do kill \"$p\"; done"),
	} {
		if len(patternKills(body)) == 0 {
			t.Errorf("%s: not detected:\n%s", name, body)
		}
	}
	for name, body := range map[string]string{
		"the rule":               "No `pkill`, and no `pgrep` or `ps | grep` whose output goes to `kill`.",
		"forbids pkill -f":       "**Never run `pkill -f`.** `pkill -f` matches every process on the machine.",
		"prose":                  "pkill matches processes you did not start, so never pkill anything.",
		"comment in a fence":     fenced("kill \"$PID\"   # never pkill -f x"),
		"kill by noted pid":      fenced("[ \"$(ps -o lstart= -p \"$PID\")\" = \"$(cat \"$NOTE\")\" ] && kill \"$PID\""),
		"trapped cleanup":        "`jobs -p | xargs kill` kills nothing; use `trap 'kill \"${PIDS[@]}\"' EXIT`",
		"pgrep that only reads":  fenced("PID=\"$(pgrep -ax pogod | head -1)\"\n  ps eww \"$PID\""),
		"separate blocks differ": fenced("PID=$(pgrep x)\n  ps \"$PID\"") + "\n" + fenced("PID=$!\n  kill \"$PID\""),
	} {
		if got := patternKills(body); len(got) != 0 {
			t.Errorf("%s: false alarm on %q", name, got)
		}
	}
}

// TestShippedPromptsWarnPgrepIsNotALivenessInstrument guards mg-cbee's hazard in
// every prompt that drives a shell.
//
// THE MECHANISM, measured 2026-08-20 from a worker shell and reproducible on any
// macOS box: `pgrep`/`pkill` exclude the calling process and every one of its
// ancestors unless passed `-a` (`man pgrep`), and pogod is the ancestor of every
// agent it spawns. `pgrep -x pogod`, `pgrep -f pogod` and bare `pgrep pogod` all
// returned empty at exit 1 while `lsof -iTCP:10000 -sTCP:LISTEN` showed pogod
// serving; `pgrep -ax pogod` returned the pid. It is not a `-x` versus `-f`
// matter — the process is filtered out before the pattern is applied. Same for
// the caller's own shell, for `claude`, and for `launchd`, which no caller
// anywhere on the machine can ever see.
//
// THE HARM IS NOT THE EMPTY RESULT. An empty command substitution takes the
// argument off the command wrapped around it: `ps eww $(pgrep -x pogod)` becomes
// bare `ps eww`, which describes the CALLER's own processes with their
// environments attached and exits 0. An architect polecat read its own harness's
// `POGO_HOME` back out of that during a deploy verification and nearly filed a
// confident, well-evidenced, entirely false finding that the live daemon was
// misconfigured into a temp dir — on the night pogod's `POGO_HOME` was
// independently confirmed correct.
//
// WHY IT IS PINNED IN THE POLECAT TEMPLATES SPECIFICALLY. The ancestor exclusion
// was measured once before, under mg-ce2c, and written into mayor.md and
// crew/doctor.md — inside the unanchored-`pkill` bullet, framed as a reason a
// KILL will not land. The agent that hit this was a polecat, and it was reading,
// not killing. Neither prompt that knew was in front of it. Two agents already
// carried the trap in private memory; a fact in an agent's memory is not in the
// corpus, which is why it kept being rediscovered at the cost of nearly-filed
// false findings.
//
// BOTH HALVES are pinned, deliberately. A prompt that keeps only the "pgrep
// misses pogod" half teaches the reader to reach for `-a` and leaves the
// substitution armed against every OTHER pattern they write; a prompt that keeps
// only the substitution half leaves them reading an empty `pgrep` as a dead
// daemon. The replacement instrument is pinned too, because a bare prohibition
// with nothing to do instead gets ignored under time pressure — the same lesson
// the kill rule above is written from.
//
// A THIRD CLAUSE — THE SIBLINGS — IS PINNED AS OF mg-fb1c, and it is the half
// that explains why the two above were not enough. The ancestor mechanism was
// already shipped verbatim in mayor.md and in a crew memory note on the night
// mg-cbee happened, and mg-cbee happened anyway; mg-cbee itself was archived
// still asking why pgrep missed pogod at all. The reason a true, shipped, read
// rule loses is that pgrep's SIBLINGS stay visible. Re-measured 2026-09-08 from
// a polecat shell: `pgrep -f claude` returned 7 of pogod's 8 `claude` children
// and omitted exactly one — the caller's own parent — while `pgrep -ax pogod`
// returned the daemon's pid at the same instant `pgrep -x pogod` returned empty.
// Same binary, same argv shape, same user, same pattern; ancestry is the only
// difference. So the instrument passes its own smoke test on plausible non-empty
// output nearly every time it is used, and the single case it answers wrongly is
// the case under test. Nothing trains the reader to distrust it, which is why
// "ancestors are excluded" is a fact a careful reader can hold and still be
// surprised by. The failure is structural, not intermittent: "it worked when I
// checked" is guaranteed and worthless.
func TestShippedPromptsWarnPgrepIsNotALivenessInstrument(t *testing.T) {
	names := []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-triage.md",
		"prompts/templates/polecat-review.md",
		"prompts/templates/polecat-architect.md",
		"prompts/mayor.md",
		"prompts/crew/doctor.md",
		"prompts/pm/pm-template.md",
	}
	for _, name := range names {
		data, err := defaultPrompts.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		body := string(data)
		for _, want := range []string{
			// Half one: the mechanism, and that it is documented rather than a
			// property of this box, so the reader does not go looking for a
			// pogod bug that is not there.
			"and every one of its ancestors",
			"`man pgrep`",
			// The reading that must not be made.
			"is not evidence that pogod is down",
			// Half two: the construction, in the exact form that cost a night.
			"ps eww $(pgrep -x pogod)",
			// Not "exits 0" — several of these prompts already contain that
			// phrase for unrelated reasons, so it would pass on a prompt that
			// had lost the paragraph entirely (checked: it did).
			"loses its only argument",
			// The replacement, without which the rule gets ignored.
			"pogo server status",
			`[ -n "$PID" ]`,
			`pgrep -ax pogod`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing pgrep-liveness guidance %q (mg-cbee)", name, want)
			}
		}
		// Half three, pinned separately so its failure names its own ticket:
		// the siblings clause is what makes halves one and two stick. Two
		// strings — the claim, and the reason it matters — so a prompt cannot
		// keep the word and drop the mechanism it names.
		for _, want := range []string{
			"SIBLINGS stay visible",
			"passes its own smoke test",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing the pgrep SIBLINGS clause %q; without it the prompt states the ancestor rule and leaves the reader with no reason to distrust an instrument that answers plausibly every other time — which is the configuration mg-cbee was already shipped into (mg-fb1c)", name, want)
			}
		}
	}

	// The rule applied to the whole corpus, not just the eight prompts above: any
	// prompt that shows a `$(pgrep ...)` capture must ship the empty-guard with
	// it. Unguarded, the substitution vanishes and the surrounding command
	// answers a different question at exit 0 — which is the entire ticket. It is
	// a sweep because the next prompt to grow one of these will not be one of
	// the eight.
	var entries []string
	if err := fs.WalkDir(defaultPrompts, "prompts", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			entries = append(entries, path)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk prompts: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no shipped prompts found; the sweep below would pass vacuously")
	}
	displayLabelPrompts := 0
	for _, path := range entries {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)
		if strings.Contains(body, "$(pgrep") && !strings.Contains(body, `[ -n "$PID" ]`) {
			t.Errorf("%s: shows a $(pgrep ...) capture with no `[ -n \"$PID\" ]` guard beside it; an empty match silently removes the argument and the wrapping command answers a different question at exit 0 (mg-cbee)", path)
		}
		// mg-2646: a prompt may not ship the mg-710c display-label line ALONE.
		// That line says nothing sets `pogo-crew-<name>`/`pogo-cat-<name>` on any
		// process, so a pgrep for it matches nothing against a healthy agent —
		// true, and a DIFFERENT defect with the same symptom. A reader holding
		// only it has been taught that an empty pgrep is a naming artifact, which
		// is the wrong lesson to carry into an ancestry failure, where the empty
		// result means the process was filtered out before the pattern was
		// applied and the agent may be entirely fine or entirely gone. That
		// configuration was not hypothetical: pm-template.md carried the
		// display-label line and not the ancestry rule, and mg-fb1c's original
		// measurement was taken from pm-pogo, which is a pm-template stub. Every
		// pm-* crew agent is such a stub, so the gap was fleet-wide across the
		// tier that does the most independent diagnosis. Keyed on the
		// display-label line rather than on a file list, because the next prompt
		// to grow one will not be one of the nine that carry it today.
		//
		// Keyed on the ticket id OR the phrasing, because either alone is an
		// instrument that goes quiet without saying so: a prompt that reworded
		// the sentence and dropped the citation would sail past a ticket-id key,
		// and the count check below is what makes that silence audible rather
		// than a vacuous pass.
		if strings.Contains(body, "mg-710c") || strings.Contains(body, "**display label**") {
			displayLabelPrompts++
			for _, want := range []string{
				"and every one of its ancestors",
				"is not evidence that pogod is down",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s: carries the mg-710c display-label line but not %q; half the story teaches the reader that an empty pgrep is a naming artifact, and they carry that reading into an ancestry failure where it is wrong (mg-2646)", path, want)
				}
			}
		}
	}
	if displayLabelPrompts < len(names) {
		t.Errorf("the display-label sweep matched %d prompts but %d are pinned by name above and every one of them carries that line today; the key has drifted and the sweep is now passing over prompts it no longer reads (mg-2646)", displayLabelPrompts, len(names))
	}
}

// THE EVIDENCE DISCIPLINE — one section in the two templates whose worker
// verdicts on work someone else did (mg-0d85, folding mg-04c3 and mg-c742 in
// with two additions). Four habits, one idea: a claim about your own work is
// worth what it cost to make.
//
// 1. PREDICT BEFORE THE RUN (mg-04c3). mg-218d ran sixteen mutations against a
// documentation control with each row's exit code predicted before the run;
// sixteen of sixteen matched, so no row was a post-hoc expectation. That is the
// missing half of "a control must be able to fail" — a positive control proves
// the instrument can speak, and a prediction made first cannot be fitted to the
// result afterwards. The failure mode is not fraud but a test set quietly drawn
// around the answer its author already had, invisible afterwards because every
// row passes and the write-up reads as thorough.
//
// 2. MAKE THE CONTROL FAIL, THEN TRY TO DISARM IT. The second half is the
// addition: mg-16eb fired its control, regenerated both baseline tables with the
// instrument's own --emit-baseline, spliced them back verbatim, and fired the
// control again — exit 1 before, exit 1 after. That answers "is this guard
// defeated by a legitimate refresh?", the question that retires guards quietly
// when nobody asks it: a guard a sanctioned regeneration disarms passes every
// test it has and protects nothing thereafter, and the disarming looks like
// maintenance.
//
// 3. MEASURE EVERY "do not X" (mg-c742). An instruction reliably produces the
// SENTENCE about the risk, not the avoidance of it — the more precisely a brief
// names a failure mode, the more precisely a deliverable can assert it was
// avoided, with no more evidence behind the assertion. mg-a893's acceptance said
// in terms "do not over-correct"; its commit asserts "AND NOT OVER-CORRECTED",
// sitting next to the over-correction mg-c6bc then found. The author did not
// volunteer that cover; the instruction supplied the words.
//
// 4. WEIGH A SELF-ACCUSATION, DISCOUNT A COMPLIANCE CLAIM. The asymmetry is why
// this is not symmetric advice: a compliance claim is free to produce and
// satisfies whoever asked for not-X, while an admission of X invites scrutiny of
// the admitter's own work, so nobody makes it unless it happened. An auditor
// recording that its own reproduce16eb.py printed "0 figures ... unreproduced"
// unconditionally — on a run where one of seven had not reproduced — was the day
// that made the point. Hence: look where the self-assessment does NOT point
// (mg-7d75 pre-filed an attack naming two sections, neither over the line, and
// the one broken claim was the row its list omitted), and ask for near-misses
// rather than compliance.
//
// 5. MEASURE THE HELD-CONSTANT CAUSE IN EVERY CELL (mg-622f, corrected by
// mg-1023). The first four make a CLAIM falsifiable before you look; this one
// makes an ATTRIBUTION falsifiable, and the failure it prevents — a true
// observation credited to the wrong cause — is one no amount of care in measuring
// the observation will catch.
//
// The worked instance is CAUTIONARY, and it is the reason the rule reads
// "MEASURE" rather than "hold constant". mg-622f shipped this bullet teaching
// mg-db09's TL_n(β) column as a model of control design: β = 3, 2, 1, 0, the
// branching graph asserted to be the same multiplicity-free graph at every β, 132
// path pairs at n=6 at every β, and the conclusion then holding at two values and
// not the other two. mg-2060 had already refuted it. Measuring the branching graph
// under the definition mg-db09 itself quotes — vertices the irreducibles, edges
// the restriction multiplicities — the vertex set DIFFERS across the column
// (1,1,2,2,3,3 irreducibles at n=1..6 for β=0 against 1,2,2,3,3,4 for β=3) and
// multiplicities reach 2 ([L(4,1):L(3,0)] = 2 and [L(6,2):L(5,1)] = 2 at β=1,
// three more at β=0). Multiplicity-freeness varied down the column in exact step
// with semisimplicity — precisely what the design needed it not to do.
//
// The 132 path pairs DID match at every β, which is what made the column look
// controlled. That is the sharp half of the rule: a single matching statistic is
// not the invariant, and matching one number is not holding the object fixed. An
// asserted invariant is not a control either — hence the measurement has to be
// taken in every cell and REPORTED, not arranged and described.
//
// Why the templates rather than a brief: the same argument as mg-2530. A rule in
// one author's brief is bypassed by whoever is moving fastest — and a "do not X"
// is worse than bypassed, it is *answered*. The templates are the one place every
// worker of that kind passes.
func TestQAAndReviewTemplatesCarryTheEvidenceDiscipline(t *testing.T) {
	// Every literal below is written IDENTICALLY in the two files on purpose:
	// mg-04c3's own first run caught a defect in itself because the two
	// templates opened a shared clause differently, so a shared assertion
	// silently checked only one of them.
	for _, path := range []string{
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-review.md",
	} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		body := string(data)

		for _, want := range []string{
			// The five are one section, and the section says what it is for.
			"Evidence discipline — five habits, one idea",

			// 1. Predict, then run, then record both. The exit code is named
			// specifically: "what do you expect" invites a mood, "pass or
			// fail, and the exit code" invites a record.
			"Predict the outcome before the run",
			"pass or fail, and the exit code if there is one",
			// The verdict on a mismatch — otherwise the reader silently
			// corrects the prediction and the discipline evaporates.
			"A mismatch is a finding about the instrument",
			// Why the ORDER is the whole mechanism.
			"cannot be fitted to the result afterwards",

			// 2. A control must be exhibited failing. Matched on the tail the
			// two templates share — they open the clause differently ("the
			// deliverable is" / "the PR's claim is"), and asserting either
			// literal silently checks only one of the two files.
			`now catches X", exhibit the failing case`,
			// The half that "prove it can fire" was missing. Three checks in
			// one evening PASSED the fire test while being blind to the defect
			// they guarded: a figure gate that passes when the figure a reader
			// reads is wrong, because it is a presence test and the correction
			// prints the value twice (mg-8a5c); a repair's own "43 rows, 0
			// label change(s)", which HOLDS on an artifact where every row
			// reads [FAIL], because it measures label stability rather than
			// correctness (mg-d0e2); and per-section checkers all green while
			// a quotation is struck in section 4 and asserted live in section
			// 0 (mg-7dd3). Every one of them could be made to fire. Each
			// measures a property INVARIANT under the failure it guards, so
			// firing proves nothing about that failure — hence the second
			// half: name the change under which the ANSWER would move.
			"name the change under which",
			"answer would DIFFER",
			"a property invariant under the failure it guards cannot catch that failure",
			"however loudly it fires",
			// mg-7dd3's half, which invariance alone does not cover: a
			// per-section checker cannot see a cross-section strike BY
			// CONSTRUCTION. The remedy is the check's scope; a second checker
			// at the same scope is the same blindness twice.
			"a check scoped narrower than the defect cannot see it by construction",
			"widen the check, do not add another at the same scope",
			// The recovery demonstration: regenerate the baseline the way
			// anyone legitimately would, and show the guard still fires.
			"regenerate it and show the check still fires",
			// The same concern one step later in time, from mg-a318, whose
			// audit instrument was made to tell the truth on a re-run rather
			// than only against a fresh tree. A check that passes on first
			// pass only quietly stops meaning anything, exactly as a guard a
			// sanctioned refresh disarms does.
			"on a RE-RUN as well as a first pass",
			// Why a defeated guard is invisible rather than noisy.
			"the disarming looks like maintenance",
			// The same question at the last point on the path: does the
			// failure reach the EXIT CODE. A runner had
			// `python3 -B selftest.py | tee out_selftest.txt`; under `set -e`
			// a pipeline's status is its last command's and `tee` always
			// exits 0, so when its self-test went red it printed six
			// `*** FAILED ***` lines and exited 0. Not an anecdote — 23 of 63
			// `run_all.sh` in the arc pipe to `tee` and exactly 1 sets
			// `pipefail`. Printing failures and exiting non-zero are
			// trivially separated by a pipe, so "the check CAN fail" does not
			// imply "the runner reports it". Matched on fragments contiguous
			// in BOTH files: polecat-qa.md wraps this clause across three
			// lines and polecat-review.md keeps it on one.
			"positive control is not that its self-test CAN fail but that the RUNNER EXITS NON-ZERO",
			"pipeline's status is its LAST command's",
			"and `tee` always exits 0",
			"23 of 63 `run_all.sh` (1 sets",
			"print `*** FAILED ***` and exit 0",
			// A fitted battery must be declared and extended past the
			// author's known answers.
			"never saw",
			"reads as thorough",

			// 3. Enumerate the "do not X" constraints, and check by measuring.
			`do not X" constraints and check each BY MEASUREMENT`,
			// The deliverable's own claim of not-X is unevidenced until then —
			// without this the rule is satisfied by reading the commit
			// message, which is exactly what failed.
			"carries no evidential weight",
			"quote what you measured, not what it claimed",

			// 4. The asymmetry that makes self-accusation informative and
			// self-praise worthless — stated, not assumed, because it is the
			// reason the advice is one-sided.
			"we caught ourselves doing X",
			"including about the rest of the same document",
			// Where to look. An incomplete self-attack list is the observed
			// failure mode, so the self-assessment directs attention AWAY.
			"self-assessment does NOT point",
			// Matched from "self-attack" rather than from "An incomplete",
			// which wraps mid-phrase in polecat-qa.md — the same defect
			// mg-04c3's own first run caught in itself.
			"self-attack list is the observed failure mode, not a false one",
			// The entry a repair's self-attack list is required to have, and
			// the one an auditor cannot get from the diff: a remedy is an
			// artifact of the same kind as the defect, so a fix that reproduces
			// its own defect inside itself passes every check aimed at the
			// original. Whether the ENUMERATION happened and whether the fix is
			// correct are different questions, and only the first tests the
			// discipline — so the correct-fix case must be named explicitly,
			// since that is the case in which the check gets skipped (mg-2375).
			// Matched on fragments contiguous in BOTH files: polecat-qa.md
			// wraps this clause across three lines and polecat-review.md keeps
			// it on one, so a literal spanning a qa line break would check only
			// the review template and pass while qa said nothing.
			"is a repair that list has a required entry",
			"whether its author enumerated how the",
			"fix itself could exhibit the defect it remedies",
			"Whether that enumeration HAPPENED is a different question",
			"from whether the fix is correct",
			"only the first tests the discipline; ask it of a repair that worked",
			// And what the worker owes about its own process.
			"record your own near-misses",
			"carries information; one saying everything went to plan carries none",

			// 5. The other four make a CLAIM falsifiable; this one makes an
			// ATTRIBUTION falsifiable. The failure it prevents is a true
			// observation credited to the wrong cause, which no amount of
			// care in measuring the observation catches. MEASURE and IN EVERY
			// CELL are upper-cased for the same reason BY MEASUREMENT is:
			// "held constant" is what the weak design already believes it did,
			// and mg-622f's own worked instance believed exactly that.
			"MEASURE the held-constant one under the definition in play",
			"IN EVERY CELL, and report the measurement",
			// Half the rule. A control nobody measured is a control the
			// reader takes on trust — which is how the refuted instance
			// below got published as a model of control design.
			"An asserted invariant is not a control",
			// The sharp half, and the one that would have caught mg-622f:
			// the 132 path pairs DID match at every β while the branching
			// graph differed, so the column looked controlled. Matched on
			// fragments that survive polecat-qa.md's line wrapping.
			"is not a control — and a single",
			"matching statistic is not the invariant",
			"TL_n(β) matched 132 path pairs, not its graph",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing evidence discipline %q (mg-0d85)", path, want)
			}
		}

		// One section, not five paragraphs bolted on in sequence. The whole
		// point of the fold is that a template every worker of its type reads
		// gets skimmed when it accretes; a second "Evidence discipline" heading
		// means the next addition appended instead of merging.
		if got := strings.Count(body, "Evidence discipline"); got != 1 {
			t.Errorf("%s: %d evidence-discipline sections, want exactly 1 — the five habits are one idea and were folded into one section on purpose (mg-0d85)", path, got)
		}
		if got := strings.Count(body, "Predict the outcome before the run"); got != 1 {
			t.Errorf("%s: %d copies of the predict-before-run rule, want exactly 1 — it lives in the evidence-discipline section, not also inline in a step (mg-0d85)", path, got)
		}

		// Five bullets, counted structurally rather than trusted from the
		// heading. mg-ae41's invariance and scope clauses EXTEND the
		// fires-check bullet; a sixth sibling was the wrong shape, because the
		// section was consolidated at net +10 lines for four rules (mg-0d85)
		// and corrected once since (mg-1023), and a template every worker of
		// its type reads gets skimmed once it accretes.
		nextStep := regexp.MustCompile(`^\d+\. `)
		bullets := 0
		for _, line := range strings.Split(body[strings.Index(body, "Evidence discipline"):], "\n") {
			trimmed := strings.TrimSpace(line)
			if nextStep.MatchString(trimmed) {
				break
			}
			if strings.HasPrefix(trimmed, "- **") {
				bullets++
			}
		}
		if bullets != 5 {
			t.Errorf("%s: %d evidence-discipline bullets, want exactly 5 — a new lesson extends the rule it belongs to; the section must not accrete a sixth (mg-ae41)", path, bullets)
		}

		// The refuted first version must not come back, and must not sit
		// beside its own correction. mg-622f shipped mg-db09's TL_n(β) column
		// as the MODEL of a control; mg-2060 had already measured the
		// branching graph and found the vertex set differed at every step
		// where semisimplicity did. A template asserting both the claim and
		// its correction is worse than either alone — a later reader builds
		// on whichever they reach first — so this is a replacement, checked
		// as one (mg-1023).
		for _, gone := range []string{
			"holding the other LITERALLY constant",
			"and report the invariant",
			"mg-db09 ran TL_n(β) at β=3,2,1,0",
			"same multiplicity-free branching",
			"132 path pairs at n=6 at every β",
			"the conclusion held at two values, not the other two",
		} {
			if strings.Contains(body, gone) {
				t.Errorf("%s: still carries the refuted attribution rule %q — mg-2060 measured the branching graph mg-db09 asserted constant and the vertex set differed (1,1,2,2,3,3 irreducibles at β=0 against 1,2,2,3,3,4 at β=3, multiplicities reaching 2); only the 132 path pairs matched. It is the cautionary case, never the model (mg-1023)", path, gone)
			}
		}
	}

	// polecat-qa.md owns the fuller statement: it is the template whose entire
	// deliverable is a verdict on someone else's work, so the worked instances
	// land there rather than compressed into a review lens — the claim that sat
	// next to its own violation, and the one clean verdict of that day, which
	// got there by closing its weakest link by measurement rather than defending
	// it in prose.
	qa, err := defaultPrompts.ReadFile("prompts/templates/polecat-qa.md")
	if err != nil {
		t.Fatalf("read polecat-qa.md: %v", err)
	}
	qaBody := string(qa)
	for _, want := range []string{
		`asserted "AND NOT OVER-CORRECTED"`,
		"weakest link by measurement instead of defending it in prose",
	} {
		if !strings.Contains(qaBody, want) {
			t.Errorf("polecat-qa.md: missing evidence discipline %q (mg-0d85)", want)
		}
	}

	// None of the five is a gate. Nothing can verify that a prediction preceded
	// a run, that a measurement was taken, or that a near-miss was disclosed, so
	// a template refusing on any of them would be enforcing an unobservable —
	// and a refusal a worker cannot satisfy gets routed around, taking the cheap
	// useful part with it. Their value is that they change what the worker
	// writes down before they look.
	for _, forbid := range []string{
		"do not proceed until you have predicted",
		"refuse to report a verdict unless",
		"do not report a verdict until you have measured",
		"refuse to verdict unless",
		"do not report a verdict until you have disclosed",
		// mg-622f's addition is no more gateable than the other four:
		// nothing can verify that a control family was looked for, only
		// that one was reported.
		"do not report a verdict until you have found a control",
		"refuse to verdict without a control",
		// Nor is mg-ae41's clause gateable: nothing can verify that an
		// invariance question was asked, only that an answer was written down.
		"do not report a verdict until you have named the change",
		"refuse to verdict unless the check",
	} {
		if strings.Contains(strings.ToLower(qaBody), forbid) {
			t.Errorf("polecat-qa.md: turned the evidence discipline into a gate (%q); nothing can verify a prediction preceded a run, a measurement was taken, a near-miss was disclosed, or a control family was sought (mg-0d85, mg-622f)", forbid)
		}
	}

	// The scope pin, inherited from mg-04c3 and mg-c742 and unchanged by the
	// fold. The default, PR-build, triage and architect templates were
	// deliberately left alone: this is an auditor's section, aimed at a reader
	// checking someone else's compliance claim, and most build work has no
	// battery to fit at all. A template that talks past its reader gets skimmed,
	// which would cost the rules that ARE aimed at that reader. Widening this
	// into polecat.md needs its own argument, not a blanket edit.
	for _, path := range []string{
		"prompts/templates/polecat.md",
		"prompts/templates/polecat-build-pr.md",
		"prompts/templates/polecat-triage.md",
		"prompts/templates/polecat-architect.md",
	} {
		data, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, forbid := range []string{
			"Evidence discipline",
			"Predict the outcome before the run",
			"constraints and check each BY MEASUREMENT",
			// Same pin for mg-622f's addition, stated in its own brief:
			// widening the attribution rule into polecat.md needs its own
			// argument, not a ride on this one. Pinned on the corrected
			// wording, since the original was withdrawn (mg-1023).
			"MEASURE the held-constant one",
			"holding the other LITERALLY constant",
		} {
			if strings.Contains(string(data), forbid) {
				t.Errorf("%s: gained %q, but the evidence-discipline scope is QA + review; widening it to a build worker's template needs a separate argument (mg-0d85)", path, forbid)
			}
		}
	}
}

// The repairer's half of mg-2375, which is the half the auditor templates cannot
// reach: the enumeration has to happen while the fix is being built, and the
// worker building it reads polecat.md — agent.BuildWorkerTemplate, the
// general-purpose build worker every repair item routes to.
//
// mg-0d85 fenced polecat.md off from the auditor section on the grounds that a
// template talking past its reader gets skimmed. That fence is intact and still
// checked above: what lands here is not the evidence-discipline section, it is
// one rule addressed to the worker doing the repair, which is a different reader
// with a different job.
//
// The evidence is a lineage of repairs each reproducing its own defect inside its
// own remedy — a per-return deletion test that pushed the error it measured down
// one level, a summary-vs-rows check that shipped as x == x, a census implemented
// as a multiset. The last two are the sharp ones: the requirement's author wrote
// the requirement and still shipped an implementation that could not fail. Two
// levels above this one held the general form and did not transfer it — 4 of 5
// briefs filed from it lacked the rule, and the one that carried it was the one
// it had been handed directly.
func TestBuildTemplateCarriesTheRemedyIsTheSameKindRule(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/templates/polecat.md")
	if err != nil {
		t.Fatalf("read polecat.md: %v", err)
	}
	body := string(data)

	for _, want := range []string{
		// The claim the rule rests on, stated rather than left implicit: it is
		// WHY a fix deserves the scrutiny its target got, not a reminder to be
		// careful.
		"A remedy is an artifact of the same kind as the defect, so it is subject to that defect",
		// Enumerate and check EACH — one plausible way considered and dismissed
		// is the failure mode, not a weak version of compliance.
		"Enumerate the ways your own fix could exhibit the defect it remedies, and check each",
		// The case that gets skipped, named explicitly because it is the case
		// every instance in the lineage was in: the repair WORKED. A rule that
		// reads as "check your fix works" is already covered by the tests and
		// would carry nothing.
		"Expect this",
		"even when the repair WORKED",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("polecat.md: missing the remedy-is-the-same-kind rule %q (mg-2375)", want)
		}
	}

	// General form only, checked structurally rather than trusted. A named
	// hazard is the failure this rule exists to prevent: it covers the instance
	// the reader could already picture and makes the whole class look handled,
	// so the reader enumerates the one example and stops. Naming an instance
	// here would be that failure committed by the rule against itself, which is
	// why this is a check and not a comment.
	rule := body[strings.Index(body, "A remedy is an artifact of the same kind"):]
	if end := strings.Index(rule, "\n   - **"); end >= 0 {
		rule = rule[:end]
	}
	if id := regexp.MustCompile(`mg-[0-9a-f]{4}`).FindString(rule); id != "" {
		t.Errorf("polecat.md: the remedy rule names the instance %s; it must stay in general form — a named hazard covers the case the reader could already picture and makes the class look handled, which is the failure the rule exists to prevent (mg-2375)", id)
	}

	// Not a gate, for the same reason none of the auditor's five is: nothing can
	// verify that an enumeration happened, still less that it was honest. A
	// template refusing to let a worker commit until they assert one would be
	// enforcing an unobservable, and would buy an assertion — which is the
	// evidential nothing the "do not X" rule already exists to discount.
	for _, forbid := range []string{
		"do not commit until you have enumerated",
		"do not commit until you enumerate",
		"refuse to commit unless",
		"do not submit until you have enumerated",
	} {
		if strings.Contains(strings.ToLower(body), forbid) {
			t.Errorf("polecat.md: turned the remedy rule into a gate (%q); nothing verifies that an enumeration happened or that it was honest, and a refusal a worker cannot satisfy gets routed around (mg-2375)", forbid)
		}
	}

	// The auditor's half is one clause inside an existing bullet, not a sibling
	// of it — pinned as a count so a later edit that "adds the repairer rule to
	// the QA template too" fails here rather than quietly making the section
	// six. The bullet count itself is checked in
	// TestQAAndReviewTemplatesCarryTheEvidenceDiscipline.
	for _, path := range []string{
		"prompts/templates/polecat-qa.md",
		"prompts/templates/polecat-review.md",
	} {
		auditor, err := defaultPrompts.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if strings.Contains(string(auditor), "Enumerate the ways your own fix could exhibit") {
			t.Errorf("%s: gained the repairer's imperative form of the rule; the auditor's job is to check whether the enumeration HAPPENED, and the repairer's form belongs in polecat.md where the repair is done (mg-2375)", path)
		}
	}
}

// TestMayorAckWatchRatioIsNotActionable pins the answer to mg-a14c's fourth
// question — who receives this signal and what they are supposed to DO on
// receipt.
//
// A `FLEET DEFICIT: median 42% of fires` sat escalated to the mayor for 46
// hours and produced no action, correctly, because the report named none the
// coordinator could take. An alarm whose only recipient cannot act on it is
// decorative. The playbook's answer is not a new action but an explicit
// non-action: the ratio is a turn length, its ceiling is below 100%, and the
// findings that DO name an agent and a remedy are listed separately below it.
//
// This is pinned by test because the old wording pointed at
// `pogo schedule list` as "completed/delivered per schedule" with no ceiling —
// which is exactly the reading that cost the 46 hours — and a caveat that lives
// only in a Go package comment is a caveat this file's reader never sees.
func TestMayorAckWatchRatioIsNotActionable(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read embedded mayor.md: %v", err)
	}
	body := string(data)
	// Matched against whitespace-collapsed prose. Every phrase below is a
	// sentence fragment in a wrapped markdown paragraph, and a raw substring
	// match would break — or worse, silently pass — the next time someone
	// rewraps the block. Same defect class as the closing-keyword gate that a
	// line wrap walked straight through.
	flat := strings.Join(strings.Fields(body), " ")

	for _, want := range []string{
		// The non-action, stated as such.
		"A low ratio in that table is NOT a finding",
		// What the column actually counts.
		"token redemptions, not work",
		// The ceiling, so nobody reads the gap as a shortfall again.
		"100% is not available",
		// The cost, so the rule is not filed away as pedantry.
		"for 46 hours",
		// Where the action IS, so this reads as a redirect rather than a shrug.
		"Do not act on the ratio",
		// The tool that splits the deficit by mechanism, with its real flag.
		"pogo check-acks --populations",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("mayor.md: expected %q", want)
		}
	}

	// The old pointer asserted the column measured completed work. It is the
	// sentence the 46-hour escalation was read through.
	if strings.Contains(flat, "the raw table: completed/delivered per schedule") {
		t.Errorf("mayor.md: the ack table is described as completed/delivered again — " +
			"only the newest fire's token is redeemable, so the column counts acks, " +
			"and 100%% is not reachable by an agent whose turns outlast its cadence")
	}
}

// mayor.md prescribed the mass archive; the single-id form made it obsolete a
// month before this test was written (mg-c2e1).
//
// `mg archive --days=0` existed in the cleanup step for one reason: the
// single-id form used to silently no-op. That was fixed and verified live on
// 2026-07-21, so the reason was gone and only the blast radius was left. Two
// independent things make the sweep the wrong instrument, and neither is
// visible from the callsite:
//
//  1. It is estate-wide, and the coordinator's own items are the ones LEAST
//     likely to be in it — they get archived as they close. Measured 2026-08-19
//     with `mg archive --days=0 --dry-run`: 4 items would have been taken and
//     none of them was mayor's (architect's two in ~/.claude, pm-onethird's in
//     ~/research/onethird_program, and a request Daniel filed that morning).
//
//  2. It cannot see a workflow gate, structurally rather than by omission.
//     Carrier state is pogod's parse, not mg's: `mg show --json` has no
//     `workflow` key and no `stage` key, while pogod's `GET /workitems` reports
//     mg-3050 as workflow=gh-issue stage=gated. `mg archive` is mg, so the gate
//     is absent from the data model the sweep reads. It has eaten live gh-issue
//     carriers twice.
//
// Pinned rather than patched because the exposure is a session property, not a
// code property: the running coordinator had been using the per-id form all day
// out of a memory note, while the prompt still said otherwise. A fresh session
// reads the prompt and does what it says, and mayor is restarted routinely.
//
// The assertions split the way mg-e52c's did, and for the same reason: the
// PRESCRIPTION lives in the bash fences and the PROHIBITION has to quote the
// forbidden form in prose to explain it, so a whole-document substring check
// would score the correction as the defect.
func TestMayorArchivesByIdNotByMassSweep(t *testing.T) {
	data, err := defaultPrompts.ReadFile("prompts/mayor.md")
	if err != nil {
		t.Fatalf("read embedded mayor.md: %v", err)
	}
	body := string(data)

	cmds := mayorBashCommands(t, body)

	// The regression itself. Scoped to command lines: the prose says the words
	// `mg archive --days=0` several times on purpose.
	if m := regexp.MustCompile(`(?m)^.*mg archive\s+--days=0.*$`).FindString(cmds); m != "" {
		t.Errorf("mayor.md: a bash fence still tells the coordinator to run the mass archive (%q) — "+
			"it is estate-wide and gate-blind, and the single-id form it was standing in for has worked "+
			"since 2026-07-21 (mg-c2e1)", strings.TrimSpace(m))
	}
	if !regexp.MustCompile(`mg archive <id>`).MatchString(cmds) {
		t.Error("mayor.md: no bash fence prescribes `mg archive <id>` — removing the mass form without " +
			"putting the per-id form in its place leaves the coordinator with no archiving instruction at all (mg-c2e1)")
	}
	// The gate is the substance of the fix, not decoration: the sweep's second
	// defect is that it archives items whose agent is still running. A per-id
	// archive with no liveness check keeps that half.
	if !strings.Contains(cmds, `pogo agent list | grep "work-item=`) {
		t.Error("mayor.md: the archive fence does not check that the {{.Worker}} has exited — " +
			"per-id archiving fixes the blast radius, not the missing liveness gate (mg-c2e1)")
	}

	// Matched against whitespace-collapsed prose: every fragment below is a
	// sentence fragment inside a wrapped paragraph, so a raw substring match
	// would break on the next rewrap.
	flat := strings.Join(strings.Fields(body), " ")

	for _, want := range []struct{ frag, why string }{
		// The prohibition has to be explicit. "Stopped prescribing it" is not
		// the same as "told not to do it" for a reader who remembers the old
		// step, and the whole ticket is about what a fresh session does.
		{"**Never `mg archive --days=0`.**",
			"the mass form must be forbidden by name, not merely omitted"},
		// Why it was there, so nobody restores it as a lost convenience.
		{"the single-id form used to silently no-op",
			"the sweep's only justification has to be recorded as spent, or it reads as a capability someone deleted"},
		// Defect 1, with the measurement that makes it concrete.
		{"not one of them was yours",
			"the sweep's blast radius is other agents' work, and that is the fact that makes it dangerous rather than merely broad"},
		// Defect 2, at the level that stops it being read as a fixable oversight.
		{"absent from the data model the sweep reads",
			"gate-blindness is structural — a callsite cannot compensate for state mg does not carry"},
		{"has eaten live `gh-issue` gate carriers twice",
			"the cost has to travel with the rule"},
		// The guards exist and are NOT gate checks. Without this, the next
		// reader meets a refusal, concludes the sweep is guarded, and uses it.
		{"neither is a gate check",
			"the design/blocked-on guards must not be mistaken for the gate the sweep lacks"},
		// The safe way to get the batch view, so the rule does not cost a
		// capability and get worked around.
		{"`mg archive --days=0 --dry-run` is safe",
			"forbidding the sweep without naming its safe form invites the sweep back"},

		// The coupling, in the same spirit as cad63fe's — the two prompts
		// constrain each other and neither said so.
		{"This step is coupled to `pm/pm-template.md`, in both directions.",
			"the archiving step is what empties `done`, which is what pm-template's shipped query had to be corrected for (mg-e52c)"},
		{"not** `{{.Coordinator}}.md`",
			"the literal filename needs its reason attached, or a later pass placeholder-ises it and breaks the pointer (mg-04ce)"},

		// The contradiction found in the same pass. §Work item archival told
		// the coordinator the refinery archives automatically, which is what
		// made the sweep look like harmless catch-up.
		{"You are the only archiver",
			"the section that said the refinery archives automatically is what made the archiving step look optional"},
		{"false for 146 days",
			"the correction has to say how long the claim stood, or it reads as a wording change"},
	} {
		if !strings.Contains(flat, strings.Join(strings.Fields(want.frag), " ")) {
			t.Errorf("mayor.md: missing %q — %s (mg-c2e1)", want.frag, want.why)
		}
	}

	// The retracted claim, by its own words — and this assertion had to be
	// written twice, because the first version failed on the fix rather than on
	// the defect. The correction QUOTES the old sentence in order to retract it
	// (mg-724c: a retraction that does not name what it retracts leaves the
	// reader unable to recognise the belief they are carrying), so a bare
	// substring check on the claim scores the retraction as a relapse.
	//
	// Two assertions instead of one. The first forbids the ASSERTED form — the
	// full sentence, lead-in included, which the retraction does not reproduce.
	// The second requires the retraction marker, so the quoted fragment cannot
	// exist except as a quote: delete "said the opposite" and the fragment is
	// standing on its own again, and this fails.
	if strings.Contains(flat, "Once a ticket's code is merged, the refinery archives the work item automatically") {
		t.Error("mayor.md: the claim that the refinery archives automatically is asserted again — the " +
			"refinery's auto-archive call was removed on 2026-03-26 by mg-1f67 and client.ArchiveMGDoneItems, " +
			"which had had zero callers since, was deleted by mg-eadd; believing it leaves every " +
			"completed item sitting in done/ (mg-c2e1)")
	}
	if strings.Contains(flat, "the refinery archives the work item automatically") &&
		!strings.Contains(flat, "This section said the opposite") {
		t.Error("mayor.md: the old auto-archive sentence appears without the retraction that frames it — " +
			"an unmarked quote of a withdrawn claim reads as the claim (mg-724c, mg-c2e1)")
	}
}

// mayorBashCommands returns the non-comment lines of every ```bash fence in
// mayor.md — the commands the coordinator is instructed to RUN, with the `#`
// lines that merely discuss commands stripped out.
//
// Both exclusions are load-bearing, exactly as in roadmapInputCommands above:
// mayor.md's prose must quote `mg archive --days=0` to forbid it, and an
// in-fence comment may name a form in order to warn about it. A check that
// could not tell those from a prescription would either fail on the fix or
// pass on the defect.
//
// It fails the test rather than returning empty when it finds no fences: an
// absence assertion handed an empty string reports the prompt clean having
// examined nothing.
func mayorBashCommands(t *testing.T, body string) string {
	t.Helper()

	fences := regexp.MustCompile("(?s)```bash\n(.*?)\n[ \t]*```").FindAllStringSubmatch(body, -1)
	if len(fences) == 0 {
		t.Fatal("mayor.md: no ```bash fences found — the command-line assertions examined nothing (mg-c2e1)")
	}
	var cmds []string
	for _, m := range fences {
		for _, line := range strings.Split(m[1], "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				cmds = append(cmds, line)
			}
		}
	}
	out := strings.Join(cmds, "\n")
	// Sanity: mayor.md's fences are full of mg/pogo invocations. If neither
	// appears, the extraction is broken rather than the prompt being clean.
	if !strings.Contains(out, "mg ") || !strings.Contains(out, "pogo ") {
		t.Fatalf("mayor.md: extracted fence lines contain no mg/pogo commands — extraction is broken:\n%s", out)
	}
	return out
}
