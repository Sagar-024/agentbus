- **`review_turn` is gone.** To have work checked, an agent asks a reviewer with
  `ask_agent`, and a script starts a turn on the reviewer. Either names what to
  review, such as "review PR #12 at commit abc123". The reviewer reads it with the GitHub integration's tools, or with
  git. Its result comes back as any asked agent's does.
- **`POST /api/v0/sessions` no longer takes `reviews`**, and its reply no longer
  has `reviews_workspace`. A request that sends `reviews` is refused with 400,
  as any unknown field is. A new `session.created` no longer has
  `reviews_turn` or `reviews_workspace`. Sessions recorded with them still
  read, unchanged. A key line that names `review_turn` still loads and still
  matches nothing.
