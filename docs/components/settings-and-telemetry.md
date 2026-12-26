---
description: The modules settings and insight.
---

# Settings and telemetry

## `settings`

Every timeout, size and limit is declared here once, with its default, its range and its description. A test compares this list with the
[settings page](../settings.md), so the page is always complete.

Values live in Postgres. The API copies them to the store, where each call reads them, so a change needs no restart.

## `insight`

`insight/telemetry` holds the measurements of a call (an *observation*), and the bus that carries log lines.

```mermaid
flowchart LR
  c1["Call"] --> obs["Observation"] --> q["Queue"]
  q --> ch[("ClickHouse")]
  q --> pr["/metrics"]
  q --> ot["OpenTelemetry collector"]
  c1 -->|"debug call"| x[("X-ray, in the store")]
  fn["Function output"] --> mem["Last 1000 lines, in memory"]
  fn --> ch
```

A call never waits for any of these. When a queue is full, data is dropped and counted.

How to use it: [Watching calls](../observability.md). Tables: [ClickHouse](../schemas/clickhouse.md).
