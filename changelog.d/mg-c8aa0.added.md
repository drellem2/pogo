- **pogod checks the pi receipt extension before starting pi with it
  (mg-c8aa0, mg-e0a54).** pi exits at startup if an extension fails to load, so
  pogod first runs `pi -e <extension> --list-models`, once per pi binary and
  extension version (about half a second, limited to 5s). If the check fails,
  pogod logs why and starts pi without the extension, on the old wait-for-idle
  nudges. A restart decides again, so upgrading pi cannot leave an agent
  crash-looping on a stale flag. The check holds no registry lock, so a slow one
  delays only the spawns waiting on it.
