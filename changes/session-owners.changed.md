- **A session belongs to keys,** written once as it is made (`owners` on
  `session.created`): the key that opened it, or every key of the turn that did.
  An agent sends work only to its own session and to those that belong to its
  own key, from any of its sessions. Work that began in a copy goes only to
  sessions opened from a copy.
- **An agent no longer sends to a session that an agent below it opened while
  answering you.** That was your work, not the first agent's.
- **An agent cannot go on with a session opened before 0.7.6,** other than its
  own. API keys can.
- **A session opened with `report: none`, or by a step of an automation, is
  below none.** An archive of the session that opened it leaves it alone.
