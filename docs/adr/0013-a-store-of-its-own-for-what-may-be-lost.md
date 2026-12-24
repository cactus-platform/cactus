---
status: accepted
---

# What may be lost has a Redis of its own

Cached replies, sessions and the copy of the settings are in a second Redis, the store. The first one
holds queues, which must never lose an entry. A cache must: it is useful when it is full and drops
what is used least. One Redis has one policy for both, so a full cache would stop deploys, or drop jobs.

The API's own memory would have been faster and needed no service. But it would be lost on every
restart, differ between replicas, and compete with the open connections. A call that uses no cache and
no session pays one short trip, which reads its settings.

The store is optional. Without it nothing is cached, settings come from Postgres, and only `stateful`
functions serve WebSockets.
