- **Automations start on a schedule or an event.** `on.schedule` takes `every`,
  or `cron` with `timezone`; `on.event` starts a run when a turn ends, filtered
  by agent, session or the automation that asked. `with` gives the inputs as you
  add it. An automation belongs to the key that added it, and such a run acts with
  that key: the dry run shows what it asks of it, and an add your key does not
  allow is refused. Its result comes back to the session it was added from. A
  start while the last run works is skipped, and an automation never starts for
  work it is on the way to: `on.skipped` says why.
- **Ending a key ends its automations**, and those of the keys below it: nothing
  starts them again, and their open runs end and start no further step. So does a
  run started with such a key. A turn of it that runs may finish. `GET /api/v0/keys/{id}/made` lists them first
  (`ends.automations`).
- **Automations: a step may run another automation.** The step ends when that
  run does, with its outputs, and a stop reaches it.
- **Agents find and run automations.** `GET /api/v0/automations?q=` lists those
  your key may run, and the tool `run_automation`, there on
  every install, runs one.
- **A step that failed by itself says so in a run stopped after it**, with its
  reason.
