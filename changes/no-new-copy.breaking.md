- **Copy is retired: no new copy of your folder is made.** A turn that would
  need one (a session's first on a folder, the next after a close or a
  put-away, a fork from a checkpoint) ends failed and says so, and your folder
  is unchanged. A copy made before goes on working: more turns, Review, Apply,
  Update and Discard. What to do: apply or discard the work in each copy you
  want to finish. When AgentBus starts it lists the copies that hold work not
  yet applied, and nothing is deleted.
- **No agent is made or set to Copy.** An agent you saved in Copy mode keeps
  it and is never set to Direct for you. With no folder it works in a scratch
  of its own; on a folder it is refused until you set it to Direct. The start
  lists such agents.
- **`POST /api/v0/workspaces` needs `mode: direct`.** No mode, which meant
  copy, mode copy, several folders and `from` are refused with 410. A command
  (`shell`) on a folder is refused too: make a direct workspace on the folder
  and run it in a session there. An agent package that names no mode is
  refused on a create, with words that name it: send `mode: direct`.
