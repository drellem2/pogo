package agent

import (
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// pmScheduleIDRe captures the --id of a `pogo schedule` registration line.
var pmScheduleIDRe = regexp.MustCompile(`pogo schedule \S+ --cron "[^"]+" --id (\S+)`)

// TestPMPromptsSpellTheAgentNameOneWay guards mg-24640. The PM template
// defines `<your-name>` as the config `name` (e.g. `pm-pogo`), which already
// carries the `pm-` prefix. It also used to write the agent as
// `pm-<your-name>`, so a literal substitution registered
// `mail-check-pm-pm-pogo` beside the live `mail-check-pm-pogo`: six schedules,
// every fire twice. Two PMs did exactly that at boot, repeatedly, each holding
// a memory note saying not to.
func TestPMPromptsSpellTheAgentNameOneWay(t *testing.T) {
	const name = "pm-pogo" // a real config `name`
	files := 0
	var ids []string
	err := fs.WalkDir(DefaultPromptsFS(), "pm", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		data, readErr := fs.ReadFile(DefaultPromptsFS(), path)
		if readErr != nil {
			return readErr
		}
		files++
		body := string(data)
		// Control: the placeholder this test is about must still exist, or
		// the absence check below passes on a file that renamed it.
		if !strings.Contains(body, "<your-name>") {
			t.Errorf("%s: no `<your-name>` placeholder at all — this test no longer checks anything here", path)
		}
		for i, line := range strings.Split(body, "\n") {
			if strings.Contains(line, "pm-<your-name>") {
				t.Errorf("%s:%d: `pm-<your-name>` doubles the prefix (`<your-name>` is the config name and already starts `pm-`); write `<your-name>`", path, i+1)
			}
			if m := pmScheduleIDRe.FindStringSubmatch(line); m != nil {
				ids = append(ids, strings.ReplaceAll(m[1], "<your-name>", name))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk pm prompts: %v", err)
	}
	if files == 0 {
		t.Fatal("no prompt files under pm/ — the walk is broken, not the prompts")
	}

	// The rendered ids must be the ones existing PMs already hold: any other
	// spelling stacks a second set next to them instead of replacing them.
	want := []string{"mail-check-pm-pogo", "sweep-evening-pm-pogo", "sweep-morning-pm-pogo"}
	sort.Strings(ids)
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Errorf("schedule ids rendered for %s = %v, want %v", name, ids, want)
	}
}
