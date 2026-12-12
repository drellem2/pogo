- **The repo's `pre-push` hook can run a word scan of your own before a branch
  goes public (mg-13ba5).** For people working on pogo itself with
  `core.hooksPath` set to `hooks`: if an executable `public-mirror-scan` exists in
  `$POGO_HOME/bin` or `~/.pogo/bin`, the hook runs it over the commits being
  pushed and refuses the push on a hit. It uses the same environment variables as
  the refinery's extra gates, so one scanner serves both. With no scanner
  installed, pushes are unchanged. See CONTRIBUTING.md.
