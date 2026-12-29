In the box, a long Claude Code turn can shorten its conversation again. Before,
the box refused the folder Claude Code saves its sessions in, so each summary it
made was dropped, and a very long turn ended failed with "Prompt is too long"
(#877). A boxed turn now saves no session of Claude Code's own. Where own replay
does not carry the earlier turns (`-replay=false`), its next turn gets them as
text.
A session begun in a terminal, not by AgentBus, takes no Claude Code or OpenCode
turn in the box, and the turn ends failed saying why.
