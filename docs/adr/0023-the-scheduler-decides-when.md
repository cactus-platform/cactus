---
status: accepted
---

# The scheduler decides when, the API decides whether and how

Schedules, queues and retries need a process that remembers what is waiting. It could have been the API,
but there is one API process, and it holds instances and open connections: work that waits would be lost or
doubled with it. So a second program, the scheduler, keeps the Runs and decides when each begins. To run
one it asks the API, which checks that the environment still serves the function and calls it like any other.

The scheduler knows no release, no access rule and no secret, and starts no container. There is one way to run
a function, with the same limits, logs and measurements, whatever started it. It reads the full list of
triggers every 15 seconds instead of being told about changes: a message can be lost, and a list cannot.

It shares the Postgres server of the API, in a schema of its own, since queues of this size do not need
another system to run and back up. Several schedulers claim work with `FOR UPDATE SKIP LOCKED` and a lease.
Kafka was planned for this. It would have added a cluster, and still needed a database for delays, retries and
the history.

A platform without a scheduler works, and refuses to deploy what only a scheduler could start.
