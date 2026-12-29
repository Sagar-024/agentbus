- **An asked agent gets a scratch of its own.** When a turn in a folder or in a
  scratch asks an agent and names no place, the agent works in a new, empty
  scratch on the asker's machine. In 0.7.6 it worked where the asker worked. Now
  it does not see the asker's files or work that is not pushed. To share them,
  name the folder, send `scratch: asker`, or push a branch first. An API key's ask is unchanged.
- **The agents AgentBus ships are Direct.** Claude, Codex, Antigravity,
  OpenCode, Builder, Reviewer, Designer, Steward and Gap Scout edit the folder
  you start them on at once. The general four keep a limit: their keys forbid
  `permissions`.
- **Builder hands its work over as a pull request.** It pushes a branch and
  opens a pull request through the GitHub integration, and never merges. Its key
  now allows write on `Integration::github`, and only there.
