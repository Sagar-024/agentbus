- **Copy is retired, and an old copy takes no more turns. Before you upgrade,
  apply or discard what your copies hold.** Do it on the version you run now:
  let the turns that work in a copy end, then apply or discard each copy's work.
  After the upgrade AgentBus cannot apply, discard, update or close a copy. A
  turn or a command sent to a session that works in one is refused with 410, and
  one that still waited in the queue ends failed. Nothing runs, and your folder
  is unchanged.
- **AgentBus touches no copy any more.** The copies made before stay on their
  machine's disk, whole, also when you archive their session. So do the stored
  contents of old changes. The storage report still shows how much room they
  take. When AgentBus starts and knows of such a copy, it says so in one line.
- **An old Copy session still opens and can be searched.** To go on, start a new
  session and ask its agent to continue from the old one. It works in a scratch
  of its own, or in your folder when you name it.
- **No agent is made or set to Copy.** An agent you saved in Copy mode keeps
  it and is never set to Direct for you. With no folder it works in a scratch
  of its own; on a folder it is refused until you set it to Direct. The start
  lists such agents.
- **`POST /api/v0/workspaces` needs `mode: direct`.** No mode, which meant
  copy, mode copy, several folders and `from` are refused with 410. A command
  (`shell`) on a folder is refused too: make a direct workspace on the folder
  and run it in a session there. An agent package that names no mode is
  refused on a create, with words that name it: send `mode: direct`.
