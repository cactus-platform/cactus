---
status: accepted
---

# Triggers start a function, destinations receive its result

The libraries spoke of entries, exits, `then`, `pre` and `post`. Only HTTP and WebSocket entries did
anything: the others were recorded and skipped, so a function with a `cron` entry looked deployed and
never ran. There are now two words. A trigger starts a function, and a destination takes the result of
one that nobody waits for.

Every kind of trigger is a row of one table (`build/trigger`), with its parameters, whether someone waits
for the answer, and whether Cactus supports it. A kind that is not supported fails the deploy. So do the
options that never had an effect: whoever wrote `then=["notify"]` expects `notify` to run, and it is
better to learn at the deploy that it does not. Projects that deployed with them have to remove them.

The stored specification keeps the field `entries`. Renaming it would need every stored version to be
migrated, or read in two ways for ever, and nobody outside Cactus sees the name.
