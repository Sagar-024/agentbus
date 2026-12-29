- **A machine whose runner is being replaced says so.** When `agentbus up`
  restarts on a new build, or `agentbus runner -finish-within` gets SIGTERM,
  the runner finishes its running turns first and takes no new ones. Its row
  in `GET /api/v0/runners` now has `finishing`, with how many turns it still
  runs, and a turn waiting for that machine says why in `wait_reason` and
  `wait_why`: the runner is being replaced, and new turns start when its
  running turns end (#851).
