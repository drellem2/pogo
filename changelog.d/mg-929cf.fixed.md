- **`pogo check-stranded` judges each item against its own target branch
  (mg-929cf).** It ignored the item's `branch:` field, so it compared
  release-branch work with the default branch and printed a submit command with no
  `--target`. It now compares against that field and prints
  `--target=<branch>`. Passing `--target` yourself still overrides the
  comparison.
