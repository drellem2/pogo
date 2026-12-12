- **`wake_pointer_sent` carries `corr` when your tags hold mail ids
  (drellem2/pogo#310, mg-53e2f).** With the default `mail:` prefix, the event for
  a mail pointer carries `details.corr` equal to its `msg_id`, so it joins to the
  worker's events. `[events] corr_is_msg_id` states that the tag values are mail
  ids. A config file that sets its own `corr_tag_prefix` turns it off unless it
  also sets `corr_is_msg_id = true`, so the pointer never carries a `corr` that
  could not match.
