- **The record names what was refused in the box.** Each tool call whose result
  says "Operation not permitted" or "Read-only file system" is a `wall.refused`
  event with the call's id, its tool and its command, on macOS and Linux. On
  macOS it also has the path, when the result names a write the wall reported.
  When AgentBus saw only the words, the event says so (`refused.unconfirmed`):
  the system may have refused it, not the box. The turn's note names the same
  calls. A turn keeps 20 refused writes and 20 more calls, and counts the rest
  (`refused.more`, `refused.more_calls`).
- **A Claude tool result that AgentBus added a note after is in the record.** It
  had no `tool.completed` before.
