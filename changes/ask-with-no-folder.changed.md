- **An ask with no folder needs `createSession` on the asking turn's key.** A
  turn's `POST /api/v0/turns` that names no folder opens a new session, so a key
  that forbids `createSession` gets 403.
