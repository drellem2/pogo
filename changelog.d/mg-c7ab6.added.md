- **A mail can be joined to the worker it caused (drellem2/pogo#307,
  mg-c7ab6).** When a work item carries a tag `mail:<MSG-ID>`, pogod copies the
  id onto that worker's `agent_spawn_requested`, `agent_spawned`,
  `agent_stopped`, `agent_crashed` and `agent_restarted` events as
  `details.corr`. The shipped coordinator prompt now adds that tag to items it
  files from mail. `[events] corr_tag_prefix` sets a different prefix, and `""`
  turns it off. An item with no matching tag gets no `corr`. See
  docs/CONFIGURATION.md and docs/event-log.md.
