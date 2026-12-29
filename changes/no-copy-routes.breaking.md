- **The API of a copy's changes is gone, with Copy.** These answer 404: a turn's
  `/diff` and `/changes`; a workspace's `/changes`, `/outcome`, `/apply`,
  `/discard`, `/update` and `/close`; and `POST /api/v0/updates`. To see what a
  turn did, read `/api/v0/turns/{id}/tools` (its edits and commands) or
  `/record`, which lists no files any more.
- **The tool `update_files` is gone.** An agent another one asks is now pointed
  at that turn's tool calls.
- **Old records stay readable.** An old session still shows what was applied or
  discarded in its events.
- A key whose lines name one of these actions, such as `applyWorkspace`, still
  loads. Such a line matches nothing now, and no key may do more than before.
