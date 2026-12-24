- **Low-disk mail goes to the coordinator, not to a person (mg-5b7d4).**
  `pogo-reclaim.sh` mails `[agents] coordinator` by default, read with `pogo
  config get` and falling back to `mayor` with a log line when it cannot be
  read. Below `POGO_RECLAIM_CRITICAL_FREE_GB` (2) it also mails `[agents]
  escalation_box`, on a separate cooldown
  (`POGO_RECLAIM_CRITICAL_ALERT_COOLDOWN`) that an earlier ordinary mail cannot
  suppress; at that level a failed measurement or a failed `go clean` is mailed
  too. The sender is now `pogo-reclaim`. `POGO_RECLAIM_ALERT_TO` still
  overrides. **Not live until `pogo service install-reclaim` is re-run.**
