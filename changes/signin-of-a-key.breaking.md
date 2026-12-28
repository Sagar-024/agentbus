- **A cockpit sign-in is a login of a key, not a key.** It has no policy and
  owns nothing: what you do in the browser is done by its key, and the record
  names that key, with the sign-in beside it (`by.signin`). Ending a sign-in
  signs that browser out and ends nothing else; ending the key ends its
  sign-ins. `GET /api/v0/keys` no longer lists sign-ins: `GET
  /api/v0/keys/{id}/signins` lists a key's, and `DELETE
  /api/v0/keys/{id}/signins/{signin}` ends one. `GET /api/v0/keys/me` names the
  calling sign-in. New events `signin.created` and `signin.ended` record each
  one, and who ended it.
- **Sign in again** in every browser after the upgrade, with a new link from
  `agentbus open`: a sign-in made before 0.7.7 no longer works. Work made
  through it goes on, now under its key.
- **Policy lines and timers that named a sign-in's key match nothing now.** Name
  the key the browser signs in with instead, and sign in again.
- Up to 10 sign-ins per key; an eleventh ends the one used longest ago. Use is
  kept to the minute, and in the same minute one never used goes first (thanks
  to #708).
- A key's name may now start with the word cockpit.
