package queue

// Copy is retired (0.7.7): no new copy of a person's folder is made, by any
// path. A copy that exists goes on working: its turns, apply, update, discard,
// checkpoints and its changes. The runner decides it where every copy is made
// (runner.isolate); control refuses earlier where it already knows a request
// would need one. The words are fixed, and the same on every path.

// CopyRetired is why a turn that would need a new copy did not start.
const CopyRetired = "Copy is retired, so no new copy was made. Your folder is unchanged and nothing was lost. " +
	"Start a new session: it works in a scratch of its own, or in the folder when you name it."

// CopyAgentRetired is why a new session of an agent saved in Copy mode is
// refused on a folder. Nothing was made, and the request's key was not used.
// The agent is never switched to direct for it: a direct agent edits the
// person's folder at once, and nobody chose that.
func CopyAgentRetired(agent string) string {
	return "agent " + agent + " is saved in Copy mode, and Copy is retired, so no new copy was made and nothing was started. " +
		"Your folder is unchanged and nothing was lost. " +
		"To go on, set the agent to Direct (mode direct), so it works in the folder itself, " +
		"or ask it with no folder, so it works in a scratch of its own."
}

// CopyWorkspaceRetired is why POST /api/v0/workspaces refuses a workspace of
// mode copy, one made from another's copy (from) included. Nothing was made.
const CopyWorkspaceRetired = "Copy is retired, so no workspace of mode copy is made any more, and none was made. " +
	"Your folder is unchanged. Send mode direct to work in the folder itself, " +
	"or start a session with no folder: it works in a scratch of its own."

// CommandNoMode is why a command (shell), which has no mode, is refused on a
// folder: it ran in a new copy there, and Copy is retired. Nothing was made.
// The way that works runs it in the folder itself, as the person asks; it is
// never put there without their asking.
const CommandNoMode = "A command has no mode, and on a folder it ran in a new copy, which Copy, now retired, no longer makes: " +
	"nothing was made and nothing ran. Your folder is unchanged. " +
	"To run it in the folder itself, make a workspace of mode direct on that folder (POST /api/v0/workspaces with mode direct) " +
	"and run the command in a session there. Or send no folder: it runs in a scratch of its own."
