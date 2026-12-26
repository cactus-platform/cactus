---
status: accepted
---

# Stages are environments in an order, and promotion reuses the release

A project can list `stages` in `cactus.yaml`. They are not a new kind of thing, only environments that
it already declares, in the order in which a release goes through them. Promotion serves the release of
one stage in the next: the images that were tested, with the variables of the target. Building again
could give something else.

The order comes from the last deployment to the main environment, as settings do, so that a branch or
a preview cannot open a shorter way to production. A project that never deployed there takes it from
its last deployment, or its first release could never be promoted.

A promotion names the deployment that the caller looked at, and is refused when the stage serves
another one since. It goes one stage further, never two. Pushing to a branch still deploys to its
environment: stages add a path, and lock nothing.
