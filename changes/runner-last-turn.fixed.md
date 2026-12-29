- **A turn handed to a runner as it is told to stop runs at once.** A restart
  of `agentbus up`, or of `agentbus runner -finish-within`, could hand the
  runner one more turn in that same moment; the runner dropped it, and the
  turn waited half a minute for its lease to run out. That runner now runs
  it, once, before it leaves.
