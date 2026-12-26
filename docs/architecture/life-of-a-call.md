---
description: What happens between a request and its answer, in order.
---

# Life of a call

```mermaid
flowchart TD
  req(["Request to /run/..."]) --> tok["Read the caller's token, if any"]
  tok --> alias["Find the alias and its release"]
  alias -->|none| e404(["404"])
  alias --> route["Match method and path"]
  route -->|"no route, or not visible"| e404
  route --> acc{"May they call it?"}
  acc -->|no| e404
  acc -->|yes| cache{"Reply in the cache?"}
  cache -->|yes| done(["Answer"])
  cache -->|no| lim{"Below max_concurrency?"}
  lim -->|no| e429(["429"])
  lim -->|yes| pool{"Idle instance?"}
  pool -->|"yes: warm"| run["Send the event, wait for the result"]
  pool -->|"no: cold"| start["Read secrets, start an instance"] --> run
  run -->|"over the timeout"| e504(["504, instance stopped"])
  run --> done
```

Access is checked **before** an instance starts, so a refused call costs no cold start. A refusal is a 404 that looks like a missing
route, so it does not reveal what exists.

## How an instance is chosen

Instances are kept in a pool. One can be reused only by calls with the same:

- function version
- project and environment
- version of the secrets

So two environments never share an instance, and a changed secret leads to new instances. An instance serves **one call at a time**: ten calls at once need ten.

After a call it stays idle for `pool.idle_ttl` (5 minutes), at most `pool.max_idle` (4) of them. `warm: N` keeps N alive in addition.

## The conversation with the shim

The API writes one JSON event per line to the instance and reads the result the same way. The event carries the input, path parameters, headers, the raw
request if the function wants it, and a **pass**: a signed statement of which function is running and for whom.

What the function prints goes another way, and becomes [log lines](../observability.md) with the id of the call.

## Time limits

The function's `timeout` applies, or else `call.timeout`. It includes the cold start. When it runs out, the caller gets a 504 and the instance is stopped, because its
state is unknown.

## Other shapes

- [Event streams](../realtime.md#event-streams) hold their instance until they end.
- [WebSockets](../realtime.md) are a series of calls with a session between them, or one long call when `stateful`.
