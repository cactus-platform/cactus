---
description: The optional history of calls, traces, logs and usage.
---

# ClickHouse

Only used when `CMAESTRO_CLICKHOUSE_URL` is set. The API creates the tables in the database `cactus`. Nothing is written until an administrator turns on
the [telemetry settings](../observability.md#turning-it-on).

Every row has its own `expires`, because each project chooses how long its data is kept. Expired rows are deleted by ClickHouse.

## `calls`

One row per call, refused ones included.

| Columns | About |
|---|---|
| `invocation`, `trace`, `parent`, `connection` | what the call is, and what it belongs to |
| `time`, `project`, `environment`, `function`, `version`, `release` | when, and which code |
| `method`, `route`, `caller` | `route` is the pattern, not the path; `caller` is a kind, not a person |
| `start`, `why`, `container` | cold, warm or cache, and the reason |
| `failed`, `status`, `error_code`, `exit` | the result |
| `total_us`, `instance_us`, `handler_us`, `first_byte_us`, `cpu_us` | times in microseconds |
| `bytes_in`, `bytes_out`, `memory` | sizes in bytes |

Sorted by `project, environment, function, time`.

## `spans`

The steps of traced calls: `trace`, `span`, `parent`, `invocation`, `project`, `environment`, `function`, `name`, `time`, `took_us`, `error`. Sorted by `trace, time`.

## `logs`

What functions printed: `seq`, `time`, `project`, `environment`, `function`, `version`, `invocation`, `level`, `message`. Secrets are removed before a line is written.

## `usage`

Samples of instances: `time`, `project`, `environment`, `function`, `instance`, `cpu_percent`, `memory`.

## `minutes`

Sums per minute and function, filled by the view `minutes_from_calls`: `calls`, `errors`, `refused`, `cold`, `cached`, and `took`, the state from which
p50, p95 and p99 are computed. Kept for 90 days.

## What is never stored

Payloads, headers, query strings, path parameters and names of callers. See
[what is stored](../observability.md#what-is-stored-and-what-is-not).
