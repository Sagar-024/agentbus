- **Copy is retired, and an old copy takes no more turns. Before you upgrade,
  apply or discard what your copies hold.** Do it on the version you run now:
  let the turns that work in a copy end, then apply or discard each copy's work.
  After the upgrade AgentBus cannot. A turn or a command sent to a session that
  worked in a copy is refused. What still waited in the queue, an apply too,
  ends failed. Nothing runs, and your folder is unchanged. Start a new session.
- **AgentBus touches no copy any more.** The copies made before stay whole on
  their machine's disk, in `~/.local/share/agentbus-runner/work/copies` (or
  `work/copies` in your `AGENTBUS_RUNNER_HOME`). AgentBus does not show them or
  remove them. Once you need nothing in them, you can delete that folder
  yourself.
- **An agent's mode is set when it is made, and never changed.** No agent is
  made in Copy mode. One you saved in it is refused on a folder: make a new
  agent from Packages. You can still rename it, edit it or remove it, and its
  key keeps every line it had.
- **`POST /api/v0/workspaces` makes one kind of workspace: `mode: direct`, on
  one folder.** Any other mode, or none, is refused with 400, and so are
  `folders` and `from`, which are no fields any more. `start_agent` has no
  `mode`. A command on a folder needs a workspace: make one on the folder and
  run the command in a session there.
- A request sent before the upgrade and sent again after it with the same
  `idempotency_key` can be refused with 409. It never runs twice.
