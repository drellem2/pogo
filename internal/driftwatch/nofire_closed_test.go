package driftwatch

import (
	"strings"
	"testing"
)

// mg-4d6b1 / drellem2/pogo#313: the 2026-08-08 hang reached mayor twice on
// 2026-12-14 (03:02Z and 15:03Z), four months after it ended. Two causes: the
// judged window ran back to the log's oldest line, and the notice ratchet is
// in-memory, so the 03:00 nightly's pogod restart gave the stale finding a
// fresh budget every day. Closing findings at the newest clean run fixes both
// without new state — each sample below is a FRESH watcher, which is what a
// restarted pogod is.

const closedHistory = hangIncidentLog + `[2026-09-23T02:00:04Z] pogo-deploy: start (src=/x window=2-6 dry_run=false)
[2026-09-23T02:04:10Z] pogo-deploy: end (rc=0 after 246s)
[2026-09-27T02:00:04Z] pogo-deploy: start (src=/x window=2-6 dry_run=false)
[2026-09-27T02:04:10Z] pogo-deploy: end (rc=0 after 246s)
`

const cleanDec14 = `[2026-12-14T02:00:05Z] pogo-deploy: start (src=/x window=2-6 dry_run=false)
[2026-12-14T02:04:28Z] pogo-deploy: done — pogod redeployed to af94de47
[2026-12-14T02:05:06Z] pogo-deploy: end (rc=0 after 301s)
`

func TestNoFireDoesNotRemailAClosedHangAcrossRestarts(t *testing.T) {
	// Positive control: the hang as the newest run still mails, from a fresh
	// watcher, at the same instants.
	for _, at := range []string{"2026-08-09T12:00"} {
		rec := &recorder{}
		New(noFireCfg(), noFireOpts(rec, hangIncidentLog)).Check(nofireAt(t, at))
		if rec.mailCount() != 1 || !strings.Contains(rec.mails[0].subject, "HUNG on 2026-08-08") {
			t.Fatalf("control: the hang as the newest run did not mail at %s (mails=%d)", at, rec.mailCount())
		}
	}
	// And the same history WITHOUT the clean 12-14 run still mails on 12-14:
	// the silent nights since 09-27 are open.
	{
		rec := &recorder{}
		New(noFireCfg(), noFireOpts(rec, closedHistory)).Check(nofireAt(t, "2026-12-14T15:03"))
		if rec.mailCount() != 1 {
			t.Fatalf("control: open silent nights after the last clean run did not mail (mails=%d)", rec.mailCount())
		}
		if strings.Contains(rec.mails[0].subject, "HUNG") {
			t.Errorf("control subject %q leads with the 08-08 hang, which clean runs since have closed", rec.mails[0].subject)
		}
	}

	// The 2026-12-14 morning: two fresh pogods, as at 03:02Z and 15:03Z (BST
	// fixture, so 04:06 and 16:03 local), with the clean 03:00 run in the log.
	for _, at := range []string{"2026-12-14T04:06", "2026-12-14T16:03"} {
		rec := &recorder{}
		New(noFireCfg(), noFireOpts(rec, closedHistory+cleanDec14)).Check(nofireAt(t, at))
		if rec.mailCount() != 0 {
			t.Fatalf("mailed at %s on a log whose newest run finished cleanly: %q", at, rec.mails[0].subject)
		}
		for _, e := range rec.events {
			if e.EventType == "deploy_nofire" {
				t.Errorf("deploy_nofire emitted at %s for findings a clean run closed: %v", at, e.Details)
			}
		}
	}
}
