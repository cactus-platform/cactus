# Middlewares run in the function's instance

Auth checks and middlewares are part of the function's image and run in its shim. As functions of
their own they could be shared between languages, but every request would pay for another call, and
sometimes for another cold start. The consequence is that a shim which does not know them would skip
them silently, so libraries and shims refuse to start when they disagree.
