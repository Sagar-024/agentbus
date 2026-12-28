- **A runner's service restarts without stopping its turns.** With `agentbus
  runner -finish-within 3h`, SIGTERM makes the runner take no new turn, let the
  running ones finish (at most 3 hours, then they are stopped) and leave; the
  next runner takes what was queued. A second SIGTERM or Ctrl-C stops them at
  once. The README's systemd unit uses it (#845). The first restart after the
  upgrade still stops turns: the runner that stops is the old one.
