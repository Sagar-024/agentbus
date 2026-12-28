- **An asked agent gets a scratch of its own.** When a turn in a folder or in a
  scratch asks an agent and names no place, the agent works in a new, empty
  scratch on the asker's machine. It no longer sees the asker's files or work
  that is not pushed. To share them, name the folder, send `scratch: asker`, or
  push a branch first. An ask from a Copy session still works in that copy. An
  API key's ask is unchanged.
- **The agents AgentBus ships are Direct.** Claude, Codex, Antigravity,
  OpenCode, Builder, Reviewer, Designer, Steward and Gap Scout no longer ask for
  Copy. One you add now edits the folder you start it on at once. The general
  four keep the limits a Copy agent had: their keys forbid `permissions` and
  `applyWorkspace`. An agent you already saved keeps its mode and its key.
- **Builder hands its work over as a pull request.** It pushes a branch and
  opens a pull request through the GitHub integration, and never merges. Its key
  now allows write on `Integration::github`, and only there.
