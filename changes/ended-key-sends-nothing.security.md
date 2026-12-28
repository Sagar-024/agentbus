- **A turn whose key has ended sends nothing more out through AgentBus**: no call
  of an integration, no git, and no model call that control relays. It belongs to
  its agent's key and to every key of whoever asked for it, all the way up: when
  A asks B and B asks C, the end of A's key reaches B's turn and C's. It starts
  nothing new either, its timers and other ons end, and one that waits does not
  start. A turn that runs is not stopped: it
  may finish and hand in its work.
- **A cockpit sign-in's end cancels no waiting folder job**, such as an apply:
  what is asked through a sign-in belongs to the key it holds.
