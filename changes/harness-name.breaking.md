- **A tool's name alone is no agent.** A turn that names `claude` needs an agent
  of that name; without one it is refused, and the refusal names the package that
  makes one.
- **Run `upgrade076` once** on a data folder of 0.7.4 or 0.7.5, with agentbus
  stopped. It makes no agents: it says which names you used, and which package
  to add. Old sessions on such a name take no more turns, and keys and agents
  they made stop. `upgrade074` is no longer in the release.
- It stops, changing nothing, when the shell's own key had ended or held lines,
  since commands could then do more than before. It says what to do.
- It also stops while a turn or a command runs or waits. Let it end or stop it
  first. It names the workspaces made for a command whose copy was never made,
  and goes on.
