---
status: accepted
---

# Calls are observed in place, off by default, and dropped under load

Watching must not slow down what it watches. Every call fills one struct of a fixed size, taken from a
pool, and leaves it in a queue that never makes it wait. Reading settings, sums, databases and exports
happen after the reply. When the queue is full the observation is dropped and counted. We prefer a
hole in the history to a slower call. The OpenTelemetry SDK would have allocated for every span, so
traces are only written in its format on the way out.

Nothing is kept by default, because the output and timing of functions are the data of someone else.
Every kind of data is a time to live, 0 by default, that an admin has to allow before a project can ask
for it in `cactus.yaml`.
