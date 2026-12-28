- **A tool's name alone is no agent.** A turn that names `claude` needs an agent
  of that name; without one it is refused, and the refusal names the package that
  makes one.
- **Run `upgrade076` once** on a data folder of 0.7.4 or 0.7.5, with agentbus
  stopped. It saves an agent for each tool your turns named, on the key it had,
  so they go on as before. `upgrade074` is no longer in the release.
- It stops, changing nothing, where something could do more than before: when the
  shell's own key had ended or held lines, or when a key's line would not say the
  same of a tool that needs a new name. It says what to do.
- It also stops while a turn or a command runs or waits. Let it end or stop it
  first. It names the workspaces made for a command whose copy was never made,
  and goes on.
