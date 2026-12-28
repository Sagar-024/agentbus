- **A session's row says whether your key started it:** `mine` on
  `GET /api/v0/sessions` and `GET /api/v0/sessions/{id}`, true for a session
  your key, a key below it that is not an agent's, or a browser sign-in of
  either began, false for one a turn, an automation or a command began. No key
  id comes with it.
