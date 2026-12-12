- **`revision-probe.sh` says BEHIND when pogod is merely behind (mg-f85c0).** A
  pogod a few commits old and one built from a different history both read
  `DIVERGED`. The first now reads `BEHIND`, with the commit count. `DIVERGED` is
  left for another history, or says `ancestry unknown` when a commit is missing
  from the checkout. Exit codes and the stale `ALERT` are unchanged.
