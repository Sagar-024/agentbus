- **An integration's tools can be read again without saving its token.** When
  the token gets more rights at the service, or the service offers more of the
  package's tools, `POST /api/v0/integrations/{id}/tools` reads the list again
  with the token kept (#826). A call of a tool the package offers and the list
  lacks reads it once more before it is refused, at most once in 10 minutes for
  each integration. The integration's answer names such tools in `unserved`.
