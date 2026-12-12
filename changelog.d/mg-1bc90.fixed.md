- **Agent lifecycle events record `work_item_id` (drellem2/pogo#307,
  mg-1bc90).** `agent_spawned`, `agent_stopped`, `agent_crashed` and
  `agent_restarted` were documented as carrying it but did not. Agents with no
  work item, such as crew, still leave the field out. Events written before this
  release lack it.
