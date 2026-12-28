- **Each agent keeps one warm build cache on each machine.** Every turn of it in
  the box uses it, whatever session or folder it works in, and so does a command
  it hands over. Before, a turn outside a copy started with an empty cache.
- The runner clears an agent's cache after 24 hours with no turn, when the disk
  is tight, and when the agent is removed. No other agent reads or writes it.
