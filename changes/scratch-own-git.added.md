- **Git works in a scratch of its own:** when the first agent of a `scratch`
  `own` runs in the box, clone, config, hooks and commit work there as in any
  folder. Everything in that scratch runs in the box from then on, your own
  commands too; an agent of `"box": "none"` is refused there, and the refusal
  says to ask it with `scratch` `own`. Every other scratch, and your folder,
  keep the wall's guard of `.git/hooks` and `.git/config` as before.
