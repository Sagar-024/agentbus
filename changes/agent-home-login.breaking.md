- **An agent with a home of its own never uses your sign-in** (#852). If you
  have a Claude Code or Codex agent with `home: agent` on a subscription, sign
  its home in once on each machine it runs on. Until then its turns there end,
  and say which line to run on which machine. The first turn on a new machine
  ends that way too. Its sessions go on once the home is signed in. Agents on
  a key and agents with `home: person` need nothing.
- **Update every runner with AgentBus itself.** A runner of 0.7.6 or older gets
  no work from 0.7.7, since it can still lend your sign-in to such an agent. Its
  row on the Machines page says to update it.
