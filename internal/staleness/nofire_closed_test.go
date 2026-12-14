package staleness

import (
	"strings"
	"testing"
)

// A CLEAN RUN CLOSES WHAT CAME BEFORE IT (mg-4d6b1, drellem2/pogo#313).
//
// On 2026-12-14 the same notice reached mayor twice — "nightly deploy HUNG on
// 2026-08-08 — one run took 31h43m" — four months after that hang was diagnosed
// (mg-56ac), with the August silent nights (a measured power-off) under it, on a
// morning the 03:00 deploy had written `pogo-deploy: end (rc=0)`. The judged
// window ran back to the log's oldest line, so an ended outage could never
// leave the report and the reader had nothing to do about it.
//
// Each RED below is run before the GREEN it pairs with, so the silence of the
// GREEN is not the silence of a broken instrument.

// historyLog is the real record's shape from 07-29 to the 08-08 hang: the
// power-off nights 08-01..08-04 (no start line at all) and the 31h43m run.
// It is realLog with its 08-07 line replaced by hangLog, which carries the same
// 08-07 fire with its terminal line.
var historyLog = strings.Replace(realLog,
	"[2026-08-07T02:00:05Z] pogo-deploy: start (src=/Users/daniel/.pogo/deploy-src window=2-6 dry_run=false)\n",
	"", 1) + hangLog

// septemberSilence adds the later silent nights: runs on 09-23 and 09-27 that
// both finish, and no line at all for 09-24..09-26.
const septemberSilence = `[2026-09-23T02:00:04Z] pogo-deploy: start (src=/Users/daniel/.pogo/deploy-src window=2-6 dry_run=false)
[2026-09-23T02:04:10Z] pogo-deploy: end (rc=0 after 246s)
[2026-09-27T02:00:04Z] pogo-deploy: start (src=/Users/daniel/.pogo/deploy-src window=2-6 dry_run=false)
[2026-09-27T02:04:10Z] pogo-deploy: end (rc=0 after 246s)
`

// cleanDecember14 is the 03:00 run of 2026-12-14 as the real log holds it.
const cleanDecember14 = `[2026-12-14T02:00:05Z] pogo-deploy: start (src=/Users/daniel/.pogo/deploy-src window=2-6 dry_run=false)
[2026-12-14T02:04:28Z] pogo-deploy: done — pogod redeployed to af94de47
[2026-12-14T02:04:28Z] attempt recorded: 2026-12-14 attempt=1 rc=0 (/Users/daniel/.pogo/deploy-attempt.stamp)
[2026-12-14T02:05:06Z] pogo-deploy: end (rc=0 after 301s)
`

// (b) The hang is the NEWEST run: nothing clean has happened since, so it is
// still the current state and must still be reported — together with the
// power-off nights, which the hang's predecessor (08-07, which finished in five
// seconds) closes.
func TestHangThatIsTheNewestRunIsStillReported(t *testing.T) {
	rep := CheckNoFire(logPath, historyLog, true, atBST(t, "2026-08-09T12:00"), prodSchedule)
	if rep.HungTotal != 1 || rep.Hung[0].Night != "2026-08-08" {
		t.Fatalf("the 08-08 hang, the newest run in the log, was not reported: hung=%+v", rep.Hung)
	}
	if rep.Clean() {
		t.Fatal("Clean() on a log whose newest run hung for 31h43m")
	}
	if rep.ClosedNight != "2026-08-07" {
		t.Errorf("ClosedNight = %q, want 2026-08-07 — the newest run that finished in time", rep.ClosedNight)
	}
	for _, m := range rep.Missed {
		if m <= "2026-08-07" {
			t.Errorf("missed night %s is older than the clean 08-07 run and should be closed", m)
		}
	}
}

// (c) Silent nights AFTER the last clean run are open findings.
func TestSilentNightsAfterTheLastCleanRunAreStillReported(t *testing.T) {
	log := historyLog + septemberSilence[:strings.Index(septemberSilence, "[2026-09-27")]
	rep := CheckNoFire(logPath, log, true, atBST(t, "2026-09-26T12:00"), prodSchedule)
	if rep.Clean() {
		t.Fatalf("Clean() with three silent nights after the last clean run: %+v", rep)
	}
	want := []string{"2026-09-26", "2026-09-25", "2026-09-24"}
	if rep.MissedTotal != len(want) {
		t.Fatalf("MissedTotal = %d, want %d (%v); missed = %v", rep.MissedTotal, len(want), want, rep.Missed)
	}
	for i, n := range want {
		if rep.Missed[i] != n {
			t.Errorf("Missed[%d] = %s, want %s", i, rep.Missed[i], n)
		}
	}
	if rep.HungTotal != 0 {
		t.Errorf("the 08-08 hang is older than the clean 09-23 run and was reported again: %+v", rep.Hung)
	}
	if rep.EarliestJudged != "2026-09-24" {
		t.Errorf("EarliestJudged = %q, want 2026-09-24 — the first night after the clean run", rep.EarliestJudged)
	}
}

// (a) The 2026-12-14 morning: every past finding is followed by a clean run,
// so nothing is reported. Its REDs are the two tests above and the control at
// the top of this one, all against the same history.
func TestCleanRunClosesEveryOlderFinding(t *testing.T) {
	now := atBST(t, "2026-12-14T15:03")

	// Positive control: the same history WITHOUT the clean 12-14 run, judged at
	// the same instant, fires.
	red := CheckNoFire(logPath, historyLog+septemberSilence, true, now, prodSchedule)
	if red.Clean() || red.MissedTotal == 0 {
		t.Fatalf("control did not fire — the instrument cannot be trusted to be silent: %+v", red)
	}

	rep := CheckNoFire(logPath, historyLog+septemberSilence+cleanDecember14, true, now, prodSchedule)
	if !rep.Clean() {
		t.Fatalf("a clean 2026-12-14 run did not close the 08-08 hang and the Aug/Sep silent nights: missed=%v hung=%+v", rep.Missed, rep.Hung)
	}
	if rep.ClosedNight != "2026-12-14" {
		t.Errorf("ClosedNight = %q, want 2026-12-14", rep.ClosedNight)
	}
	if rep.HorizonLimited {
		t.Error("HorizonLimited set by a clean-run cutoff — closed nights are answered, not unknowable")
	}
}

// A run that FINISHED late is not clean: it is the finding. A run that never
// terminated is not clean either. Neither may close anything.
func TestOnlyARunThatFinishedInTimeCloses(t *testing.T) {
	now := atBST(t, "2026-08-09T12:00")
	rep := CheckNoFire(logPath, hangLog, true, now, prodSchedule)
	if rep.ClosedNight != "2026-08-07" {
		t.Errorf("ClosedNight = %q, want 2026-08-07 — the 31h43m 08-08 run must not count as clean", rep.ClosedNight)
	}

	onlyStarts := "[2026-08-05T02:00:03Z] pogo-deploy: start (src=/x window=2-6 dry_run=false)\n" +
		"[2026-08-06T02:00:04Z] pogo-deploy: start (src=/x window=2-6 dry_run=false)\n"
	rep = CheckNoFire(logPath, onlyStarts, true, atBST(t, "2026-08-07T12:00"), prodSchedule)
	if rep.ClosedBy != "" {
		t.Errorf("ClosedBy = %q on a log with no terminal line at all", rep.ClosedBy)
	}

	// A dry run deploys nothing and closes nothing, however cleanly it ends.
	dry := "[2026-08-05T02:00:03Z] pogo-deploy: start (src=/x window=2-6 dry_run=false)\n" +
		"[2026-08-07T09:00:00Z] pogo-deploy: start (src=/x window=2-6 dry_run=true)\n" +
		"[2026-08-07T09:00:05Z] pogo-deploy: end (rc=0 after 5s)\n"
	rep = CheckNoFire(logPath, dry, true, atBST(t, "2026-08-07T12:00"), prodSchedule)
	if rep.ClosedBy != "" {
		t.Errorf("a dry run closed findings: ClosedBy = %q", rep.ClosedBy)
	}
	if rep.MissedTotal != 2 {
		t.Errorf("MissedTotal = %d, want 2 (08-06, 08-07): %v", rep.MissedTotal, rep.Missed)
	}
}
