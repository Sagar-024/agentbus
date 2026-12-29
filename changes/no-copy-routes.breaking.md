- **The API of a copy's changes is gone, with Copy.** These answer 404: a turn's
  `/diff` and `/changes`; a workspace's `/changes`, `/outcome`, `/apply`,
  `/discard`, `/update` and `/close`; and `POST /api/v0/updates`. To see what a
  turn did, read `/api/v0/turns/{id}/tools` (its edits and commands) or
  `/record`, which lists no files any more.
- **The tool `update_files` is gone.** An agent another one asks is now pointed
  at that turn's tool calls.
- **Old records stay readable.** An old session still shows what was applied or
  discarded in its events.
- **A workspace no longer has `sandbox`, `asked`, `head_turn`, `applied_turn`,
  `discarded_at`, `closed` or `last_action`.** `mode` says
  what `sandbox` said. What happened to an old copy is in its sessions' events.
- **A session no longer has `sandbox` or `copy`.** Read its `mode`, and its
  workspace's `folder_ref` and `machine`.
- **`policy` on a turn's events** is absent for a turn with no folder. It said
  `copy`.
- **The setting `put_away_after_minutes` is gone.** A stored value is kept and
  not read.
- **The runner protocol moves no files.** Its blob routes and
  `POST /api/v0/runner/removed` answer 404. Files that old changes were made of
  stay where they are, in control's `blobs` folder and each runner's
  `blob-cache`. AgentBus does not read or remove them.
- A key whose lines name one of these actions, such as `applyWorkspace`, still
  loads. Such a line matches nothing now, and no key may do more than before.
