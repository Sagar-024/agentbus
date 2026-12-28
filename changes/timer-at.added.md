- **A one-time timer starts one turn at one time.** `POST /api/v0/ons` takes
  `at` (a time with its offset) beside `every` and `cron`. At that time, or
  when AgentBus is back if it was away, it starts the turn once and is over.
