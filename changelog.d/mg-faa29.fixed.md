- **Work merged into a release branch is no longer reported as stranded
  (mg-faa29).** pogod's `[stranded-push]` mail, its restart sweep and
  stall-watch's `stranded_push` notice compared every polecat's branch with the
  repo's default branch. A polecat dispatched with `--branch release/vX` was
  therefore reported after its work had merged, with a ready-to-paste submit
  command aimed at the default branch. These checks now compare against the
  branch the polecat was dispatched to, and the suggested command carries
  `--target=<branch>`.
