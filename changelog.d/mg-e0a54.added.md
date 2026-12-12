- **Nudges to pi agents are confirmed by a submission receipt
  (drellem2/pogo#294, mg-e0a54).** pogod could confirm a nudge to a Claude Code
  agent but not to a pi agent, where it waited for the terminal to go idle and
  refused the nudge while pi's screen was redrawing. pogod now starts pi with a
  small extension that ships inside the binary (`-e <path>`), and the extension
  reports each submitted prompt. The mid-session wedge detector can judge pi
  agents too. Nothing is installed by you or written into the agent's working
  directory. `[agents] pi_receipt_hook = false` turns it off. A command that
  starts with a wrapper rather than `pi` itself gets no receipt, and pogod logs
  why. A receipt means pi received the prompt, not that it accepted it. See
  docs/CONFIGURATION.md.
