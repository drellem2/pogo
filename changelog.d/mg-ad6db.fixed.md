- **The refinery no longer overstates a gate's CPU use on a busy host
  (mg-ad6db).** When `ps` took longer than the sampling interval, the reading was
  timed from a stale tick, and one busy core could read as 2.4. Readings are now
  timed from when the process table comes back.
