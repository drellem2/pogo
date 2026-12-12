- **The cap on blocked-item reminders holds across re-blocks and restarts
  (drellem2/pogo#300, mg-bb9eb).** stall-watch forgot how many reminders it had
  sent whenever an item was briefly unblocked or pogod restarted, so one item
  drew 10 notices in 15 hours against a cap of 4. The count is now kept per item
  and blocking agent, and saved in
  `$POGO_HOME/stallwatch/blocked-reminders.json`. Blocking the item on a different
  agent starts a fresh count. If the file cannot be read, pogod logs why and
  starts with no counts, so no reminder is lost.
